package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

type retryAttempt struct {
	Prompt            methods.ConversationSendBlocks
	Target, MessageID string
	Draft, Steer      bool
}

func (d *OwnedSessions) Retry(ctx context.Context, p *methods.ConversationRetry, caller string) (methods.ConversationAck, error) {
	if err := d.validateAction(p); err != nil {
		return methods.ConversationAck{}, err
	}
	s := d.s
	r, unlock, err := s.beginOwned(ctx, p.ConversationCommand, "retry", p)
	if unlock == nil {
		return r.ack, err
	}
	defer unlock()
	var attempt retryAttempt
	if err = s.nav.ReadControlState(ctx, "ownedRetry/"+p.ConversationID, &attempt); err != nil {
		return r.ack, err
	}
	valid := attempt.Target != "" && ((attempt.Draft && p.DraftAttemptID != nil && attempt.Target == *p.DraftAttemptID) || (!attempt.Draft && p.FailedTurnID != nil && attempt.Target == *p.FailedTurnID))
	if valid && !attempt.Draft && !attempt.Steer {
		var rec Record
		if err = s.nav.ReadControlState(ctx, "turn/"+attempt.Target, &rec); err != nil {
			return r.ack, err
		}
		valid = rec.Status == "failed" || rec.Status == "interrupted"
	}
	if !valid {
		return s.rejectAction(ctx, &r, "STALE_TURN", "Failed attempt is no longer retryable")
	}
	if _, active := s.owned.live.Load(p.ConversationID); active {
		return s.rejectAction(ctx, &r, "BUSY", "Conversation is active")
	}
	v, err := s.view(ctx, p.ConversationID, s.owned.g)
	if err != nil {
		return r.ack, err
	}
	if v.Archived || s.checkPromptEscalation(ctx, v, caller, "retrying", s.owned.g) != nil {
		return s.rejectAction(ctx, &r, "FORBIDDEN", "Retry is unavailable for this conversation")
	}
	if err = s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error { return tx.PutReceipt(p.CommandID, r.digest, "pending", nil) }); err != nil {
		return r.result(err)
	}
	releaseAgent, err := d.reserveAgent(ctx, v.AgentServer)
	if err != nil {
		return r.ack, err
	}
	if err = checkOwnedSource(ctx); err == nil {
		err = d.restartForRetry(ctx, v.AgentServer)
	}
	releaseAgent()
	if err != nil {
		return s.rejectAction(ctx, &r, "AGENT_REJECTED", s.redactError(err).Error())
	}
	d.mu.Lock()
	delete(d.warm, v.ID)
	d.mu.Unlock()
	if p.Intent == "restore" && !attempt.Draft {
		if _, err = d.openLocked(ctx, methods.ConversationOpen{ConversationID: v.ID, Intent: "view"}, caller); err != nil {
			return s.rejectAction(ctx, &r, "AGENT_REJECTED", s.redactError(err).Error())
		}
		return r.result(s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error {
			if err := tx.SetControlRecord("ownedRetry/"+v.ID, retryAttempt{}); err != nil {
				return err
			}
			seq, err := tx.Append("operationSettled", methods.ConversationOperationSettled{CommandID: p.CommandID, Operation: "retry", Outcome: "succeeded"})
			if err != nil {
				return err
			}
			return r.save(tx, seq)
		}))
	}
	rich := attempt.Prompt
	rich.ConversationCommand = p.ConversationCommand
	rich.Dispatch = "start"
	rich.TurnID = nil
	rich.ItemID = nil
	prompt := ownedPrompt{rich: &rich, ConversationSend: methods.ConversationSend{ConversationCommand: p.ConversationCommand, Dispatch: "start", Text: rich.Text}, messageID: attempt.MessageID, requestID: p.CommandID, caller: caller, prepared: true, instance: acpproxy.ControlInstance(ctx)}
	if !attempt.Draft {
		prompt.retryOf = &attempt.Target
	}
	prompt.checkCaller, _ = ctx.Value(ownedCallerProofKey{}).(func() bool)
	return d.prepareActionLocked(ctx, &r, prompt, true)
}

