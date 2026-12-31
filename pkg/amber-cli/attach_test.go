package ambercli

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestAttachListAndSend(t *testing.T) {
	upgrader := websocket.Upgrader{}
	c := newAttachTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ws-ticket" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ticket":"test","rpcNamespace":"amber"}`))
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var req map[string]json.RawMessage
		if conn.ReadJSON(&req) != nil {
			return
		}
		var method string
		_ = json.Unmarshal(req["method"], &method)
		id := req["id"]
		var result any
		switch method {
		case "amber/conversation/list":
			result = map[string]any{"conversations": []any{map[string]any{"conversationId": "c1", "title": "T", "agentServer": "a"}}}
		case "amber/conversation/send":
			result = map[string]any{"commandId": "id", "seq": 2}
		}
		_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
	}))

	var list json.RawMessage
	require.NoError(t, c.call(context.Background(), "amber/conversation/list", map[string]any{}, &list))
	require.Contains(t, string(list), `"conversationId":"c1"`)
	var ack json.RawMessage
	require.NoError(t, c.call(context.Background(), "amber/conversation/send", map[string]any{"conversationId": "c1", "commandId": "id", "dispatch": "start", "text": "hello"}, &ack))
	require.JSONEq(t, `{"commandId":"id","seq":2}`, string(ack))
}

func TestAttachWatchBacklogAndLive(t *testing.T) {
	upgrader := websocket.Upgrader{}
	stop := make(chan struct{})
	c := newAttachTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ws-ticket" {
			_, _ = w.Write([]byte(`{"ticket":"t","rpcNamespace":"amber"}`))
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var req map[string]json.RawMessage
		if conn.ReadJSON(&req) != nil {
			return
		}
		var params struct {
			SubscriptionID string `json:"subscriptionId"`
		}
		_ = json.Unmarshal(req["params"], &params)
		_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"subscriptionId": params.SubscriptionID, "headSeq": 2, "events": []any{testAttachEvent(1), testAttachEvent(2)}}})
		_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "amber/conversation/didAppend", "params": map[string]any{"subscriptionId": params.SubscriptionID, "event": testAttachEvent(3)}})
		_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "amber/conversation/didAppend", "params": map[string]any{"subscriptionId": params.SubscriptionID, "event": testAttachEvent(2)}})
		<-stop
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output attachSafeBuffer
	cmd := &cobra.Command{}
	cmd.SetOut(&output)
	done := make(chan error, 1)
	go func() { done <- c.watch(ctx, cmd, "c1", 0) }()
	require.Eventually(t, func() bool { return strings.Count(output.String(), "\n") == 3 }, time.Second, 5*time.Millisecond)
	cancel()
	close(stop)
	require.ErrorIs(t, <-done, context.Canceled)
	require.Equal(t, []int{1, 2, 3}, attachOutputSeqs(t, output.String()))
}

func TestAttachWatchReconnectsFromPrintedCursor(t *testing.T) {
	upgrader := websocket.Upgrader{}
	stop := make(chan struct{})
	tickets := 0
	subs := make(chan int64, 2)
	subIDs := make(chan string, 2)
	c := newAttachTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ws-ticket" {
			tickets++
			_, _ = w.Write([]byte(`{"ticket":"fresh","rpcNamespace":"amber"}`))
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		var req struct {
			Params struct {
				After          int64  `json:"afterSeq"`
				SubscriptionID string `json:"subscriptionId"`
			} `json:"params"`
		}
		if conn.ReadJSON(&req) != nil {
			return
		}
		subs <- req.Params.After
		subIDs <- req.Params.SubscriptionID
		if req.Params.After == 0 {
			_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"subscriptionId": req.Params.SubscriptionID, "headSeq": 1, "events": []any{testAttachEvent(1)}}})
			return
		}
		_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"subscriptionId": req.Params.SubscriptionID, "headSeq": 2, "events": []any{testAttachEvent(1), testAttachEvent(2)}}})
		_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "amber/conversation/didAppend", "params": map[string]any{"subscriptionId": req.Params.SubscriptionID, "event": testAttachEvent(2)}})
		<-stop
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output attachSafeBuffer
	cmd := &cobra.Command{}
	cmd.SetOut(&output)
	done := make(chan error, 1)
	go func() { done <- c.watch(ctx, cmd, "c1", 0) }()
	require.Eventually(t, func() bool { return strings.Count(output.String(), "\n") == 2 }, 2*time.Second, 5*time.Millisecond)
	cancel()
	close(stop)
	require.ErrorIs(t, <-done, context.Canceled)
	require.Equal(t, int64(0), <-subs)
	require.Equal(t, int64(1), <-subs)
	first, second := <-subIDs, <-subIDs
	require.NotEqual(t, first, second)
	require.Equal(t, 2, tickets)
	require.Equal(t, []int{1, 2}, attachOutputSeqs(t, output.String()))
}

func testAttachEvent(seq int) map[string]any {
	return map[string]any{"conversationId": "c1", "seq": seq, "at": "2026-01-01T00:00:00Z", "kind": "turnStarted", "data": map[string]any{"turnId": "t"}}
}
func attachOutputSeqs(t *testing.T, s string) []int {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(s), "\n")
	out := make([]int, 0, len(lines))
	for _, line := range lines {
		var event attachEvent
		require.NoError(t, json.Unmarshal([]byte(line), &event))
		out = append(out, int(event.Seq))
	}
	return out
}

// attachSafeBuffer lets the polling assertion observe watch output safely.
type attachSafeBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *attachSafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *attachSafeBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

func TestAttachCommandRetriesWithSameID(t *testing.T) {
	upgrader := websocket.Upgrader{}
	var seen = make(chan string, 2)
	var calls atomic.Int32
	c := newAttachTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ws-ticket" {
			_, _ = w.Write([]byte(`{"ticket":"t","rpcNamespace":"amber"}`))
			return
		}
		conn, e := upgrader.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer conn.Close()
		var req struct {
			ID     json.RawMessage `json:"id"`
			Params struct {
				CommandID string `json:"commandId"`
			} `json:"params"`
		}
		if conn.ReadJSON(&req) != nil {
			return
		}
		seen <- req.Params.CommandID
		callNum := calls.Add(1)
		if callNum == 1 {
			return
		}
		_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"commandId": req.Params.CommandID, "seq": 7}})
	}))

	var ack json.RawMessage
	require.NoError(t, c.command(context.Background(), "amber/conversation/send", map[string]any{"commandId": "stable"}, "stable", &ack))
	require.Equal(t, "stable", <-seen)
	require.Equal(t, "stable", <-seen)
	require.JSONEq(t, `{"commandId":"stable","seq":7}`, string(ack))
}

func TestAttachWatchUnauthorizedStops(t *testing.T) {
	calls := 0
	c := newAttachTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; http.Error(w, "no", http.StatusUnauthorized) }))
	cmd := &cobra.Command{}
	err := c.watch(context.Background(), cmd, "c1", 0)
	require.Error(t, err)
	require.Contains(t, err.Error(), "401")
	require.Equal(t, 1, calls)
}

func TestAttachWatchGapResubscribesWithoutSkipping(t *testing.T) {
	upgrader := websocket.Upgrader{}
	stop := make(chan struct{})
	afterValues := make(chan int64, 3)
	firstDone := make(chan struct{})
	c := newAttachTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/ws-ticket" {
			_, _ = w.Write([]byte(`{"ticket":"t","rpcNamespace":"amber"}`))
			return
		}
		conn, e := upgrader.Upgrade(w, r, nil)
		if e != nil {
			return
		}
		defer conn.Close()
		var req struct {
			ID     json.RawMessage `json:"id"`
			Params struct {
				After int64  `json:"afterSeq"`
				Sub   string `json:"subscriptionId"`
			} `json:"params"`
		}
		if conn.ReadJSON(&req) != nil {
			return
		}
		afterValues <- req.Params.After
		if req.Params.After == 0 {
			_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"subscriptionId": req.Params.Sub, "headSeq": 1, "events": []any{testAttachEvent(1)}}})
			_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "method": "amber/conversation/didAppend", "params": map[string]any{"subscriptionId": req.Params.Sub, "event": testAttachEvent(3)}})
			<-firstDone
			return
		}
		_ = conn.WriteJSON(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"subscriptionId": req.Params.Sub, "headSeq": 2, "events": []any{testAttachEvent(2)}}})
		<-stop
	}))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var output attachSafeBuffer
	cmd := &cobra.Command{}
	cmd.SetOut(&output)
	done := make(chan error, 1)
	go func() { done <- c.watch(ctx, cmd, "c1", 0) }()
	require.Eventually(t, func() bool { return strings.Count(output.String(), "\n") == 1 }, time.Second, 5*time.Millisecond)
	close(firstDone)
	require.Eventually(t, func() bool { return strings.Count(output.String(), "\n") == 2 }, 2*time.Second, 5*time.Millisecond)
	cancel()
	close(stop)
	require.ErrorIs(t, <-done, context.Canceled)
	require.Equal(t, int64(0), <-afterValues)
	require.Equal(t, int64(1), <-afterValues)
	require.Equal(t, []int{1, 2}, attachOutputSeqs(t, output.String()))
}

// Exercise the HTTP ticket exchange and WebSocket framing without binding a host port.
func newAttachTestClient(t *testing.T, handler http.Handler) *attachClient {
	t.Helper()
	listener := &attachListener{connections: make(chan net.Conn), closed: make(chan struct{})}
	server := &http.Server{Handler: handler}
	go server.Serve(listener)
	transport := &http.Transport{DialContext: listener.dial}
	t.Cleanup(func() { transport.CloseIdleConnections(); server.Close() })
	return &attachClient{base: "http://attach.test", token: "secret", httpClient: &http.Client{Transport: transport}, dialer: &websocket.Dialer{NetDialContext: listener.dial}}
}

type attachListener struct {
	connections chan net.Conn
	closed      chan struct{}
	once        sync.Once
}

func (l *attachListener) dial(ctx context.Context, network, address string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case l.connections <- server:
		return client, nil
	case <-ctx.Done():
		client.Close()
		server.Close()
		return nil, ctx.Err()
	case <-l.closed:
		client.Close()
		server.Close()
		return nil, net.ErrClosed
	}
}

func (l *attachListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.connections:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *attachListener) Close() error   { l.once.Do(func() { close(l.closed) }); return nil }
func (l *attachListener) Addr() net.Addr { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
