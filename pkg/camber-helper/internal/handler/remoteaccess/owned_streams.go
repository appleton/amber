package remoteaccess

import (
	"context"
	"log/slog"
	"sync"

	"github.com/sourcegraph/jsonrpc2"
)

// OwnedStreamRegistry stages subscriptions until their reply is on the wire.
type OwnedStreamRegistry struct {
	mu          sync.Mutex
	connections map[string]*ownedStreamConnection
}

func NewOwnedStreamRegistry() *OwnedStreamRegistry {
	return &OwnedStreamRegistry{connections: make(map[string]*ownedStreamConnection)}
}

func (r *OwnedStreamRegistry) Stage(origin, requestID, subscriptionID string, worker func(context.Context, func(method string, params any) error) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.connections[origin]
	if c == nil || c.ctx.Err() != nil {
		return &jsonrpc2.Error{Code: jsonrpc2.CodeInternalError, Message: "connection is closed"}
	}
	if c.subscriptions[subscriptionID] != nil || c.pending[requestID] != nil {
		err := &jsonrpc2.Error{Code: -32040, Message: "subscription or request ID already in use"}
		err.SetError(map[string]string{"reason": "ID_CONFLICT"})
		return err
	}
	ctx, cancel := context.WithCancel(c.ctx)
	stream := &ownedStream{requestID: requestID, subscriptionID: subscriptionID, ctx: ctx, cancel: cancel, worker: worker}
	c.subscriptions[subscriptionID] = stream
	c.pending[requestID] = stream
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
	c.removePendingLocked(stream)
	r.mu.Unlock()

	stream.writeMu.Lock()
	stream.writeMu.Unlock()

	r.mu.Lock()
	c.removeSubscriptionLocked(stream)
	r.mu.Unlock()
}

func (r *OwnedStreamRegistry) attach(origin string, parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connections[origin] = &ownedStreamConnection{
		ctx: ctx, cancel: cancel,
		subscriptions: make(map[string]*ownedStream),
		pending:       make(map[string]*ownedStream),
	}
}

func (r *OwnedStreamRegistry) detach(origin string) {
	r.mu.Lock()
	c := r.connections[origin]
	delete(r.connections, origin)
	c.cancel()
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
		stream.cancel()
		c.removeSubscriptionLocked(stream)
		return
	}

	c.workers.Go(func() {
		defer func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			stream.cancel()
			c.removeSubscriptionLocked(stream)
		}()
		if stream.ctx.Err() != nil {
			return
		}
		if err := stream.worker(stream.ctx, func(method string, params any) error {
			stream.writeMu.Lock()
			defer stream.writeMu.Unlock()
			if err := stream.ctx.Err(); err != nil {
				return err
			}
			err := conn.Notify(stream.ctx, method, params)
			if err != nil {
				_ = conn.Close()
			}
			return err
		}); err != nil && stream.ctx.Err() == nil {
			slog.Warn("remoteaccess: owned stream failed", "error", err)
			_ = conn.Close()
		}
	})
}

type ownedStreamConnection struct {
	ctx           context.Context
	cancel        context.CancelFunc
	subscriptions map[string]*ownedStream
	pending       map[string]*ownedStream
	workers       sync.WaitGroup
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
	requestID      string
	subscriptionID string
	ctx            context.Context
	cancel         context.CancelFunc
	worker         func(context.Context, func(method string, params any) error) error
	writeMu        sync.Mutex
}
