package remoteaccess

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const ownedTestOrigin = "http://localhost:5177"

var ownedTestToken = strings.Repeat("12", 32)

func TestOwnedTicketAuth(t *testing.T) {
	h := newOwnedTestServer(t, NewOwnedStreamRegistry(), func(_ string, _ *glsp.Context) (any, bool, bool, error) {
		err := &jsonrpc2.Error{Code: -32040, Message: "conversation missing"}
		err.SetError(map[string]string{"reason": "NOT_FOUND"})
		return nil, true, true, err
	})
	h.ticket(http.MethodPost, "", "", http.StatusUnauthorized)
	h.ticket(http.MethodPost, "incorrect", ownedTestOrigin, http.StatusUnauthorized)
	h.ticket(http.MethodOptions, "", "http://other.test", http.StatusForbidden)
	h.ticket(http.MethodPost, ownedTestToken, "http://other.test", http.StatusForbidden)
	h.ticket(http.MethodOptions, "", ownedTestOrigin, http.StatusNoContent)

	h.dial("", "", http.StatusUnauthorized)
	ticket := h.ticket(http.MethodPost, ownedTestToken, ownedTestOrigin, http.StatusOK)
	h.dial(ticket, "http://other.test", http.StatusForbidden)
	socket := h.dial(ticket, ownedTestOrigin, http.StatusSwitchingProtocols)
	h.dial(ticket, ownedTestOrigin, http.StatusUnauthorized)

	resp, err := h.client.Get(h.url + "/api/status")
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)

	sendOwnedRequest(t, socket, "legacy", methods.ACPNavListMethod)
	message := readOwnedMessage(t, socket)
	require.NotNil(t, message.Error)
	assert.Equal(t, int64(jsonrpc2.CodeMethodNotFound), message.Error.Code)

	sendOwnedRequest(t, socket, "workspace", (methods.WorkspaceReadParams{}).MethodName())
	denied := readOwnedMessage(t, socket)
	require.NotNil(t, denied.Error)
	assert.EqualValues(t, jsonrpc2.CodeMethodNotFound, denied.Error.Code)

	sendOwnedRequest(t, socket, "list", methods.ConversationListMethod)
	message = readOwnedMessage(t, socket)
	require.NotNil(t, message.Error)
	require.NotNil(t, message.Error.Data)
	assert.Equal(t, -32040, int(message.Error.Code))
	assert.JSONEq(t, `{"reason":"NOT_FOUND"}`, string(*message.Error.Data))
}

func TestOwnedStreamsReplyBarrierAndDisconnect(t *testing.T) {
	streams := NewOwnedStreamRegistry()
	staged := make(chan struct{})
	releaseReply := make(chan struct{})
	started := make(chan struct{})
	canceled := make(chan struct{})
	unsubscribed := make(chan error, 1)
	h := newOwnedTestServer(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
		switch req.Method {
		case methods.ConversationSubscribeMethod:
			err := streams.Stage(origin, req.RequestID.String(), "same-subscription", func(ctx context.Context, notify func(string, any) error) error {
				close(started)
				defer close(canceled)
				if err := notify(methods.ConversationDidAppendMethod, map[string]int{"seq": 129}); err != nil {
					return err
				}
				<-ctx.Done()
				unsubscribed <- notify(methods.ConversationDidAppendMethod, map[string]int{"seq": 130})
				return ctx.Err()
			})
			if err != nil {
				return nil, true, true, err
			}
			close(staged)
			select {
			case <-releaseReply:
			case <-req.Context.Done():
				return nil, true, true, req.Context.Err()
			}
		case methods.ConversationUnsubscribeMethod:
			streams.Stop(origin, "same-subscription")
		case methods.ConversationListMethod:
			_ = req.Notify(req.Context, methods.ACPApprovalsDidChangeMethod, nil)
		}
		return struct{}{}, true, true, nil
	})
	sub := h.dial(h.ticket(http.MethodPost, ownedTestToken, "", http.StatusOK), "", http.StatusSwitchingProtocols)
	other := h.dial(h.ticket(http.MethodPost, ownedTestToken, "", http.StatusOK), "", http.StatusSwitchingProtocols)

	sendOwnedRequest(t, sub, "subscribe", methods.ConversationSubscribeMethod)
	requireSignal(t, staged, "stage subscription")
	select {
	case <-started:
		t.Fatal("worker started while the subscribe reply was blocked")
	case <-time.After(30 * time.Millisecond):
	}
	close(releaseReply)

	reply := readOwnedMessage(t, sub)
	require.Nil(t, reply.Error)
	assert.Equal(t, "subscribe", reply.ID)
	delivery := readOwnedMessage(t, sub)
	assert.Empty(t, delivery.ID)
	assert.Equal(t, methods.ConversationDidAppendMethod, delivery.Method)
	assert.JSONEq(t, `{"seq":129}`, string(delivery.Params))
	requireSignal(t, started, "start stream")

	h.server.opts.Hub.NotifyAll(methods.ACPApprovalsDidChangeMethod, nil)
	sendOwnedRequest(t, other, "unsubscribe", methods.ConversationUnsubscribeMethod)
	assert.Equal(t, "unsubscribe", readOwnedMessage(t, other).ID)
	sendOwnedRequest(t, other, "list", methods.ConversationListMethod)
	assert.Equal(t, "list", readOwnedMessage(t, other).ID)

	select {
	case <-canceled:
		t.Fatal("another connection stopped the stream")
	default:
	}
	require.NoError(t, sub.Close())
	requireSignal(t, canceled, "cancel stream on disconnect")
	assert.ErrorIs(t, <-unsubscribed, context.Canceled)
}

