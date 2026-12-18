package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Bound separately from the staged handoff until the successor admits its first turn.
type firstPromptContext struct {
	AgentServer, SessionID string
	Block                  methods.ConversationContentBlock
}

func (s *Service) firstPromptContext(ctx context.Context, v View) (*methods.ConversationContentBlock, error) {
	var saved *firstPromptContext
	if err := s.nav.ReadControlState(ctx, "ownedFirstPrompt/"+v.ID, &saved); err != nil {
		return nil, err
	}
	if saved != nil && saved.SessionID == v.SessionID && saved.AgentServer == v.AgentServer {
		return &saved.Block, nil
	}
	return nil, nil
}

type ownedHandoff struct {
	StageSeq int64
	methods.ConversationHandoffChanged
	Source    methods.ConversationBindingIdentity
	Snapshot  methods.ConversationHandoffSnapshot
	CreatedAt string
}

// Reopening a staged conversation can mark it read or refresh the source
// configuration. Accept only a contiguous, fully inspected page of those
// events. Content, new turns, rebases and leg changes invalidate the snapshot.
func (p *ownedHandoff) acceptsHead(head int64, rows []methods.ConversationEvent) bool {
	if head-p.StageSeq != int64(len(rows)) {
		return false
	}
	for i, row := range rows {
		if row.Seq != p.StageSeq+int64(i)+1 {
			return false
		}
		switch row.Kind {
		case "summaryChanged":
			var summary methods.ConversationSummaryChanged
			if json.Unmarshal(row.Data, &summary) != nil || len(summary.ChangedFields) != 1 ||
				summary.ChangedFields[0] != "unreadThrough" || summary.UnreadThrough == nil {
				return false
			}
		case "configState":
			var config struct{ LegID string }
			if json.Unmarshal(row.Data, &config) != nil || config.LegID != p.Source.LegID {
				return false
			}
		case "acp":
			var frame struct {
				Method string
				Params struct {
					SessionID string
					Update    struct{ SessionUpdate string }
				}
			}
			if json.Unmarshal(row.Data, &frame) != nil || frame.Method != "session/update" ||
				frame.Params.SessionID != p.Source.SessionID || frame.Params.Update.SessionUpdate != "config_option_update" {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func (d *OwnedSessions) StageHandoff(ctx context.Context, p methods.ConversationStageHandoff) (methods.ConversationAck, error) {
	// Establish host visibility before looking up even a duplicate receipt.
	v, err := d.s.view(ctx, p.ConversationID)
	if err != nil {
		return methods.ConversationAck{}, err
	}
	if v.Archived {
		return methods.ConversationAck{}, acpnav.ErrOwnedNotFound
	}
	// Freeze only a snapshot safe to persist, before hashing the command.
	if p.Snapshot != nil && d.s.callers != nil {
		raw, err := json.Marshal(p.Snapshot)
		if err != nil {
			return methods.ConversationAck{}, err
		}
		if !bytes.Equal(raw, d.s.callers.RedactCallerTokens(raw)) {
			return methods.ConversationAck{}, invalidOwned("snapshot contains private host context")
		}
	}
	r, err := d.s.beginOwned(ctx, p.ConversationCommand, "stageHandoff", p)
	if r.release == nil {
		return r.ack, err
	}
	defer r.release()
	v, err = d.s.view(ctx, v.ID)
	if err != nil {
		return r.ack, err
	}
	b, _, err := d.s.nav.OwnedImportBinding(ctx, v.ID)
	if err != nil {
		return r.ack, err
	}
	var old *ownedHandoff
	if err = d.s.nav.ReadControlState(ctx, "ownedHandoff/"+v.ID, &old); err != nil {
		return r.ack, err
	}
	var opened methods.ConversationOpenResult
	if err = d.s.nav.ReadControlState(ctx, "ownedOpen/"+v.ID, &opened); err != nil {
		return r.ack, err
	}
	_, busy := d.s.owned.live.Load(v.ID)
	target := acpproxy.NormalizeAgentServerName(p.TargetAgentServer)
	err = d.s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error {
		var after int64
		limit := 1
		if old != nil {
			after, limit = old.StageSeq, methods.ConversationPageSize
		}
		head, rows, err := tx.HeadPage(after, limit)
		if err != nil {
			return err
		}
		switch {
		case opened.ReadOnly || v.Archived:
			r.rejection = ownedError("READ_ONLY", "Read-only conversation")
		case busy || ownedBusy(v):
			r.rejection = ownedError("BUSY", "Conversation is active")
		case b == nil || b.LegID != p.ExpectedLeg || head != p.SourceHeadSeq || (old != nil && (old.Source != *b || (target != b.AgentServer && !old.acceptsHead(head, rows)))):
			r.rejection = ownedError("STALE_REVISION", "Source leg or head changed")
		case old == nil && (target == b.AgentServer || p.Snapshot == nil || p.Snapshot.SchemaVersion != 1):
			r.rejection = ownedError("STALE_REVISION", "A frozen source snapshot is required")
		}
		if r.rejection != nil {
			return r.save(tx, 0)
		}
		pending := old
		if pending == nil {
			pending = &ownedHandoff{Source: *b, CreatedAt: d.now().UTC().Format(time.RFC3339Nano), Snapshot: *p.Snapshot, ConversationHandoffChanged: methods.ConversationHandoffChanged{HandoffID: p.CommandID, SourceLeg: b.LegID, SourceHeadSeq: head, Phase: "staged"}}
		} else {
			pending.Phase = "redirected"
			if p.Snapshot != nil {
				pending.Snapshot.Context = p.Snapshot.Context
			}
		}
		pending.TargetAgentServer = target
		if target == b.AgentServer {
			pending.Phase = "reverted"
		}
		seq, err := tx.Append("handoffChanged", pending.ConversationHandoffChanged)
		if err != nil {
			return err
		}
		pending.StageSeq = seq
		if pending.Phase == "reverted" {
			pending = nil
		}
		if err = tx.SetControlRecord("ownedHandoff/"+v.ID, pending); err != nil {
			return err
		}
		return r.save(tx, seq)
	})
	return r.result(err)
}

func (d *OwnedSessions) switchDraftAgentLocked(ctx context.Context, id, expected, target string) error {
	if target == "" || expected == "" {
		return invalidOwned("missing draft agent")
	}
	v, err := d.s.view(ctx, id)
	if err != nil {
		return err
	}
	if v.Archived || v.SessionID != "" || v.AgentServer != expected {
		return acpnav.ErrOwnedImportStale
	}
	if err = d.s.nav.EnrollOwned(ctx, id, nil); err != nil {
		return err
	}

	var draft *methods.ConversationOpen
	if err = d.s.nav.ReadControlState(ctx, "ownedDraft/"+id, &draft); err != nil {
		return err
	}
	if draft != nil {
		draft.AgentServer = &target
		if draft.Setup != nil {
			draft.Setup.NewSessionMeta = nil
		}
	}
	err = d.s.nav.WriteOwnedBinding(ctx, id, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
		now := d.now().UTC().Format(time.RFC3339Nano)
		res, err := db.ExecContext(ctx, `UPDATE conversations SET agent_server=?,updated_at=?,touched_at=?,metadata_json=CASE WHEN metadata_json='' THEN '' ELSE json_remove(metadata_json,'$.sessionConfig') END WHERE id=? AND agent_server=? AND session_id IS NULL AND archived=0`, target, now, now, id, expected)
		if err = oneOwnedRow(res, err); err != nil {
			return err
		}
		return tx.SetControlRecord("ownedDraft/"+id, draft)
	})
	if err == nil {
		d.s.nav.NotifyDidChange(ctx, d.s.owned.g)
	}
	return err
}

func (d *OwnedSessions) prepareSendLocked(ctx context.Context, id, caller string, initial *spawnDefault, explicit *methods.ConversationDraftConfig, admit func(View, *methods.ConversationContentBlock) error) error {
	var draft methods.ConversationOpen
	var pending *ownedHandoff
	var out methods.ConversationOpenResult
	var err error
	if emptyReplacement(ctx, id) != nil {
		// The caller already witnessed the restore failure under the conversation lock.
		err = d.s.nav.ReadControlState(ctx, "ownedOpen/"+id, &out)
	} else {
		out, err = d.openConversationLocked(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, caller, openForSend)
	}
	if err != nil {
		return err
	}
	revision := out.Revision
	if out.ReadOnly {
		return ownedError("READ_ONLY", "Read-only conversation")
	}
	v, err := d.s.view(ctx, id)
	if err != nil {
		return err
	}
	if err = d.s.checkPromptEscalation(ctx, v, caller, "sending to"); err != nil {
		return err
	}
	if err = d.s.nav.ReadControlState(ctx, "ownedHandoff/"+id, &pending); err != nil {
		return err
	}
	replacement := emptyReplacement(ctx, id)
	if replacement != nil && (pending != nil || out.Binding == nil || out.Binding.ConversationBindingIdentity != replacement.binding) {
		return acpnav.ErrOwnedImportStale
	}
	if explicit != nil && pending == nil && v.SessionID != "" {
		return invalidOwned("Draft config requires a new session")
	}
	if pending == nil && v.SessionID != "" && replacement == nil {
		return admit(v, nil)
	}
	if _, busy := d.s.owned.live.Load(id); (busy || ownedBusy(v)) && replacement == nil {
		return ownedError("BUSY", "Conversation is active")
	}
	if pending != nil {
		head, rows, err := d.s.nav.OwnedHeadPage(ctx, id, pending.StageSeq, methods.ConversationPageSize)
		if err != nil {
			return err
		}
		if out.Binding == nil || pending.Source != out.Binding.ConversationBindingIdentity || !pending.acceptsHead(head, rows) {
			return acpnav.ErrOwnedImportStale
		}
	}
	if pending == nil {
		if err = d.s.nav.ReadControlState(ctx, "ownedDraft/"+id, &draft); err != nil {
			return err
		}
	}

	if initial != nil && (pending != nil || replacement != nil || v.SessionID != "") {
		return acpnav.ErrOwnedImportStale
	}
	var cleanup *handoffSource
	if pending != nil {
		cleanup = d.handoffSource(id, pending.Source, out.State.Capabilities)
	}
	source := v
	v.AgentServer = acpproxy.NormalizeAgentServerName(v.AgentServer)
	if pending != nil {
		v.AgentServer = pending.TargetAgentServer
	}
	v.SessionID = ""
	v.ConfigOptions = nil
	v.Modes = nil
	binding := methods.ConversationBindingIdentity{LegID: uuid.NewString(), AgentServer: v.AgentServer}
	var selections Args
	if pending == nil {
		selections, _, err = savedConfiguration(source.Metadata)
		if err != nil {
			return err
		}
	}
	if explicit != nil {
		if selections.Config == nil {
			selections.Config = make(map[string]any)
		}
		for id, raw := range explicit.Selections {
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				return err
			}
			selections.Config[id] = value
		}
		if explicit.ModeID != "" {
			selections.Mode = explicit.ModeID
		}
	}
	defaults, err := d.agentDefaults(ctx, v.AgentServer)
	if err != nil {
		return err
	}
	releaseAgent, err := d.reserveAgent(ctx, v.AgentServer)
	if err != nil {
		return err
	}
	var readOnly bool
	caps, agentInfo, err := d.capabilities(ctx, v.AgentServer)
	if err != nil {
		releaseAgent()
		return err
	}
	err = d.s.createOwnedSessionLocked(ctx, v, func(target *View) error {
		meta := ownedSessionMeta(v.AgentServer, agentInfo)
		if meta == nil {
			meta = map[string]any{}
		}
		meta["enabled_tools"] = []string{}
		if draft.Setup != nil {
			if draft.Setup.NewSessionMeta != nil {
				raw, err := json.Marshal(draft.Setup.NewSessionMeta)
				if err != nil {
					return err
				}
				if err = json.Unmarshal(raw, &meta); err != nil {
					return err
				}
				delete(meta, "useHostContext")
				if draft.Setup.NewSessionMeta.UseHostContext && caps.PromptCapabilities.EmbeddedContext {
					if code, ok := meta["claudeCode"].(map[string]any); ok {
						options, ok := code["options"].(map[string]any)
						if !ok {
							options = map[string]any{}
							code["options"] = options
						}
						var userPrompt string
						if target.WorkspacePath != "" && target.WorkspacePath != "IDE" && target.WorkspacePath != "CHAT" {
							project, err := d.s.nav.GetProjectSettings(ctx, &methods.ACPNavGetProjectSettingsParams{Path: target.WorkspacePath}, nil)
							if err == nil {
								userPrompt = project.Settings.UserPrompt
							}
						}
						var version string
						if d.initialize.ClientInfo != nil {
							version = d.initialize.ClientInfo.Version
						}
						options["appendSystemPrompt"] = ownedHostContext(version, userPrompt)
					}
				}
			}
			if draft.Setup.SandboxDefinitionID != nil {
				delete(meta, "enabled_tools")
				meta["sandbox_definition_id"] = *draft.Setup.SandboxDefinitionID
			}
		}

		resp, err := d.s.agent.NewSession(ctx, &methods.ACPNewSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: target.AgentServer}, NewSessionRequest: acpsdk.NewSessionRequest{Cwd: target.Cwd, McpServers: []acpsdk.McpServer{}, Meta: meta}}, d.s.owned.g)
		if err != nil {
			var rejected *jsonrpc2.WireError
			if errors.As(err, &rejected) {
				return &ownedNewRejection{err}
			}
			return err
		}
		target.SessionID = string(resp.SessionId)
		if target.SessionID == "" {
			return errors.New("agent returned empty session ID")
		}
		readOnly, _ = resp.Meta["camber/read_only"].(bool)
		target.ConfigOptions, target.Modes = captureConfig(resp)
		if initial != nil {
			// Native creation applies the caller and parent selections against this
			// exact response below the session/new boundary, in legacy setter order.
			*initial = spawnDefault{conversation: target.ID, agent: target.AgentServer, session: target.SessionID, options: bytes.Clone(target.ConfigOptions), modes: bytes.Clone(target.Modes)}
			if source, ok := d.s.agent.(ownedGenerationSource); ok {
				initial.generation, err = source.OwnedGeneration(target.AgentServer)
				if err != nil {
					return err
				}
			}
			return setOwnedSeedConfig(target)
		}
		return d.prepareDraftConfig(target, resp, defaults, selections)
	}, func(target View, frames []json.RawMessage) error {
		binding.SessionID = target.SessionID
		out := boundResult(binding, target.Cwd, target.WorkingDirectories, revision+1)
		out.State.HistoryState = "empty"
		out.State.Capabilities = caps
		if owner := d.s.owned.routes[sessionKey{binding.AgentServer, binding.SessionID}]; owner != "" {
			return acpnav.ErrOwnedBindingConflict
		}
		var info replaySessionInfo
		for _, frame := range frames {
			info.observe(frame)
		}
		out.ReadOnly = readOnly || (info.ReadOnly != nil && *info.ReadOnly)
		out.State.ReadOnly = out.ReadOnly
		finish := func(tx *acpnav.OwnedTx, db *sql.Tx) error {
			if err := replacement.checkPublish(ctx, db, source); err != nil {
				return err
			}
			if err := writeOwnedSuccessor(ctx, tx, db, source, out, pending); err != nil {
				return err
			}
			if _, err := tx.Append("sessionBound", out.Binding); err != nil {
				return err
			}
			// On the first interactive send a saved draft preview gives way to
			// the first prompt. Subsequent provider titles still take priority.
			if initial == nil && source.SessionID == "" && source.Title != "" && source.Title != "New conversation" && !out.ReadOnly && methods.ClientOriginFromContext(ctx) != "control" {
				if err := tx.ApplyOwnedDraftTitleReset(methods.ConversationDraftTitleReset{ExpectedTitle: source.Title, SessionID: binding.SessionID}); err != nil {
					return err
				}
			}
			for _, frame := range frames {
				if _, err := tx.Append("acp", frame); err != nil {
					return err
				}
			}
			if len(target.Metadata) > 0 {
				if _, err := db.ExecContext(ctx, `UPDATE conversations SET metadata_json=json_patch(json_remove(coalesce(nullif(metadata_json,''),'{}'),'$.sessionConfig'),?) WHERE id=?`, string(target.Metadata), id); err != nil {
					return err
				}
			}
			if _, err := tx.Append("sessionState", out.State); err != nil {
				return err
			}
			return saveOpenProjection(tx, target, out, true, info.Commands)
		}
		err := d.s.nav.WriteOwnedBinding(ctx, id, finish)
		if err != nil {
			return err
		}
		if pending != nil || replacement != nil {
			delete(d.s.owned.routes, sessionKey{source.AgentServer, source.SessionID})
		}
		d.s.owned.staging[target.AgentServer] = nil
		readOnly = out.ReadOnly
		v = target
		return d.s.owned.bindLocked(target)
	})
	releaseAgent()
	if err != nil {
		return err
	}
	if cleanup != nil {
		if err := d.closeHandoffSource(ctx, *cleanup); err != nil {
			slog.Warn("source session close deferred", "conversation", id, "error", err)
		}
	}
	d.s.nav.NotifyDidChange(ctx, d.s.owned.g)
	if readOnly {
		return ownedError("READ_ONLY", "Read-only conversation")
	}
	if initial != nil {
		d.remember(id, binding, isClaudeAdapter(binding.AgentServer, agentInfo))
		return admit(v, nil)
	}
	beforeOptions, beforeModes := v.ConfigOptions, v.Modes
	if err = d.restoreOwnedConfig(ctx, &v, caller); err != nil {
		d.s.owned.captureMu.Lock()
		delete(d.s.owned.routes, sessionKey{v.AgentServer, v.SessionID})
		d.s.owned.captureMu.Unlock()
		return d.s.closeRefusedRestore(ctx, v, &restoreRefusedError{err}, d.s.owned.g)
	}
	if !bytes.Equal(beforeOptions, v.ConfigOptions) || !bytes.Equal(beforeModes, v.Modes) {
		if err = d.syncOwnedNavConfig(ctx, v); err != nil {
			return err
		}
		var current methods.ConversationOpenResult
		var commands []methods.ConversationAvailableCommand
		if err = d.s.nav.ReadControlState(ctx, "ownedOpen/"+id, &current); err != nil {
			return err
		}
		if err = d.s.nav.ReadControlState(ctx, "ownedCommands/"+id, &commands); err != nil {
			return err
		}
		if err = d.s.nav.OwnedWrite(ctx, id, func(tx *acpnav.OwnedTx) error { return saveOpenProjection(tx, v, current, true, commands) }); err != nil {
			return err
		}
	}
	d.remember(id, binding, isClaudeAdapter(binding.AgentServer, agentInfo))
	if err = d.s.checkPromptEscalation(ctx, v, caller, "sending to"); err != nil {
		return err
	}
	if pending != nil {
		return admit(v, pending.Snapshot.Context)
	}
	return admit(v, nil)
}

