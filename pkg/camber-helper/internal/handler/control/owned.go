package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/google/uuid"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// SetupOwned installs capture before the first session starts. ctx lives until helper shutdown.
func (s *Service) SetupOwned(ctx context.Context) {
	// Standalone provisioning needs to see every row, including rows hidden
	// by the desktop host filter, to reject seed ID collisions.
	s.nav.SetStateFilter(nil)
	s.owned.ctx = ctx
	s.owned.g = &glsp.Context{Context: ctx, Notify: func(context.Context, string, any) error { return nil },
		Call: func(context.Context, string, any, any) error {
			return errors.New("standalone client calls are unavailable")
		}}
	if agent, ok := s.agent.(interface {
		SetOwnedCapture(func(string, string, json.RawMessage) error)
	}); ok {
		agent.SetOwnedCapture(s.captureOwned)
	}
	if agent, ok := s.agent.(interface{ ApprovalStore() *approvals.Store }); ok {
		s.owned.approvals = agent.ApprovalStore()
		if s.owned.approvals != nil {
			s.owned.approvals.SetOwnedHooks(s.requestOwnedApproval, s.abandonOwnedApproval)
		}
	}
}

type ownedDriver struct {
	approvals *approvals.Store
	ctx       context.Context
	g         *glsp.Context
	live      sync.Map // conversationID -> *ownedTurn, guarded by lockConversation(id)
	captureMu sync.Mutex
	routes    map[sessionKey]string
	staging   map[string]map[string][]json.RawMessage // agent -> session -> frames during seed
}

type sessionKey struct{ agent, session string }
type ownedTurn struct {
	permissionsOpen atomic.Bool
	session         sessionKey
	id              string
	queue           []methods.ConversationSend
}

func ownedError(reason, message string) *jsonrpc2.WireError {
	e := &jsonrpc2.WireError{Code: -32040, Message: message}
	e.SetError(map[string]string{"reason": reason})
	return e
}

func invalidOwned(message string) error { return &jsonrpc2.WireError{Code: -32602, Message: message} }

func ownedStorageError(err error) error {
	if errors.Is(err, acpnav.ErrOwnedNotFound) {
		return ownedError("NOT_FOUND", "Owned conversation not found")
	}
	slog.Error("control: owned conversation persistence failed", "error", err)
	return &jsonrpc2.WireError{Code: -32603, Message: err.Error()}
}

type ownedReceipt struct {
	command   methods.ConversationCommand
	digest    string
	ack       methods.ConversationAck
	rejection *jsonrpc2.WireError
}

// beginOwned returns with the conversation lock held only for a new command.
func (s *Service) beginOwned(ctx context.Context, c methods.ConversationCommand, method string, params any) (ownedReceipt, func(), error) {
	r := ownedReceipt{command: c}
	if c.ConversationID == "" || len(c.CommandID) != 36 || uuid.Validate(c.CommandID) != nil {
		return r, nil, invalidOwned("Invalid conversationId or commandId")
	}
	if s.owned.ctx == nil {
		return r, nil, &jsonrpc2.WireError{Code: -32603, Message: "Owned service is not initialized"}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return r, nil, invalidOwned(err.Error())
	}
	r.digest = fmt.Sprintf("%x", sha256.Sum256(append([]byte(method+"\x00"), raw...)))
	unlock, err := s.lockConversation(ctx, c.ConversationID)
	if err != nil {
		return r, nil, err
	}
	var found bool
	err = s.nav.OwnedWrite(ctx, c.ConversationID, func(tx *acpnav.OwnedTx) error {
		digest, state, result, err := tx.Receipt(c.CommandID)
		if err != nil || state == "" {
			return err
		}
		found = true
		switch {
		case digest != r.digest:
			r.rejection = ownedError("ID_CONFLICT", "Command ID already used with different parameters")
		case state == "ok":
			return json.Unmarshal(result, &r.ack)
		case state == "error":
			return json.Unmarshal(result, &r.rejection)
		default:
			r.rejection = ownedError("DELIVERY_UNKNOWN", "Command delivery is unknown")
		}
		return nil
	})
	if err != nil {
		unlock()
		return r, nil, ownedStorageError(err)
	}
	if found {
		unlock()
		if r.rejection != nil {
			return r, nil, r.rejection
		}
		return r, nil, nil
	}
	return r, unlock, nil
}

