package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/mattn/go-sqlite3"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// SetupOwned installs capture before the first session starts. ctx lives until helper shutdown.
func (s *Service) SetupOwned(ctx context.Context) {
	// Standalone provisioning needs to see every row, including rows hidden
	// by the desktop host filter, to reject seed ID collisions.
	s.nav.SetStateFilter(nil)
	g := &glsp.Context{Context: ctx, Notify: func(context.Context, string, any) error { return nil },
		Call: func(context.Context, string, any, any) error {
			return errors.New("standalone client calls are unavailable")
		}}
	s.setupOwned(ctx, g)
}

// SetupOwnedHost installs the elected driver on the helper lifetime, retaining
// the host filter and real GLSP callbacks. onFault must retire and reap owned
// agent processes; it runs outside ACP and approval callback locks.
func (s *Service) SetupOwnedHost(ctx context.Context, host *glsp.Context, onFault func(error)) error {
	if host == nil || onFault == nil {
		return errors.New("owned host requires host services and a fault handler")
	}
	ctx, s.owned.cancel = context.WithCancelCause(ctx)
	s.owned.onFault = onFault
	g := *host
	g.Context = ctx
	s.setupOwned(ctx, &g)
	return nil
}

func (s *Service) setupOwned(ctx context.Context, g *glsp.Context) {
	s.owned.ctx, s.owned.g = ctx, g
	if agent, ok := s.agent.(interface {
		SetOwnedCapture(func(string, string, json.RawMessage) error)
	}); ok {
		agent.SetOwnedCapture(func(agent, session string, frame json.RawMessage) error {
			if err := context.Cause(ctx); err != nil {
				return err
			}
			err := s.captureOwned(agent, session, frame)
			return s.owned.checkWrite(err)
		})
	}
	if agent, ok := s.agent.(interface{ ApprovalStore() *approvals.Store }); ok {
		s.owned.approvals = agent.ApprovalStore()
		if s.owned.approvals != nil {
			s.owned.approvals.SetOwnedHooks(func(card methods.ACPApproval, prev approvals.OwnedRequest) (approvals.OwnedRequest, error) {
				if err := context.Cause(ctx); err != nil {
					return approvals.OwnedRequest{}, err
				}
				req, err := s.requestOwnedApproval(card, prev)
				var storage *ownedPersistenceFailure
				if errors.As(err, &storage) {
					err = s.owned.checkWrite(err)
				}
				return req, err
			}, func(req approvals.OwnedRequest) error { return s.owned.checkWrite(s.abandonOwnedApproval(req)) })
		}
	}
}

type ownedDriver struct {
	cancel    context.CancelCauseFunc
	onFault   func(error)
	faultOnce sync.Once
	turns     sync.WaitGroup
	approvals *approvals.Store
	ctx       context.Context
	g         *glsp.Context
	live      sync.Map // conversationID -> *ownedTurn, guarded by lockConversation(id)
	captureMu sync.Mutex
	routes    map[sessionKey]string
	staging   map[string]map[string][]json.RawMessage // agent -> session -> frames during seed
}

// WaitOwnedTurns drains settlement after admissions stop and the helper cancels its lifetime.
func (s *Service) WaitOwnedTurns() { s.owned.turns.Wait() }

type sessionKey struct{ agent, session string }
type ownedTurn struct {
	permissionsOpen atomic.Bool
	session         sessionKey
	id              string
	queue           []ownedPrompt
}

type ownedPrompt struct {
	methods.ConversationSend
	requestID   string
	instance    string
	caller      string
	hidden      []acpsdk.ContentBlock
	prepared    bool
	checkCaller func() bool
}

func ownedError(reason, message string) *jsonrpc2.WireError {
	e := &jsonrpc2.WireError{Code: -32040, Message: message}
	e.SetError(map[string]string{"reason": reason})
	return e
}

func invalidOwned(message string) error { return &jsonrpc2.WireError{Code: -32602, Message: message} }

// The wire error preserves standalone v1, while the cause lets the elected
// driver distinguish a full volume at the raw tap and approval hooks.
type ownedPersistenceFailure struct {
	wire  *jsonrpc2.WireError
	cause error
}

func (e *ownedPersistenceFailure) Error() string   { return e.wire.Error() }
func (e *ownedPersistenceFailure) Unwrap() []error { return []error{e.wire, e.cause} }

