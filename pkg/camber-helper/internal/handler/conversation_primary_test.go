package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const primaryTestSub = "c1488ba0-0b27-4f3f-9d64-34abe8b65bcc"
const primaryTestStore = "00c0a912-9b00-405b-839d-21ff053105c0"

func TestPrimaryConversationTwoWindowsAndPairedSocket(t *testing.T) {
	r := NewPrimaryConversationStreams(t.Context())
	windowRows := make(chan string, 4)
	blocked := make(chan struct{})
	released := make(chan struct{})
	attach := func(endpoint string, stall bool) {
		t.Helper()
		_, _, _, err := r.Handle(&glsp.Context{Method: primaryPrefix + "attach", Params: primaryJSON(t, primaryEnvelope{Endpoint: endpoint}), Call: func(ctx context.Context, method string, params, result any) error {
			envelope := params.(map[string]any)
			assert.Equal(t, primaryPrefix+"deliver", method)
			assert.Equal(t, endpoint, envelope["endpoint"])
			assert.Equal(t, methods.ConversationDidAppendMethod, envelope["method"])
			row := envelope["params"].(methods.ConversationDeliveryV2)
			assert.Equal(t, primaryTestSub, row.SubscriptionID)
			assert.Equal(t, endpoint, row.Event.ConversationID)
			windowRows <- endpoint
			if stall {
				close(blocked)
				select {
				case <-ctx.Done():
				case <-released:
				}
			}
			return nil
		}}, nil)
		require.NoError(t, err)
	}
	attach("one", true)
	attach("two", false)
	for _, id := range []string{"one", "two"} {
		require.NoError(t, r.StageV2("window/"+id, "1", primaryTestSub, primaryRowWorker(id)))
	}
	socket := primaryPairedSocket(t)
	send := func(id int, method string, params any) {
		require.NoError(t, socket.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}))
	}
	read := func() map[string]any {
		var msg map[string]any
		require.NoError(t, socket.ReadJSON(&msg))
		require.Nil(t, msg["error"])
		return msg
	}
	send(1, methods.ConversationSubscribeV2Method, methods.ConversationSubscribeV2{ConversationSubscribe: methods.ConversationSubscribe{SubscriptionID: primaryTestSub, ConversationID: "phone"}, StoreID: primaryTestStore})
	require.Equal(t, float64(1), read()["id"])

	assert.Empty(t, windowRows)
	require.NoError(t, r.Activate("window/one", primaryTestSub))
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("first window did not receive its delivery")
	}
	require.NoError(t, r.Activate("window/one", primaryTestSub))
	require.NoError(t, r.Activate("window/two", primaryTestSub))
	for _, want := range []string{"one", "two"} {
		select {
		case id := <-windowRows:
			require.Equal(t, want, id)
		case <-time.After(3 * time.Second):
			t.Fatal("delivery missing")
		}
	}

	send(2, methods.ConversationActivateSubscriptionMethod, methods.ConversationActivateSubscription{SubscriptionID: primaryTestSub})
	// Activation and first live row may race on different transports.
	var reply, delivery bool
	for range 2 {
		msg := read()
		if msg["method"] == methods.ConversationDidAppendMethod {
			var row methods.ConversationDeliveryV2
			require.NoError(t, json.Unmarshal(primaryJSON(t, msg["params"]), &row))
			assert.Equal(t, "phone", row.Event.ConversationID)
			assert.Equal(t, primaryTestSub, row.SubscriptionID)
			delivery = true
		} else {
			require.Equal(t, float64(2), msg["id"])
			reply = true
		}
	}
	require.True(t, reply && delivery)
	stopped := make(chan struct{})
	go func() { r.Stop("window/one", primaryTestSub); close(stopped) }()
	select {
	case <-stopped:
		t.Fatal("stop overtook unapplied delivery")
	case <-time.After(10 * time.Millisecond):
	}
	close(released)
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("stop did not finish")
	}
	r.detach("window/one")
	require.Error(t, r.Activate("window/one", primaryTestSub))
	require.NoError(t, r.Activate("window/two", primaryTestSub))
	r.Stop("window/two", primaryTestSub)
	assert.Empty(t, windowRows)
}

