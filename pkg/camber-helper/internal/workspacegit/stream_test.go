package workspacegit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStreamProgressAfterGitEOF(t *testing.T) {
	output := strings.Repeat("progress…\x1b[0m\r", 4000)
	token, port, err := Prepare(func(_ context.Context, wire io.ReadWriter) (any, error) {
		s := wire.(*stream)
		if err := s.CloseWrite(); err != nil {
			return nil, err
		}
		s.WriteProgress("setup", output)
		return "done", nil
	})
	require.NoError(t, err)
	socket := dialStream(t, loopbackURL(port), token)
	readStreamEOF(t, socket)
	var got strings.Builder
	for got.Len() < len(output) {
		kind, data := readStreamMessage(t, socket)
		require.Equal(t, websocket.TextMessage, kind)
		require.LessOrEqual(t, len(data), maxMessageBytes)
		var update struct{ Stage, Output string }
		require.NoError(t, json.Unmarshal(data, &update))
		require.Equal(t, "setup", update.Stage)
		require.NotEmpty(t, update.Output)
		got.WriteString(update.Output)
	}
	assert.Equal(t, output, got.String())
	_, status := readStreamMessage(t, socket)
	assert.JSONEq(t, `{"result":"done"}`, string(status))
}

func TestStreamHalfCloseAndResult(t *testing.T) {
	payload := bytes.Repeat([]byte{0, 127, 255}, maxMessageBytes)
	token, port, err := Prepare(func(_ context.Context, wire io.ReadWriter) (any, error) {
		request := make([]byte, 4)
		if _, err := io.ReadFull(wire, request); err != nil {
			return nil, err
		}
		if _, err := wire.Write(payload); err != nil {
			return nil, err
		}
		half := wire.(interface{ CloseWrite() error })
		for range 2 {
			if err := half.CloseWrite(); err != nil {
				return nil, err
			}
		}
		if _, err := wire.Write([]byte("late")); !errors.Is(err, io.ErrClosedPipe) {
			return nil, fmt.Errorf("write after EOF: %v", err)
		}
		trailer, err := io.ReadAll(wire)
		if err != nil {
			return nil, err
		}
		return struct {
			Received string `json:"received"`
		}{string(request) + string(trailer)}, nil
	})
	require.NoError(t, err)

	socket := dialStream(t, loopbackURL(port), token)
	require.NoError(t, socket.WriteMessage(websocket.BinaryMessage, []byte("gi")))
	require.NoError(t, socket.WriteMessage(websocket.BinaryMessage, []byte("t ")))
	var received []byte
	for range 3 {
		kind, data := readStreamMessage(t, socket)
		require.Equal(t, websocket.BinaryMessage, kind)
		require.Len(t, data, maxMessageBytes)
		received = append(received, data...)
	}
	assert.True(t, bytes.Equal(payload, received))
	readStreamEOF(t, socket)
	require.NoError(t, socket.WriteMessage(websocket.BinaryMessage, []byte("request")))
	require.NoError(t, socket.WriteMessage(websocket.BinaryMessage, nil))
	kind, data := readStreamMessage(t, socket)
	require.Equal(t, websocket.TextMessage, kind)
	assert.JSONEq(t, `{"result":{"received":"git request"}}`, string(data))
	_, err = net.DialTimeout("tcp4", socket.UnderlyingConn().RemoteAddr().String(), time.Second)
	require.Error(t, err, "the loopback listener must close on claim")
}

func TestLocalClaimChecks(t *testing.T) {
	first, firstPort, err := Prepare(successfulCallback)
	require.NoError(t, err)
	second, secondPort, err := Prepare(successfulCallback)
	require.NoError(t, err)
	assert.NotEqual(t, first, second)

	checks := []struct {
		url    string
		header http.Header
		status int
	}{
		{loopbackURL(firstPort), nil, http.StatusUnauthorized},
		{loopbackURL(firstPort) + "?token=" + first, nil, http.StatusUnauthorized},
		{loopbackURL(firstPort), http.Header{streamHeader: {first, second}}, http.StatusUnauthorized},
		{loopbackURL(firstPort), http.Header{streamHeader: {second}}, http.StatusNotFound},
		{loopbackURL(firstPort), http.Header{streamHeader: {first}, "Origin": {"null"}}, http.StatusForbidden},
		{loopbackURL(firstPort), http.Header{streamHeader: {first}, "Origin": {""}}, http.StatusForbidden},
		{loopbackURL(firstPort), http.Header{streamHeader: {first}, "Host": {"other.example"}}, http.StatusForbidden},
		{loopbackURL(firstPort) + "/other", http.Header{streamHeader: {first}}, http.StatusNotFound},
	}
	for _, check := range checks {
		_, response, err := websocket.DefaultDialer.Dial(check.url, check.header)
		require.Error(t, err)
		require.NotNil(t, response)
		require.NoError(t, response.Body.Close())
		assert.Equal(t, check.status, response.StatusCode)
	}
	for _, socket := range []*websocket.Conn{dialStream(t, loopbackURL(firstPort), first), dialStream(t, loopbackURL(secondPort), second)} {
		readStreamEOF(t, socket)
		kind, data := readStreamMessage(t, socket)
		require.Equal(t, websocket.TextMessage, kind)
		assert.JSONEq(t, `{"result":{}}`, string(data))
	}
}

