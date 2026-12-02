package remoteaccess

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/sourcegraph/jsonrpc2"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const ownedStageTTL = 30 * time.Second

type OwnedStreamWorker = func(context.Context, func(method string, params any) error) error

// OwnedStreamRegistry tracks subscriptions scoped to authenticated sockets.
type OwnedStreamRegistry struct {
	mu          sync.Mutex
	connections map[string]*ownedStreamConnection
	stageTTL    time.Duration
}

func NewOwnedStreamRegistry() *OwnedStreamRegistry {
	return &OwnedStreamRegistry{
		connections: make(map[string]*ownedStreamConnection),
		stageTTL:    ownedStageTTL,
	}
}

// Stage starts a standalone v1 worker after the subscribe reply is written.
func (r *OwnedStreamRegistry) Stage(origin, requestID, subscriptionID string, worker OwnedStreamWorker) error {
	return r.stage(origin, requestID, subscriptionID, worker, false)
}

// StageV2 reserves a subscription until the reply is written and its origin
// activates it. requestID is the namespaced subscribe request ID.
func (r *OwnedStreamRegistry) StageV2(origin, requestID, subscriptionID string, worker OwnedStreamWorker) error {
	return r.stage(origin, requestID, subscriptionID, worker, true)
}

// Activate releases a replied v2 subscription. Repeating activation on a
// running subscription is harmless.
func (r *OwnedStreamRegistry) Activate(origin, subscriptionID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.connections[origin]
	if c == nil || c.ctx.Err() != nil {
		return &jsonrpc2.Error{Code: jsonrpc2.CodeInternalError, Message: "connection is closed"}
	}
	stream := c.subscriptions[subscriptionID]
	if stream == nil || stream.ctx.Err() != nil || !stream.explicitActivation {
		return ownedStreamError(methods.ConversationReasonNotFound, "subscription is unavailable")
	}
	if stream.conn == nil {
		return ownedStreamError(methods.ConversationReasonBusy, "subscribe reply is pending")
	}
	r.startLocked(c, stream)
	return nil
}

// Stop cancels the subscription and waits for any write already in progress.
func (r *OwnedStreamRegistry) Stop(origin, subscriptionID string) {
	r.mu.Lock()
	c := r.connections[origin]
	if c == nil || c.subscriptions[subscriptionID] == nil {
		r.mu.Unlock()
		return
	}
	stream := c.subscriptions[subscriptionID]
	stream.cancel()
	stream.stopExpiry()
	c.removePendingLocked(stream)
	r.mu.Unlock()

	stream.writeMu.Lock()
	defer stream.writeMu.Unlock()

	r.mu.Lock()
	c.removeSubscriptionLocked(stream)
	r.mu.Unlock()
}

func (r *OwnedStreamRegistry) stage(origin, requestID, subscriptionID string, worker OwnedStreamWorker, explicitActivation bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.connections[origin]
	if c == nil || c.ctx.Err() != nil {
		return &jsonrpc2.Error{Code: jsonrpc2.CodeInternalError, Message: "connection is closed"}
	}
	if c.subscriptions[subscriptionID] != nil || c.pending[requestID] != nil {
		return ownedStreamError(methods.ConversationReasonIDConflict, "subscription or request ID already in use")
	}

	ctx, cancel := context.WithCancel(c.ctx)
	stream := &ownedStream{
		requestID: requestID, subscriptionID: subscriptionID, ctx: ctx, cancel: cancel,
		worker: worker, explicitActivation: explicitActivation,
	}
	// Standalone v1 has always used the reply as its only barrier.
	if explicitActivation {
		stream.expiry = time.AfterFunc(r.stageTTL, func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			if !stream.started {
				c.removeStreamLocked(stream)
			}
		})
	}
	c.subscriptions[subscriptionID] = stream
	c.pending[requestID] = stream
	return nil
}

func (r *OwnedStreamRegistry) attach(origin string, parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connections[origin] = &ownedStreamConnection{
		ctx: ctx, cancel: cancel, batches: make(chan struct{}, 64),
		subscriptions: make(map[string]*ownedStream),
		pending:       make(map[string]*ownedStream),
	}
}

func (r *OwnedStreamRegistry) detach(origin string) {
	r.mu.Lock()
	c := r.connections[origin]
	delete(r.connections, origin)
	c.cancel()
	for _, stream := range c.subscriptions {
		c.removeStreamLocked(stream)
	}
	r.mu.Unlock()
	c.workers.Wait()
}