func TestPrimaryConversationEnvelope(t *testing.T) {
	r := NewPrimaryConversationStreams(t.Context())
	params := json.RawMessage(`{"endpoint":"1","method":"camber/conversation/activateSubscription","params":{"subscriptionId":"c1488ba0-0b27-4f3f-9d64-34abe8b65bcc"}}`)
	req := &glsp.Context{Method: primaryPrefix + "request", Params: params}
	_, _, _, err := r.Handle(req, nil)
	var wire *jsonrpc2.WireError
	require.ErrorAs(t, err, &wire)
	require.Equal(t, int64(-32040), wire.Code)
	require.NotNil(t, wire.Data)
	assert.JSONEq(t, `{"reason":"NOT_FOUND"}`, string(*wire.Data))
	_, _, _, err = r.Handle(&glsp.Context{Method: primaryPrefix + "attach", Params: []byte(`{"endpoint":"1"}`)}, nil)
	require.NoError(t, err)
	called := false
	_, _, _, err = r.Handle(req, func(inner *glsp.Context, origin string) (any, bool, bool, error) {
		called = true
		assert.Equal(t, "window/1", origin)
		assert.Equal(t, methods.ConversationActivateSubscriptionMethod, inner.Method)
		_, err := methods.DecodeConversationV2[methods.ConversationActivateSubscription](inner.Params)
		return nil, true, true, err
	})
	require.NoError(t, err)
	assert.True(t, called)
	for _, raw := range []string{`{"endpoint":"1","method":"camber/control/dispatch","params":{}}`, `{"endpoint":"1","method":"camber/conversation/open","params":{},"extra":1}`} {
		req.Params = []byte(raw)
		_, _, _, err = r.Handle(req, nil)
		require.ErrorAs(t, err, &wire)
		assert.Equal(t, int64(-32602), wire.Code)
	}
}

func TestPrimaryConversationUnactivatedStageExpires(t *testing.T) {
	r := NewPrimaryConversationStreams(t.Context())
	r.stageTTL = time.Millisecond
	_, _, _, err := r.Handle(&glsp.Context{Method: primaryPrefix + "attach", Params: []byte(`{"endpoint":"1"}`)}, nil)
	require.NoError(t, err)
	var started atomic.Bool
	err = r.StageV2("window/1", "1", primaryTestSub, func(context.Context, func(string, any) error) error { started.Store(true); return nil })
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.endpoints["window/1"].streams) == 0
	}, time.Second, time.Millisecond)
	require.Error(t, r.Activate("window/1", primaryTestSub))
	assert.False(t, started.Load())
}

func primaryRowWorker(id string) func(context.Context, func(string, any) error) error {
	return func(ctx context.Context, notify func(string, any) error) error {
		err := notify(methods.ConversationDidAppendMethod, methods.ConversationDeliveryV2{SubscriptionID: primaryTestSub, Event: methods.ConversationEventV2{ConversationEvent: methods.ConversationEvent{ConversationID: id, Seq: 1, At: "2026-01-01T00:00:00Z", Kind: "acp", Data: json.RawMessage(`{"jsonrpc":"2.0","method":"test","params":{}}`)}}})
		if err != nil {
			return err
		}
		<-ctx.Done()
		return ctx.Err()
	}
}

func primaryJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return data
}

