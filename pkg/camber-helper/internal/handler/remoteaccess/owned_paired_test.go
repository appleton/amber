package remoteaccess

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const (
	pairedStoreID        = "87197113-4f71-4fc7-afbf-91452f9b397e"
	pairedSubscriptionID = "3354b522-3201-4fae-bf50-76a3e339a974"
)

func TestPairedOwnedSocketIsolation(t *testing.T) {
	streams := NewOwnedStreamRegistry()
	started := make(chan string, 4)
	h := newPairedOwnedHarness(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
		return dispatchPairedOwned(streams, origin, req, func(ctx context.Context, notify func(string, any) error) error {
			started <- origin
			for i, kind := range []string{methods.ConversationKindTurnStarted, methods.ConversationKindApprovalRequested} {
				if err := notify(methods.ConversationDidAppendMethod, pairedDelivery("conversation", int64(i+2), kind)); err != nil {
					return err
				}
			}
			<-ctx.Done()
			return ctx.Err()
		})
	})

	h.dialVersion("", http.StatusUpgradeRequired)
	h.dialVersion("1", http.StatusUpgradeRequired)
	first := h.dialVersion("2", http.StatusSwitchingProtocols)
	second := h.dialVersion("2", http.StatusSwitchingProtocols)
	for _, socket := range []*websocket.Conn{first, second} {
		for _, method := range []string{"camber/control/dispatch", methods.ConversationSubscribeMethod} {
			sendOwnedRequest(t, socket, "denied", method)
			reply := readOwnedMessage(t, socket)
			require.NotNil(t, reply.Error)
			assert.EqualValues(t, jsonrpc2.CodeMethodNotFound, reply.Error.Code)
		}
	}

	subscribePaired(t, first, 0)
	callPaired(t, second, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	assertOwnedReason(t, readOwnedMessage(t, second), methods.ConversationReasonNotFound)
	subscribePaired(t, second, 0)
	select {
	case <-started:
		t.Fatal("subscription started before activation")
	default:
	}

	var primaryDeliveries atomic.Int32
	h.server.opts.Hub.SetPrimary(func(_ context.Context, method string, _ any) error {
		if method == methods.ConversationDidAppendMethod {
			primaryDeliveries.Add(1)
		}
		return nil
	})

	callPaired(t, first, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	requirePairedDelivery(t, first, "activate")
	firstOrigin := <-started
	// Ordinary pushes still reach both paired sockets. Owned deliveries
	// cannot reach either socket through the hub, even if published by mistake.
	broadcast := pairedDelivery("broadcast", 4, methods.ConversationKindTurnStarted)
	h.server.opts.Hub.NotifyAll(methods.ConversationDidAppendMethod, broadcast)
	wrapped := h.server.opts.Hub.WrapNotify(firstOrigin, func(context.Context, string, any) error {
		primaryDeliveries.Add(1)
		return nil
	})
	assert.Error(t, wrapped(context.Background(), methods.ConversationDidAppendMethod, broadcast))
	h.server.opts.Hub.NotifyAll(methods.ConversationOverviewDidChangeMethod, struct{}{})
	assert.Equal(t, methods.ConversationOverviewDidChangeMethod, readOwnedMessage(t, second).Method)
	assert.Equal(t, methods.ConversationOverviewDidChangeMethod, readOwnedMessage(t, first).Method)
	assert.Zero(t, primaryDeliveries.Load())

	callPaired(t, first, "again", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	assert.Equal(t, "again", readOwnedMessage(t, first).ID)
	callPaired(t, first, "stop", methods.ConversationUnsubscribeMethod, methods.ConversationUnsubscribe{SubscriptionID: pairedSubscriptionID})
	assert.Equal(t, "stop", readOwnedMessage(t, first).ID)

	callPaired(t, second, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	requirePairedDelivery(t, second, "activate")
	secondOrigin := <-started
	assert.NotEqual(t, firstOrigin, secondOrigin)
	sendOwnedRequest(t, first, "still-online", "camber/hello")
	assert.Equal(t, "still-online", readOwnedMessage(t, first).ID)
	assert.Len(t, started, 0)
}

func TestPairedOwnedFailedSubscribeReply(t *testing.T) {
	streams := NewOwnedStreamRegistry()
	var starts atomic.Int32
	staged := make(chan string, 2)
	h := newPairedOwnedHarness(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
		result, method, params, err := dispatchPairedOwned(streams, origin, req, func(context.Context, func(string, any) error) error {
			starts.Add(1)
			return nil
		})
		if req.Method == methods.ConversationSubscribeV2Method && err == nil {
			staged <- origin
			var p methods.ConversationSubscribeV2
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return nil, true, false, err
			}
			if p.AfterSeq == 0 {
				return nil, true, true, ownedStreamError(methods.ConversationReasonBusy, "test refusal")
			}
			return make(chan struct{}), true, true, nil // Force a reply encoding failure.
		}
		return result, method, params, err
	})
	socket := h.dialVersion("2", http.StatusSwitchingProtocols)
	params := pairedSubscribe(0)
	callPaired(t, socket, "business-error", methods.ConversationSubscribeV2Method, params)
	assertOwnedReason(t, readOwnedMessage(t, socket), methods.ConversationReasonBusy)
	origin := <-staged
	requireNoPairedStage(t, streams, origin)
	callPaired(t, socket, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	assertOwnedReason(t, readOwnedMessage(t, socket), methods.ConversationReasonNotFound)

	callPaired(t, socket, "failed-write", methods.ConversationSubscribeV2Method, pairedSubscribe(1))
	_, _, err := socket.ReadMessage()
	require.Error(t, err)
	requireNoPairedStage(t, streams, <-staged)
	assert.Zero(t, starts.Load())
}

func TestPairedOwnedStageExpiry(t *testing.T) {
	streams := NewOwnedStreamRegistry()
	streams.stageTTL = 100 * time.Millisecond
	origins := make(chan string, 1)
	var starts atomic.Int32
	h := newPairedOwnedHarness(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
		if req.Method == methods.ConversationSubscribeV2Method {
			origins <- origin
		}
		return dispatchPairedOwned(streams, origin, req, func(context.Context, func(string, any) error) error {
			starts.Add(1)
			return nil
		})
	})
	socket := h.dialVersion("2", http.StatusSwitchingProtocols)
	subscribePaired(t, socket, 0)
	origin := <-origins
	requireNoPairedStage(t, streams, origin)
	callPaired(t, socket, "expired", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	assertOwnedReason(t, readOwnedMessage(t, socket), methods.ConversationReasonNotFound)
	assert.Zero(t, starts.Load())
	subscribePaired(t, socket, 2)
	callPaired(t, socket, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	require.Nil(t, readOwnedMessage(t, socket).Error)
	require.Eventually(t, func() bool { return starts.Load() == 1 }, time.Second, time.Millisecond)
}

func TestPairedOwnedDisconnectDuringStage(t *testing.T) {
	streams := NewOwnedStreamRegistry()
	staged := make(chan string, 1)
	var starts atomic.Int32
	h := newPairedOwnedHarness(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
		result, method, params, err := dispatchPairedOwned(streams, origin, req, func(context.Context, func(string, any) error) error {
			starts.Add(1)
			return nil
		})
		if req.Method == methods.ConversationSubscribeV2Method && err == nil {
			staged <- origin
			<-req.Context.Done()
		}
		return result, method, params, err
	})
	socket := h.dialVersion("2", http.StatusSwitchingProtocols)
	callPaired(t, socket, "subscribe", methods.ConversationSubscribeV2Method, pairedSubscribe(0))
	var origin string
	select {
	case origin = <-staged:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for stage")
	}
	require.NoError(t, socket.Close())
	requireNoPairedStage(t, streams, origin)
	assert.Zero(t, starts.Load())

	newSocket := h.dialVersion("2", http.StatusSwitchingProtocols)
	callPaired(t, newSocket, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	assertOwnedReason(t, readOwnedMessage(t, newSocket), methods.ConversationReasonNotFound)
}

func TestPairedOwnedBlockedWriter(t *testing.T) {
	streams := NewOwnedStreamRegistry()
	started, writeFailed := make(chan struct{}), make(chan error, 1)
	payload := strings.Repeat("x", 96<<10)
	h := newPairedOwnedHarness(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
		return dispatchPairedOwned(streams, origin, req, func(ctx context.Context, notify func(string, any) error) error {
			// The resumed reader sends a small event, while the slow reader
			// streams enough individually bounded rows to fill its TCP window.
			var p methods.ConversationSubscribeV2
			if err := json.Unmarshal(req.Params, &p); err != nil {
				return err
			}
			if p.AfterSeq > 0 {
				if err := notify(methods.ConversationDidAppendMethod, pairedDelivery(p.ConversationID, p.AfterSeq+1, methods.ConversationKindTurnStarted)); err != nil {
					return err
				}
				<-ctx.Done()
				return ctx.Err()
			}
			close(started)
			for seq := int64(2); ; seq++ {
				event := pairedDelivery(p.ConversationID, seq, methods.ConversationKindUserMessage)
				event.Event.Data, _ = json.Marshal(methods.ConversationUserMessage{TurnID: "turn", Text: payload, Dispatch: "start"})
				if err := notify(methods.ConversationDidAppendMethod, event); err != nil {
					writeFailed <- err
					return err
				}
			}
		})
	})
	slow := h.dialVersion("2", http.StatusSwitchingProtocols)
	require.NoError(t, slow.UnderlyingConn().(*net.TCPConn).SetReadBuffer(4096))
	subscribePaired(t, slow, 0)
	callPaired(t, slow, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	requireSignal(t, started, "start the slow writer")

	fast := h.dialVersion("2", http.StatusSwitchingProtocols)
	subscribePaired(t, fast, 20)
	callPaired(t, fast, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	var delivery methods.ConversationDeliveryV2
	for range 2 {
		message := readOwnedMessage(t, fast)
		require.Nil(t, message.Error)
		if message.Method == methods.ConversationDidAppendMethod {
			require.NoError(t, json.Unmarshal(message.Params, &delivery))
		} else {
			assert.Equal(t, "activate", message.ID)
		}
	}
	assert.EqualValues(t, 21, delivery.Event.Seq)
	select {
	case err := <-writeFailed:
		var timeout net.Error
		require.True(t, errors.As(err, &timeout), "expected a write deadline, got %v", err)
		assert.True(t, timeout.Timeout())
	case <-time.After(wsWriteTimeout + 4*time.Second):
		t.Fatal("blocked writer had no deadline")
	}
	sendOwnedRequest(t, fast, "healthy", "camber/hello")
	assert.Equal(t, "healthy", readOwnedMessage(t, fast).ID)
}

type pairedOwnedHarness struct{ *testHarness }

func newPairedOwnedHarness(t *testing.T, streams *OwnedStreamRegistry, dispatch DispatchFunc) pairedOwnedHarness {
	t.Helper()
	h := newHarnessWithStreams(t, streams)
	h.server.opts.Dispatch = dispatch
	t.Cleanup(func() { assert.NoError(t, h.server.Disable()) })
	unauth := h.get("/api/ws-ticket")
	defer unauth.Body.Close()
	require.Equal(t, http.StatusUnauthorized, unauth.StatusCode)
	h.pairAndLogin()
	return pairedOwnedHarness{h}
}

func (h pairedOwnedHarness) dialVersion(version string, wantStatus int) *websocket.Conn {
	t := h.t
	t.Helper()
	resp := h.get("/api/ws-ticket")
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var ticket struct {
		Ticket                 string                         `json:"ticket"`
		ConversationCapability methods.ConversationCapability `json:"conversationCapability"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&ticket))
	require.NotEmpty(t, ticket.Ticket)
	assert.Equal(t, methods.NewConversationCapability(pairedStoreID), ticket.ConversationCapability)

	query := url.Values{"ticket": {ticket.Ticket}}
	if version != "" {
		query.Set("conversationProtocol", version)
	}
	header := http.Header{"Origin": {h.http.URL}}
	socket, upgrade, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(h.http.URL, "http")+"/api/ws?"+query.Encode(), header)
	require.NotNil(t, upgrade, "dial error: %v", err)
	defer upgrade.Body.Close()
	require.Equal(t, wantStatus, upgrade.StatusCode)
	if wantStatus != http.StatusSwitchingProtocols {
		require.ErrorIs(t, err, websocket.ErrBadHandshake)
		return nil
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = socket.Close() })
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(20*time.Second)))
	return socket
}

func dispatchPairedOwned(streams *OwnedStreamRegistry, origin string, req *glsp.Context, worker OwnedStreamWorker) (any, bool, bool, error) {
	switch req.Method {
	case methods.ConversationSubscribeV2Method:
		p, err := methods.DecodeConversationV2[methods.ConversationSubscribeV2](req.Params)
		if err != nil {
			return nil, true, false, err
		}
		if p.StoreID != pairedStoreID {
			return nil, true, true, ownedStreamError(methods.ConversationReasonStaleRevision, "wrong store")
		}
		err = streams.StageV2(origin, req.RequestID.String(), p.SubscriptionID, worker)
		result := methods.ConversationSubscriptionV2{
			SubscriptionID: p.SubscriptionID, StoreID: p.StoreID, HeadSeq: p.AfterSeq,
			Events: []methods.ConversationEventV2{},
		}
		if p.AfterSeq == 0 {
			result.HeadSeq = 1
			result.Events = append(result.Events, pairedDelivery(p.ConversationID, 1, methods.ConversationKindTurnStarted).Event)
		}
		return result, true, true, err
	case methods.ConversationActivateSubscriptionMethod:
		p, err := methods.DecodeConversationV2[methods.ConversationActivateSubscription](req.Params)
		if err != nil {
			return nil, true, false, err
		}
		return methods.ConversationEmpty{}, true, true, streams.Activate(origin, p.SubscriptionID)
	case methods.ConversationUnsubscribeMethod:
		p, err := methods.DecodeConversationV2[methods.ConversationUnsubscribe](req.Params)
		if err != nil {
			return nil, true, false, err
		}
		streams.Stop(origin, p.SubscriptionID)
	}
	return methods.ConversationEmpty{}, true, true, nil
}

func pairedSubscribe(cursor int64) methods.ConversationSubscribeV2 {
	return methods.ConversationSubscribeV2{
		ConversationSubscribe: methods.ConversationSubscribe{
			SubscriptionID: pairedSubscriptionID, ConversationID: "conversation", AfterSeq: cursor,
		},
		StoreID: pairedStoreID,
	}
}

func pairedActivation() methods.ConversationActivateSubscription {
	return methods.ConversationActivateSubscription{SubscriptionID: pairedSubscriptionID}
}

func subscribePaired(t *testing.T, socket *websocket.Conn, cursor int64) {
	t.Helper()
	callPaired(t, socket, "subscribe", methods.ConversationSubscribeV2Method, pairedSubscribe(cursor))
	reply := readOwnedMessage(t, socket)
	require.Nil(t, reply.Error)
	require.Equal(t, "subscribe", reply.ID)
	page, err := methods.DecodeConversationV2[methods.ConversationSubscriptionV2](reply.Result)
	require.NoError(t, err)
	assert.Equal(t, pairedStoreID, page.StoreID)
	assert.Equal(t, pairedSubscriptionID, page.SubscriptionID)
	if cursor == 0 {
		require.Len(t, page.Events, 1)
		assert.EqualValues(t, 1, page.Events[0].Seq)
	} else {
		assert.Empty(t, page.Events)
		assert.Equal(t, cursor, page.HeadSeq)
	}
}

func callPaired(t *testing.T, socket *websocket.Conn, id, method string, params any) {
	t.Helper()
	require.NoError(t, socket.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}))
}

func pairedDelivery(conversationID string, seq int64, kind string) methods.ConversationDeliveryV2 {
	data := json.RawMessage(`{"turnId":"turn"}`)
	if kind == methods.ConversationKindApprovalRequested {
		data = json.RawMessage(`{"generation":"generation","approval":{"agentServer":"claude","sessionId":"session","kind":"permission","id":"permission","acpPermission":{"options":[],"toolCall":{"toolCallId":"tool"}}}}`)
	}
	return methods.ConversationDeliveryV2{
		SubscriptionID: pairedSubscriptionID,
		Event: methods.ConversationEventV2{ConversationEvent: methods.ConversationEvent{
			ConversationID: conversationID, Seq: seq, Kind: kind, At: "2026-01-01T00:00:00Z", Data: data,
		}},
	}
}

func requirePairedDelivery(t *testing.T, socket *websocket.Conn, replyID string) {
	t.Helper()
	var events []methods.ConversationEventV2
	var replies []string
	for range 3 {
		message := readOwnedMessage(t, socket)
		require.Nil(t, message.Error)
		if message.Method == methods.ConversationDidAppendMethod {
			var delivery methods.ConversationDeliveryV2
			require.NoError(t, json.Unmarshal(message.Params, &delivery))
			assert.Equal(t, pairedSubscriptionID, delivery.SubscriptionID)
			events = append(events, delivery.Event)
		} else {
			replies = append(replies, message.ID)
		}
	}
	assert.Equal(t, []string{replyID}, replies)
	require.Len(t, events, 2)
	assert.Equal(t, methods.ConversationKindTurnStarted, events[0].Kind)
	assert.Equal(t, methods.ConversationKindApprovalRequested, events[1].Kind)
	assert.EqualValues(t, 2, events[0].Seq)
	assert.EqualValues(t, 3, events[1].Seq)
	assert.Equal(t, "conversation", events[0].ConversationID)
	assert.Equal(t, "conversation", events[1].ConversationID)
}

func assertOwnedReason(t *testing.T, reply ownedWireMessage, reason string) {
	t.Helper()
	require.NotNil(t, reply.Error)
	require.NotNil(t, reply.Error.Data)
	var data methods.ConversationErrorData
	require.NoError(t, json.Unmarshal(*reply.Error.Data, &data))
	assert.EqualValues(t, methods.ConversationErrorCode, reply.Error.Code)
	assert.Equal(t, reason, data.Reason)
}

func requireNoPairedStage(t *testing.T, streams *OwnedStreamRegistry, origin string) {
	t.Helper()
	require.Eventually(t, func() bool {
		streams.mu.Lock()
		defer streams.mu.Unlock()
		c := streams.connections[origin]
		return c == nil || (len(c.subscriptions) == 0 && len(c.pending) == 0)
	}, 3*time.Second, time.Millisecond)
}

func TestPairedRejectsIncompatibleConversationVersion(t *testing.T) {
	server, err := NewServer(Options{StatePath: filepath.Join(t.TempDir(), "state.json")})
	require.NoError(t, err)
	require.NoError(t, server.ConfigureOwnedStreams(NewOwnedStreamRegistry(), methods.NewConversationCapability(pairedStoreID)))
	for _, version := range []string{"", "1"} {
		ticket := server.auth.createWSTicket("phone")
		request := httptest.NewRequest(http.MethodGet, "/api/ws?ticket="+ticket+"&conversationProtocol="+version, nil)
		response := httptest.NewRecorder()
		server.handleWS(response, request)
		assert.Equal(t, http.StatusUpgradeRequired, response.Code)
	}
}

func TestPairedBatchAckLifetime(t *testing.T) {
	const chunk = 256 << 10
	payload, err := json.Marshal(methods.ConversationUserMessage{TurnID: "turn", Dispatch: "start", Text: strings.Repeat("x", 2*chunk)})
	require.NoError(t, err)
	ref := methods.ConversationPayloadReference{Size: int64(len(payload)), Digest: fmt.Sprintf("%x", sha256.Sum256(payload))}
	envelope, err := json.Marshal(map[string]any{"metadata": true, "payloadRef": ref})
	require.NoError(t, err)
	for _, scenario := range []string{"progress", "stalled", "retired"} {
		t.Run(scenario, func(t *testing.T) {
			idle := 15 * time.Second
			if scenario == "stalled" {
				idle = time.Second
			}
			streams := NewOwnedStreamRegistry()
			streams.ackIdle = idle
			h := newPairedOwnedHarness(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
				if req.Method == methods.ConversationReadPayloadMethod {
					var read methods.ConversationReadPayload
					if err := json.Unmarshal(req.Params, &read); err != nil {
						return nil, true, false, err
					}
					return methods.ConversationReadPayloadResult{Bytes: payload[read.Offset : read.Offset+int64(read.Length)], Total: ref.Size, Digest: ref.Digest}, true, true, nil
				}
				return dispatchPairedOwned(streams, origin, req, func(ctx context.Context, notify func(string, any) error) error {
					var p methods.ConversationSubscribeV2
					if err := json.Unmarshal(req.Params, &p); err != nil {
						return err
					}
					event := pairedDelivery(p.ConversationID, p.AfterSeq+1, methods.ConversationKindUserMessage).Event
					event.Data = envelope
					if err := notify(methods.ConversationDidAppendMethod, methods.ConversationBatchV2{SubscriptionID: p.SubscriptionID, Events: []methods.ConversationEventV2{event}}); err != nil {
						return err
					}
					return notify("batch-applied", p.SubscriptionID)
				})
			})
			socket := h.dialVersion("2", http.StatusSwitchingProtocols)
			require.NoError(t, socket.SetReadDeadline(time.Now().Add(3*idle+5*time.Second)))
			start := func(p methods.ConversationSubscribeV2) jsonrpc2.ID {
				callPaired(t, socket, "subscribe", methods.ConversationSubscribeV2Method, p)
				require.Nil(t, readOwnedMessage(t, socket).Error)
				callPaired(t, socket, "activate", methods.ConversationActivateSubscriptionMethod, methods.ConversationActivateSubscription{SubscriptionID: p.SubscriptionID})
				var id jsonrpc2.ID
				for range 2 {
					var frame struct {
						ID     jsonrpc2.ID
						Method string
						Error  *jsonrpc2.Error
					}
					require.NoError(t, socket.ReadJSON(&frame))
					require.Nil(t, frame.Error)
					if frame.Method == methods.ConversationDidAppendMethod {
						id = frame.ID
					} else {
						require.Equal(t, "activate", frame.ID.Str)
					}
				}
				return id
			}
			ack := func(id jsonrpc2.ID, seq int64) {
				require.NoError(t, socket.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": id, "result": methods.ConversationBatchAck{AppliedSeq: seq}}))
			}
			p := pairedSubscribe(1)
			old := start(p)
			// A different conversation can apply rows on this same socket
			// while the first batch is outstanding.
			other := pairedSubscribe(7)
			other.ConversationID = "other"
			other.SubscriptionID = "ac618793-b449-4659-b091-ae740e1091dd"
			ack(start(other), 8)
			require.Equal(t, "batch-applied", readOwnedMessage(t, socket).Method)
			if scenario == "retired" {
				callPaired(t, socket, "stop", methods.ConversationUnsubscribeMethod, pairedActivation())
				require.Equal(t, "stop", readOwnedMessage(t, socket).ID)
			}
			if scenario == "progress" {
				seq := int64(2)
				var received []byte
				for offset := 0; offset < len(payload); offset += chunk {

					callPaired(t, socket, "chunk", methods.ConversationReadPayloadMethod, methods.ConversationReadPayload{ConversationID: p.ConversationID, EventSeq: &seq, Offset: int64(offset), Length: min(chunk, len(payload)-offset)})
					reply := readOwnedMessage(t, socket)
					require.Equal(t, "chunk", reply.ID)
					var part methods.ConversationReadPayloadResult
					require.NoError(t, json.Unmarshal(reply.Result, &part))
					received = append(received, part.Bytes...)
				}
				require.Equal(t, payload, received)
				ack(old, 2)
				require.Equal(t, "batch-applied", readOwnedMessage(t, socket).Method)
			} else if scenario == "stalled" {
				msg := readOwnedMessage(t, socket)
				require.Equal(t, "camber/primary/resync", msg.Method)
				require.JSONEq(t, `{"subscriptionId":"`+p.SubscriptionID+`"}`, string(msg.Params))
			}
			p.AfterSeq = 2
			replacement := start(p)
			if scenario == "retired" {

				ack(old, 2)
			}
			ack(replacement, 3)
			require.Equal(t, "batch-applied", readOwnedMessage(t, socket).Method)
		})
	}
}

func TestBatchIdleDeadlineOnlyAdvancesForMatchingReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		row := pairedDelivery("c", 1, methods.ConversationKindUserMessage).Event
		row.Data = json.RawMessage(`{"meta":true, "payloadRef":{"size":1024}}`)
		batch := methods.ConversationBatchV2{Events: []methods.ConversationEventV2{row}}
		pending := newPendingBatch(batch)
		socket := &ownedSocketStream{ackIdle: 15 * time.Second, batches: map[string]*pendingBatch{"batch": pending}}
		done := make(chan error, 1)
		go func() { done <- pending.wait(t.Context(), socket, batch) }()
		finishes := map[int64]func(bool){}
		read := func(id string, offset int64, completed bool) {
			seq := int64(1)
			if completed {
				if finish := finishes[offset]; finish != nil {
					finish(true)
					delete(finishes, offset)
				}
			} else {
				finishes[offset] = socket.beginBatchRead(methods.ConversationReadPayload{ConversationID: id, EventSeq: &seq, Offset: offset, Length: 128})
			}
			synctest.Wait()
		}
		synctest.Wait()
		read("c", 0, false)
		time.Sleep(20 * time.Second)
		synctest.Wait()
		select {
		case err := <-done:
			require.FailNowf(t, "expired during advancing read", "%v", err)
		default:
		}
		read("c", 0, true)
		time.Sleep(10 * time.Second)
		read("c", 0, false)
		read("c", 0, true)
		read("another", 128, false)
		read("another", 128, true)
		time.Sleep(5 * time.Second)
		require.ErrorIs(t, <-done, context.DeadlineExceeded)
	})
}

func TestPairedBatchWaitsForAvailableSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		socket := &ownedSocketStream{batchSlots: make(chan struct{}, 64), admittedBatches: make(chan struct{}, 128)}
		for range cap(socket.batchSlots) {
			socket.batchSlots <- struct{}{}
			socket.admittedBatches <- struct{}{}
		}
		s := &ownedStream{ctx: ctx}
		done := make(chan error, 1)
		batch := methods.ConversationBatchV2{Events: []methods.ConversationEventV2{pairedDelivery("c", 1, methods.ConversationKindUserMessage).Event}}
		go func() {
			done <- s.deliverBatch(&ownedStreamConnection{socket: socket}, methods.ConversationDidAppendMethod, batch)
		}()
		synctest.Wait()
		assert.Len(t, socket.admittedBatches, 65)
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		assert.Len(t, socket.admittedBatches, 64)
	})
}

func TestReadRenewsOnlyItsSubscription(t *testing.T) {
	row := pairedDelivery("c", 1, methods.ConversationKindUserMessage).Event
	row.Data = json.RawMessage(`{"payloadRef":{"size":1024}}`)
	socket := &ownedSocketStream{batches: map[string]*pendingBatch{}}
	for _, id := range []string{"left", "right"} {
		socket.batches[id] = newPendingBatch(methods.ConversationBatchV2{SubscriptionID: id, Events: []methods.ConversationEventV2{row}})
	}
	seq := int64(1)
	finish := socket.beginBatchRead(methods.ConversationReadPayload{ConversationID: "c", EventSeq: &seq, Length: 100, SubscriptionID: "left"})
	require.NotNil(t, finish)
	finish(true)
	assert.EqualValues(t, 100, socket.batches["left"].payloads[1].readThrough)
	assert.Equal(t, batchPayload{size: 1024}, socket.batches["right"].payloads[1])
}

func TestOverlappingBatchReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		row := pairedDelivery("c", 1, methods.ConversationKindUserMessage).Event
		row.Data = json.RawMessage(`{"payloadRef":{"size":1048576}}`)
		pending := newPendingBatch(methods.ConversationBatchV2{Events: []methods.ConversationEventV2{row}})
		socket := &ownedSocketStream{ackIdle: 15 * time.Second, batches: map[string]*pendingBatch{"batch": pending}}
		seq := int64(1)
		read := func(offset int64) func(bool) {
			finish := socket.beginBatchRead(methods.ConversationReadPayload{ConversationID: "c", EventSeq: &seq, Length: 65536, Offset: offset})
			require.NotNil(t, finish)
			return finish
		}
		first := read(0)
		second := read(65536)
		second(true)
		assert.GreaterOrEqual(t, time.Until(pending.deadline), time.Minute)
		first(true)
		assert.Equal(t, 15*time.Second, time.Until(pending.deadline))
	})
}

func TestOneByteBatchReadsExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		row := pairedDelivery("c", 1, methods.ConversationKindUserMessage).Event
		row.Data = json.RawMessage(`{"payloadRef":{"size":1048576}}`)
		pending := newPendingBatch(methods.ConversationBatchV2{Events: []methods.ConversationEventV2{row}})
		socket := &ownedSocketStream{ackIdle: 15 * time.Second, batches: map[string]*pendingBatch{"batch": pending}}
		seq := int64(1)
		for i := range 61 {
			finish := socket.beginBatchRead(methods.ConversationReadPayload{ConversationID: "c", EventSeq: &seq, Length: 1, Offset: int64(i)})
			if finish != nil {
				finish(true)
			}
			time.Sleep(10 * time.Second)
		}
		assert.False(t, pending.deadline.After(time.Now()))
	})
}

func TestSubscriptionAdmission(t *testing.T) {
	r := NewOwnedStreamRegistry()
	r.attach("phone", t.Context(), nil)
	defer r.detach("phone")
	worker := func(ctx context.Context, _ func(string, any) error) error { <-ctx.Done(); return nil }
	for i := range MaxOwnedSubscriptions {
		id := fmt.Sprint(i)
		require.NoError(t, r.StageV2("phone", id, id, worker))
	}
	r.finishReply("phone", "0", &jsonrpc2.Conn{}, true)
	require.NoError(t, r.Activate("phone", "0"))
	assert.Error(t, r.StageV2("phone", "extra", "extra", worker))
	r.Stop("phone", "0")
	require.NoError(t, r.StageV2("phone", "replacement", "replacement", worker))
}

func TestStagedPairedPageRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewOwnedStreamRegistry()
		r.attach("phone", t.Context(), nil)
		defer r.detach("phone")
		delivered := make(chan struct{})
		worker := func(context.Context, func(string, any) error) error { close(delivered); return nil }
		row := pairedDelivery("c", 1, methods.ConversationKindUserMessage).Event
		row.Data = json.RawMessage(`{"payloadRef":{"size":1048576}}`)
		for _, id := range []string{"live", "idle"} {
			require.NoError(t, r.StageV2("phone", id, id, worker, row))
			r.finishReply("phone", id, &jsonrpc2.Conn{}, true)
		}
		seq := int64(1)
		read := methods.ConversationReadPayload{ConversationID: "c", SubscriptionID: "live", EventSeq: &seq, Length: 65536}
		time.Sleep(20 * time.Second)
		finish := r.beginStageRead("phone", read)
		require.NotNil(t, finish)
		time.Sleep(35 * time.Second)
		finish()
		require.Nil(t, r.beginStageRead("phone", read))
		require.Error(t, r.Activate("phone", "idle"))
		require.NoError(t, r.Activate("phone", "live"))
		<-delivered
	})
}

func TestFirstPageReadRequiresReferenceAndExpiresAtCeiling(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewOwnedStreamRegistry()
		r.attach("phone", t.Context(), nil)
		defer r.detach("phone")
		row := pairedDelivery("c", 1, methods.ConversationKindUserMessage).Event
		row.Data = json.RawMessage(`{"payloadRef":{"size":1048576}}`)
		require.NoError(t, r.StageV2("phone", "subscribe", "sub", nil, row))
		seq := int64(1)
		read := methods.ConversationReadPayload{ConversationID: "other", SubscriptionID: "sub", EventSeq: &seq, Length: 1}
		require.Nil(t, r.beginStageRead("phone", read))
		read.ConversationID = "c"
		seq = 2
		require.Nil(t, r.beginStageRead("phone", read))
		seq = 1
		lifetime := r.SubscriptionContext("phone", "sub")
		for i := range 20 {
			read.Offset = int64(i)
			finish := r.beginStageRead("phone", read)
			require.NotNil(t, finish)
			finish()
			time.Sleep(30 * time.Second)
		}
		synctest.Wait()
		require.ErrorIs(t, lifetime.Err(), context.Canceled)
	})
}

func TestPairedSlowFirstPageThenLiveAppend(t *testing.T) {
	streams := NewOwnedStreamRegistry()
	streams.stageTTL = 500 * time.Millisecond
	row := pairedDelivery("conversation", 1, methods.ConversationKindUserMessage).Event
	payload := []byte(`{"text":"hello"}`)
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	row.Data = json.RawMessage(fmt.Sprintf(`{"payloadRef":{"size":%d,"digest":"%s"}}`, len(payload), digest))
	worker := func(ctx context.Context, notify func(string, any) error) error {
		return notify(methods.ConversationDidAppendMethod, pairedDelivery("conversation", 2, methods.ConversationKindTurnStarted))
	}
	h := newPairedOwnedHarness(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
		switch req.Method {
		case methods.ConversationSubscribeV2Method:
			page := methods.ConversationSubscriptionV2{SubscriptionID: pairedSubscriptionID, StoreID: pairedStoreID, HeadSeq: 1, Events: []methods.ConversationEventV2{row}}
			return page, true, true, streams.StageV2(origin, req.RequestID.String(), pairedSubscriptionID, worker, row)
		case methods.ConversationReadPayloadMethod:
			time.Sleep(streams.stageTTL + 100*time.Millisecond)
			return methods.ConversationReadPayloadResult{Total: int64(len(payload)), Bytes: payload, Digest: digest}, true, true, nil
		default:
			return dispatchPairedOwned(streams, origin, req, worker)
		}
	})
	socket := h.dialVersion("2", http.StatusSwitchingProtocols)
	subscribePaired(t, socket, 0)
	seq := int64(1)
	callPaired(t, socket, "chunk", methods.ConversationReadPayloadMethod, methods.ConversationReadPayload{ConversationID: "conversation", EventSeq: &seq, SubscriptionID: pairedSubscriptionID, Length: len(payload)})
	reply := readOwnedMessage(t, socket)
	require.Nil(t, reply.Error)
	var part methods.ConversationReadPayloadResult
	require.NoError(t, json.Unmarshal(reply.Result, &part))
	require.Equal(t, payload, part.Bytes)
	callPaired(t, socket, "activate", methods.ConversationActivateSubscriptionMethod, pairedActivation())
	var delivery methods.ConversationDeliveryV2
	for range 2 {
		msg := readOwnedMessage(t, socket)
		require.Nil(t, msg.Error)
		if msg.Method == methods.ConversationDidAppendMethod {
			require.NoError(t, json.Unmarshal(msg.Params, &delivery))
		} else {
			require.Equal(t, "activate", msg.ID)
		}
	}
	assert.EqualValues(t, 2, delivery.Event.Seq)
}