func writeOwnedSuccessor(ctx context.Context, tx *acpnav.OwnedTx, db *sql.Tx, v View, out methods.ConversationOpenResult, p *ownedHandoff) error {
	if p != nil {
		// Recheck inside the write transaction in case the source changed
		// while the target provider was starting.
		head, rows, err := tx.HeadPage(p.StageSeq, methods.ConversationPageSize)
		if err != nil {
			return err
		}
		if !p.acceptsHead(head, rows) {
			return acpnav.ErrOwnedImportStale
		}
	}
	ordinal, err := bindOwnedSuccessor(ctx, db, v, *out.Binding, out.Revision, p)
	if err != nil {
		return err
	}
	if p != nil {
		if b := p.Snapshot.Context; b != nil {
			if _, err := db.ExecContext(ctx, `CREATE TRIGGER IF NOT EXISTS owned_delete_first_prompt AFTER DELETE ON conversations
 BEGIN DELETE FROM metadata WHERE key='control/ownedFirstPrompt/'||OLD.id; END`); err != nil {
				return err
			}
			if err := tx.SetControlRecord("ownedFirstPrompt/"+v.ID, firstPromptContext{AgentServer: out.Binding.AgentServer, SessionID: out.Binding.SessionID, Block: *b}); err != nil {
				return err
			}
		}
		leg := methods.ConversationLegacyLeg{ConversationMaterializedHistory: p.Snapshot.ConversationMaterializedHistory, HandoffID: p.HandoffID, Source: p.Source, Target: out.Binding.ConversationBindingIdentity, Ordinal: ordinal, CreatedAt: &p.CreatedAt}
		if _, err := tx.Append("legacyLeg", leg); err != nil {
			return err
		}
		event := p.ConversationHandoffChanged
		event.Phase = "committed"
		if _, err := tx.Append("handoffChanged", event); err != nil {
			return err
		}
		if err := tx.SetControlRecord("ownedHandoff/"+v.ID, nil); err != nil {
			return err
		}
	}
	return nil
}

