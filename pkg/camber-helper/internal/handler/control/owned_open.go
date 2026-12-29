package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// OwnedSessions is scoped to the elected v2 writer. Construct once, after SetupOwnedHost.
type OwnedSessions struct {
	agentGates       sync.Map // normalized agent -> capacity-one preparation gate
	s                *Service
	initialize       acpsdk.InitializeRequest
	mu               sync.Mutex
	warm             map[string]ownedWarm
	pendingCloses    []handoffSource
	visibilityDriven bool
	visible          map[string]map[string]viewLease
	now              func() time.Time
}

type viewLease struct {
	until   time.Time
	focused bool
}

type ownedWarm struct {
	binding methods.ConversationBindingIdentity
	since   time.Time
	claude  bool
}

func NewOwnedSessions(s *Service, initialize acpsdk.InitializeRequest) *OwnedSessions {
	return &OwnedSessions{s: s, initialize: initialize, warm: make(map[string]ownedWarm), visible: make(map[string]map[string]viewLease), now: time.Now}
}

// caller is the already resolved CLI conversation ID. Endpoint authorization
// belongs to the adapter, before it invokes the driver.
func (d *OwnedSessions) Open(ctx context.Context, p methods.ConversationOpen, caller string) (methods.ConversationOpenResult, error) {
	release, err := d.s.lockConversation(ctx, p.ConversationID)
	if err != nil {
		return methods.ConversationOpenResult{}, err
	}
	defer release()
	if err := checkOwnedSource(ctx); err != nil {
		return methods.ConversationOpenResult{}, err
	}
	return d.openConversationLocked(ctx, p, caller, openForView)
}

func (d *OwnedSessions) openLocked(ctx context.Context, p methods.ConversationOpen, caller string) (out methods.ConversationOpenResult, err error) {
	return d.openConversationLocked(ctx, p, caller, openForProvider)
}

type openPurpose int

const (
	openForView openPurpose = iota
	openForProvider
	openForSend
)

func (d *OwnedSessions) openConversationLocked(ctx context.Context, p methods.ConversationOpen, caller string, purpose openPurpose) (out methods.ConversationOpenResult, err error) {
	if p.ConversationID == "" || d.s.owned.ctx == nil {
		return out, invalidOwned("missing conversation or uninitialized driver")
	}
	if err = context.Cause(d.s.owned.ctx); err != nil {
		return out, err
	}
	if p.Intent != "view" && p.Intent != "draft" && p.Intent != "inspect" {
		return out, invalidOwned("unknown open intent")
	}
	if p.ExpectedDraftCwd != nil && (p.Intent != "draft" || p.Cwd == nil || p.ExpectedDraftAgentServer != nil || p.Setup != nil) {
		return out, invalidOwned("invalid draft directory change")
	}
	if p.ExpectedDraftAgentServer != nil {
		if p.Intent != "draft" || p.AgentServer == nil || p.Setup != nil || p.Workspace != nil || p.Cwd != nil || p.WorkingDirectories != nil {
			return out, invalidOwned("draft switch requires only expected and target agents")
		}
		err = d.switchDraftAgentLocked(ctx, p.ConversationID, *p.ExpectedDraftAgentServer, *p.AgentServer)
		return emptyOwnedDraft(false), err
	}
	if p.Intent == "draft" {
		return d.openDraftLocked(ctx, p, caller)
	}
	v, err := d.s.view(ctx, p.ConversationID)
	if err != nil {
		return out, err
	}
	inspect := p.Intent == "inspect"
	if v.Archived && !inspect {
		return out, acpnav.ErrOwnedNotFound
	}
	if v.SessionID == "" {
		if !inspect {
			err = d.s.nav.EnrollOwned(ctx, v.ID, nil)
		}
		return emptyOwnedDraft(inspect), err
	}
	b, revision, err := d.s.nav.OwnedImportBinding(ctx, v.ID)
	if err != nil {
		return out, err
	}
	if b != nil {
		if err = d.s.nav.ReadControlState(ctx, "ownedOpen/"+v.ID, &out); err != nil {
			return out, err
		}
		if out.Binding != nil && (out.Binding.ConversationBindingIdentity != *b || out.Revision != revision) {
			return out, acpnav.ErrOwnedImportStale
		}
		// Until a handoff is committed or reverted, views and sends use the
		// frozen source. Even loading a truncated title can invalidate its head.
		if (purpose == openForSend || purpose == openForView) && !inspect && out.Binding != nil {
			var pending *struct {
				Source methods.ConversationBindingIdentity
			}
			if err = d.s.nav.ReadControlState(ctx, "ownedHandoff/"+v.ID, &pending); err != nil {
				return out, err
			}
			if pending != nil {
				if pending.Source != *b {
					return out, acpnav.ErrOwnedImportStale
				}
				return out, nil
			}
		}
		// On helper restart the durable transcript and configuration are ready to
		// view. Defer full history replay until a provider action needs the session.
		// Codex supplies the full fallback title only in its load snapshot.
		if purpose == openForView && !inspect && out.Binding != nil && out.State.LoadState == "ready" && !needsCodexLoadTitle(v) {
			d.mu.Lock()
			_, previouslyOpened := d.warm[v.ID]
			d.mu.Unlock()
			if !previouslyOpened {
				return out, nil
			}
		}
		if out.Binding == nil {
			out = boundResult(*b, v.Cwd, v.WorkingDirectories, revision)
		}
		_, active := d.s.owned.live.Load(v.ID)
		if inspect || active || d.isWarm(v.ID, *b) {
			if inspect {
				out.ReadOnly = true
				out.State.ReadOnly = true
			} else {
				d.mu.Lock()
				d.touchWarmLocked(v.ID)
				d.mu.Unlock()
			}
			return out, nil
		}
	}
	if _, running := d.s.owned.live.Load(v.ID); running || ownedBusy(v) {
		return out, ownedError("BUSY", "Conversation is active")
	}
	if b == nil {
		if revision > 0 {
			return out, acpnav.ErrOwnedImportStale
		}
		b = &methods.ConversationBindingIdentity{LegID: uuid.NewString(), AgentServer: acpproxy.NormalizeAgentServerName(v.AgentServer), SessionID: v.SessionID}
	}
	return d.loadLocked(ctx, v, *b, revision, out, inspect, caller)
}

