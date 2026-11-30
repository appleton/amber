package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

type ownedUploadOwnerKey struct{}

// WithOwnedUploadOwner binds finalized upload handles to the authenticated
// endpoint used by the upload writer.
func WithOwnedUploadOwner(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, ownedUploadOwnerKey{}, owner)
}

func (d *OwnedSessions) SendBlocks(ctx context.Context, p *methods.ConversationSendBlocks, caller string) (methods.ConversationAck, error) {
	frozen, err := freezeOwnedAction(d, p)
	if err != nil {
		return methods.ConversationAck{}, err
	}
	return d.sendBlocks(ctx, frozen, caller)
}

func (d *OwnedSessions) actionJSON(p any) (json.RawMessage, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, invalidOwned("Invalid conversation command")
	}
	if d.s.callers != nil && !bytes.Equal(raw, d.s.callers.RedactCallerTokens(bytes.Clone(raw))) {
		return nil, invalidOwned("Private caller token in command")
	}
	return raw, nil
}

func (d *OwnedSessions) validateAction(p any) error {
	raw, err := d.actionJSON(p)
	if err != nil {
		return err
	}
	if err = methods.ValidateConversationV2Params(raw, p); err != nil {
		return invalidOwned(err.Error())
	}
	return nil
}

// Retain an immutable copy once the caller can return from admission.
func freezeOwnedAction[T any](d *OwnedSessions, p *T) (*T, error) {
	raw, err := d.actionJSON(p)
	if err != nil {
		return nil, err
	}
	value, err := methods.DecodeConversationV2[T](raw)
	if err != nil {
		return nil, invalidOwned(err.Error())
	}
	return &value, nil
}

func (d *OwnedSessions) sendText(ctx context.Context, p *methods.ConversationSend, caller string) (methods.ConversationAck, error) {
	raw, _ := json.Marshal(acpsdk.TextBlock(p.Text))
	rich := methods.ConversationSendBlocks{ConversationCommand: p.ConversationCommand, Dispatch: p.Dispatch, Text: p.Text, TurnID: p.TurnID, Content: []methods.ConversationContentBlock{{RawMessage: raw}}}
	return d.SendBlocks(ctx, &rich, caller)
}

func (d *OwnedSessions) sendBlocks(ctx context.Context, p *methods.ConversationSendBlocks, caller string) (methods.ConversationAck, error) {
	s := d.s
	basic := methods.ConversationSend{ConversationCommand: p.ConversationCommand, Dispatch: p.Dispatch, Text: p.Text, TurnID: p.TurnID}
	var digest any = p

	// Retain receipts made by Phase 2/3 for exactly the original text shape.
	if len(p.Content) == 1 && p.Cwd == nil && p.NewSessionMeta == nil && p.SandboxDefinitionID == nil && p.UploadHandle == nil && p.ItemID == nil && p.DraftConfig == nil {
		var block map[string]any
		if json.Unmarshal(p.Content[0].RawMessage, &block) == nil && len(block) == 2 && block["type"] == "text" && block["text"] == p.Text {
			digest = &basic
		}
	}
	r, unlock, err := s.beginOwned(ctx, p.ConversationCommand, "sendBlocks", digest)
	if unlock == nil {
		return r.ack, err
	}
	defer unlock()
	prompt := ownedPrompt{sessions: d, ConversationSend: basic, rich: p, requestID: p.CommandID, caller: caller, messageID: p.CommandID, prepared: true, instance: acpproxy.ControlInstance(ctx)}
	prompt.origin = methods.ClientOriginFromContext(ctx)
	prompt.checkCaller, _ = ctx.Value(ownedCallerProofKey{}).(func() bool)
	if p.UploadHandle != nil {
		owner, _ := ctx.Value(ownedUploadOwnerKey{}).(string)
		if owner == "" {
			return r.ack, ownedError("FORBIDDEN", "Missing upload owner")
		}
		var raw bytes.Buffer
		if err := s.nav.ReadOwnedUpload(ctx, p.ConversationID, owner, *p.UploadHandle, &raw); err != nil {
			return r.ack, err
		}
		resolved := *p
		resolved.UploadHandle = nil
		if err := json.Unmarshal(raw.Bytes(), &resolved.Content); err != nil {
			return r.ack, invalidOwned("Invalid uploaded content")
		}
		if err := d.validateAction(&resolved); err != nil {
			return r.ack, err
		}
		prompt.rich = &resolved
	}
	if p.Dispatch == "steer" {
		active, _ := s.owned.live.Load(p.ConversationID)
		if active == nil || active.(*ownedTurn).id != *p.TurnID {
			return s.rejectAction(ctx, &r, "STALE_TURN", "Target turn is no longer running")
		}
		return s.steerOwnedLocked(ctx, &r, active.(*ownedTurn), prompt, false)
	}
	return d.prepareActionLocked(ctx, &r, prompt, false)
}