func bindOwnedSuccessor(ctx context.Context, tx *sql.Tx, v View, b methods.ConversationBinding, revision int64, p *ownedHandoff) (int, error) {
	names := []string{b.AgentServer, b.AgentServer, b.AgentServer}
	if b.AgentServer == acpproxy.DefaultAgentServerName {
		names[1], names[2] = "default", ""
	}
	var used bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversations WHERE agent_server IN (?1,?2,?3) AND session_id=?4)
 OR EXISTS(SELECT 1 FROM owned_legs WHERE agent_server IN (?1,?2,?3) AND session_id=?4)
 OR EXISTS(SELECT 1 FROM conversation_legs WHERE committed=1 AND ((agent_server IN (?1,?2,?3) AND session_id=?4) OR (target_agent_server IN (?1,?2,?3) AND target_session_id=?4)))`, names[0], names[1], names[2], b.SessionID).Scan(&used)
	if err != nil {
		return 0, err
	}
	if used {
		return 0, acpnav.ErrOwnedBindingConflict
	}
	var previousRevision int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(import_revision),0) FROM owned_legs WHERE conversation_id=?", v.ID).Scan(&previousRevision); err != nil {
		return 0, err
	}
	if previousRevision+1 != revision {
		return 0, acpnav.ErrOwnedImportStale
	}
	res, err := tx.ExecContext(ctx, `UPDATE conversations SET agent_server=?,session_id=?,cwd=?,metadata_json=CASE WHEN metadata_json='' THEN '' ELSE json_remove(metadata_json,'$.sessionConfig') END WHERE id=? AND agent_server=? AND coalesce(session_id,'')=? AND archived=0`, b.AgentServer, b.SessionID, b.Cwd, v.ID, v.AgentServer, v.SessionID)
	if err = oneOwnedRow(res, err); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO owned_legs(conversation_id,leg_id,agent_server,session_id,import_revision) VALUES(?,?,?,?,?)`, v.ID, b.LegID, b.AgentServer, b.SessionID, revision)
	if err != nil || p == nil {
		return 0, err
	}
	events, err := json.Marshal(p.Snapshot.Events)
	if err != nil {
		return 0, err
	}
	turns, err := json.Marshal(p.Snapshot.Turns)
	if err != nil {
		return 0, err
	}
	plan, err := json.Marshal(p.Snapshot.Plan)
	if err != nil {
		return 0, err
	}
	var ordinal int
	err = tx.QueryRowContext(ctx, `INSERT INTO conversation_legs(handoff_id,conversation_id,ordinal,agent_server,session_id,target_agent_server,target_session_id,schema_version,events_json,turns_json,plan_json,created_at,committed)
 VALUES(?,?,(SELECT coalesce(max(ordinal),-1)+1 FROM conversation_legs WHERE conversation_id=?),?,?,?,?,1,?,?,?,?,1) RETURNING ordinal`, p.HandoffID, v.ID, v.ID, v.AgentServer, v.SessionID, b.AgentServer, b.SessionID, string(events), string(turns), string(plan), p.CreatedAt).Scan(&ordinal)
	return ordinal, err
}

func oneOwnedRow(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return acpnav.ErrOwnedImportStale
	}
	return err
}

// ownedNewRejection marks a witnessed negative reply, as distinct from a
// lost response or a conflicting identity returned by a successful create.
type ownedNewRejection struct{ error }

func (e *ownedNewRejection) Unwrap() error { return e.error }

// Keep the command metadata identical to the resource used for ordinary first prompts.
func ownedHostContext(version, project string) string {
	text := "<camber-system-instructions>\n# Amber Host Context\n\nYou are running within Amber via the Agent Client Protocol (ACP). Amber is a GUI application for working with agents.\n\n"
	if version = strings.TrimSpace(version); version != "" {
		text += "Amber version: " + version + "\n"
	}
	if project = strings.TrimSpace(project); project != "" {
		text += "\n<project-instructions>\n" + project + "\n</project-instructions>\n"
	}
	return text + "</camber-system-instructions>"
}