// Codex resume omits the replay title. When the visible label still has the
// truncated composer fallback, use one load instead of resume on recovery.
func needsCodexLoadTitle(v View) bool {
	return (v.AgentServer == "codex-native" || v.AgentServer == "codex-acp" || v.AgentServer == "codex") && v.Nickname == "" && strings.HasSuffix(v.Title, "...") && len(utf16.Encode([]rune(v.Title))) == 80
}

func emptyOwnedDraft(inspect bool) methods.ConversationOpenResult {
	return methods.ConversationOpenResult{ReadOnly: inspect, State: methods.ConversationSessionState{LoadState: "idle", HistoryState: "empty", ReadOnly: inspect}}
}

func boundResult(b methods.ConversationBindingIdentity, cwd string, dirs []string, rev int64) methods.ConversationOpenResult {
	return methods.ConversationOpenResult{Binding: &methods.ConversationBinding{ConversationBindingIdentity: b, Cwd: cwd, WorkingDirectories: append([]string{}, dirs...)}, State: methods.ConversationSessionState{LegID: &b.LegID, LoadState: "ready", HistoryState: "ready"}, Revision: rev}
}

func ownedBusy(v View) bool {
	return v.Status == "running" || v.Status == "preparing" || (v.LiveStatus != nil && (v.LiveStatus.Working || v.LiveStatus.WaitingForUser))
}

func (d *OwnedSessions) isWarm(id string, b methods.ConversationBindingIdentity) bool {
	d.mu.Lock()
	warm, ok := d.warm[id]
	d.mu.Unlock()
	if !ok || warm.binding != b {
		return false
	}
	if source, ok := d.s.agent.(ownedGenerationSource); ok {
		gen, err := source.OwnedGeneration(b.AgentServer)
		if err != nil || !gen.Owns(b.SessionID, id) {
			return false
		}
		if _, _, live := d.s.liveConfiguration(View{ACPNavConversation: methods.ACPNavConversation{AgentServer: b.AgentServer, SessionID: b.SessionID}}); !live {
			return false
		}
	}
	return true
}

