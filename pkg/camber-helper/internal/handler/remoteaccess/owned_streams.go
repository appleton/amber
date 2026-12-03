package remoteaccess

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/sourcegraph/jsonrpc2"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const ownedStageTTL = 30 * time.Second
const payloadReadGrace = time.Minute

type OwnedStreamWorker = func(context.Context, func(method string, params any) error) error

// OwnedStreamRegistry tracks subscriptions scoped to authenticated sockets.
type OwnedStreamRegistry struct {
	mu          sync.Mutex
	connections map[string]*ownedStreamConnection
	stageTTL    time.Duration
	ackIdle     time.Duration
}

func NewOwnedStreamRegistry() *OwnedStreamRegistry {
	return &OwnedStreamRegistry{
		connections: make(map[string]*ownedStreamConnection),
		stageTTL:    ownedStageTTL,
		ackIdle:     15 * time.Second,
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

func (r *OwnedStreamRegistry) attach(origin string, parent context.Context, socket *ownedSocketStream) {
	ctx, cancel := context.WithCancel(parent)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.connections[origin] = &ownedStreamConnection{
		ctx: ctx, cancel: cancel, socket: socket,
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
	socket        *ownedSocketStream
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

// jsonrpc2 keeps dispatched calls in its pending table until the peer replies.
// Track batch replies here so unsubscribe and idle expiry can reclaim them
// even when the socket stays open and the client never answers.
type pendingBatch struct {
	subscriptionID string
	conversationID string
	payloads       map[int64]batchPayload
	progress       chan struct{}
	deadline       time.Time
	reply          chan *jsonrpc2.Response
}

type batchPayload struct {
	size             int64
	readThrough      int64
	requestedThrough int64
}

func (s *ownedSocketStream) payloadRead(params *json.RawMessage, completed bool) {
	var p methods.ConversationReadPayload
	if params == nil || json.Unmarshal(*params, &p) != nil || p.EventSeq == nil || p.Offset < 0 || p.Length < 1 || p.Length > 256<<10 {
		return
	}
	s.batchMu.Lock()
	defer s.batchMu.Unlock()
	for _, batch := range s.batches {
		payload, ok := batch.payloads[*p.EventSeq]
		if !ok || batch.conversationID != p.ConversationID || (p.SubscriptionID != "" && p.SubscriptionID != batch.subscriptionID) {
			continue
		}
		end := min(payload.size, p.Offset+int64(p.Length))
		through := &payload.requestedThrough
		grace := payloadReadGrace // Allow one advancing request time to read and transfer its chunk.
		if completed {
			through = &payload.readThrough
			grace = s.ackIdle
			if end == payload.size {
				grace = payloadReadGrace
			}
		}
		if end <= *through || p.Offset >= end {
			continue
		}
		*through = end
		batch.deadline = time.Now().Add(grace)
		batch.payloads[*p.EventSeq] = payload
		select {
		case batch.progress <- struct{}{}:
		default:
		}
	}
}

func (s *ownedStream) deliverBatch(c *ownedStreamConnection, method string, batch methods.ConversationBatchV2) error {
	if len(batch.Events) == 0 {
		return s.resync(errors.New("empty conversation batch"))
	}
	pending := newPendingBatch(batch)
	id := "batch:" + uuid.NewString()
	socket := c.socket
	// Keep a bounded waiting room so one more live pane can wait for an ack
	// without accumulating unbounded batches when a peer stops responding.
	select {
	case socket.admittedBatches <- struct{}{}:
		defer func() { <-socket.admittedBatches }()
	default:
		return s.resync(errors.New("conversation socket delivery queue full"))
	}
	select {
	case socket.batchSlots <- struct{}{}:
		defer func() { <-socket.batchSlots }()
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
	socket.batchMu.Lock()
	socket.batches[id] = pending
	socket.batchMu.Unlock()
	defer func() {
		socket.batchMu.Lock()
		delete(socket.batches, id)
		socket.batchMu.Unlock()
	}()
	request := jsonrpc2.Request{ID: jsonrpc2.ID{Str: id, IsString: true}, Method: method}
	if err := request.SetParams(batch); err != nil {
		return s.resync(err)
	}
	s.writeMu.Lock()
	err := s.ctx.Err()
	if err == nil {
		err = c.socket.WriteObject(request)
	}
	s.writeMu.Unlock()
	if err != nil {
		return err
	}
	if err := pending.wait(s.ctx, socket, batch); err != nil {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		return s.resync(err)
	}
	return nil
}

func newPendingBatch(batch methods.ConversationBatchV2) *pendingBatch {
	pending := &pendingBatch{
		subscriptionID: batch.SubscriptionID,
		conversationID: batch.Events[0].ConversationID,
		payloads:       make(map[int64]batchPayload),
		progress:       make(chan struct{}, 1),
		reply:          make(chan *jsonrpc2.Response, 1),
	}
	for _, event := range batch.Events {
		var envelope methods.ConversationExternalPayload
		if json.Unmarshal(event.Data, &envelope) == nil && envelope.PayloadRef.Size > 0 {
			pending.payloads[event.Seq] = batchPayload{size: envelope.PayloadRef.Size}
		}
	}
	return pending
}

func (pending *pendingBatch) wait(ctx context.Context, socket *ownedSocketStream, batch methods.ConversationBatchV2) error {
	timer := time.NewTimer(socket.ackIdle)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			socket.batchMu.Lock()
			remaining := time.Until(pending.deadline)
			socket.batchMu.Unlock()
			if remaining <= 0 {
				return context.DeadlineExceeded
			}
			timer.Reset(remaining)
		case <-pending.progress:
			socket.batchMu.Lock()
			timer.Reset(time.Until(pending.deadline))
			socket.batchMu.Unlock()
		case resp := <-pending.reply:
			if resp.Error != nil {
				return resp.Error
			}
			var ack methods.ConversationBatchAck
			if resp.Result == nil {
				return errors.New("missing batch acknowledgement")
			}
			if err := json.Unmarshal(*resp.Result, &ack); err != nil {
				return err
			}
			return batch.CheckAck(ack)
		}
	}
}

func (s *ownedStream) resync(err error) error {
	if resetErr := s.notify("camber/primary/resync", methods.ConversationUnsubscribe{SubscriptionID: s.subscriptionID}); resetErr == nil {
		s.cancel()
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
