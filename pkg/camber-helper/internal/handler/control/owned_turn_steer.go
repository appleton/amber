package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// A steer response decides whether preceding notifications belong to this
// turn or a detached successor. Spool them before allowing the reader to
// consume another frame. No conversation lock is needed on the ACP reader.
type ownedSteerStage struct {
	mu     sync.Mutex
	id     string
	closed bool
}

const steerFrameSchema = `CREATE TABLE IF NOT EXISTS owned_steer_frames(
 conversation_id TEXT NOT NULL REFERENCES owned_conversations ON DELETE CASCADE,
 ordinal INTEGER PRIMARY KEY, frame BLOB NOT NULL)`

func (s *Service) captureOwnedTurnFrame(agent, session string, frame json.RawMessage) error {
	if pending, ok := s.owned.steerStages.Load(sessionKey{agent, session}); ok {
		st := pending.(*ownedSteerStage)
		st.mu.Lock()
		defer st.mu.Unlock()
		if !st.closed {
			return s.nav.WriteOwnedBinding(s.owned.ctx, st.id, func(_ *acpnav.OwnedTx, tx *sql.Tx) error {
				_, err := tx.ExecContext(s.owned.ctx, "INSERT INTO owned_steer_frames(conversation_id,frame) VALUES(?,?)", st.id, []byte(frame))
				return err
			})
		}
	}
	return s.captureOwned(agent, session, frame)
}

// RecoverOwnedSteerFrames runs inside the elected recovery transaction before
// recovery appends interrupted turn boundaries. Outstanding receipts become
// DELIVERY_UNKNOWN through the existing pending-receipt sweep.
func RecoverOwnedSteerFrames(ctx context.Context, tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='owned_steer_frames')").Scan(&exists); err != nil || !exists {
		return err
	}
	for {
		var id string
		var frame json.RawMessage
		var ordinal int64
		err := tx.QueryRowContext(ctx, "SELECT conversation_id,ordinal,frame FROM owned_steer_frames ORDER BY ordinal LIMIT 1").Scan(&id, &ordinal, &frame)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = appendRecovery(ctx, tx, id, "acp", frame); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "DELETE FROM owned_steer_frames WHERE ordinal=?", ordinal); err != nil {
			return err
		}
	}
}

type ownedWriteBarrier interface {
	WaitOwnedPromptWritten(context.Context, string, string, string, <-chan struct{}) error
}

func (s *Service) waitOwnedTarget(ctx context.Context, t *ownedTurn) error {
	if t.detached {
		return ownedError("BUSY", "Detached agent turn has no verified control target")
	}
	if b, ok := s.agent.(ownedWriteBarrier); ok && t.returned != nil {
		return b.WaitOwnedPromptWritten(ctx, t.session.agent, t.session.session, t.proxyTarget(), t.returned)
	}
	return nil
}