// reserveAgent prevents a session/new with an unknown reply identity from
// overlapping an adoption on the same subprocess. Raw callbacks never take it.
func (d *OwnedSessions) reserveAgent(ctx context.Context, agent string) (func(), error) {
	value, _ := d.agentGates.LoadOrStore(agent, make(chan struct{}, 1))
	gate := value.(chan struct{})
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Opening a warm conversation is activity even before its subscription is visible.
func (d *OwnedSessions) touchWarmLocked(id string) {
	if w, ok := d.warm[id]; ok {
		w.since = d.now()
		d.warm[id] = w
	}
}

func (d *OwnedSessions) remember(id string, b methods.ConversationBindingIdentity, claude bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.warm[id] = ownedWarm{binding: b, since: d.now(), claude: claude}
}

func (d *OwnedSessions) openDraftLocked(ctx context.Context, p methods.ConversationOpen, caller string) (methods.ConversationOpenResult, error) {
	out := emptyOwnedDraft(false)
	if p.AgentServer == nil || *p.AgentServer == "" {
		return out, invalidOwned("missing draft agent")
	}
	// The client invokes draft open at the existing persistence trigger.
	// A filtered ID must never be overwritten by a new draft.
	state, err := d.s.nav.List(ctx, &methods.ACPNavListParams{}, d.s.owned.g)
	if err != nil {
		return out, err
	}
	expectedCwd := p.ExpectedDraftCwd
	p.ExpectedDraftCwd = nil // A move precondition is not part of the saved draft.
	for _, c := range state.Conversations {
		if c.ID != p.ConversationID {
			continue
		}
		var original *methods.ConversationOpen
		if err := d.s.nav.ReadControlState(ctx, "ownedDraft/"+c.ID, &original); err != nil {
			return out, err
		}
		if expectedCwd != nil {
			if c.Archived || c.SessionID != "" || c.AgentServer != *p.AgentServer || original == nil || original.Setup != nil {
				return out, acpnav.ErrOwnedImportStale
			}
			if reflect.DeepEqual(*original, p) {
				return out, nil // The move committed but its response was lost.
			}
			if c.Cwd != *expectedCwd {
				return out, acpnav.ErrOwnedImportStale
			}
			return out, d.writeDraftLocked(ctx, p, expectedCwd)
		}
		if c.Archived || (original != nil && !reflect.DeepEqual(*original, p)) {
			return out, acpnav.ErrOwnedBindingConflict
		}
		if original != nil {
			return d.openLocked(ctx, methods.ConversationOpen{ConversationID: c.ID, Intent: "view"}, caller)
		}
		if c.SessionID != "" || c.AgentServer != *p.AgentServer || (p.Cwd != nil && c.Cwd != *p.Cwd) || (p.Workspace != nil && c.WorkspacePath != *p.Workspace) || (p.WorkingDirectories != nil && !slices.Equal(c.WorkingDirectories, p.WorkingDirectories)) {
			return out, acpnav.ErrOwnedBindingConflict
		}
		if err := d.s.nav.EnrollOwned(ctx, c.ID, nil); err != nil {
			return out, err
		}
		// Normalize placeholder titles on first adoption while preserving the saved
		// draft title. Repeated opens must not bump recency.
		err = d.s.nav.WriteOwnedBinding(ctx, c.ID, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
			now := d.now().UTC().Format(time.RFC3339Nano)
			res, err := db.ExecContext(ctx, `UPDATE conversations SET title=CASE WHEN nickname='' AND title IN ('','Untitled draft','Untitled Conversation') THEN 'New conversation' ELSE title END,
 updated_at=?, touched_at=? WHERE id=? AND session_id IS NULL AND archived=0 AND agent_server=?`, now, now, c.ID, c.AgentServer)
			if err = oneOwnedRow(res, err); err != nil {
				return err
			}
			return tx.SetControlRecord("ownedDraft/"+c.ID, p)
		})
		if err == nil {
			d.s.nav.NotifyDidChange(ctx, d.s.owned.g)
		}
		return out, err
	}
	if expectedCwd != nil {
		return out, acpnav.ErrOwnedImportStale
	}
	return out, d.writeDraftLocked(ctx, p, nil)
}