// Match the two definitive ACP errors recognized by SessionPrompting.
// Transport failures do not prove that the prompt was rejected.
func staleOwnedSession(err error) bool {
	var rpc *jsonrpc2.WireError
	if !errors.As(err, &rpc) {
		return false
	}
	msg := strings.ToLower(rpc.Message)
	if rpc.Code == -32002 {
		return strings.Contains(msg, "resource not found")
	}
	if rpc.Data != nil {
		msg += " " + strings.ToLower(string(*rpc.Data))
	}
	return rpc.Code == -32603 && strings.Contains(msg, "session not found")
}

func (d *OwnedSessions) restoreTurnLocked(ctx context.Context, v View, p ownedPrompt, t *ownedTurn) error {
	b, rev, err := d.s.nav.OwnedImportBinding(ctx, v.ID)
	if err != nil {
		return err
	}
	if b == nil || b.SessionID != v.SessionID || b.AgentServer != v.AgentServer {
		return acpnav.ErrOwnedImportStale
	}
	prior := methods.ConversationOpenResult{}
	if err = d.s.nav.ReadControlState(ctx, "ownedOpen/"+v.ID, &prior); err != nil {
		return err
	}
	if prior.Binding == nil || prior.Binding.ConversationBindingIdentity != *b {
		return acpnav.ErrOwnedImportStale
	}
	if err = d.s.checkPromptEscalation(ctx, v, p.caller, "restoring", d.s.owned.g); err != nil {
		return err
	}
	out, err := d.loadLocked(ctx, v, *b, rev, prior, false, nil, p.caller)
	if err != nil {
		return err
	}
	if out.ReadOnly {
		return ownedError("READ_ONLY", "Restored conversation is read-only")
	}
	err = d.s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error {
		_, err := tx.Append("operationSettled", methods.ConversationOperationSettled{CommandID: p.CommandID, Operation: "restore", Outcome: "succeeded"})
		return err
	})
	if err != nil {
		return d.s.owned.checkWrite(err)
	}
	if source, ok := d.s.agent.(ownedGenerationSource); ok {
		gen, err := source.OwnedGeneration(v.AgentServer)
		if err != nil {
			return err
		}
		p.generation = gen
	}
	p.restored = true
	d.s.launchOwnedBlocksLocked(v, p, t)
	return nil
}

// ownedEmptySessionRebinder creates a same-agent replacement under the caller's
// conversation reservation. The implementation must compare the source binding
// and head in its publish transaction, preserve title/config, and return the
// newly confirmed generation's view.
type ownedEmptySessionRebinder func(ctx context.Context, source View, expected methods.ConversationBindingIdentity, head int64, caller string) (View, error)

func unresumableOwnedSession(err error) bool {
	var rpc *jsonrpc2.WireError
	if !errors.As(err, &rpc) || rpc.Code != -32603 {
		return false
	}
	detail := strings.ToLower(rpc.Message)
	if rpc.Data != nil {
		detail += " " + strings.ToLower(string(*rpc.Data))
	}
	return strings.Contains(detail, "agent_session_pkey") || strings.Contains(detail, "duplicate key") && strings.Contains(detail, "agent session")
}

