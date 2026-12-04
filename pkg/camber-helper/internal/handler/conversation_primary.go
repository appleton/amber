package handler

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// PrimaryConversationStreams belongs to one initialized stdio helper. Handle
// unwraps requests from the primary connection before wrapping Notify.
type PrimaryConversationStreams struct {
	mu        sync.Mutex
	parent    context.Context
	stageTTL  time.Duration
	endpoints map[string]*primaryEndpoint
}

func NewPrimaryConversationStreams(lifetime context.Context) *PrimaryConversationStreams {
	return &PrimaryConversationStreams{parent: lifetime, stageTTL: 30 * time.Second, endpoints: make(map[string]*primaryEndpoint)}
}

type primaryEnvelope struct {
	Endpoint string `json:"endpoint" minLength:"1" maxLength:"64"`
}
type primaryRequest struct {
	Endpoint string          `json:"endpoint" minLength:"1" maxLength:"64"`
	Method   string          `json:"method" minLength:"1"`
	Params   json.RawMessage `json:"params"`
}

const primaryPrefix = "camber/primary/"

// Handle unwraps the private Rust bridge. The ordinary v2 adapter still
// validates the inner params and handles both stdio and socket operations.
func (r *PrimaryConversationStreams) Handle(req *glsp.Context, dispatch func(*glsp.Context, string) (any, bool, bool, error)) (any, bool, bool, error) {
	switch req.Method {
	case primaryPrefix + "attach", primaryPrefix + "detach":
		p, err := methods.DecodeConversationV2[primaryEnvelope](req.Params)
		if err != nil {
			return nil, true, false, primaryInvalid()
		}
		origin := "window/" + p.Endpoint
		if req.Method == primaryPrefix+"detach" {
			r.detach(origin)
		} else {
			r.mu.Lock()
			defer r.mu.Unlock()
			if r.endpoints[origin] != nil {
				return nil, true, true, primaryError(methods.ConversationReasonIDConflict)
			}
			ctx, cancel := context.WithCancel(r.parent)
			r.endpoints[origin] = &primaryEndpoint{ctx: ctx, cancel: cancel, call: req.Call, batchSlots: make(chan struct{}, 64), streams: make(map[string]*primaryStream), id: p.Endpoint}
		}
		return methods.ConversationEmpty{}, true, true, nil
	case primaryPrefix + "request":
		p, err := methods.DecodeConversationV2[primaryRequest](req.Params)
		if err != nil || !strings.HasPrefix(p.Method, "camber/conversation/") {
			return nil, true, false, primaryInvalid()
		}
		origin := "window/" + p.Endpoint
		r.mu.Lock()
		e := r.endpoints[origin]
		r.mu.Unlock()
		if e == nil || e.ctx.Err() != nil {
			return nil, true, true, primaryError(methods.ConversationReasonNotFound)
		}
		inner := *req
		inner.Method, inner.Params = p.Method, p.Params
		var finish func()
		if inner.Method == methods.ConversationReadPayloadMethod {
			var read methods.ConversationReadPayload
			if json.Unmarshal(inner.Params, &read) == nil && read.SubscriptionID != "" {
				r.mu.Lock()
				if s := e.streams[read.SubscriptionID]; s != nil {
					finish = s.timer.BeginReadLocked(read)
				}
				r.mu.Unlock()
			}
		}
		result, handled, valid, err := dispatch(&inner, origin)
		if finish != nil && err == nil && valid {
			finish()
		}
		return result, handled, valid, err
	default:
		return nil, false, false, nil
	}
}

// StageV2 matches the paired stream registry interface. Stdio uses explicit
// activation by the window after the first page has been installed.
func (r *PrimaryConversationStreams) StageV2(origin, _, subscriptionID string, worker func(context.Context, func(string, any) error) error, events ...methods.ConversationEventV2) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.endpoints[origin]
	if e == nil || e.ctx.Err() != nil {
		return primaryError(methods.ConversationReasonNotFound)
	}
	if e.streams[subscriptionID] != nil {
		return primaryError(methods.ConversationReasonIDConflict)
	}
	if len(e.streams) >= remoteaccess.MaxOwnedSubscriptions {
		return primaryError(methods.ConversationReasonBusy)
	}
	ctx, cancel := context.WithCancel(e.ctx)
	s := &primaryStream{ctx: ctx, cancel: cancel, worker: worker, done: make(chan struct{})}
	e.streams[subscriptionID] = s
	s.timer = remoteaccess.NewStageLease(r.stageTTL, events, &r.mu, func() {
		delete(e.streams, subscriptionID)
		s.cancel()
	})

	return nil
}