func (d *OwnedSessions) writeDraftLocked(ctx context.Context, p methods.ConversationOpen, expectedCwd *string) error {
	cwd, workspace := "", ""
	if p.Workspace != nil {
		workspace = *p.Workspace
	}
	if p.Cwd != nil {
		cwd = *p.Cwd
	} else if filepath.IsAbs(workspace) {
		cwd = workspace
	}
	if workspace == "" {
		workspace = chatWorkspacePath
	}
	if cwd == "" && workspace == chatWorkspacePath {
		var err error
		cwd, err = d.s.chatDirectory(ctx, p.ConversationID, d.s.owned.g)
		if err != nil {
			return err
		}
	}
	if !filepath.IsAbs(cwd) {
		return invalidOwned("draft needs an absolute working directory")
	}
	dirs := p.WorkingDirectories
	if len(dirs) == 0 {
		dirs = []string{cwd}
	}
	release, err := d.s.admitWorkspaceBinding(append([]string{workspace, cwd}, dirs...)...)
	if err != nil {
		return err
	}
	defer release()
	raw, err := json.Marshal(dirs)
	if err != nil {
		return err
	}
	err = d.s.nav.WriteOwnedBinding(ctx, p.ConversationID, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
		now := d.now().UTC().Format(time.RFC3339Nano)
		if expectedCwd != nil {
			res, err := db.ExecContext(ctx, `UPDATE conversations SET workspace_path=?,cwd=?,working_directories_json=?,updated_at=?,touched_at=?
 WHERE id=? AND cwd=? AND agent_server=? AND session_id IS NULL AND archived=0`, workspace, cwd, string(raw), now, now, p.ConversationID, *expectedCwd, *p.AgentServer)
			if err := oneOwnedRow(res, err); err != nil {
				return err
			}
			return tx.SetControlRecord("ownedDraft/"+p.ConversationID, p)
		}
		res, err := db.ExecContext(ctx, `INSERT INTO conversations(id,workspace_path,agent_server,cwd,created_at,touched_at,updated_at,working_directories_json,title)
  SELECT ?,?,?,?,?,?,?,?,'New conversation' WHERE NOT EXISTS(SELECT 1 FROM metadata WHERE key='control/ownedDelete/'||?) ON CONFLICT(id) DO NOTHING`, p.ConversationID, workspace, *p.AgentServer, cwd, now, now, now, string(raw), p.ConversationID)
		if err = oneOwnedRow(res, err); errors.Is(err, acpnav.ErrOwnedImportStale) {
			return acpnav.ErrOwnedBindingConflict
		} else if err != nil {
			return err
		}
		if _, err = db.ExecContext(ctx, "INSERT INTO owned_conversations VALUES(?)", p.ConversationID); err != nil {
			return err
		}
		return tx.SetControlRecord("ownedDraft/"+p.ConversationID, p)
	})
	if err == nil {
		d.s.nav.NotifyDidChange(ctx, d.s.owned.g)
	}
	return err
}

type ownedLoader interface {
	OwnedLoadSession(context.Context, acpproxy.OwnedLoadParams, *glsp.Context) (*acpproxy.OwnedLoadResult, error)
}