func (s *Service) rejectAction(ctx context.Context, r *ownedReceipt, reason, detail string) (methods.ConversationAck, error) {
	r.rejection = ownedError(reason, detail)
	return r.result(s.nav.OwnedWrite(ctx, r.command.ConversationID, func(tx *acpnav.OwnedTx) error { return r.save(tx, 0) }))
}

func (d *OwnedSessions) prepareActionLocked(ctx context.Context, r *ownedReceipt, p ownedPrompt, reserved bool) (methods.ConversationAck, error) {
	s := d.s
	p.sessions = d
	p.origin = methods.ClientOriginFromContext(ctx)
	opened, err := d.openLocked(ctx, methods.ConversationOpen{ConversationID: p.ConversationID, Intent: "view"}, p.caller)
	if err != nil {
		return r.ack, err
	}
	if opened.ReadOnly {
		return s.rejectAction(ctx, r, "READ_ONLY", "Read-only conversation")
	}
	v, err := s.view(ctx, p.ConversationID, s.owned.g)
	if err != nil {
		return r.ack, err
	}
	if err = s.checkPromptEscalation(ctx, v, p.caller, "sending to", s.owned.g); err != nil {
		return s.rejectAction(ctx, r, "FORBIDDEN", "Permission mode disallows this prompt")
	}
	if p.rich.Cwd != nil && *p.rich.Cwd != v.Cwd {
		return s.rejectAction(ctx, r, "STALE_REVISION", "Conversation working directory changed")
	}
	if current, ok := s.owned.live.Load(v.ID); ok {
		t := current.(*ownedTurn)
		if t.detached || p.Dispatch == "start" {
			return s.rejectAction(ctx, r, "BUSY", "Conversation already has a running turn")
		}
		for _, item := range t.queue {
			if item.itemID() == p.itemID() {
				return s.rejectAction(ctx, r, "ID_CONFLICT", "Queue item already exists")
			}
		}
	}
	var existing Record
	if err = s.nav.ReadControlState(ctx, "turn/"+v.ID+"/"+p.requestID, &existing); err != nil {
		return r.ack, err
	}
	if existing.TurnID != "" {
		return s.rejectAction(ctx, r, "ID_CONFLICT", "Turn ID already belongs to another command")
	}
	var draft methods.ConversationOpen
	setup := v.SessionID == "" && (p.rich.NewSessionMeta != nil || p.rich.SandboxDefinitionID != nil)
	if setup {
		if err = s.nav.ReadControlState(ctx, "ownedDraft/"+v.ID, &draft); err != nil {
			return r.ack, err
		}
		if draft.Setup == nil {
			draft.Setup = &methods.ConversationDraftSetup{}
		}
		if p.rich.NewSessionMeta != nil {
			draft.Setup.NewSessionMeta = p.rich.NewSessionMeta
		}
		if p.rich.SandboxDefinitionID != nil {
			draft.Setup.SandboxDefinitionID = p.rich.SandboxDefinitionID
		}
	}
	// session/new and handoff are external effects too. A lost preparation
	// cannot be replayed automatically under the same command ID.
	err = s.nav.WriteOwnedBinding(ctx, v.ID, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
		raw, err := json.Marshal(p.rich)
		if err != nil {
			return err
		}
		if err = tx.PreflightOwnedAdmission(int64(len(raw))); err != nil {
			return err
		}
		if setup {
			if _, err := db.ExecContext(ctx, `INSERT INTO metadata(key,value) VALUES(?,COALESCE((SELECT value FROM metadata WHERE key=?),'null'))`, "control/ownedDraftRestore/"+v.ID, "control/ownedDraft/"+v.ID); err != nil {
				return err
			}
			if err := tx.SetControlRecord("ownedDraft/"+v.ID, draft); err != nil {
				return err
			}
		}
		if reserved {
			return nil
		}
		return tx.PutReceipt(r.command.CommandID, r.digest, "pending", nil)
	})
	if errors.Is(err, acpnav.ErrOwnedStorageFull) {
		return r.ack, ownedError("STORAGE_FULL", "Owned storage is full")
	}
	if err != nil {
		return r.result(err)
	}
	// The receipt now belongs to the helper. Keep the caller identity while
	// detaching preparation and prompt launch from the submitting connection.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(s.owned.ctx, cancel)
	defer func() { stop(); cancel() }()
	called := false
	err = d.prepareSendLocked(ctx, v.ID, p.caller, nil, p.rich.DraftConfig, func(view View, hidden *methods.ConversationContentBlock) error {
		if hidden != nil {
			b, err := hidden.ACPContentBlock()
			if err != nil {
				return err
			}
			p.hidden = []acpsdk.ContentBlock{b}
		}
		if gen, ok := s.agent.(ownedGenerationSource); ok {
			var genErr error
			p.generation, genErr = gen.OwnedGeneration(view.AgentServer)
			if genErr != nil {
				return genErr
			}
		}
		called = true
		_, err := s.admitOwnedLocked(ctx, &p.ConversationSend, r, view, p)
		return err
	})
	if setup && s.owned.ctx.Err() == nil {
		if restoreErr := s.nav.WriteOwnedBinding(ctx, v.ID, func(_ *acpnav.OwnedTx, db *sql.Tx) error { return restoreOwnedDraftSetup(ctx, db, v.ID) }); restoreErr != nil {
			return r.result(restoreErr)
		}
	}
	if err == nil || called {
		return r.ack, err
	}
	if ctx.Err() != nil || s.owned.ctx.Err() != nil {
		return r.ack, err
	}
	reason := s.redactError(err)
	var wire *jsonrpc2.WireError
	if errors.As(reason, &wire) {
		r.rejection = wire
	} else {
		r.rejection = ownedError("AGENT_REJECTED", reason.Error())
	}
	return r.result(s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error {
		if err := tx.SetControlRecord("ownedRetry/"+v.ID, retryAttempt{Prompt: *p.rich, Target: r.command.CommandID, Draft: true, MessageID: p.messageID}); err != nil {
			return err
		}
		return r.save(tx, 0)
	}))
}