// A fresh bind is justified only by a proven empty imported session followed
// by this one prompt. The commit-side head check also catches late replay.
func (d *OwnedSessions) replaceEmptyTurnLocked(ctx context.Context, v View, p ownedPrompt, t *ownedTurn) (bool, error) {

	binding, _, err := d.s.nav.OwnedImportBinding(ctx, v.ID)
	if err != nil {
		return false, err
	}
	if binding == nil || binding.SessionID != v.SessionID || binding.AgentServer != v.AgentServer {
		return false, acpnav.ErrOwnedImportStale
	}
	var empty bool
	var starts, messages int
	var cursor int64
	for {
		head, rows, err := d.s.nav.OwnedHeadPage(ctx, v.ID, cursor, methods.ConversationPageSize)
		if err != nil {
			return false, err
		}
		for _, row := range rows {
			cursor = row.Seq
			switch row.Kind {
			case "importCompleted":
				var imported methods.ConversationImportCompleted
				if err = json.Unmarshal(row.Data, &imported); err != nil {
					return false, err
				}
				empty = imported.SourceBinding == *binding && imported.ReplayCount == 0 && imported.HistoryState == "empty"
			case "turnStarted":
				var start methods.ConversationTurnStarted
				if err = json.Unmarshal(row.Data, &start); err != nil {
					return false, err
				}
				if start.TurnID != t.id {
					return false, nil
				}
				starts++
			case "userMessage":
				var msg methods.ConversationUserMessageV2
				if err = json.Unmarshal(row.Data, &msg); err != nil {
					return false, err
				}
				if msg.CommandID != p.CommandID {
					return false, nil
				}
				messages++
			case "turnEnded", "legacyLeg", "acp", "approvalRequested", "historyRebased":
				return false, nil
			}
		}
		if cursor == head {
			break
		}
	}
	if !empty || starts != 1 || messages != 1 {
		return false, nil
	}
	if err = d.s.checkPromptEscalation(ctx, v, p.caller, "restoring", d.s.owned.g); err != nil {
		return false, err
	}
	rebind := d.rebindEmptySessionLocked
	if d.s.owned.rebindEmpty != nil {
		rebind = d.s.owned.rebindEmpty
	}
	next, err := rebind(ctx, v, *binding, cursor, p.caller)
	if err != nil {
		return false, err
	}
	if next.ID != v.ID || next.AgentServer != v.AgentServer || next.SessionID == "" || next.SessionID == v.SessionID {
		return false, acpnav.ErrOwnedBindingConflict
	}
	actual, _, err := d.s.nav.OwnedImportBinding(ctx, v.ID)
	if err != nil {
		return false, err
	}
	if actual == nil || actual.AgentServer != next.AgentServer || actual.SessionID != next.SessionID {
		return false, acpnav.ErrOwnedImportStale
	}
	p.restored = true
	p.generation = nil
	d.s.launchOwnedBlocksLocked(next, p, t)
	return true, nil
}

// This private ticket exists only after a definitive rejection and an empty
// replay check, while the conversation lock pins the completed ACP attempt.
type ownedEmptyReplacement struct {
	id      string
	binding methods.ConversationBindingIdentity
	head    int64
}

type ownedEmptyReplacementKey struct{}

func emptyReplacement(ctx context.Context, id string) *ownedEmptyReplacement {
	p, _ := ctx.Value(ownedEmptyReplacementKey{}).(*ownedEmptyReplacement)
	if p == nil || p.id != id {
		return nil
	}
	return p
}

func (p *ownedEmptyReplacement) checkPublish(ctx context.Context, tx *sql.Tx, source View) error {
	if p == nil {
		return nil
	}
	if source.ID != p.id || source.AgentServer != p.binding.AgentServer || source.SessionID != p.binding.SessionID {
		return acpnav.ErrOwnedImportStale
	}
	var head int64
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM conversation_events WHERE conversation_id=?", p.id).Scan(&head); err != nil {
		return err
	}
	if head != p.head {
		return acpnav.ErrOwnedImportStale
	}
	return nil
}

func (d *OwnedSessions) rebindEmptySessionLocked(ctx context.Context, v View, expected methods.ConversationBindingIdentity, head int64, caller string) (View, error) {
	ctx = context.WithValue(ctx, ownedEmptyReplacementKey{}, &ownedEmptyReplacement{id: v.ID, binding: expected, head: head})
	var next View
	err := d.PrepareSendLocked(ctx, v.ID, caller, func(confirmed View, _ *methods.ConversationContentBlock) error {
		if confirmed.SessionID == v.SessionID {
			return acpnav.ErrOwnedImportStale
		}
		next = confirmed
		return nil
	})
	return next, err
}

func (d *OwnedSessions) restartForRetry(ctx context.Context, agent string) error {
	var err error
	d.s.owned.live.Range(func(id, _ any) bool {
		var c methods.ACPNavConversation
		c, err = d.s.nav.ControlConversation(ctx, id.(string))
		if err == nil && acpproxy.NormalizeAgentServerName(c.AgentServer) == acpproxy.NormalizeAgentServerName(agent) {
			err = ownedError("BUSY", "Agent has working conversations")
		}
		return err == nil
	})
	if err != nil {
		return err
	}
	_, err = d.s.restartAgentServer(ctx, agentRestartArgs{AgentServer: agent}, d.s.owned.g)
	return err
}