func (d *OwnedSessions) loadLocked(ctx context.Context, v View, b methods.ConversationBindingIdentity, revision int64, previous methods.ConversationOpenResult, inspect bool, caller string) (out methods.ConversationOpenResult, resultErr error) {
	loader, ok := d.s.agent.(ownedLoader)
	if !ok {
		return out, errors.New("agent lacks owned load")
	}
	oldOptions, oldModes := v.ConfigOptions, v.Modes
	restore := previous.Binding != nil
	state, err := d.s.nav.GetConversationHistory(ctx, &methods.ACPNavGetConversationHistoryParams{ConversationID: v.ID}, nil)
	if err != nil {
		return out, err
	}
	release, err := d.reserveAgent(ctx, b.AgentServer)
	if err != nil {
		return out, err
	}
	defer release()
	caps, agentInfo, err := d.capabilities(ctx, b.AgentServer)
	if err != nil {
		return out, err
	}
	v.AgentServer = b.AgentServer
	saved, _, err := savedConfiguration(v.Metadata)
	if err != nil {
		return out, err
	}
	proven := d.s.provenPromptCaller(ctx, caller, v)
	var info replaySessionInfo
	var reportedConfig bool
	if restore {
		if err = d.s.nav.ReadControlState(ctx, "ownedCommands/"+v.ID, &info.Commands); err != nil {
			return out, err
		}
	}
	cwds := slices.Clone(v.WorkingDirectories)
	if filepath.IsAbs(v.WorkspacePath) {
		cwds = append(cwds, v.WorkspacePath)
	}
	cwds = append(cwds, "/")
	if previous.Binding != nil && previous.Binding.Cwd != "" {
		cwds = append([]string{v.Cwd}, cwds...)
		v.Cwd = previous.Binding.Cwd
	}
	p := acpproxy.OwnedLoadParams{
		ACPLoadSessionParams: methods.ACPLoadSessionParams{
			ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: b.AgentServer},
			LoadSessionRequest:   acpsdk.LoadSessionRequest{SessionId: acpsdk.SessionId(b.SessionID), Cwd: v.Cwd, McpServers: []acpsdk.McpServer{}, Meta: d.s.hostSessionMeta(ctx, v, agentInfo, d.initialize)},
		},
		ConversationID: v.ID, FallbackCwds: cwds, Restore: restore, LoadTitle: restore && needsCodexLoadTitle(v), InitializeRequest: &d.initialize,
	}
	var attempt *acpnav.OwnedImport
	var count int64
	var pending []json.RawMessage
	var size int
	abort := func() error {
		if attempt != nil {
			return attempt.Abort(context.WithoutCancel(ctx))
		}
		return nil
	}
	defer func() { resultErr = errors.Join(resultErr, abort()) }()
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		if err := attempt.Stage(ctx, count, pending); err != nil {
			return err
		}
		count += int64(len(pending))
		pending = nil
		size = 0
		return nil
	}
	if !restore {
		p.Begin = func(string) error {
			if err := abort(); err != nil {
				return err
			}
			info = replaySessionInfo{}
			pending = nil
			size = 0
			count = 0
			attempt, err = d.s.nav.BeginOwnedImport(ctx, v.ID, b, revision, inspect)
			return err
		}
		p.Stage = func(frame json.RawMessage) error {
			info.observe(frame)
			pending = append(pending, bytes.Clone(frame))
			size += len(frame)
			if size >= 256<<10 || len(pending) >= 128 {
				return flush()
			}
			return nil
		}
	}
	p.Publish = func(res acpproxy.OwnedLoadResult) error {
		if err := flush(); err != nil {
			return err
		}
		out = boundResult(b, res.Cwd, v.WorkingDirectories, revision)
		out.State.Capabilities = caps
		ro, reported := res.Meta["camber/read_only"].(bool)
		if !reported && info.ReadOnly != nil {
			ro = *info.ReadOnly
		} else if !reported && restore {
			ro = previous.ReadOnly
		}
		var history struct {
			ReadOnly bool `json:"providerHistoryReadOnly"`
		}
		_ = json.Unmarshal(v.Metadata, &history)
		ro = ro || history.ReadOnly
		out.ReadOnly = ro
		out.State.ReadOnly = ro
		reportedConfig = res.ConfigOptions != nil || res.Modes != nil
		v.ConfigOptions, v.Modes = captureConfig(res.LoadSessionResponse)
		if !inspect && !ro && (!proven || !stillOwnsCaller(ctx)) && restoreNeedsAuthority(v, advertisedSelections(v, saved)) {
			return &restoreRefusedError{promptEscalationError(v, "restoring")}
		}
		v.Cwd = res.Cwd
		if restore {
			out.State.HistoryState = previous.State.HistoryState
			info.Title = res.Title
		} else {
			out.Revision++
			if count == 0 && len(state.Legs) == 0 {
				out.State.HistoryState = "empty"
			}
		}
		key := sessionKey{b.AgentServer, b.SessionID}
		d.s.owned.captureMu.Lock()
		owner := d.s.owned.routes[key]
		creating := d.s.owned.staging[b.AgentServer] != nil
		d.s.owned.captureMu.Unlock()
		if owner != "" && owner != v.ID {
			return acpnav.ErrOwnedBindingConflict
		}
		if creating {
			return acpnav.ErrOwnedImportBusy
		}
		if attempt != nil {
			if err := attempt.Promote(ctx, count, res.Cwd, v.WorkingDirectories, func(tx *acpnav.OwnedTx, r *methods.ConversationSeqRange) error {
				if _, err := tx.Append("sessionState", out.State); err != nil {
					return err
				}
				if info.Title != "" && !inspect && !out.ReadOnly {
					if err := tx.ApplyOwnedImportTitle(info.Title); err != nil {
						return err
					}
				}
				return saveOpenProjection(tx, v, out, true, info.Commands)
			}); err != nil {
				return err
			}
			attempt = nil
		}
		if !inspect {
			d.s.owned.captureMu.Lock()
			defer d.s.owned.captureMu.Unlock()
			return d.s.owned.bindLocked(v)
		}
		return nil
	}
	if _, err = loader.OwnedLoadSession(ctx, p, d.s.owned.g); err != nil {
		return methods.ConversationOpenResult{}, d.s.closeRefusedRestore(ctx, v, err, d.s.owned.g)
	}
	if inspect {
		out.ReadOnly = true
		out.State.ReadOnly = true
		return out, nil
	}
	beforeOptions, beforeModes := v.ConfigOptions, v.Modes
	if !out.ReadOnly {
		restoreConfig := d.restoreOwnedConfig
		if methods.ClientOriginFromContext(ctx) == "control" {
			restoreConfig = d.restoreCLIConfig
		}
		if err = restoreConfig(ctx, &v, caller); err != nil {
			if methods.ClientOriginFromContext(ctx) == "control" {
				v.ConfigOptions, v.Modes = oldOptions, oldModes
				if saveErr := d.s.save(context.WithoutCancel(ctx), v); saveErr != nil {
					return out, errors.Join(err, saveErr)
				}
			}
			d.s.owned.captureMu.Lock()
			delete(d.s.owned.routes, sessionKey{v.AgentServer, v.SessionID})
			d.s.owned.captureMu.Unlock()
			return out, d.s.closeRefusedRestore(ctx, v, &restoreRefusedError{err}, d.s.owned.g)
		}
	}
	// A load may omit configuration altogether. Keep the saved nav selections
	// until the provider supplies a schema to reconcile them against.
	if !out.ReadOnly && reportedConfig {
		// Backfill pre-snapshot rows and remove obsolete selections while
		// retaining the title, unrelated metadata and archive state.
		if err = d.syncOwnedNavConfig(ctx, v); err != nil {
			return out, err
		}
	}
	if restore || !bytes.Equal(beforeOptions, v.ConfigOptions) || !bytes.Equal(beforeModes, v.Modes) {
		err = d.s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error {
			if restore && !out.ReadOnly && info.Title != "" {
				if err := tx.ApplyOwnedImportTitle(info.Title); err != nil {
					return err
				}
			}
			if restore && !reflect.DeepEqual(previous.State, out.State) {
				if _, err := tx.Append("sessionState", out.State); err != nil {
					return err
				}
			}
			return saveOpenProjection(tx, v, out, !bytes.Equal(oldOptions, v.ConfigOptions) || !bytes.Equal(oldModes, v.Modes) || !restore, info.Commands)
		})
		if err != nil {
			return out, err
		}
	}
	d.remember(v.ID, b, isClaudeAdapter(b.AgentServer, agentInfo))
	return out, nil
}