func (s *Service) appendTurnStart(tx *acpnav.OwnedTx, v View, p ownedPrompt) (int64, error) {
	if p.origin == "control" {
		tx.KeepRecency()
	}
	turn := p.ConversationID + "/" + p.requestID
	s.setRunning(&v, p, turn)
	if err := writeTurnRecords(tx, v); err != nil {
		return 0, err
	}
	if p.rich == nil {
		return appendStart(tx, p)
	}
	if err := tx.SetControlRecord("ownedRetry/"+v.ID, retryAttempt{Prompt: *p.rich, Target: turn, MessageID: p.messageID}); err != nil {
		return 0, err
	}
	seq, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: turn})
	if err != nil || p.fallback {
		return seq, err
	}
	seq, err = p.appendMessage(tx, turn)
	if err == nil && p.rich.DraftTitleReset != nil {
		err = tx.ApplyOwnedDraftTitleReset(*p.rich.DraftTitleReset)
	}
	return seq, err
}

func (p ownedPrompt) appendMessage(tx *acpnav.OwnedTx, turn string) (int64, error) {
	return tx.Append("userMessage", methods.ConversationUserMessageV2{ConversationUserMessage: methods.ConversationUserMessage{CommandID: p.CommandID, Text: p.Text, TurnID: turn, Dispatch: p.Dispatch}, Content: p.rich.Content, MessageID: p.messageID, RetryOf: p.retryOf})
}

func (s *Service) setRunning(v *View, p ownedPrompt, turn string) {
	v.Status = "running"
	v.TurnID = turn
	v.Error = ""
	v.Result = nil
	v.EndCursor = ""
	v.Cursor = s.log.ControlCursor(v.AgentServer, v.SessionID)
	v.TurnRequestHash = fmt.Sprintf("%x", sha256.Sum256([]byte(p.Text)))
}

func writeTurnRecords(tx *acpnav.OwnedTx, v View) error {
	if err := tx.SetControlRecord("turn/"+v.TurnID, v.Record); err != nil {
		return err
	}
	return tx.SetControlRecord("conversation/"+v.ID, storedRecord{Record: v.Record, ParentID: v.ParentID, RootID: v.RootID, OriginID: v.OriginID})
}

