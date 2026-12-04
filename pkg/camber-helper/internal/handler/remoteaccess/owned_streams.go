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

// MaxOwnedSubscriptions bounds idle workers as well as subscriptions awaiting activation.
const MaxOwnedSubscriptions = 256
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
	return r.stage(origin, requestID, subscriptionID, worker, false, nil)
}

// StageV2 reserves a subscription until the reply is written and its origin
// activates it. requestID is the namespaced subscribe request ID.
func (r *OwnedStreamRegistry) StageV2(origin, requestID, subscriptionID string, worker OwnedStreamWorker, events ...methods.ConversationEventV2) error {
	return r.stage(origin, requestID, subscriptionID, worker, true, events)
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

func (r *OwnedStreamRegistry) stage(origin, requestID, subscriptionID string, worker OwnedStreamWorker, explicitActivation bool, events []methods.ConversationEventV2) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.connections[origin]
	if c == nil || c.ctx.Err() != nil {
		return &jsonrpc2.Error{Code: jsonrpc2.CodeInternalError, Message: "connection is closed"}
	}
	if c.subscriptions[subscriptionID] != nil || c.pending[requestID] != nil {
		return ownedStreamError(methods.ConversationReasonIDConflict, "subscription or request ID already in use")
	}

	if len(c.subscriptions) >= MaxOwnedSubscriptions {
		return ownedStreamError(methods.ConversationReasonBusy, "subscription limit reached")
	}

	ctx, cancel := context.WithCancel(c.ctx)
	stream := &ownedStream{
		requestID: requestID, subscriptionID: subscriptionID, ctx: ctx, cancel: cancel,
		worker: worker, explicitActivation: explicitActivation,
	}
	// Standalone v1 has always used the reply as its only barrier.
	if explicitActivation {
		stream.expiry = NewStageLease(r.stageTTL, events, &r.mu, func() { c.removeStreamLocked(stream) })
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
	expiry             *StageLease
	started            bool
	conn               *jsonrpc2.Conn
	writeMu            sync.Mutex
}

func (s *ownedStream) stopExpiry() {
	if s.expiry != nil {
		s.expiry.StopLocked()
	}
}

// StageLease tracks the first page only until activation. All operations use
// the registry lock, including the timer callback and read completions.
type StageLease struct {
	mu              *sync.Mutex
	timer           *time.Timer
	deadline, limit time.Time
	conversationID  string
	payloads        map[int64]batchPayload
}

func NewStageLease(ttl time.Duration, events []methods.ConversationEventV2, mu *sync.Mutex, expire func()) *StageLease {
	now := time.Now()
	l := &StageLease{mu: mu, deadline: now.Add(ttl), limit: now.Add(10 * time.Minute)}
	if len(events) > 0 {
		l.conversationID = events[0].ConversationID
		l.payloads = payloadReferences(events)
	}
	l.timer = time.AfterFunc(ttl, func() {
		mu.Lock()
		defer mu.Unlock()
		if l.timer == nil {
			return
		}
		if left := time.Until(l.deadline); left > 0 {
			l.timer.Reset(left)
			return
		}
		expire()
	})
	return l
}

func (l *StageLease) StopLocked() {
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.payloads = nil
}

// BeginReadLocked grants one transfer interval to a matching advancing read.
// The completion belongs to this generation even if the peer reuses its ID.
func (l *StageLease) BeginReadLocked(p methods.ConversationReadPayload) func() {
	if l == nil || l.timer == nil || p.EventSeq == nil || p.ConversationID != l.conversationID {
		return nil
	}
	payload, ok := l.payloads[*p.EventSeq]
	if !ok || !payload.advance(p, 1) {
		return nil
	}
	l.payloads[*p.EventSeq] = payload
	l.renewLocked()
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.timer != nil {
			l.renewLocked()
		}
	}
}

func (l *StageLease) renewLocked() {
	next := time.Now().Add(payloadReadGrace)
	if next.After(l.limit) {
		next = l.limit
	}
	if next.After(l.deadline) {
		l.deadline = next
	}
}

func (r *OwnedStreamRegistry) beginStageRead(origin string, p methods.ConversationReadPayload) func() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.connections[origin]; c != nil && p.SubscriptionID != "" {
		if s := c.subscriptions[p.SubscriptionID]; s != nil {
			return s.expiry.BeginReadLocked(p)
		}
	}
	return nil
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
	inFlight       int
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

// The initial and final chunks may be shorter than the progress interval.
func (payload *batchPayload) advance(p methods.ConversationReadPayload, interval int64) bool {
	if p.Offset < 0 || p.Offset >= payload.size || p.Length < 1 || p.Length > 256<<10 {
		return false
	}
	end := p.Offset + min(payload.size-p.Offset, int64(p.Length))
	previous := payload.requestedThrough
	if end <= previous || (previous != 0 && end < payload.size && end-previous < interval) {
		return false
	}
	payload.requestedThrough = end
	return true
}

func (s *ownedSocketStream) beginBatchRead(p methods.ConversationReadPayload) func(bool) {
	if p.EventSeq == nil {
		return nil
	}
	seq := *p.EventSeq
	s.batchMu.Lock()
	defer s.batchMu.Unlock()
	var reads []*pendingBatch
	for _, batch := range s.batches {
		payload, ok := batch.payloads[seq]
		if !ok || batch.conversationID != p.ConversationID || (p.SubscriptionID != "" && batch.subscriptionID != p.SubscriptionID) {
			continue
		}
		// The adaptive remote reader uses chunks down to 8 KiB on slow links.
		if !payload.advance(p, 8<<10) {
			continue
		}
		batch.payloads[seq] = payload
		batch.inFlight++
		batch.renew(payloadReadGrace)
		reads = append(reads, batch)
	}
	if len(reads) == 0 {
		return nil
	}
	return func(success bool) {
		s.batchMu.Lock()
		defer s.batchMu.Unlock()
		for _, batch := range reads {
			batch.inFlight--
			payload := batch.payloads[seq]
			if success {
				end := p.Offset + min(payload.size-p.Offset, int64(p.Length))
				payload.readThrough = max(payload.readThrough, end)
				batch.payloads[seq] = payload
			}
			if batch.inFlight == 0 && success {
				grace := s.ackIdle
				if payload.readThrough == payload.size {
					grace = payloadReadGrace
				}
				batch.renew(grace)
			}
		}
	}
}

func (pending *pendingBatch) renew(grace time.Duration) {
	pending.deadline = time.Now().Add(grace)
	select {
	case pending.progress <- struct{}{}:
	default:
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
	return &pendingBatch{
		subscriptionID: batch.SubscriptionID,
		conversationID: batch.Events[0].ConversationID,
		payloads:       payloadReferences(batch.Events),
		progress:       make(chan struct{}, 1),
		reply:          make(chan *jsonrpc2.Response, 1),
	}
}
func payloadReferences(events []methods.ConversationEventV2) map[int64]batchPayload {
	var refs map[int64]batchPayload
	for _, event := range events {
		var envelope methods.ConversationExternalPayload
		if json.Unmarshal(event.Data, &envelope) == nil && envelope.PayloadRef.Size > 0 {
			if refs == nil {
				refs = make(map[int64]batchPayload)
			}
			refs[event.Seq] = batchPayload{size: envelope.PayloadRef.Size}
		}
	}
	return refs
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