func saveOpenProjection(tx *acpnav.OwnedTx, v View, out methods.ConversationOpenResult, emitConfig bool, commands []methods.ConversationAvailableCommand) error {
	if emitConfig {
		var config methods.ConversationConfigState
		config.LegID = out.Binding.LegID
		config.AvailableCommands = append([]methods.ConversationAvailableCommand{}, commands...)
		config.Options = []methods.ConversationConfigOption{}
		if len(v.ConfigOptions) > 0 {
			if err := json.Unmarshal(v.ConfigOptions, &config.Options); err != nil {
				return err
			}
		}
		if len(v.Modes) > 0 {
			if err := json.Unmarshal(v.Modes, &config.Modes); err != nil {
				return err
			}
		}
		if err := tx.SetControlRecord("ownedCommands/"+v.ID, config.AvailableCommands); err != nil {
			return err
		}
		if _, err := tx.Append("configState", config); err != nil {
			return err
		}
	}
	if err := tx.SetControlRecord("conversation/"+v.ID, v.storedRecord()); err != nil {
		return err
	}
	return tx.SetControlRecord("ownedOpen/"+v.ID, out)
}

func isClaudeAdapter(agent string, info *acpsdk.Implementation) bool {
	return agent == "claude-native" || agent == "claude-acp" || (info != nil && (info.Name == "@agentclientprotocol/claude-agent-acp" || info.Name == "amber-claude"))
}

