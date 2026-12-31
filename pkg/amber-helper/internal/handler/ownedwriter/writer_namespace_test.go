package ownedwriter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFollowerRenegotiatesAfterOwnerReplacement(t *testing.T) {
	for _, firstLegacy := range []bool{false, true} {
		for _, nextLegacy := range []bool{false, true} {
			name := map[bool]string{false: "amber", true: "legacy"}[firstLegacy] + " to " + map[bool]string{false: "amber", true: "legacy"}[nextLegacy]
			t.Run(name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "nav.db")
				first := newNamespaceOwner(t, path, firstLegacy)
				follower, err := Open(path, func(string) (Dispatch, func(), error) {
					t.Error("follower unexpectedly became owner")
					return nil, nil, io.ErrUnexpectedEOF
				})
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, follower.Close()) })
				req := Request{Source: Source{Instance: "fixture", Endpoint: "window", Principal: "desktop"}, Method: "amber/probe", Params: json.RawMessage(`{"text":"camber/probe","_meta":{"amber/step_id":"step"}}`)}
				for range 2 {
					_, err = follower.Call(t.Context(), req)
					require.NoError(t, err)
				}
				assert.EqualValues(t, 1, first.readiness.Load(), "reuse negotiation while the owner is unchanged")
				require.NoError(t, first.writer.Close())
				next := newNamespaceOwner(t, path, nextLegacy)
				for range 2 {
					result, callErr := follower.Call(t.Context(), req)
					require.NoError(t, callErr)
					assert.JSONEq(t, `{"_meta":{"amber/step_id":"step"}}`, string(result))
				}
				assert.EqualValues(t, 1, next.readiness.Load(), "negotiate the replacement before its first operation")
				assert.EqualValues(t, 2, next.calls.Load())
				next.fail.Store(true)
				_, err = follower.Call(t.Context(), req)
				var wire *jsonrpc2.WireError
				require.ErrorAs(t, err, &wire)
				assert.EqualValues(t, -32601, wire.Code)
				assert.EqualValues(t, 3, next.requests.Load(), "never retry an operation to negotiate a namespace")
				assert.EqualValues(t, 3, next.calls.Load())
			})
		}
	}
}

func TestFollowerCancelsReplacementReadiness(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nav.db")
	first := newNamespaceOwner(t, path, false)
	follower, err := Open(path, func(string) (Dispatch, func(), error) { return nil, nil, io.ErrUnexpectedEOF })
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, follower.Close()) })
	require.NoError(t, first.writer.Close())
	next := newNamespaceOwner(t, path, true)
	next.wait.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = follower.Call(ctx, Request{Source: Source{Instance: "fixture", Endpoint: "window", Principal: "desktop"}, Method: "amber/probe"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Zero(t, next.requests.Load(), "cancelled readiness must not send an operation")
}

type namespaceOwner struct {
	writer                     *Writer
	readiness, requests, calls atomic.Int64
	fail, wait                 atomic.Bool
}

// Exercise real election credentials and sockets, with the wire behavior of
// either an older authenticated writer or the current one.
func newNamespaceOwner(t *testing.T, path string, legacy bool) *namespaceOwner {
	t.Helper()
	fixture := &namespaceOwner{}
	owner, err := Open(path, func(string) (Dispatch, func(), error) {
		return func(_ context.Context, req Request) (json.RawMessage, error) {
			fixture.calls.Add(1)
			if fixture.fail.Load() {
				return nil, &jsonrpc2.WireError{Code: -32601, Message: "operation failed after dispatch"}
			}
			return json.RawMessage(`{"_meta":{"amber/step_id":"step"}}`), nil
		}, func() {}, nil
	})
	require.NoError(t, err)
	fixture.writer = owner
	t.Cleanup(func() { require.NoError(t, owner.Close()) })
	original := owner.server.Handler
	require.NoError(t, owner.listener.Close())
	require.NoError(t, owner.server.Close())
	listener, err := net.Listen("unix", owner.socket)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(owner.socket, 0600))
	server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != owner.credential {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/ready" {
			fixture.readiness.Add(1)
			if fixture.wait.Load() {
				<-r.Context().Done()
				return
			}
			if legacy {
				w.WriteHeader(http.StatusNoContent)
			} else {
				original.ServeHTTP(w, r)
			}
			return
		}
		fixture.requests.Add(1)
		body, readErr := io.ReadAll(r.Body)
		var req Request
		if readErr != nil || json.Unmarshal(body, &req) != nil {
			http.Error(w, "invalid", http.StatusBadRequest)
			return
		}
		expected := "amber/"
		if legacy {
			expected = "camber/"
		}
		if !strings.HasPrefix(req.Method, expected) {
			_ = json.NewEncoder(w).Encode(reply{Error: &jsonrpc2.WireError{Code: -32601, Message: "wrong namespace: " + req.Method}})
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		original.ServeHTTP(w, r)
	})}
	owner.server = server
	owner.listener = listener
	go func() { _ = server.Serve(writerListener{listener}) }()
	return fixture
}