func (r *ownedReceipt) save(tx *acpnav.OwnedTx, seq int64) error {
	state := "ok"
	r.ack = methods.ConversationAck{CommandID: r.command.CommandID, Seq: seq}
	var result any = r.ack
	if r.rejection != nil {
		state = "error"
		result = r.rejection
		r.ack = methods.ConversationAck{}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return tx.PutReceipt(r.command.CommandID, r.digest, state, raw)
}

func (r *ownedReceipt) result(err error) (methods.ConversationAck, error) {
	if err != nil {
		return methods.ConversationAck{}, ownedStorageError(err)
	}
	if r.rejection != nil {
		return methods.ConversationAck{}, r.rejection
	}
	return r.ack, nil
}

func (s *Service) OwnedSend(ctx context.Context, p *methods.ConversationSend) (methods.ConversationAck, error) {
	if p == nil || strings.TrimSpace(p.Text) == "" {
		return methods.ConversationAck{}, invalidOwned("Text is required")
	}
	switch p.Dispatch {
	case "start", "queue":
		if p.TurnID != nil {
			return methods.ConversationAck{}, invalidOwned("Unexpected turnId")
		}
	case "steer":
		if p.TurnID == nil || *p.TurnID == "" {
			return methods.ConversationAck{}, invalidOwned("Steer requires turnId")
		}
	default:
		return methods.ConversationAck{}, invalidOwned("Unknown dispatch")
	}
	r, unlock, err := s.beginOwned(ctx, p.ConversationCommand, "send", p)
	if unlock == nil {
		return r.ack, err
	}
	defer unlock()
	v, err := s.view(ctx, p.ConversationID, s.owned.g)
	if err != nil {
		return r.result(err)
	}
	current, _ := s.owned.live.Load(p.ConversationID)
	busy := current != nil
	switch {
	case p.Dispatch == "steer":
		r.rejection = ownedError("UNSUPPORTED", "Steering is unavailable for owned sessions")
	case s.checkPromptEscalation(ctx, v, "", "sending to", s.owned.g) != nil:
		r.rejection = ownedError("FORBIDDEN", "Permission mode disallows this prompt")
	case busy && p.Dispatch == "start":
		r.rejection = ownedError("BUSY", "Conversation already has a running turn")
	}
	err = s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error {
		var seq int64
		var err error
		if r.rejection == nil {
			if busy {
				seq, err = appendQueue(tx, *p, "added")
			} else {
				seq, err = appendStart(tx, *p)
			}
		}
		if err != nil {
			return err
		}
		return r.save(tx, seq)
	})
	if err == nil && r.rejection == nil {
		if busy {
			t := current.(*ownedTurn)
			t.queue = append(t.queue, *p)
		} else {
			t := &ownedTurn{}
			s.owned.live.Store(v.ID, t)
			s.startOwnedLocked(v, *p, t)
		}
	}
	return r.result(err)
}

func appendQueue(tx *acpnav.OwnedTx, p methods.ConversationSend, action string) (int64, error) {
	return tx.Append("queueChanged", methods.ConversationQueueChanged{CommandID: p.CommandID, Text: p.Text, Action: action})
}
func appendStart(tx *acpnav.OwnedTx, p methods.ConversationSend) (int64, error) {
	turn := p.ConversationID + "/" + p.CommandID
	if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: turn}); err != nil {
		return 0, err
	}
	return tx.Append("userMessage", methods.ConversationUserMessage{CommandID: p.CommandID, Text: p.Text, TurnID: turn, Dispatch: p.Dispatch})
}