func ownedSessionMeta(agent string, info *acpsdk.Implementation) map[string]any {
	if !isClaudeAdapter(agent, info) {
		return nil
	}
	return map[string]any{"claudeCode": map[string]any{"options": map[string]bool{"promptSuggestions": true}, "emitRawSDKMessages": []map[string]string{{"type": "prompt_suggestion"}, {"type": "active_goal"}}}}
}

func (d *OwnedSessions) capabilities(ctx context.Context, agent string) (caps methods.ConversationCapabilities, agentInfo *acpsdk.Implementation, err error) {
	initializer, ok := d.s.agent.(interface {
		Initialize(context.Context, *methods.ACPInitializeParams, *glsp.Context) (*methods.ACPInitializeOutput, error)
	})
	if !ok {
		return caps, nil, nil
	}
	resp, err := initializer.Initialize(ctx, &methods.ACPInitializeParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: agent}, InitializeRequest: d.initialize}, d.s.owned.g)
	if err != nil {
		return caps, nil, err
	}
	applyCapabilities(&caps, resp)
	return caps, resp.AgentInfo, nil
}

func applyCapabilities(caps *methods.ConversationCapabilities, resp *methods.ACPInitializeOutput) {
	caps.ConversationACPCapabilities = methods.ConversationACPCapabilities(resp.AgentCapabilities)
	steering, _ := resp.Meta["steering"].(map[string]any)
	caps.Steer, _ = steering["supported"].(bool)
	caps.MCP, _ = resp.AgentCapabilities.Meta["camber/mcp_settings"].(bool)
	caps.Rename, _ = resp.AgentCapabilities.Meta["rename_session"].(bool)
	caps.Delete = resp.AgentCapabilities.SessionCapabilities.Delete != nil
}

type replaySessionInfo struct {
	Title    string
	Commands []methods.ConversationAvailableCommand
	ReadOnly *bool
}

func (i *replaySessionInfo) observe(frame json.RawMessage) {
	var n struct {
		Method string
		Params struct {
			Update struct {
				Title             string
				SessionUpdate     string
				AvailableCommands []methods.ConversationAvailableCommand
				Meta              struct {
					ReadOnly *bool `json:"camber/read_only"`
				} `json:"_meta"`
			}
		}
	}
	if json.Unmarshal(frame, &n) != nil || n.Method != "session/update" {
		return
	}
	u := n.Params.Update
	switch u.SessionUpdate {
	case "available_commands_update":
		i.Commands = u.AvailableCommands
	case "session_info_update":
		if u.Title != "" {
			i.Title = u.Title
		}
		if u.Meta.ReadOnly != nil {
			i.ReadOnly = u.Meta.ReadOnly
		}
	}
}

func (d *OwnedSessions) syncOwnedNavConfig(ctx context.Context, v View) error {
	var previous struct {
		Config json.RawMessage `json:"sessionConfig"`
	}
	if len(v.Metadata) > 0 {
		if err := json.Unmarshal(v.Metadata, &previous); err != nil {
			return err
		}
	}
	desired, err := sessionConfigSnapshot(&v)
	if err != nil {
		return err
	}
	if bytes.Equal(previous.Config, desired) {
		return nil
	}
	nav, err := d.s.nav.ControlConversation(ctx, v.ID)
	if err != nil {
		return err
	}
	if nav.SessionID != v.SessionID || acpproxy.NormalizeAgentServerName(nav.AgentServer) != v.AgentServer || nav.Archived {
		return acpnav.ErrOwnedImportStale
	}
	if desired != nil {
		return d.s.nav.SetConversationConfig(ctx, v.ID, nav.AgentServer, v.SessionID, desired, d.s.owned.g)
	}

	return d.s.nav.WriteOwnedBinding(ctx, v.ID, func(_ *acpnav.OwnedTx, db *sql.Tx) error {
		res, err := db.ExecContext(ctx, `UPDATE conversations SET metadata_json=json_remove(metadata_json,'$.sessionConfig') WHERE id=? AND archived=0 AND agent_server=? AND session_id=?`, v.ID, nav.AgentServer, v.SessionID)
		return oneOwnedRow(res, err)
	})
}