func (s *Service) steerOwnedLocked(ctx context.Context, r *ownedReceipt, t *ownedTurn, p ownedPrompt, queued bool) (methods.ConversationAck, error) {
	v, err := s.view(ctx, p.ConversationID, s.owned.g)
	if err != nil {
		return r.ack, err
	}
	if v.Archived || s.checkPromptEscalation(ctx, v, p.caller, "steering", s.owned.g) != nil {
		return s.rejectAction(ctx, r, "FORBIDDEN", "Permission mode disallows this steer")
	}
	if err = s.waitOwnedTarget(ctx, t); err != nil {
		return s.rejectAction(ctx, r, "STALE_TURN", err.Error())
	}
	blocks, err := p.blocks()
	if err != nil {
		return r.ack, err
	}
	ctx = p.deliveryContext(s.owned.ctx)
	if !stillOwnsCaller(ctx) || s.checkPromptEscalation(ctx, v, p.caller, "steering", s.owned.g) != nil {
		return s.rejectAction(ctx, r, "FORBIDDEN", "Permission mode disallows this steer")
	}
	target := t.proxyTarget()
	st := &ownedSteerStage{id: v.ID}
	err = s.nav.WriteOwnedBinding(ctx, v.ID, func(tx *acpnav.OwnedTx, sqlTx *sql.Tx) error {
		if _, err := sqlTx.ExecContext(ctx, steerFrameSchema); err != nil {
			return err
		}
		if queued {
			if _, err := p.appendQueue(tx, "started", nil); err != nil {
				return err
			}
		}
		return reserveTurnControl(tx, r, t, "steer")
	})
	if err != nil {
		return r.result(err)
	}
	if queued {
		t.queue = slices.DeleteFunc(t.queue, func(q ownedPrompt) bool { return q.itemID() == p.itemID() })
	}
	key := t.session
	s.owned.steerStages.Store(key, st)
	t.resolving = make(chan struct{})
	s.owned.turns.Add(1)
	defer s.owned.turns.Done()
	r.release()
	result, callErr := s.agent.Steer(ctx, &methods.ACPSteerParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer}, ACPSteerRequest: methods.ACPSteerRequest{SessionID: acpsdk.SessionId(v.SessionID), Prompt: blocks, Meta: map[string]any{"camber/expectedTurnId": target, "steering": map[string]any{"idleBehavior": "promptRequired"}}}}, s.owned.g)
	release, _ := s.lockConversation(context.Background(), v.ID)
	defer release()
	defer func() {
		close(t.resolving)
		t.resolving = nil
		settled := t.settlement
		t.settlement = nil
		if settled != nil && settled.TurnID == t.id && !t.detached {
			s.finishOwnedLocked(*settled, t)
		}
	}()
	st.mu.Lock()
	defer st.mu.Unlock()
	defer func() { st.closed = true; s.owned.steerStages.Delete(key) }()
	var outcome methods.ACPSteerOutcome
	if result != nil {
		outcome = result.Outcome
	}
	turn := t.id
	detached := outcome == methods.ACPSteerOutcomeStartedNewTurn
	uncertain := false
	var refusal *jsonrpc2.WireError
	if callErr != nil {
		refusal = s.turnControlFailure(callErr)
	}
	var before *string
	if len(t.queue) > 0 {
		id := t.queue[0].itemID()
		before = &id
	}
	err = s.nav.WriteOwnedBinding(ctx, v.ID, func(tx *acpnav.OwnedTx, sqlTx *sql.Tx) error {
		if detached {
			if _, err := tx.Append("turnEnded", methods.ConversationTurnEnded{TurnID: turn, Status: "completed"}); err != nil {
				return err
			}
			v.Status = "completed"
			v.EndCursor = s.log.ControlCursor(v.AgentServer, v.SessionID)
			if err := tx.SetControlRecord("turn/"+turn, v.Record); err != nil {
				return err
			}
			turn = v.ID + "/" + p.requestID
			s.setRunning(&v, p, turn)
			if err := writeTurnRecords(tx, v); err != nil {
				return err
			}
			if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: turn}); err != nil {
				return err
			}
		}
		var seq int64
		var err error
		if refusal == nil || !targetMismatch(callErr) {
			seq, err = p.appendMessage(tx, turn)
		}
		if err != nil {
			return err
		}
		if err = flushSteerStage(ctx, tx, sqlTx, v.ID); err != nil {
			return err
		}
		if result != nil {
			if err = tx.SetControlRecord("ownedSteer/"+v.ID+"/"+r.command.CommandID, result); err != nil {
				return err
			}
		}
		switch outcome {
		case methods.ACPSteerOutcomePromptRequired:
			p.fallback = true
			seq, err = p.appendQueue(tx, "added", before)
		case methods.ACPSteerOutcomeInjected, methods.ACPSteerOutcomeStartedNewTurn:
		default:
			settled := "failed"
			r.rejection = refusal
			if refusal == nil && outcome == methods.ACPSteerOutcomeFailed {
				r.rejection = ownedError("AGENT_REJECTED", "The agent could not apply the steering prompt.")
			}
			if r.rejection == nil {
				detail := "Steering delivery is unknown"
				if outcome != "" {
					detail += fmt.Sprintf(" (outcome %q)", outcome)
				}
				r.rejection = ownedError("DELIVERY_UNKNOWN", detail)
			}
			var wire *jsonrpc2.WireError
			uncertain = outcome != methods.ACPSteerOutcomeFailed && !errors.As(callErr, &wire)
			if uncertain {
				settled = "deliveryUnknown"
			}
			detail := r.rejection.Message
			if !targetMismatch(callErr) {
				if err = tx.SetControlRecord("ownedRetry/"+v.ID, retryAttempt{Prompt: *p.rich, Target: v.ID + "/" + p.requestID, MessageID: p.messageID, Steer: true}); err != nil {
					return err
				}
			}
			_, err = tx.Append("operationSettled", methods.ConversationOperationSettled{CommandID: r.command.CommandID, Operation: "steer", Outcome: settled, Error: &methods.ConversationFailure{Code: -32040, Message: detail}})
		}
		if err != nil {
			return err
		}
		return r.save(tx, seq)
	})
	if err == nil {
		if uncertain {
			t.detached = true
		}
		if detached {
			t.id = turn
			t.detached = true
			t.current = p
			t.proxyID = ""
			t.cancelSeq = 0
			t.stopping = false
		}
		if p.fallback {
			t.queue = slices.Insert(t.queue, 0, p)
		}
	}
	return r.result(err)
}