func (s *Service) startOwnedLocked(v View, p methods.ConversationSend, t *ownedTurn) {
	ctx, g := s.owned.ctx, s.owned.g
	t.id = v.ID + "/" + p.CommandID
	err := s.checkPromptEscalation(ctx, v, "", "sending to", g)
	if err == nil {
		err = s.restoreIfCold(ctx, &v, "", g)
	}
	if err == nil {
		t.session = sessionKey{v.AgentServer, v.SessionID}
		t.permissionsOpen.Store(true)
		err = s.launchTurn(ctx, &v, Args{ConversationID: v.ID, RequestID: p.CommandID, Text: p.Text}, g, func(done View) { s.finishOwnedLocked(done, t) })
	}
	if err != nil {
		v.Status = "failed"
		v.Error = s.redactError(err).Error()
		v.TurnID = t.id
		s.finishOwnedLocked(v, t)
	}
}

func (s *Service) finishOwnedLocked(v View, t *ownedTurn) {
	if s.owned.ctx.Err() != nil {
		return
	} // restart recovery closes this turn
	if err := s.closePermissionsLocked(t); err != nil {
		return
	} // recovery closes the turn after a failed durable write
	end := methods.ConversationTurnEnded{TurnID: t.id, Status: v.Status}
	if v.Error != "" {
		detail := s.redactError(errors.New(v.Error)).Error()
		end.Detail = &detail
	}
	err := s.nav.OwnedWrite(s.owned.ctx, v.ID, func(tx *acpnav.OwnedTx) error {
		if _, err := tx.Append("turnEnded", end); err != nil {
			return err
		}
		if err := tx.SetControlRecord("turn/"+t.id, v.Record); err != nil {
			return err
		}
		if err := tx.SetControlRecord("conversation/"+v.ID, storedRecord{Record: v.Record, ParentID: v.ParentID, RootID: v.RootID, OriginID: v.OriginID}); err != nil {
			return err
		}
		if len(t.queue) > 0 {
			if _, err := appendQueue(tx, t.queue[0], "started"); err != nil {
				return err
			}
			_, err := appendStart(tx, t.queue[0])
			return err
		}
		return nil
	})
	if err != nil {
		ownedStorageError(err)
		return
	}
	if len(t.queue) == 0 {
		s.owned.live.Delete(v.ID)
		return
	}
	next := t.queue[0]
	t.queue = t.queue[1:]
	s.startOwnedLocked(v, next, t)
}

func (s *Service) OwnedCancel(ctx context.Context, p *methods.ConversationCancel) (methods.ConversationAck, error) {
	if p == nil || p.TurnID == "" {
		return methods.ConversationAck{}, invalidOwned("Cancel requires turnId")
	}
	r, unlock, err := s.beginOwned(ctx, p.ConversationCommand, "cancel", p)
	if unlock == nil {
		return r.ack, err
	}
	defer unlock()
	current, _ := s.owned.live.Load(p.ConversationID)
	if current == nil || current.(*ownedTurn).id != p.TurnID {
		r.rejection = ownedError("STALE_TURN", "Target turn is no longer running")
	}
	err = s.nav.OwnedWrite(ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
		if r.rejection != nil {
			return r.save(tx, 0)
		}
		return tx.PutReceipt(p.CommandID, r.digest, "pending", nil)
	})
	if err != nil || r.rejection != nil {
		return r.result(err)
	}
	ctx = s.owned.ctx
	if _, err = s.stop(ctx, Args{ConversationID: p.ConversationID, TurnID: p.TurnID}, s.owned.g); err != nil {
		reason := "AGENT_REJECTED"
		var wire *jsonrpc2.WireError
		if errors.As(err, &wire) && wire.Data != nil {
			var data struct{ Code string }
			if json.Unmarshal(*wire.Data, &data) == nil && data.Code == "TURN_MISMATCH" {
				reason = "STALE_TURN"
			}
		}
		r.rejection = ownedError(reason, s.redactError(err).Error())
	} else if err = s.closePermissionsLocked(current.(*ownedTurn)); err != nil {
		return r.result(err)
	}
	err = s.nav.OwnedWrite(ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
		if r.rejection != nil {
			return r.save(tx, 0)
		}
		seq, err := tx.Append("cancelRequested", methods.ConversationTurnStarted{TurnID: p.TurnID})
		if err != nil {
			return err
		}
		return r.save(tx, seq)
	})
	return r.result(err)
}
