package remoteaccess

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/internal/workspacegit"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestWorkspaceGitEnrolledRoute(t *testing.T) {
	h := newWorkspaceGitHarness(t)
	token, port, err := workspacegit.Prepare(func(_ context.Context, stream io.ReadWriter) (any, error) {
		request, err := io.ReadAll(stream)
		if err != nil {
			return nil, err
		}
		if _, err := stream.Write(request); err != nil {
			return nil, err
		}
		return "complete", nil
	})
	require.NoError(t, err)
	validTicket := h.ticket(t)

	h.dial(t, "", http.Header{"X-Amber-Stream": {token}, "Cookie": {h.session.String()}}, http.StatusUnauthorized)
	h.dial(t, validTicket, http.Header{"X-Amber-Stream": {token}, "Origin": {"https://other.example"}}, http.StatusForbidden)
	h.dial(t, h.ticket(t), nil, http.StatusUnauthorized)
	h.dial(t, h.ticket(t), http.Header{"X-Amber-Stream": {"invalid"}}, http.StatusNotFound)

	ws := h.dial(t, validTicket, http.Header{"X-Amber-Stream": {token}, "Origin": {h.http.URL}}, http.StatusSwitchingProtocols)
	require.NoError(t, ws.WriteMessage(websocket.BinaryMessage, []byte("git bytes")))
	require.NoError(t, ws.WriteMessage(websocket.BinaryMessage, nil))
	kind, data, err := ws.ReadMessage()
	require.NoError(t, err)
	assert.Equal(t, websocket.BinaryMessage, kind)
	assert.Equal(t, "git bytes", string(data))
	assertWorkspaceGitResult(t, ws, `{"result":"complete"}`)

	address := fmt.Sprintf("127.0.0.1:%d", port)
	_, err = net.DialTimeout("tcp4", address, time.Second)
	require.Error(t, err, "remote claim must release the local listener")
	h.dial(t, h.ticket(t), http.Header{"X-Amber-Stream": {token}}, http.StatusNotFound)

	nextToken, nextPort, err := workspacegit.Prepare(func(context.Context, io.ReadWriter) (any, error) { return nil, nil })
	require.NoError(t, err)
	h.dial(t, validTicket, http.Header{"X-Amber-Stream": {nextToken}}, http.StatusUnauthorized)

	localURL := fmt.Sprintf("ws://127.0.0.1:%d%s", nextPort, workspacegit.Path)
	local, _, err := websocket.DefaultDialer.Dial(localURL, http.Header{"X-Amber-Stream": {nextToken}})
	require.NoError(t, err)
	defer local.Close()
	require.NoError(t, local.SetReadDeadline(time.Now().Add(3*time.Second)))
	assertWorkspaceGitResult(t, local, `{"result":null}`)
	h.dial(t, h.ticket(t), http.Header{"X-Amber-Stream": {nextToken}}, http.StatusNotFound)
}

func TestWorkspaceGitRouteRequiresEnrollmentAndTLS(t *testing.T) {
	for _, test := range []struct {
		name   string
		daemon bool
		paired bool
		scheme string
		status int
	}{
		{"desktop", false, true, "https", http.StatusNotFound},
		{"unconfigured daemon", true, false, "https", http.StatusNotFound},
		{"unencrypted daemon", true, true, "http", http.StatusForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, err := NewServer(Options{Daemon: test.daemon, StatePath: filepath.Join(t.TempDir(), "state.json")})
			require.NoError(t, err)
			if test.paired {
				require.NoError(t, server.ConfigureOwnedStreams(NewOwnedStreamRegistry(), methods.NewConversationCapability(pairedStoreID)))
			}
			request := httptest.NewRequest(http.MethodGet, test.scheme+"://host"+workspacegit.Path, nil)
			response := httptest.NewRecorder()
			server.routes("", "").ServeHTTP(response, request)
			assert.Equal(t, test.status, response.Code)
		})
	}
}