// SettleDetachedTurn accepts a terminal indication positively correlated by a
// provider adapter. Session-only idle notifications cannot prove this boundary.
func (d *OwnedSessions) SettleDetachedTurn(ctx context.Context, id, expected string, result *methods.ACPPromptOutput) error {
	if result == nil || result.StopReason == "" {
		return invalidOwned("Detached settlement requires a terminal result")
	}
	release, err := d.s.lockConversation(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	live, ok := d.s.owned.live.Load(id)
	if !ok || !live.(*ownedTurn).detached || live.(*ownedTurn).id != expected {
		return ownedError("STALE_TURN", "Detached turn changed")
	}
	t := live.(*ownedTurn)
	v, err := d.s.view(ctx, id, d.s.owned.g)
	if err != nil {
		return err
	}
	v.TurnID = expected
	v.Status = "completed"
	if result.StopReason == acpsdk.StopReasonCancelled {
		v.Status = "cancelled"
	}
	v.Result = result
	v.EndCursor = d.s.log.ControlCursor(v.AgentServer, v.SessionID)
	t.detached = false
	d.s.finishOwnedLocked(v, t)
	return context.Cause(d.s.owned.ctx)
}

func (t *ownedTurn) proxyTarget() string {
	if t.proxyID != "" {
		return t.proxyID
	}
	return t.id
}

func targetMismatch(err error) bool {
	var wire *jsonrpc2.WireError
	if !errors.As(err, &wire) || wire.Data == nil {
		return false
	}
	var data struct{ Code string }
	return json.Unmarshal(*wire.Data, &data) == nil && data.Code == "TURN_MISMATCH"
}

func (s *Service) turnControlFailure(err error) *jsonrpc2.WireError {
	if targetMismatch(err) {
		return ownedError("STALE_TURN", "Target turn is no longer running")
	}
	var wire *jsonrpc2.WireError
	if errors.As(s.redactError(err), &wire) {
		return wire
	}
	return ownedError("DELIVERY_UNKNOWN", "Inspect the conversation before retrying")
}

// SteerCLI returns the provider's outcome even when "failed" is a durable
// business refusal on the conversation API.
func (d *OwnedSessions) SteerCLI(ctx context.Context, p *methods.ConversationSendBlocks, caller string) (*methods.ACPSteerOutput, error) {
	_, err := d.SendBlocks(ctx, p, caller)
	if err != nil {
		var wire *jsonrpc2.WireError
		if !errors.As(err, &wire) || wire.Data == nil {
			return nil, err
		}
		var data struct{ Reason string }
		if json.Unmarshal(*wire.Data, &data) != nil || data.Reason != "AGENT_REJECTED" {
			return nil, err
		}
	}
	var result *methods.ACPSteerOutput
	if readErr := d.s.nav.ReadControlState(ctx, "ownedSteer/"+p.ConversationID+"/"+p.CommandID, &result); readErr != nil {
		return nil, readErr
	}
	if result != nil && (err == nil || result.Outcome == methods.ACPSteerOutcomeFailed) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, ownedError("DELIVERY_UNKNOWN", "Steer outcome is unavailable")
}

func flushSteerStage(ctx context.Context, tx *acpnav.OwnedTx, sqlTx *sql.Tx, id string) error {
	rows, err := sqlTx.QueryContext(ctx, "SELECT frame FROM owned_steer_frames WHERE conversation_id=? ORDER BY ordinal", id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var frame json.RawMessage
		if err := rows.Scan(&frame); err != nil {
			return err
		}
		if _, err = tx.Append("acp", frame); err != nil {
			return err
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if _, err = sqlTx.ExecContext(ctx, "DELETE FROM owned_steer_frames WHERE conversation_id=?", id); err != nil {
		return err
	}
	return nil
}

// Native chat.steer without --turn can address an idle session. Serialize
// its idle selection against admission and use the provider's idle outcome.
// An explicit turn ID always takes the targeted path.
func (d *OwnedSessions) cliIdleSteer(ctx context.Context, observed View, args Args, caller string) (any, error) {
	s := d.s
	release, err := s.lockOwnedCommand(ctx, observed.ID, "chat.steer")
	if err != nil {
		return nil, err
	}
	release = sync.OnceFunc(release)
	defer release()
	v, err := s.view(ctx, observed.ID, s.owned.g)
	if err != nil {
		return nil, err
	}
	if _, running := s.owned.live.Load(v.ID); running || v.TurnID != observed.TurnID || v.SessionID != observed.SessionID || v.AgentServer != observed.AgentServer || v.SessionID == "" {
		return nil, ownedError("STALE_TURN", "Conversation changed before idle steer")
	}
	if err = checkOwnedSource(ctx); err != nil {
		return nil, err
	}
	if err = s.checkPromptEscalation(ctx, v, caller, "steering", s.owned.g); err != nil {
		return nil, err
	}
	opened, err := d.openLocked(ctx, methods.ConversationOpen{ConversationID: v.ID, Intent: "view"}, caller)
	if err != nil {
		return nil, err
	}
	if opened.ReadOnly {
		return nil, ownedError("READ_ONLY", "Conversation is read-only")
	}
	if opened.Binding == nil || opened.Binding.SessionID != v.SessionID || opened.Binding.AgentServer != v.AgentServer {
		return nil, ownedError("STALE_REVISION", "Agent binding changed")
	}
	agentRelease, err := d.reserveAgent(ctx, v.AgentServer)
	if err != nil {
		return nil, err
	}
	agentRelease = sync.OnceFunc(agentRelease)
	defer agentRelease()
	idle, err := s.reserveIdle(ctx, v.AgentServer, v.SessionID)
	if err != nil {
		return nil, err
	}
	defer idle()
	if source, ok := s.agent.(ownedGenerationSource); ok {
		gen, err := source.OwnedGeneration(v.AgentServer)
		if err != nil {
			return nil, err
		}
		if !gen.Owns(v.SessionID, v.ID) {
			return nil, ownedError("STALE_REVISION", "Agent generation changed")
		}
		ctx = acpproxy.WithOwnedSessionGuard(ctx, gen, v.ID, v.SessionID, func(atWrite context.Context) error {
			if err := checkOwnedSource(atWrite); err != nil {
				return err
			}
			if !stillOwnsCaller(atWrite) {
				return ownedError("FORBIDDEN", "Caller proof expired")
			}
			return s.checkPromptEscalation(atWrite, v, caller, "steering", s.owned.g)
		})
	}
	v, err = s.view(ctx, v.ID, s.owned.g)
	if err != nil {
		return nil, err
	}
	if err = checkOwnedSource(ctx); err != nil {
		return nil, err
	}
	if !stillOwnsCaller(ctx) {
		return nil, ownedError("FORBIDDEN", "Caller proof expired")
	}
	if err = s.checkPromptEscalation(ctx, v, caller, "steering", s.owned.g); err != nil {
		return nil, err
	}
	command := cliCommand(v.ID, "chat.steer", "")
	prompt := cliPrompt(ctx, methods.ConversationSend{ConversationCommand: command, Text: args.Text, Dispatch: "steer"}, command.CommandID, caller)
	body, err := d.actionJSON(prompt.rich)
	if err != nil {
		return nil, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	stage := &ownedSteerStage{id: v.ID}
	key := sessionKey{v.AgentServer, v.SessionID}
	err = s.nav.WriteOwnedBinding(ctx, v.ID, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
		if err := tx.PreflightOwnedAdmission(int64(len(body))); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, steerFrameSchema); err != nil {
			return err
		}
		return tx.PutReceipt(command.CommandID, digest, "pending", nil)
	})
	if err != nil {
		return nil, err
	}
	s.owned.steerStages.Store(key, stage)
	turn := v.ID + "/" + command.CommandID
	t := &ownedTurn{id: turn, current: prompt, session: key, resolving: make(chan struct{})}
	s.owned.live.Store(v.ID, t)
	s.owned.turns.Add(1)
	defer s.owned.turns.Done()
	release()
	// CLI idle steer lets the provider start a new turn, as on main.
	result, callErr := s.agent.Steer(ctx, &methods.ACPSteerParams{
		ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer},
		ACPSteerRequest:      methods.ACPSteerRequest{SessionID: acpsdk.SessionId(v.SessionID), Prompt: content(args.Text)},
	}, s.owned.g)
	agentRelease()
	finish, _ := s.lockConversation(context.Background(), v.ID)
	defer finish()
	defer func() { close(t.resolving); t.resolving = nil }()
	stage.mu.Lock()
	defer stage.mu.Unlock()
	defer func() { stage.closed = true; s.owned.steerStages.Delete(key) }()
	var outcome methods.ACPSteerOutcome
	if result != nil {
		outcome = result.Outcome
	}
	var rejection *jsonrpc2.WireError
	detached := false
	switch {
	case callErr != nil:
		rejection = s.turnControlFailure(callErr)
		var wire *jsonrpc2.WireError
		detached = !errors.As(callErr, &wire)
	case outcome == methods.ACPSteerOutcomeStartedNewTurn:
		detached = true
	case outcome == methods.ACPSteerOutcomePromptRequired, outcome == methods.ACPSteerOutcomeFailed:
	default:
		detached = true
		rejection = ownedError("DELIVERY_UNKNOWN", "Idle steer has no verified terminal outcome")
	}
	r := ownedReceipt{driver: &s.owned, command: command, digest: digest, rejection: rejection}
	ctx = context.WithoutCancel(ctx)
	err = s.nav.WriteOwnedBinding(ctx, v.ID, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
		if detached {
			s.setRunning(&v, prompt, turn)
			if err := writeTurnRecords(tx, v); err != nil {
				return err
			}
			if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: turn}); err != nil {
				return err
			}
			if _, err := prompt.appendMessage(tx, turn); err != nil {
				return err
			}
		}
		if err := flushSteerStage(ctx, tx, db, v.ID); err != nil {
			return err
		}
		settled := methods.ConversationOperationSettled{CommandID: command.CommandID, Operation: "steer", Outcome: "succeeded"}
		if rejection != nil || outcome == methods.ACPSteerOutcomeFailed {
			settled.Outcome = "failed"
		}
		if detached && rejection != nil {
			settled.Outcome = "deliveryUnknown"
		}
		seq, err := tx.Append("operationSettled", settled)
		if err != nil {
			return err
		}
		return r.save(tx, seq)
	})
	if err != nil {
		return nil, s.owned.checkWrite(err)
	}
	if detached {
		t.detached = true
	} else {
		s.owned.live.Delete(v.ID)
	}
	if rejection != nil {
		return nil, rejection
	}
	return result, nil
}