func ownedStorageError(err error) error {
	if errors.Is(err, acpnav.ErrOwnedNotFound) {
		return ownedError("NOT_FOUND", "Owned conversation not found")
	}
	slog.Error("control: owned conversation persistence failed", "error", err)
	return &ownedPersistenceFailure{wire: &jsonrpc2.WireError{Code: -32603, Message: err.Error()}, cause: err}
}

// Once a durable boundary fails no callback may close or promote this turn.
func (d *ownedDriver) checkWrite(err error) error {
	if err == nil || d.cancel == nil || errors.Is(err, acpnav.ErrOwnedNotFound) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	d.faultOnce.Do(func() {
		var sqlite sqlite3.Error
		var fault error = &jsonrpc2.WireError{Code: -32603, Message: "Owned storage failed; restart and recover before issuing commands"}
		if errors.As(err, &sqlite) && sqlite.Code == sqlite3.ErrFull {
			fault = ownedError("STORAGE_FULL", "Owned storage is full")
		}
		d.cancel(fault)
		go d.onFault(fault)
	})
	return context.Cause(d.ctx)
}

type ownedReceipt struct {
	driver    *ownedDriver
	command   methods.ConversationCommand
	digest    string
	ack       methods.ConversationAck
	rejection *jsonrpc2.WireError
}

// beginOwned returns with the conversation lock held only for a new command.
func (s *Service) beginOwned(ctx context.Context, c methods.ConversationCommand, method string, params any) (ownedReceipt, func(), error) {
	r := ownedReceipt{command: c, driver: &s.owned}
	if c.ConversationID == "" || len(c.CommandID) != 36 || uuid.Validate(c.CommandID) != nil {
		return r, nil, invalidOwned("Invalid conversationId or commandId")
	}
	if s.owned.ctx == nil {
		return r, nil, &jsonrpc2.WireError{Code: -32603, Message: "Owned service is not initialized"}
	}
	if err := context.Cause(s.owned.ctx); err != nil {
		return r, nil, err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return r, nil, invalidOwned(err.Error())
	}
	// Phase 2 used the standalone text digest for this v2 command.
	digestMethod := method
	if method == "sendBlocks" {
		digestMethod = "send"
	}
	r.digest = fmt.Sprintf("%x", sha256.Sum256(append([]byte(digestMethod+"\x00"), raw...)))
	unlock, err := s.lockConversation(ctx, c.ConversationID)
	if err != nil {
		return r, nil, err
	}
	if err := context.Cause(s.owned.ctx); err != nil {
		unlock()
		return r, nil, err
	}
	if err := checkOwnedSource(ctx); err != nil {
		unlock()
		return r, nil, err
	}
	var found bool
	lookup := func(tx *acpnav.OwnedTx) error {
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
	}
	if method == "sendBlocks" || method == "chat.send" {
		err = s.nav.WriteOwnedBinding(ctx, c.ConversationID, func(tx *acpnav.OwnedTx, _ *sql.Tx) error { return lookup(tx) })
	} else {
		err = s.nav.OwnedWrite(ctx, c.ConversationID, lookup)
	}
	if err != nil {
		unlock()
		if fault := s.owned.checkWrite(err); s.owned.ctx.Err() != nil {
			return r, nil, fault
		}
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
	if err := context.Cause(r.driver.ctx); err != nil {
		return err
	}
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
		if fault := r.driver.checkWrite(err); r.driver.ctx.Err() != nil {
			return methods.ConversationAck{}, fault
		}
		return methods.ConversationAck{}, ownedStorageError(err)
	}
	if r.rejection != nil {
		return methods.ConversationAck{}, r.rejection
	}
	return r.ack, nil
}

func (s *Service) OwnedSend(ctx context.Context, p *methods.ConversationSend) (methods.ConversationAck, error) {
	return s.sendOwned(ctx, p, nil, "", "")
}
func (d *OwnedSessions) Send(ctx context.Context, p *methods.ConversationSend, caller string) (methods.ConversationAck, error) {
	return d.s.sendOwned(ctx, p, d, caller, "")
}

type ownedSourceCheckKey struct{}

// WithOwnedSourceCheck repeats ingress host/config authorization after waiting
// for the conversation reservation, before accessing the receipt or the agent.
func WithOwnedSourceCheck(ctx context.Context, check func() error) context.Context {
	return context.WithValue(ctx, ownedSourceCheckKey{}, check)
}
func checkOwnedSource(ctx context.Context) error {
	if check, ok := ctx.Value(ownedSourceCheckKey{}).(func() error); ok {
		return check()
	}
	return nil
}

type ownedCallerProofKey struct{}