func TestClaimExpiryAndCapacity(t *testing.T) {
	reg := newRegistry(100*time.Millisecond, 1)
	token, port, err := reg.prepare(successfulCallback)
	require.NoError(t, err)
	_, _, err = reg.prepare(successfulCallback)
	require.ErrorContains(t, err, "too many")
	require.Eventually(t, func() bool { return len(reg.slots) == 0 }, 2*time.Second, time.Millisecond)
	assert.Nil(t, reg.claim(token, nil))
	_, err = net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	require.Error(t, err)

	replacement, port, err := reg.prepare(successfulCallback)
	require.NoError(t, err)
	readStreamEOF(t, dialStream(t, loopbackURL(port), replacement))
}

func TestClaimRaceAcrossRoutes(t *testing.T) {
	reg := newRegistry(claimTimeout, 1)
	called := make(chan struct{}, 2)
	token, port, err := reg.prepare(func(_ context.Context, wire io.ReadWriter) (any, error) {
		called <- struct{}{}
		_, err := io.Copy(io.Discard, wire)
		return struct{}{}, err
	})
	require.NoError(t, err)
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reg.serve(w, r, nil)
	}))
	defer remote.Close()

	remoteURL := "ws" + strings.TrimPrefix(remote.URL, "http") + Path
	start := make(chan struct{})
	outcomes := make(chan *websocket.Conn, 2)
	for _, url := range []string{loopbackURL(port), remoteURL} {
		go func(url string) {
			<-start
			socket, response, _ := websocket.DefaultDialer.Dial(url, http.Header{streamHeader: {token}})
			if socket == nil && response != nil {
				response.Body.Close()
			}
			outcomes <- socket
		}(url)
	}
	close(start)
	first, second := <-outcomes, <-outcomes
	if first == nil {
		first, second = second, first
	}
	require.NotNil(t, first)
	defer first.Close()
	require.Nil(t, second)
	<-called
	_, _, err = reg.prepare(successfulCallback)
	require.ErrorContains(t, err, "too many", "active streams count against capacity")

	_, response, err := websocket.DefaultDialer.Dial(remoteURL, http.Header{streamHeader: {token}})
	require.Error(t, err)
	require.NotNil(t, response)
	require.NoError(t, response.Body.Close())
	assert.Equal(t, http.StatusNotFound, response.StatusCode)

	require.NoError(t, first.WriteMessage(websocket.BinaryMessage, nil))
	require.NoError(t, first.SetReadDeadline(time.Now().Add(3*time.Second)))
	readStreamEOF(t, first)
	kind, _ := readStreamMessage(t, first)
	require.Equal(t, websocket.TextMessage, kind)
	require.Eventually(t, func() bool { return len(reg.slots) == 0 }, 2*time.Second, time.Millisecond)
	assert.Empty(t, called)
}