func (p ownedPrompt) blocks() ([]acpsdk.ContentBlock, error) {
	if p.rich == nil {
		return append(content(p.Text), p.hidden...), nil
	}
	out := make([]acpsdk.ContentBlock, 0, len(p.rich.Content)+len(p.hidden))
	for _, raw := range p.rich.Content {
		b, err := raw.ACPContentBlock()
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return append(out, p.hidden...), nil
}

func (t *ownedTurn) appendEnd(tx *acpnav.OwnedTx, v View, end methods.ConversationTurnEnded) (int64, error) {
	if t.current.rich == nil {
		return tx.Append("turnEnded", end)
	}
	event := methods.ConversationTurnEndedV2{ConversationTurnEnded: end, QueuePending: len(t.queue) > 0, RetryOf: t.current.retryOf}
	if v.Result != nil {
		reason := string(v.Result.StopReason)
		event.StopReason = &reason
	}
	if end.Detail != nil {
		event.Error = t.failure
		if event.Error == nil {
			event.Error = &methods.ConversationFailure{Code: -32000, Message: *end.Detail}
		}
	}
	return tx.Append("turnEnded", event)
}

func (s *Service) launchOwnedBlocksLocked(v View, p ownedPrompt, t *ownedTurn) {
	ctx := p.deliveryContext(s.owned.ctx)
	t.failure = nil
	t.id = v.ID + "/" + p.requestID
	t.session = sessionKey{v.AgentServer, v.SessionID}
	// Load the exact cursor committed with admission, and the latest config.
	latest, err := s.view(ctx, v.ID, s.owned.g)
	if err == nil {
		if latest.Archived || !stillOwnsCaller(ctx) {
			err = errors.New("caller or conversation no longer permits dispatch")
		} else if latest.SessionID != v.SessionID || latest.AgentServer != v.AgentServer {
			err = errors.New("owned binding changed before dispatch")
		} else {
			v = latest
		}
	}
	if err == nil {
		err = p.checkEscalation(ctx, s, v)
	}
	if err == nil && p.rich == nil && !p.prepared {
		err = s.restoreOwnedBinding(ctx, &v)
	}
	if source, ok := s.agent.(ownedGenerationSource); err == nil && ok {
		gen, e := source.OwnedGeneration(v.AgentServer)
		if e != nil {
			err = e
		} else if (p.generation != nil && p.generation != gen) || !gen.Owns(v.SessionID, v.ID) {
			err = errors.New("owned agent generation changed before dispatch")
		} else if p.spawnDefault != nil {
			ctx = acpproxy.WithOwnedSessionGuard(ctx, gen, v.ID, v.SessionID, func(atWrite context.Context) error { return p.checkEscalation(atWrite, s, v) })
		}
	}
	var blocks []acpsdk.ContentBlock
	if err == nil {
		blocks, err = p.blocks()
	}
	if err != nil {
		p.previousDebug.Publish()
		v.Status = "failed"
		v.Error = s.redactError(err).Error()
		v.TurnID = t.id
		s.finishOwnedLocked(v, t)
		return
	}
	// Interactive clients already construct first-send host context. Only the
	// control CLI supplies project instructions separately on every prompt.
	if p.origin == "control" || p.rich == nil {
		path := v.WorkspacePath
		if state, e := s.nav.List(ctx, &methods.ACPNavListParams{}, s.owned.g); e == nil {
			for _, project := range state.Projects {
				if project.Path == path && project.ParentPath != nil {
					path = *project.ParentPath
					break
				}
			}
		}
		if settings, e := s.nav.GetProjectSettings(ctx, &methods.ACPNavGetProjectSettingsParams{Path: path}, s.owned.g); e == nil && strings.TrimSpace(settings.Settings.UserPrompt) != "" {
			blocks = append(blocks, acpsdk.TextBlock("<camber-system-instructions>\n<project-instructions>\n"+settings.Settings.UserPrompt+"\n</project-instructions>\n</camber-system-instructions>"))
		}
	}
	turn := t.id
	t.proxyID = turn
	t.stopping = false
	t.cancelSeq = 0
	if p.restored {
		t.proxyID = turn + "/restore"
	}
	proxyID := t.proxyID
	ctx, boundary := acpproxy.WithOwnedDebugTurn(ctx, p.previousDebug)
	returned := make(chan struct{})
	t.returned = returned
	t.permissionsOpen.Store(true)
	s.owned.turns.Add(1)
	go func() {
		defer s.owned.turns.Done()
		defer func() { boundary.Publish() }()
		meta := map[string]any{"camber/turnId": proxyID}
		if p.fallback {
			meta[methods.ACPSteerFallbackMetaKey] = true
		}
		res, err := s.agent.Prompt(ctx, &methods.ACPPromptParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer}, PromptRequest: acpsdk.PromptRequest{SessionId: acpsdk.SessionId(v.SessionID), Prompt: blocks, Meta: meta}}, s.owned.g)
		p.previousDebug.Publish() // Also release when dispatch failed before the stdio write.
		close(returned)
		v.EndCursor = s.log.ControlCursor(v.AgentServer, v.SessionID)
		if b, ok := s.agent.(interface {
			TurnEndCursor(context.Context, string, string, string) (string, int64, bool, error)
		}); ok {
			epoch, seq, found, e := b.TurnEndCursor(ctx, v.AgentServer, v.SessionID, proxyID)
			if found {
				v.EndCursor = s.log.CursorAt(v.AgentServer, v.SessionID, epoch, seq)
			}
			if err == nil {
				err = e
			}
		}
		release, e := s.lockConversation(ctx, v.ID)
		if e != nil {
			return
		}
		defer release()
		if t.id != turn || t.detached {
			return
		} // An acknowledged detached steer installed a successor.
		if !p.restored && !t.stopping && t.resolving == nil && p.sessions != nil {
			switch {
			case staleOwnedSession(err):
				err = p.sessions.restoreTurnLocked(ctx, v, p, t)
				if err == nil {
					return
				}
			case unresumableOwnedSession(err):
				handled, replaceErr := p.sessions.replaceEmptyTurnLocked(ctx, v, p, t)
				if handled {
					return
				}
				if replaceErr != nil {
					err = replaceErr
				}
			}
		}
		endCursor := v.EndCursor
		if latest, readErr := s.view(ctx, v.ID, s.owned.g); readErr != nil {
			s.owned.checkWrite(readErr)
			return
		} else {
			v = latest
		}
		v.EndCursor = endCursor
		v.TurnID = turn
		v.Result = res
		v.Status = "completed"
		if err != nil {
			v.Status = "failed"
			redacted := s.redactError(err)
			v.Error = redacted.Error()
			var wire *jsonrpc2.WireError
			if errors.As(redacted, &wire) {
				t.failure = &methods.ConversationFailure{Code: wire.Code, Message: wire.Message}
			}
		} else if res != nil && res.StopReason == acpsdk.StopReasonCancelled {
			v.Status = "cancelled"
		}
		t.debug, boundary = boundary, nil // Settlement owns debug publication from here.
		s.finishOwnedLocked(v, t)
	}()
}

