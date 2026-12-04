package ownedwriter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/stretchr/testify/require"
)

func TestForwardSourceAndElect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nav.db")
	calls := make(chan Request, 1)
	expected := &jsonrpc2.WireError{Code: -32040, Message: "denied"}
	expected.SetError(map[string]string{"reason": "FORBIDDEN"})
	owner, err := Open(path, func(string) (Dispatch, func(), error) {
		return func(_ context.Context, r Request) (json.RawMessage, error) { calls <- r; return nil, expected }, func() {}, nil
	})
	require.NoError(t, err)
	defer owner.Close()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(path, alias))
	starts := 0
	follower, err := Open(alias, func(p string) (Dispatch, func(), error) {
		starts++
		return func(context.Context, Request) (json.RawMessage, error) { return json.RawMessage("true"), nil }, func() {}, nil
	})
	require.NoError(t, err)
	defer follower.Close()
	req := Request{Source: Source{Instance: "second", Endpoint: "window/3", Principal: "caller/parent", Workspace: "worktree", AgentConfig: "pool"}, Method: "send", Params: json.RawMessage(`{"text":"hello"}`)}
	invalid := req
	invalid.Source.Principal = ""
	_, err = follower.Call(t.Context(), invalid)
	require.Error(t, err)
	require.Empty(t, calls)
	_, err = follower.Call(t.Context(), req)
	var wire *jsonrpc2.WireError
	require.ErrorAs(t, err, &wire)
	require.Equal(t, expected, wire)
	require.Equal(t, req, <-calls)
	require.Zero(t, starts)
	require.NoError(t, owner.Close())
	result, err := follower.Call(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, "true", string(result))
	require.Equal(t, 1, starts)
}

func TestFailedRecoveryReleasesElection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nav.db")
	fault := errors.New("failed to read recovery index")
	_, err := Open(path, func(string) (Dispatch, func(), error) { return nil, nil, fault })
	require.ErrorIs(t, err, fault)
	w, err := Open(path, func(string) (Dispatch, func(), error) {
		return func(context.Context, Request) (json.RawMessage, error) { return nil, nil }, func() {}, nil
	})
	require.NoError(t, err)
	require.NotNil(t, w.dispatch)
	require.NoError(t, w.Close())
}

func TestCloseDrainsForwardedCallBeforeTakeover(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nav.db")
	entered := make(chan struct{})
	finished := make(chan struct{})
	owner, err := Open(path, func(string) (Dispatch, func(), error) {
		return func(ctx context.Context, _ Request) (json.RawMessage, error) {
			close(entered)
			<-ctx.Done()
			close(finished)
			return nil, ctx.Err()
		}, func() {}, nil
	})
	require.NoError(t, err)
	defer owner.Close()
	follower, err := Open(path, func(string) (Dispatch, func(), error) {
		select {
		case <-finished:
		default:
			return nil, nil, errors.New("started before previous dispatch exited")
		}
		return func(context.Context, Request) (json.RawMessage, error) { return json.RawMessage("true"), nil }, func() {}, nil
	})
	require.NoError(t, err)
	defer follower.Close()
	source := Source{Instance: "second", Endpoint: "primary", Principal: "desktop"}
	done := make(chan error, 1)
	go func() { _, err := follower.Call(t.Context(), Request{Method: "wait", Source: source}); done <- err }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("forwarded call failed to enter")
	}
	require.NoError(t, owner.Close())
	require.Error(t, <-done)
	v, err := follower.Call(t.Context(), Request{Method: "check", Source: source})
	require.NoError(t, err)
	require.Equal(t, "true", string(v))
}

func TestCloseWithStalledReply(t *testing.T) {
	entered := make(chan struct{})
	path := filepath.Join(t.TempDir(), "nav.db")
	owner, err := Open(path, func(string) (Dispatch, func(), error) {
		return func(context.Context, Request) (json.RawMessage, error) {
			close(entered)
			return json.RawMessage(`"` + strings.Repeat("x", 4<<20) + `"`), nil
		}, func() {}, nil
	})
	require.NoError(t, err)
	defer owner.Close()
	conn, err := net.Dial("unix", owner.socket)
	require.NoError(t, err)
	defer conn.Close()
	req, err := json.Marshal(Request{Method: "test", Source: Source{Instance: "test", Endpoint: "primary", Principal: "desktop"}})
	require.NoError(t, err)
	_, err = fmt.Fprintf(conn, "POST /call HTTP/1.1\r\nHost: writer\r\nAuthorization: %s\r\nContent-Length: %d\r\n\r\n%s", owner.credential, len(req), req)
	require.NoError(t, err)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch timed out")
	}
	closed := make(chan error, 1)
	go func() { closed <- owner.Close() }()
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown blocked on reply")
	}
}

func TestFollowerWaitsForRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nav.db")
	recovering := make(chan struct{})
	resume := make(chan struct{})
	type opened struct {
		w   *Writer
		err error
	}
	owner := make(chan opened, 1)
	go func() {
		w, err := Open(path, func(string) (Dispatch, func(), error) {
			close(recovering)
			<-resume
			return func(context.Context, Request) (json.RawMessage, error) { return nil, nil }, func() {}, nil
		})
		owner <- opened{w, err}
	}()
	<-recovering
	follower := make(chan opened, 1)
	go func() {
		w, err := Open(path, func(string) (Dispatch, func(), error) { return nil, nil, errors.New("second recovery") })
		follower <- opened{w, err}
	}()
	select {
	case <-follower:
		close(resume)
		t.Fatal("follower became ready during recovery")
	case <-time.After(50 * time.Millisecond):
	}
	close(resume)
	a := <-owner
	require.NoError(t, a.err)
	defer a.w.Close()
	b := <-follower
	require.NoError(t, b.err)
	defer b.w.Close()
	require.Equal(t, a.w.Path(), b.w.Path())
}

func TestWriterSocketRequiresElectionCredential(t *testing.T) {
	owner, err := Open(filepath.Join(t.TempDir(), "nav.db"), func(string) (Dispatch, func(), error) {
		return func(context.Context, Request) (json.RawMessage, error) { return nil, nil }, func() {}, nil
	})
	require.NoError(t, err)
	defer owner.Close()
	info, err := os.Stat(owner.socket)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), info.Mode().Perm())
	resp, err := owner.client.Get("http://writer/ready")
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, 403, resp.StatusCode)
	resp, err = owner.client.Post("http://writer/call", "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, 403, resp.StatusCode)
	require.NoError(t, owner.Close())
	require.NoDirExists(t, filepath.Dir(owner.socket))
}

func TestLiveLegacyWriterRequiresRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nav.db")
	require.NoError(t, os.WriteFile(path, nil, 0600))
	lock, err := os.OpenFile(path+".owned.lock", os.O_CREATE|os.O_RDWR, 0600)
	require.NoError(t, err)
	defer lock.Close()
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	info, err := os.Stat(path)
	require.NoError(t, err)
	st := info.Sys().(*syscall.Stat_t)
	dir := fmt.Sprintf("/tmp/camber-writer-%d", os.Geteuid())
	require.NoError(t, os.MkdirAll(dir, 0700))
	ln, err := net.Listen("unix", filepath.Join(dir, fmt.Sprintf("%x-%x.sock", st.Dev, st.Ino)))
	require.NoError(t, err)
	defer ln.Close()
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })}
	go server.Serve(ln)
	defer server.Close()
	started := time.Now()
	_, err = Open(path, func(string) (Dispatch, func(), error) { return nil, nil, errors.New("unexpected election") })
	require.ErrorContains(t, err, "older Camber")
	require.ErrorContains(t, err, path)
	require.Less(t, time.Since(started), 2*time.Second)
}

func TestLegacyFollowerGetsImmediateRestartResponse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nav.db")
	owner, err := Open(path, func(string) (Dispatch, func(), error) {
		return func(context.Context, Request) (json.RawMessage, error) {
			return nil, errors.New("legacy request reached dispatch")
		}, func() {}, nil
	})
	require.NoError(t, err)
	defer owner.Close()
	st := owner.identity.Sys().(*syscall.Stat_t)
	socket := fmt.Sprintf("/tmp/camber-writer-%d/%x-%x.sock", os.Geteuid(), st.Dev, st.Ino)
	client := http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	for _, probe := range []struct{ method, path string }{{http.MethodGet, "/ready"}, {http.MethodPost, "/call"}} {
		req, err := http.NewRequestWithContext(t.Context(), probe.method, "http://writer"+probe.path, nil)
		require.NoError(t, err)
		resp, err := client.Do(req)
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusUpgradeRequired, resp.StatusCode)
		require.Contains(t, string(body), "restart")
	}
}
