package control

import (
	"bytes"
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

	"github.com/google/uuid"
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
	if agent, ok := s.agent.(ownedSeedCapture); ok {
		agent.SetOwnedSeedCapture(s.stageOwnedFrame)
	}
	if agent, ok := s.agent.(interface {
		SetOwnedCapture(func(string, string, json.RawMessage) error)
	}); ok {
		agent.SetOwnedCapture(func(agent, session string, frame json.RawMessage) error {
			if err := context.Cause(ctx); err != nil {
				return err
			}
			err := s.captureOwnedTurnFrame(agent, session, frame)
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
	onIdle      func(string)
	cancel      context.CancelCauseFunc
	onFault     func(error)
	faultOnce   sync.Once
	turns       sync.WaitGroup
	approvals   *approvals.Store
	ctx         context.Context
	g           *glsp.Context
	live        sync.Map // conversationID -> *ownedTurn, guarded by lockConversation(id)
	steerStages sync.Map // sessionKey -> *ownedSteerStage
	captureMu   sync.Mutex
	routes      map[sessionKey]string
	staging     map[string]map[string][]json.RawMessage // agent -> session -> frames during seed
}

// HasLiveTurns includes prompts waiting on cards and detached successors.
func (d *OwnedSessions) HasLiveTurns() bool {
	busy := false
	d.s.owned.live.Range(func(_, _ any) bool { busy = true; return false })
	return busy
}

// HasLiveProjectTurns checks the conversations removed with the project.
func (d *OwnedSessions) HasLiveProjectTurns(ctx context.Context, path string) (bool, error) {
	ids, err := d.s.nav.ProjectConversationIDs(ctx, path)
	if err != nil {
		return false, err
	}
	for _, id := range ids {
		if _, live := d.s.owned.live.Load(id); live {
			return true, nil
		}
	}
	return false, nil
}

// WaitOwnedTurns drains settlement after admissions stop and the helper cancels its lifetime.
func (s *Service) WaitOwnedTurns() { s.owned.turns.Wait() }

type sessionKey struct{ agent, session string }
type ownedTurn struct {
	debug           *acpproxy.OwnedDebugTurn
	cancelSeq       int64
	failure         *methods.ConversationFailure
	proxyID         string
	stopping        bool
	permissionsOpen atomic.Bool
	session         sessionKey
	id              string
	queue           []ownedPrompt
	current         ownedPrompt
	returned        chan struct{}
	detached        bool
	resolving       chan struct{}
	settlement      *View
}

type ownedPrompt struct {
	previousDebug *acpproxy.OwnedDebugTurn
	spawnDefault  *spawnDefault
	origin        string
	generation    *acpproxy.OwnedCaptureGeneration
	sessions      *OwnedSessions
	restored      bool
	methods.ConversationSend
	requestID   string
	instance    string
	caller      string
	hidden      *methods.ConversationContentBlock
	checkCaller func() bool
	rich        *methods.ConversationSendBlocks
	retryOf     *string
	messageID   string
	fallback    bool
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
		var fault error = &jsonrpc2.WireError{Code: -32603, Message: "Owned storage failed; restart and recover before issuing commands"}
		if errors.Is(acpnav.OwnedStorageError(err), acpnav.ErrOwnedStorageFull) {
			fault = ownedError("STORAGE_FULL", "Owned storage is full")
		}
		d.cancel(fault)
		go d.onFault(fault)
	})
	return context.Cause(d.ctx)
}

type ownedReceipt struct {
	release   func() // idempotent conversation reservation from beginOwned
	driver    *ownedDriver
	command   methods.ConversationCommand
	digest    string
	ack       methods.ConversationAck
	rejection *jsonrpc2.WireError
}

// beginOwned returns with the conversation lock held only for a new command.
func (s *Service) beginOwned(ctx context.Context, c methods.ConversationCommand, method string, params any) (ownedReceipt, error) {
	r := ownedReceipt{command: c, driver: &s.owned}
	if c.ConversationID == "" || len(c.CommandID) != 36 || uuid.Validate(c.CommandID) != nil {
		return r, invalidOwned("Invalid conversationId or commandId")
	}
	if s.owned.ctx == nil {
		return r, &jsonrpc2.WireError{Code: -32603, Message: "Owned service is not initialized"}
	}
	if err := context.Cause(s.owned.ctx); err != nil {
		return r, err
	}
	raw, err := json.Marshal(params)
	switch params.(type) {
	case *methods.ConversationSendBlocks, *methods.ConversationUpdateQueue:
		if err == nil {
			var object any
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.UseNumber()
			if err = dec.Decode(&object); err == nil {
				raw, err = json.Marshal(object)
			}
		}
	}
	if err != nil {
		return r, invalidOwned(err.Error())
	}
	// Text and block sends share the persisted receipt namespace.
	digestMethod := method
	if method == "sendBlocks" {
		digestMethod = "send"
	}
	r.digest = fmt.Sprintf("%x", sha256.Sum256(append([]byte(digestMethod+"\x00"), raw...)))
	unlock, err := s.lockOwnedCommand(ctx, c.ConversationID, method)
	if err != nil {
		return r, err
	}
	if err := context.Cause(s.owned.ctx); err != nil {
		unlock()
		return r, err
	}
	if err := checkOwnedSource(ctx); err != nil {
		unlock()
		return r, err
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
	if method == "manage" || method == "sendBlocks" || method == "chat.send" {
		err = s.nav.WriteOwnedBinding(ctx, c.ConversationID, func(tx *acpnav.OwnedTx, _ *sql.Tx) error { return lookup(tx) })
	} else {
		err = s.nav.OwnedWrite(ctx, c.ConversationID, lookup)
	}
	if err != nil {
		unlock()
		if fault := s.owned.checkWrite(err); s.owned.ctx.Err() != nil {
			return r, fault
		}
		return r, ownedStorageError(err)
	}
	if found {
		unlock()
		if r.rejection != nil {
			return r, r.rejection
		}
		return r, nil
	}
	r.release = unlock
	return r, nil
}

// The provider can ask for approval before replying to a steer. Other commands
// wait for its frozen turn and queue decision; approval answers can proceed.
func (s *Service) lockOwnedCommand(ctx context.Context, id, method string) (func(), error) {
	for {
		unlock, err := s.lockConversation(ctx, id)
		if err != nil {
			return nil, err
		}
		active, _ := s.owned.live.Load(id)
		if method == "respond" || active == nil || active.(*ownedTurn).resolving == nil {
			return unlock, nil
		}
		done := active.(*ownedTurn).resolving
		unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.owned.ctx.Done():
			return nil, context.Cause(s.owned.ctx)
		}
	}
}

func (r *ownedReceipt) savePending(tx *acpnav.OwnedTx) error {
	return tx.PutReceipt(r.command.CommandID, r.digest, "pending", nil)
}

func (r *ownedReceipt) save(tx *acpnav.OwnedTx, seq int64) error {
	if err := context.Cause(r.driver.ctx); err != nil {
		return err
	}
	state := "ok"
	r.ack.CommandID, r.ack.Seq = r.command.CommandID, seq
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
	r, err := s.beginOwned(ctx, p.ConversationCommand, "send", p)
	if r.release == nil {
		return r.ack, err
	}
	defer r.release()
	prompt := ownedPrompt{requestID: p.CommandID, ConversationSend: *p, instance: acpproxy.ControlInstance(ctx)}
	v, err := s.view(ctx, p.ConversationID)
	if err != nil {
		return r.ack, ownedStorageError(err)
	}
	return s.admitOwnedLocked(ctx, &r, v, prompt)
}
func (s *Service) admitOwnedLocked(ctx context.Context, r *ownedReceipt, v View, prompt ownedPrompt) (methods.ConversationAck, error) {
	current, _ := s.owned.live.Load(prompt.ConversationID)
	busy := current != nil
	switch {
	case prompt.Dispatch == "steer":
		r.rejection = ownedError("UNSUPPORTED", "Steering is unavailable for owned sessions")
	case prompt.checkEscalation(ctx, s, v) != nil:
		r.rejection = ownedError("FORBIDDEN", "Permission mode disallows this prompt")
	case busy && prompt.Dispatch == "start":
		r.rejection = ownedError("BUSY", "Conversation already has a running turn")
	}
	if !busy && r.rejection == nil && prompt.hidden == nil {
		var err error
		prompt.hidden, err = s.firstPromptContext(ctx, v)
		if err != nil {
			return r.ack, err
		}
	}
	err := s.nav.OwnedWrite(ctx, v.ID, func(tx *acpnav.OwnedTx) error {
		var seq int64
		var err error
		if r.rejection == nil {
			if busy {
				seq, err = prompt.appendQueue(tx, "added", nil)
			} else {
				seq, err = s.appendTurnStart(tx, v, prompt)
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

func (s *Service) startOwnedLocked(v View, p ownedPrompt, t *ownedTurn) {
	t.current = p
	s.launchOwnedBlocksLocked(v, p, t)
}

func (s *Service) finishOwnedLocked(v View, t *ownedTurn) {
	if s.owned.ctx.Err() != nil {
		t.debug.Publish()
		return
	} // restart recovery closes this turn
	if t.resolving != nil {
		t.settlement = &v
		return
	}
	boundary := t.debug
	t.debug = nil
	defer func() { boundary.Publish() }()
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
		if _, err := t.appendEnd(tx, v, end); err != nil {
			return err
		}
		if err := tx.SetControlRecord("turn/"+t.id, v.Record); err != nil {
			return err
		}
		if err := tx.SetControlRecord("conversation/"+v.ID, v.storedRecord()); err != nil {
			return err
		}
		if len(t.queue) > 0 {
			if _, err := t.queue[0].appendQueue(tx, "started", nil); err != nil {
				return err
			}
			_, err := s.appendTurnStart(tx, v, t.queue[0])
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
		if s.owned.onIdle != nil {
			s.owned.onIdle(v.ID)
		}
		return
	}
	next := t.queue[0]
	if next.rich != nil {
		next.previousDebug, boundary = boundary, nil
	}
	t.queue = t.queue[1:]
	s.startOwnedLocked(v, next, t)
}

func (s *Service) OwnedCancel(ctx context.Context, p *methods.ConversationCancel) (methods.ConversationAck, error) {
	if p == nil || p.TurnID == "" {
		return methods.ConversationAck{}, invalidOwned("Cancel requires turnId")
	}
	r, err := s.beginOwned(ctx, p.ConversationCommand, "cancel", p)
	if r.release == nil {
		return r.ack, err
	}
	defer r.release()
	current, _ := s.owned.live.Load(p.ConversationID)
	if current == nil || current.(*ownedTurn).id != p.TurnID {
		return s.rejectAction(ctx, &r, "STALE_TURN", "Target turn is no longer running")
	}
	err = s.nav.OwnedWrite(ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
		if err := context.Cause(s.owned.ctx); err != nil {
			return err
		}
		return r.savePending(tx)
	})
	if err != nil {
		return r.result(err)
	}
	ctx = s.owned.ctx
	if _, err = s.stop(ctx, Args{ConversationID: p.ConversationID, TurnID: p.TurnID}, s.owned.g); err != nil {
		reason := "AGENT_REJECTED"
		if targetMismatch(err) {
			reason = "STALE_TURN"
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