// RecoverOwnedDraftSetups restores the immutable draft-open inputs when the
// owner died while temporarily supplying first-send overrides to Phase 3.
func RecoverOwnedDraftSetups(ctx context.Context, tx *sql.Tx) error {
	for {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT substr(key,length('control/ownedDraftRestore/')+1) FROM metadata WHERE key GLOB 'control/ownedDraftRestore/*' LIMIT 1`).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = restoreOwnedDraftSetup(ctx, tx, id); err != nil {
			return err
		}
	}
}

func restoreOwnedDraftSetup(ctx context.Context, tx *sql.Tx, id string) error {
	key, backup := "control/ownedDraft/"+id, "control/ownedDraftRestore/"+id
	_, err := tx.ExecContext(ctx, `DELETE FROM metadata WHERE key=? AND (SELECT value FROM metadata WHERE key=?)='null';
 UPDATE metadata SET value=(SELECT value FROM metadata WHERE key=?) WHERE key=?;
 DELETE FROM metadata WHERE key=?`, key, backup, backup, key, backup)
	return err
}

func (p ownedPrompt) deliveryContext(ctx context.Context) context.Context {
	if p.origin != "" {
		ctx = methods.WithClientOrigin(ctx, p.origin)
	}
	if p.checkCaller != nil {
		ctx = context.WithValue(ctx, ownedCallerProofKey{}, p.checkCaller)
	}
	if p.instance != "" {
		ctx = acpproxy.WithControlInstance(ctx, p.instance)
	}
	return ctx
}