// Activate starts at most one stream worker for the current endpoint.
func (r *PrimaryConversationStreams) Activate(origin, subscriptionID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.endpoints[origin]
	if e == nil || e.ctx.Err() != nil {
		return primaryError(methods.ConversationReasonNotFound)
	}
	s := e.streams[subscriptionID]
	if s == nil || s.ctx.Err() != nil {
		return primaryError(methods.ConversationReasonNotFound)
	}
	if s.active {
		return nil
	}
	s.active = true
	s.timer.StopLocked()
	go func() {
		defer close(s.done)
		deliver := func(method string, params any) error {
			if err := s.ctx.Err(); err != nil {
				return err
			}
			envelope := map[string]any{"endpoint": e.id, "method": method, "params": params}
			if batch, ok := params.(methods.ConversationBatchV2); ok {
				var ack methods.ConversationBatchAck
				// The native bridge enforces a per-batch idle deadline as it
				// serves payload reads. Retirement cancels this generation's call.
				write, cancel := context.WithTimeout(s.ctx, 10*time.Minute)
				defer cancel()
				select {
				case e.batchSlots <- struct{}{}:
					defer func() { <-e.batchSlots }()
				case <-write.Done():
					return write.Err()
				}
				if err := e.call(write, primaryPrefix+"deliver", envelope, &ack); err != nil {
					return err
				}
				return batch.CheckAck(ack)
			}
			write, cancel := context.WithTimeout(e.ctx, 15*time.Second)
			defer cancel()
			return e.call(write, primaryPrefix+"deliver", envelope, &methods.ConversationEmpty{})
		}
		err := s.worker(s.ctx, deliver)
		if err != nil && s.ctx.Err() == nil {
			_ = deliver("camber/primary/resync", methods.ConversationUnsubscribe{SubscriptionID: subscriptionID})
		}
		r.mu.Lock()
		if e.streams[subscriptionID] == s {
			delete(e.streams, subscriptionID)
		}
		s.cancel()
		r.mu.Unlock()
	}()
	return nil
}

// Stop cancels the current generation and waits for its worker to exit.
func (r *PrimaryConversationStreams) Stop(origin, subscriptionID string) {
	r.mu.Lock()
	e := r.endpoints[origin]
	if e == nil || e.streams[subscriptionID] == nil {
		r.mu.Unlock()
		return
	}
	s := e.streams[subscriptionID]
	s.cancel()
	s.timer.StopLocked()
	if !s.active {
		delete(e.streams, subscriptionID)
	}
	r.mu.Unlock()
	if s.active {
		<-s.done
	}
}

type primaryEndpoint struct {
	batchSlots chan struct{}
	id         string
	ctx        context.Context
	cancel     context.CancelFunc
	call       glsp.CallFunc
	streams    map[string]*primaryStream
}
type primaryStream struct {
	ctx    context.Context
	cancel context.CancelFunc
	timer  *remoteaccess.StageLease
	worker func(context.Context, func(string, any) error) error
	done   chan struct{}
	active bool
}

func (r *PrimaryConversationStreams) detach(origin string) {
	r.mu.Lock()
	e := r.endpoints[origin]
	delete(r.endpoints, origin)
	if e != nil {
		e.cancel()
		for _, s := range e.streams {
			s.timer.StopLocked()
		}
	}
	r.mu.Unlock()
}

func primaryInvalid() error {
	return &jsonrpc2.WireError{Code: -32602, Message: "invalid primary conversation envelope"}
}
func primaryError(reason string) error {
	e := &jsonrpc2.WireError{Code: methods.ConversationErrorCode, Message: "primary conversation endpoint or subscription unavailable"}
	e.SetError(methods.ConversationErrorData{Reason: reason})
	return e
}

// SubscriptionContext ends when this subscription generation is removed.
func (r *PrimaryConversationStreams) SubscriptionContext(origin, id string) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := r.endpoints[origin]
	if e != nil && e.streams[id] != nil {
		return e.streams[id].ctx
	}
	return nil
}

func (r *PrimaryConversationStreams) EndpointContext(origin string) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.endpoints[origin]; e != nil {
		return e.ctx
	}
	return nil
}
func (r *PrimaryConversationStreams) notifyEndpoint(ctx context.Context, origin, method string, params any) error {
	r.mu.Lock()
	e := r.endpoints[origin]
	r.mu.Unlock()
	if e == nil || e.ctx != ctx {
		return context.Canceled
	}
	write, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return e.call(write, primaryPrefix+"deliver", map[string]any{"endpoint": e.id, "method": method, "params": params}, &methods.ConversationEmpty{})
}