// Exercise the real paired socket alongside the two logical window transports.
// Only the phase-2E conversation dispatcher and its event source are faked.
func primaryPairedSocket(t *testing.T) *websocket.Conn {
	t.Helper()
	streams := remoteaccess.NewOwnedStreamRegistry()
	srv, err := remoteaccess.NewServer(remoteaccess.Options{StatePath: filepath.Join(t.TempDir(), "remote.json"), Hub: remoteaccess.NewHub(), Dispatch: func(origin string, req *glsp.Context) (any, bool, bool, error) {
		switch req.Method {
		case methods.ConversationSubscribeV2Method:
			p, err := methods.DecodeConversationV2[methods.ConversationSubscribeV2](req.Params)
			if err != nil {
				return nil, true, false, err
			}
			return methods.ConversationSubscriptionV2{SubscriptionID: p.SubscriptionID, StoreID: p.StoreID, Events: []methods.ConversationEventV2{}}, true, true, streams.StageV2(origin, req.RequestID.String(), p.SubscriptionID, primaryRowWorker(p.ConversationID))
		case methods.ConversationActivateSubscriptionMethod:
			p, err := methods.DecodeConversationV2[methods.ConversationActivateSubscription](req.Params)
			if err != nil {
				return nil, true, false, err
			}
			return methods.ConversationEmpty{}, true, true, streams.Activate(origin, p.SubscriptionID)
		default:
			return nil, false, false, nil
		}
	}})
	require.NoError(t, err)
	require.NoError(t, srv.ConfigureOwnedStreams(streams, methods.NewConversationCapability(primaryTestStore)))
	probe, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	port := probe.Addr().(*net.TCPAddr).Port
	require.NoError(t, probe.Close())
	_, err = srv.Enable(methods.RemoteAccessEnableParams{Port: port})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, srv.Close()) })
	base := fmt.Sprintf("127.0.0.1:%d", port)
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := http.Client{Jar: jar, Timeout: 3 * time.Second}
	post := func(path string, body any) map[string]any {
		resp, err := client.Post("http://"+base+"/api/"+path, "application/json", bytes.NewReader(primaryJSON(t, body)))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var result map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
		return result
	}
	code, err := srv.CreatePairingCode()
	require.NoError(t, err)
	pair := post("pair", map[string]string{"code": code.Code, "deviceName": "fixture"})
	require.NoError(t, srv.ConfirmPairing(pair["pairingId"].(string), pair["confirmationCode"].(string)))
	auth := post("pair/complete", map[string]any{"attemptToken": pair["attemptToken"]})
	post("session", map[string]any{"deviceToken": auth["deviceToken"]})
	dialer := websocket.Dialer{Jar: jar, HandshakeTimeout: 3 * time.Second}
	conn, _, err := dialer.Dial("ws://"+base+"/api/ws?conversationProtocol=2", nil)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	return conn
}

// The native peer enforces the idle deadline as it serves chunk reads.
func TestPrimaryBatchCanOutliveWholeCallDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		streams := NewPrimaryConversationStreams(t.Context())
		reset := make(chan string, 2)
		call := func(ctx context.Context, _ string, params, result any) error {
			body := params.(map[string]any)["params"]
			if p, ok := body.(methods.ConversationUnsubscribe); ok {
				reset <- p.SubscriptionID
				return nil
			}
			batch := body.(methods.ConversationBatchV2)
			switch batch.SubscriptionID {
			case "wrong-ack":
				return nil
			case "unresponsive":
				if _, ok := ctx.Deadline(); !ok {
					return context.Canceled
				}
				<-ctx.Done()
				return ctx.Err()
			case "stalled":
				time.Sleep(15 * time.Second)
				return context.DeadlineExceeded
			case "slow":
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(24 * time.Second):
				}
			}
			result.(*methods.ConversationBatchAck).AppliedSeq = 1
			return nil
		}
		_, _, _, err := streams.Handle(&glsp.Context{Method: primaryPrefix + "attach", Params: []byte(`{"endpoint":"editor"}`), Call: call}, nil)
		require.NoError(t, err)
		activate := func(id string) <-chan error {
			t.Helper()
			applied := make(chan error, 1)
			worker := func(_ context.Context, send func(string, any) error) error {
				batch := methods.ConversationBatchV2{
					SubscriptionID: id,
					Events:         []methods.ConversationEventV2{{ConversationEvent: methods.ConversationEvent{ConversationID: id, Seq: 1}}},
				}
				err := send(methods.ConversationDidAppendMethod, batch)
				applied <- err
				return err
			}
			require.NoError(t, streams.StageV2("window/editor", "1", id, worker))
			require.NoError(t, streams.Activate("window/editor", id))
			return applied
		}
		require.Error(t, <-activate("wrong-ack"))
		require.Equal(t, "wrong-ack", <-reset)
		require.ErrorIs(t, <-activate("unresponsive"), context.DeadlineExceeded)
		require.Equal(t, "unresponsive", <-reset)
		slow := activate("slow")
		stalled := activate("stalled")
		require.NoError(t, <-activate("other"))
		require.ErrorIs(t, <-stalled, context.DeadlineExceeded)
		require.Equal(t, "stalled", <-reset)
		require.NoError(t, <-slow)
		synctest.Wait()
		assert.Empty(t, reset)
	})
}