func stillOwnsCaller(ctx context.Context) bool {
	check, ok := ctx.Value(ownedCallerProofKey{}).(func() bool)
	return !ok || check()
}

// DispatchSend retains the normal CLI argument validation, output and redaction.
func (d *OwnedSessions) DispatchSend(ctx context.Context, p *methods.ControlDispatchParams) (json.RawMessage, error) {
	if p.Command != "chat.send" {
		return nil, invalidOwned("expected chat.send")
	}
	raw, err := d.s.dispatch(ctx, p, d.s.owned.g, d)
	if err != nil {
		return nil, d.s.redactError(err)
	}
	return raw, nil
}

func (d *OwnedSessions) sendControl(ctx context.Context, a Args, token string) (any, error) {
	if d.s.callers != nil && (string(d.s.callers.RedactCallerTokens([]byte(a.Text))) != a.Text || string(d.s.callers.RedactCallerTokens([]byte(a.RequestID))) != a.RequestID) {
		return nil, invalidOwned("private caller token in command")
	}
	if strings.TrimSpace(a.Text) == "" {
		return nil, invalidOwned("text is required")
	}
	if a.RequestID == "" {
		a.RequestID = uuid.NewString()
	}
	caller := ""
	if token != "" && d.s.callers != nil {
		caller, _ = d.s.callers.ResolveCallerToken(token)
		ctx = context.WithValue(ctx, ownedCallerProofKey{}, func() bool { id, ok := d.s.callers.ResolveCallerToken(token); return ok && id == caller })
	}
	v, err := d.s.view(ctx, a.ConversationID, d.s.owned.g)
	if err != nil {
		return nil, err
	}
	if err := archivedError(v); err != nil {
		return nil, err
	}
	if err := d.s.checkPromptEscalation(ctx, v, caller, "sending to", d.s.owned.g); err != nil {
		return nil, err
	}
	var saved Record
	turn := a.ConversationID + "/" + a.RequestID
	if err := d.s.nav.ReadControlState(ctx, "turn/"+turn, &saved); err != nil {
		return nil, err
	}
	if saved.TurnID != "" {
		if saved.TurnRequestHash != fmt.Sprintf("%x", sha256.Sum256([]byte(a.Text))) {
			return nil, errors.New("requestId was already used with different text")
		}
	} else {
		// A receipt UUID is private to this operation. The public turn retains
		// the original CLI request ID, including arbitrary non-UUID strings.
		command := uuid.NewSHA1(uuid.NameSpaceURL, []byte("camber/control/chat.send/"+a.RequestID)).String()
		p := methods.ConversationSend{ConversationCommand: methods.ConversationCommand{ConversationID: a.ConversationID, CommandID: command}, Dispatch: "start", Text: a.Text}
		if _, err := d.s.sendOwned(ctx, &p, d, caller, a.RequestID); err != nil {
			return nil, err
		}
		if err := d.s.nav.ReadControlState(ctx, "turn/"+turn, &saved); err != nil {
			return nil, err
		}
	}
	if saved.TurnID == "" {
		return nil, ownedError("DELIVERY_UNKNOWN", "Inspect the conversation before retrying")
	}
	return map[string]any{"conversationId": a.ConversationID, "turnId": saved.TurnID, "cursor": saved.Cursor}, nil
}
func (s *Service) sendOwned(ctx context.Context, p *methods.ConversationSend, d *OwnedSessions, caller, requestID string) (methods.ConversationAck, error) {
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
	method := "send"
	if d != nil {
		method = "sendBlocks"
		if p.Dispatch == "steer" {
			return methods.ConversationAck{}, ownedError("UNSUPPORTED", "Steering is unavailable for owned sessions")
		}
	}
	if requestID != "" {
		method = "chat.send"
	} else {
		requestID = p.CommandID
	}
	r, unlock, err := s.beginOwned(ctx, p.ConversationCommand, method, p)
	if unlock == nil {
		return r.ack, err
	}
	defer unlock()
	prompt := ownedPrompt{requestID: requestID, ConversationSend: *p, instance: acpproxy.ControlInstance(ctx), caller: caller, prepared: d != nil}
	prompt.checkCaller, _ = ctx.Value(ownedCallerProofKey{}).(func() bool)
	if d != nil {
		err = d.PrepareSendLocked(ctx, p.ConversationID, caller, func(v View, hidden *methods.ConversationContentBlock) error {
			if hidden != nil {
				var block acpsdk.ContentBlock
				if err := json.Unmarshal(hidden.RawMessage, &block); err != nil {
					return err
				}
				prompt.hidden = []acpsdk.ContentBlock{block}
			}
			r.ack, err = s.admitOwnedLocked(ctx, p, &r, v, prompt)
			return err
		})
		return r.ack, err
	}
	v, err := s.view(ctx, p.ConversationID, s.owned.g)
	if err != nil {
		return r.ack, ownedStorageError(err)
	}
	return s.admitOwnedLocked(ctx, p, &r, v, prompt)
}
func (s *Service) admitOwnedLocked(ctx context.Context, p *methods.ConversationSend, r *ownedReceipt, v View, prompt ownedPrompt) (methods.ConversationAck, error) {
	current, _ := s.owned.live.Load(p.ConversationID)
	busy := current != nil
	switch {
	case p.Dispatch == "steer":
		r.rejection = ownedError("UNSUPPORTED", "Steering is unavailable for owned sessions")
	case s.checkPromptEscalation(ctx, v, prompt.caller, "sending to", s.owned.g) != nil:
		r.rejection = ownedError("FORBIDDEN", "Permission mode disallows this prompt")
	case busy && p.Dispatch == "start":
		r.rejection = ownedError("BUSY", "Conversation already has a running turn")
	}
	err := s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error {
		var seq int64
		var err error
		if r.rejection == nil {
			if busy {
				seq, err = appendQueue(tx, *p, "added")
			} else {
				seq, err = appendStart(tx, prompt)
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
			t.queue = append(t.queue, prompt)
		} else {
			t := &ownedTurn{}
			s.owned.live.Store(v.ID, t)
			s.startOwnedLocked(v, prompt, t)
		}
	}
	return r.result(err)
}

func appendQueue(tx *acpnav.OwnedTx, p methods.ConversationSend, action string) (int64, error) {
	return tx.Append("queueChanged", methods.ConversationQueueChanged{CommandID: p.CommandID, Text: p.Text, Action: action})
}
func appendStart(tx *acpnav.OwnedTx, p ownedPrompt) (int64, error) {
	turn := p.ConversationID + "/" + p.requestID
	if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: turn}); err != nil {
		return 0, err
	}
	return tx.Append("userMessage", methods.ConversationUserMessage{CommandID: p.CommandID, Text: p.Text, TurnID: turn, Dispatch: p.Dispatch})
}