func TestOwnedUnsubscribeStopsDelivery(t *testing.T) {
	streams := NewOwnedStreamRegistry()
	canceled := make(chan error, 1)
	h := newOwnedTestServer(t, streams, func(origin string, req *glsp.Context) (any, bool, bool, error) {
		switch req.Method {
		case methods.ConversationSubscribeMethod:
			err := streams.Stage(origin, req.RequestID.String(), "test", func(ctx context.Context, notify func(string, any) error) error {
				if err := notify(methods.ConversationDidAppendMethod, struct{}{}); err != nil {
					return err
				}
				<-ctx.Done()
				canceled <- notify(methods.ConversationDidAppendMethod, struct{}{})
				return nil
			})
			return struct{}{}, true, true, err
		case methods.ConversationUnsubscribeMethod:
			streams.Stop(origin, "test")
		}
		return struct{}{}, true, true, nil
	})
	socket := h.dial(h.ticket(http.MethodPost, ownedTestToken, "", http.StatusOK), "", http.StatusSwitchingProtocols)
	sendOwnedRequest(t, socket, "subscribe", methods.ConversationSubscribeMethod)
	assert.Equal(t, "subscribe", readOwnedMessage(t, socket).ID)
	assert.Equal(t, methods.ConversationDidAppendMethod, readOwnedMessage(t, socket).Method)

	sendOwnedRequest(t, socket, "unsubscribe", methods.ConversationUnsubscribeMethod)
	assert.Equal(t, "unsubscribe", readOwnedMessage(t, socket).ID)
	select {
	case err := <-canceled:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("unsubscribe did not cancel the stream")
	}
}

type ownedTestServer struct {
	t      *testing.T
	server *Server
	client *http.Client
	url    string
}

func newOwnedTestServer(t *testing.T, streams *OwnedStreamRegistry, dispatch DispatchFunc) *ownedTestServer {
	t.Helper()
	s, err := NewOwnedServer(Options{
		StatePath:          filepath.Join(t.TempDir(), "remote-access.json"),
		Dispatch:           dispatch,
		Hub:                NewHub(),
		IsConcurrentMethod: func(string) bool { return true },
	}, streams, ownedTestToken, ownedTestOrigin)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.ServeOwned(ctx, 0) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			assert.Fail(t, "standalone server did not shut down")
		}
	})
	var addr net.Addr
	require.Eventually(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.listener == nil {
			return false
		}
		addr = s.listener.Addr()
		return true
	}, 3*time.Second, time.Millisecond)
	require.Equal(t, "127.0.0.1", addr.(*net.TCPAddr).IP.String())
	return &ownedTestServer{t: t, server: s, url: "http://" + addr.String(), client: &http.Client{Timeout: 3 * time.Second}}
}

func (h *ownedTestServer) ticket(method, token, origin string, wantStatus int) string {
	h.t.Helper()
	req, err := http.NewRequest(method, h.url+"/api/ws-ticket", nil)
	require.NoError(h.t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if method == http.MethodOptions {
		req.Header.Set("Access-Control-Request-Method", http.MethodPost)
		req.Header.Set("Access-Control-Request-Headers", "authorization")
	}
	resp, err := h.client.Do(req)
	require.NoError(h.t, err)
	defer resp.Body.Close()
	require.Equal(h.t, wantStatus, resp.StatusCode)
	assert.Equal(h.t, "no-store", resp.Header.Get("Cache-Control"))
	if origin == ownedTestOrigin {
		assert.Equal(h.t, origin, resp.Header.Get("Access-Control-Allow-Origin"))
		assert.Equal(h.t, http.MethodPost, resp.Header.Get("Access-Control-Allow-Methods"))
		assert.Equal(h.t, "Authorization", resp.Header.Get("Access-Control-Allow-Headers"))
	} else {
		assert.Empty(h.t, resp.Header.Get("Access-Control-Allow-Origin"))
	}
	if wantStatus != http.StatusOK {
		return ""
	}
	var body struct {
		Ticket string `json:"ticket"`
	}
	require.NoError(h.t, json.NewDecoder(resp.Body).Decode(&body))
	require.NotEmpty(h.t, body.Ticket)
	return body.Ticket
}

func (h *ownedTestServer) dial(ticket, origin string, wantStatus int) *websocket.Conn {
	h.t.Helper()
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	socket, resp, err := dialer.Dial("ws"+strings.TrimPrefix(h.url, "http")+"/api/ws?ticket="+url.QueryEscape(ticket), header)
	if socket != nil {
		h.t.Cleanup(func() { _ = socket.Close() })
	}
	require.NotNil(h.t, resp, "dial error: %v", err)
	defer resp.Body.Close()
	require.Equal(h.t, wantStatus, resp.StatusCode)
	if wantStatus == http.StatusSwitchingProtocols {
		require.NoError(h.t, err)
		require.NotNil(h.t, socket)
		require.NoError(h.t, socket.SetReadDeadline(time.Now().Add(3*time.Second)))
		require.NoError(h.t, socket.SetWriteDeadline(time.Now().Add(3*time.Second)))
	} else {
		require.ErrorIs(h.t, err, websocket.ErrBadHandshake)
	}
	return socket
}

func sendOwnedRequest(t *testing.T, socket *websocket.Conn, id, method string) {
	t.Helper()
	require.NoError(t, socket.WriteJSON(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method, "params": struct{}{},
	}))
}

type ownedWireMessage struct {
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *jsonrpc2.Error `json:"error"`
}

func readOwnedMessage(t *testing.T, socket *websocket.Conn) ownedWireMessage {
	t.Helper()
	var message ownedWireMessage
	require.NoError(t, socket.ReadJSON(&message))
	return message
}

func requireSignal(t *testing.T, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting to %s", description)
	}
}