func TestPrimaryBatchCapacityWaitsForAcknowledgements(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		streams := NewPrimaryConversationStreams(t.Context())
		release := make(chan struct{})
		var started atomic.Int32
		call := func(_ context.Context, _ string, _ any, result any) error {
			started.Add(1)
			<-release
			result.(*methods.ConversationBatchAck).AppliedSeq = 1
			return nil
		}
		_, _, _, err := streams.Handle(&glsp.Context{Method: primaryPrefix + "attach", Params: []byte(`{"endpoint":"one"}`), Call: call}, nil)
		require.NoError(t, err)
		done := make(chan error, 65)
		for i := range 65 {
			id := fmt.Sprint(i)
			batch := methods.ConversationBatchV2{SubscriptionID: id, Events: []methods.ConversationEventV2{{ConversationEvent: methods.ConversationEvent{Seq: 1}}}}
			err := streams.StageV2("window/one", "", id, func(_ context.Context, send func(string, any) error) error {
				err := send(methods.ConversationDidAppendMethod, batch)
				done <- err
				return err
			})
			require.NoError(t, err)
			require.NoError(t, streams.Activate("window/one", id))
		}
		synctest.Wait()
		assert.EqualValues(t, 64, started.Load())
		close(release)
		for range 65 {
			require.NoError(t, <-done)
		}
	})
}

func TestPrimaryFirstPageReadAndActivation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewPrimaryConversationStreams(t.Context())
		delivered := make(chan struct{})
		_, _, _, err := r.Handle(&glsp.Context{Method: primaryPrefix + "attach", Params: primaryJSON(t, primaryEnvelope{Endpoint: "one"}), Call: func(_ context.Context, _ string, _ any, _ any) error { close(delivered); return nil }}, nil)
		require.NoError(t, err)
		defer r.detach("window/one")
		event := methods.ConversationEventV2{ConversationEvent: methods.ConversationEvent{ConversationID: "c", Seq: 1, Data: json.RawMessage(`{"payloadRef":{"size":1048576}}`)}}
		require.NoError(t, r.StageV2("window/one", "request", primaryTestSub, primaryRowWorker("c"), event))
		time.Sleep(25 * time.Second)
		seq := int64(1)
		read := methods.ConversationReadPayload{ConversationID: "c", SubscriptionID: primaryTestSub, EventSeq: &seq, Length: 65536}
		_, _, _, err = r.Handle(&glsp.Context{Method: primaryPrefix + "request", Params: primaryJSON(t, primaryRequest{Endpoint: "one", Method: methods.ConversationReadPayloadMethod, Params: primaryJSON(t, read)})}, func(*glsp.Context, string) (any, bool, bool, error) {
			time.Sleep(35 * time.Second)
			return methods.ConversationReadPayloadResult{}, true, true, nil
		})
		require.NoError(t, err)
		require.NoError(t, r.Activate("window/one", primaryTestSub))
		<-delivered
	})
}