func (r *OwnedStreamRegistry) finishReply(origin, requestID string, conn *jsonrpc2.Conn, succeeded bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.connections[origin]
	if c == nil || c.pending[requestID] == nil {
		return
	}
	stream := c.pending[requestID]
	c.removePendingLocked(stream)
	if !succeeded || stream.ctx.Err() != nil {
		c.removeStreamLocked(stream)
		return
	}
	stream.conn = conn
	if !stream.explicitActivation {
		r.startLocked(c, stream)
	}
}

func (r *OwnedStreamRegistry) startLocked(c *ownedStreamConnection, stream *ownedStream) {
	if stream.started {
		return
	}
	stream.started = true
	stream.stopExpiry()

	c.workers.Go(func() {
		defer func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			c.removeStreamLocked(stream)
		}()
		if stream.ctx.Err() != nil {
			return
		}
		if err := stream.worker(stream.ctx, func(method string, params any) error {
			if batch, ok := params.(methods.ConversationBatchV2); ok {
				return stream.deliverBatch(c, method, batch)
			}
			return stream.notify(method, params)
		}); err != nil && stream.ctx.Err() == nil {
			slog.Warn("remoteaccess: owned stream failed", "error", err)
			_ = stream.conn.Close()
		}
	})
}

func ownedStreamError(reason, message string) *jsonrpc2.Error {
	err := &jsonrpc2.Error{Code: methods.ConversationErrorCode, Message: message}
	err.SetError(methods.ConversationErrorData{Reason: reason})
	return err
}

type ownedStreamConnection struct {
	batches       chan struct{}
	ctx           context.Context
	cancel        context.CancelFunc
	subscriptions map[string]*ownedStream
	pending       map[string]*ownedStream
	workers       sync.WaitGroup
}

func (c *ownedStreamConnection) removeStreamLocked(stream *ownedStream) {
	stream.cancel()
	stream.stopExpiry()
	c.removePendingLocked(stream)
	c.removeSubscriptionLocked(stream)
}

func (c *ownedStreamConnection) removePendingLocked(stream *ownedStream) {
	if c.pending[stream.requestID] == stream {
		delete(c.pending, stream.requestID)
	}
}

func (c *ownedStreamConnection) removeSubscriptionLocked(stream *ownedStream) {
	if c.subscriptions[stream.subscriptionID] == stream {
		delete(c.subscriptions, stream.subscriptionID)
	}
}

type ownedStream struct {
	requestID          string
	subscriptionID     string
	ctx                context.Context
	cancel             context.CancelFunc
	worker             OwnedStreamWorker
	explicitActivation bool
	expiry             *time.Timer
	started            bool
	conn               *jsonrpc2.Conn
	writeMu            sync.Mutex
}

func (s *ownedStream) stopExpiry() {
	if s.expiry != nil {
		s.expiry.Stop()
	}
}

func (s *ownedStream) notify(method string, params any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	err := s.conn.Notify(s.ctx, method, params)
	if err != nil {
		_ = s.conn.Close()
	}
	return err
}

// Fence the socket write against unsubscribe, then keep reading responses on
// the endpoint lifetime. This lets reentrant payload reads and replacement
// subscriptions proceed while bounding even abandoned JSON-RPC requests.
func (s *ownedStream) deliverBatch(c *ownedStreamConnection, method string, batch methods.ConversationBatchV2) error {
	select {
	case c.batches <- struct{}{}:
		defer func() { <-c.batches }()
	default:
		return errors.New("conversation socket delivery queue full")
	}
	ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
	defer cancel()
	s.writeMu.Lock()
	if err := s.ctx.Err(); err != nil {
		s.writeMu.Unlock()
		return err
	}
	call, err := s.conn.DispatchCall(ctx, method, batch)
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	var ack methods.ConversationBatchAck
	if err = call.Wait(ctx, &ack); err == nil {
		err = batch.CheckAck(ack)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		// Closing clears the JSON-RPC pending table, including retired streams.
		_ = s.conn.Close()
		return err
	}
	if err != nil && s.ctx.Err() == nil {
		// A negative acknowledgement is local to this generation.
		if resetErr := s.notify("camber/primary/resync", methods.ConversationUnsubscribe{SubscriptionID: s.subscriptionID}); resetErr == nil {
			s.cancel()
		}
	}
	return err
}

// SubscriptionContext ends when this subscription generation is removed.
func (r *OwnedStreamRegistry) SubscriptionContext(origin, id string) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.connections[origin]
	if c != nil && c.subscriptions[id] != nil {
		return c.subscriptions[id].ctx
	}
	return nil
}

func (r *OwnedStreamRegistry) EndpointContext(origin string) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e := r.connections[origin]; e != nil {
		return e.ctx
	}
	return nil
}