func TestWorkspaceGitRevocationAndDisable(t *testing.T) {
	for _, action := range []string{"revoke", "disable"} {
		t.Run(action, func(t *testing.T) {
			h := newWorkspaceGitHarness(t)
			started := make(chan struct{})
			stopped := make(chan error, 1)
			token, _, err := workspacegit.Prepare(func(ctx context.Context, stream io.ReadWriter) (any, error) {
				close(started)
				_, err := io.Copy(io.Discard, stream)
				stopped <- ctx.Err()
				return nil, err
			})
			require.NoError(t, err)
			unusedTicket := h.ticket(t)
			ws := h.dial(t, h.ticket(t), http.Header{"X-Amber-Stream": {token}}, http.StatusSwitchingProtocols)
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("callback did not start")
			}
			if action == "revoke" {
				require.NoError(t, h.server.RevokeDevice(h.device))
				h.dial(t, unusedTicket, http.Header{"X-Amber-Stream": {token}}, http.StatusUnauthorized)
			} else {
				require.NoError(t, h.server.Disable())
			}
			select {
			case err := <-stopped:
				require.ErrorIs(t, err, context.Canceled)
			case <-time.After(3 * time.Second):
				t.Fatal("callback stayed blocked after its server closed the session")
			}
			_, _, err = ws.ReadMessage()
			require.Error(t, err)
			require.Eventually(t, func() bool {
				h.server.mu.Lock()
				defer h.server.mu.Unlock()
				return len(h.server.closeFns) == 0
			}, time.Second, time.Millisecond)
		})
	}
}

type workspaceGitHarness struct {
	server  *Server
	http    *httptest.Server
	device  string
	session http.Cookie
}

func newWorkspaceGitHarness(t *testing.T) workspaceGitHarness {
	t.Helper()
	server, err := NewServer(Options{Daemon: true, StatePath: filepath.Join(t.TempDir(), "state.json")})
	require.NoError(t, err)
	require.NoError(t, server.ConfigureOwnedStreams(NewOwnedStreamRegistry(), methods.NewConversationCapability(pairedStoreID)))
	server.enabled = true
	code, _ := server.auth.createPairingCode()
	token, device, status := server.auth.enroll(code, "test device", "test source")
	require.Equal(t, http.StatusOK, status)
	session, _, err := server.auth.createSession(token)
	require.NoError(t, err)

	tlsServer := httptest.NewTLSServer(server.routes("", ""))
	t.Cleanup(tlsServer.Close)
	t.Cleanup(func() { require.NoError(t, server.Close()) })
	return workspaceGitHarness{
		server: server, http: tlsServer, device: device,
		session: http.Cookie{Name: SessionCookieName, Value: session},
	}
}

func (h workspaceGitHarness) ticket(t *testing.T) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, h.http.URL+"/api/ws-ticket", nil)
	require.NoError(t, err)
	req.AddCookie(&h.session)
	resp, err := h.http.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var ticket struct {
		Ticket string `json:"ticket"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&ticket))
	require.NotEmpty(t, ticket.Ticket)
	return ticket.Ticket
}

func (h workspaceGitHarness) dial(t *testing.T, ticket string, headers http.Header, status int) *websocket.Conn {
	t.Helper()
	tlsConfig := h.http.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	tlsConfig.MinVersion = tls.VersionTLS12
	dialer := websocket.Dialer{TLSClientConfig: tlsConfig, HandshakeTimeout: 3 * time.Second}
	wsURL := "wss" + strings.TrimPrefix(h.http.URL, "https") + workspacegit.Path + "?ticket=" + url.QueryEscape(ticket)
	ws, resp, err := dialer.Dial(wsURL, headers)
	if ws != nil {
		t.Cleanup(func() { _ = ws.Close() })
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(3*time.Second)))
	}
	require.NotNil(t, resp)
	defer resp.Body.Close()
	require.Equal(t, status, resp.StatusCode)
	if status == http.StatusSwitchingProtocols {
		require.NoError(t, err)
		require.NotNil(t, ws)
	} else {
		require.Error(t, err)
	}
	return ws
}

func assertWorkspaceGitResult(t *testing.T, ws *websocket.Conn, expected string) {
	t.Helper()
	kind, data, err := ws.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.BinaryMessage, kind)
	require.Empty(t, data)
	kind, data, err = ws.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, kind)
	assert.JSONEq(t, expected, string(data))
}