func (s *Service) startOwnedLocked(v View, p ownedPrompt, t *ownedTurn) {
	ctx, g := s.owned.ctx, s.owned.g
	if p.instance != "" {
		ctx = acpproxy.WithControlInstance(ctx, p.instance)
	}
	t.id = v.ID + "/" + p.requestID
	if ctx.Err() != nil {
		return
	}
	if p.checkCaller != nil {
		ctx = context.WithValue(ctx, ownedCallerProofKey{}, p.checkCaller)
	}
	err := s.checkPromptEscalation(ctx, v, p.caller, "sending to", g)
	if err == nil {
		if !p.prepared {
			err = s.restoreOwnedBinding(ctx, &v)
		} else if source, ok := s.agent.(ownedGenerationSource); ok {
			// A queued prompt may have outlived the subprocess that prepared it.
			gen, genErr := source.OwnedGeneration(v.AgentServer)
			if genErr != nil {
				err = genErr
			} else if !gen.Owns(v.SessionID, v.ID) {
				err = errors.New("owned agent binding changed before prompt dispatch")
			}
		}
	}

	if err == nil {
		t.session = sessionKey{v.AgentServer, v.SessionID}
		t.permissionsOpen.Store(true)
		s.owned.turns.Add(1)
		err = s.launchTurn(ctx, &v, Args{ConversationID: v.ID, RequestID: p.requestID, Text: p.Text}, g, func(done View) { defer s.owned.turns.Done(); s.finishOwnedLocked(done, t) }, p.hidden...)
		if err != nil {
			s.owned.turns.Done()
		}
	}
	if err != nil {
		var sqlite sqlite3.Error
		if s.owned.cancel != nil && (errors.As(err, &sqlite) || errors.Is(err, sql.ErrConnDone)) {
			s.owned.checkWrite(err)
			return
		}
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
		s.owned.checkWrite(err)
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
			if _, err := appendQueue(tx, t.queue[0].ConversationSend, "started"); err != nil {
				return err
			}
			_, err := appendStart(tx, t.queue[0])
			return err
		}
		return nil
	})
	if err != nil {
		s.owned.checkWrite(err)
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
		if err := context.Cause(s.owned.ctx); err != nil {
			return err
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