func TestDisconnectCancelsCallback(t *testing.T) {
	for _, afterEOF := range []bool{false, true} {
		t.Run(fmt.Sprint("after EOF ", afterEOF), func(t *testing.T) {
			reg := newRegistry(claimTimeout, 1)
			ready := make(chan struct{})
			stopped := make(chan error, 1)
			token, port, err := reg.prepare(func(ctx context.Context, wire io.ReadWriter) (any, error) {
				if afterEOF {
					_, err := io.Copy(io.Discard, wire)
					if err != nil {
						stopped <- err
						return nil, err
					}
					close(ready)
					<-ctx.Done()
					stopped <- ctx.Err()
					return nil, ctx.Err()
				}
				close(ready)
				_, err := wire.Read(make([]byte, 1))
				stopped <- err
				return nil, err
			})
			require.NoError(t, err)
			socket := dialStream(t, loopbackURL(port), token)
			if afterEOF {
				require.NoError(t, socket.WriteMessage(websocket.BinaryMessage, nil))
			}
			select {
			case <-ready:
			case <-time.After(3 * time.Second):
				t.Fatal("callback did not reach the read")
			}
			require.NoError(t, socket.UnderlyingConn().Close())
			select {
			case err := <-stopped:
				require.Error(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("callback stayed blocked after disconnect")
			}
			require.Eventually(t, func() bool { return len(reg.slots) == 0 }, 2*time.Second, time.Millisecond)
		})
	}
}

func TestInvalidClientMessagesCancelStream(t *testing.T) {
	for _, message := range []struct {
		name     string
		kind     int
		data     []byte
		afterEOF bool
	}{
		{name: "text", kind: websocket.TextMessage, data: []byte("invalid")},
		{name: "oversize", kind: websocket.BinaryMessage, data: make([]byte, maxMessageBytes+1)},
		{name: "after EOF", kind: websocket.BinaryMessage, data: []byte("invalid"), afterEOF: true},
	} {
		t.Run(message.name, func(t *testing.T) {
			stopped := make(chan struct{})
			token, port, err := Prepare(func(ctx context.Context, _ io.ReadWriter) (any, error) {
				<-ctx.Done()
				close(stopped)
				return nil, ctx.Err()
			})
			require.NoError(t, err)
			socket := dialStream(t, loopbackURL(port), token)
			if message.afterEOF {
				require.NoError(t, socket.WriteMessage(websocket.BinaryMessage, nil))
			}
			require.NoError(t, socket.WriteMessage(message.kind, message.data))
			select {
			case <-stopped:
			case <-time.After(3 * time.Second):
				t.Fatal("invalid client message did not cancel the callback")
			}
		})
	}
}

func TestGitActivityExtendsIdleDeadline(t *testing.T) {
	reg := newRegistry(claimTimeout, 1)
	reg.idleTimeout = 300 * time.Millisecond
	stopped := make(chan error, 1)
	token, port, err := reg.prepare(func(ctx context.Context, wire io.ReadWriter) (any, error) {
		_, err := io.Copy(io.Discard, wire)
		stopped <- context.Cause(ctx)
		return nil, err
	})
	require.NoError(t, err)
	socket := dialStream(t, loopbackURL(port), token)

	ticker := time.NewTicker(30 * time.Millisecond)
	defer ticker.Stop()
	// Keep the callback alive with Git data longer than one idle window.
	for range 15 {
		select {
		case err := <-stopped:
			t.Fatalf("active stream stopped: %v", err)
		case <-ticker.C:
			require.NoError(t, socket.WriteMessage(websocket.BinaryMessage, []byte("git")))
		}
	}

	// Peer pongs alone must not keep an abandoned callback alive.
	deadline := time.After(3 * time.Second)
	for {
		select {
		case err := <-stopped:
			require.ErrorContains(t, err, "idle timeout")
			return
		case <-ticker.C:
			_ = socket.WriteControl(websocket.PongMessage, nil, time.Now().Add(time.Second))
		case <-deadline:
			t.Fatal("pong-only peer kept the callback alive")
		}
	}
}

func TestStreamErrorStatus(t *testing.T) {
	token, port, err := Prepare(func(context.Context, io.ReadWriter) (any, error) {
		return nil, errors.New("Git failed")
	})
	require.NoError(t, err)
	socket := dialStream(t, loopbackURL(port), token)
	readStreamEOF(t, socket)
	kind, data := readStreamMessage(t, socket)
	require.Equal(t, websocket.TextMessage, kind)
	assert.JSONEq(t, `{"error":"Git failed"}`, string(data))
}

func successfulCallback(context.Context, io.ReadWriter) (any, error) {
	return struct{}{}, nil
}

func loopbackURL(port int) string {
	return fmt.Sprintf("ws://127.0.0.1:%d%s", port, Path)
}

func dialStream(t *testing.T, url, token string) *websocket.Conn {
	t.Helper()
	socket, _, err := websocket.DefaultDialer.Dial(url, http.Header{streamHeader: {token}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = socket.Close() })
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(3*time.Second)))
	return socket
}

func readStreamEOF(t *testing.T, socket *websocket.Conn) {
	t.Helper()
	kind, data := readStreamMessage(t, socket)
	require.Equal(t, websocket.BinaryMessage, kind)
	require.Empty(t, data)
}

func readStreamMessage(t *testing.T, socket *websocket.Conn) (int, []byte) {
	t.Helper()
	kind, data, err := socket.ReadMessage()
	require.NoError(t, err)
	return kind, data
}
