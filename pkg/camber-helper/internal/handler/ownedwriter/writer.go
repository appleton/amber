// Package ownedwriter elects the sidecar allowed to dispatch and recover owned
// commands for a physical navigation database. It is used only in owned mode.
package ownedwriter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
)

// Source is constructed by the authenticated ingress sidecar, outside the
// client's JSON params. Endpoint includes its connection/window generation.
type Source struct {
	Instance    string
	Endpoint    string
	Principal   string
	Workspace   string
	AgentConfig string
}

type Request struct {
	Source Source
	Method string
	Params json.RawMessage
}

func (r Request) validate() *jsonrpc2.WireError {
	if r.Source.Instance == "" || r.Source.Endpoint == "" || r.Source.Principal == "" || r.Method == "" {
		return &jsonrpc2.WireError{Code: -32602, Message: "Owned call requires a method, source instance, endpoint and principal"}
	}
	return nil
}

type Dispatch func(context.Context, Request) (json.RawMessage, error)

// Start runs under the exclusive lock with the canonical DB path. Recover
// before returning dispatch. stop must drain agent work before returning.
// A failed startup must clean up any work it started.
type Start func(path string) (dispatch Dispatch, stop func(), err error)

type Writer struct {
	ctx          context.Context
	cancel       context.CancelFunc
	mu           sync.RWMutex
	path, socket string
	identity     os.FileInfo
	lock         *os.File
	start        Start
	dispatch     Dispatch
	stop         func()
	server       *http.Server
	listener     net.Listener
	client       *http.Client
}

var ErrDeliveryUnknown = errors.New("owned writer reply lost; delivery unknown")

func deliveryUnknown() error {
	wire := &jsonrpc2.WireError{Code: -32040, Message: ErrDeliveryUnknown.Error()}
	wire.SetError(map[string]string{"reason": "DELIVERY_UNKNOWN"})
	return errors.Join(ErrDeliveryUnknown, wire)
}

// Open elects immediately. A follower can take over on the next Call after
// owner exit. No call is retried across an IPC failure.
func Open(dbPath string, start Start) (*Writer, error) {
	if start == nil || dbPath == "" {
		return nil, errors.New("missing owned writer start or database path")
	}
	path, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if _, err = os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		f, createErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if createErr == nil {
			if err = f.Close(); err != nil {
				return nil, err
			}
		} else if !errors.Is(createErr, os.ErrExist) {
			return nil, createErr
		}
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	st := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || st.Nlink != 1 {
		return nil, errors.New("owned database must be a regular file with one link for SQLite WAL")
	}
	// A short, host-wide path works across different TMPDIR values and long
	// worktree names. Validate before following any name inside this directory.
	dir := fmt.Sprintf("/tmp/camber-writer-%d", os.Geteuid())
	if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	di, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !di.IsDir() || di.Mode().Perm() != 0700 || int(di.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return nil, errors.New("insecure writer socket directory")
	}
	base := filepath.Join(dir, fmt.Sprintf("%x-%x", st.Dev, st.Ino))
	lock, err := os.OpenFile(path+".owned.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	w := &Writer{ctx: lifetime, cancel: cancel, path: path, socket: base + ".sock", lock: lock, start: start, identity: info}
	w.client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", w.socket)
	}}}
	if err = w.electLocked(); err == nil && w.dispatch == nil {
		err = w.awaitOwner()
	}
	if err != nil {
		cancel()
		lock.Close()
		return nil, err
	}
	return w, nil
}

// Path identifies the canonical SQLite WAL namespace for local readers.
func (w *Writer) Path() string { return w.path }

// A follower cannot announce readiness until recovery committed. Only the
// side-effect-free readiness probe can be retried during socket startup.
func (w *Writer) awaitOwner() error {
	ctx, cancel := context.WithTimeout(w.ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://writer/ready", nil)
		if err != nil {
			return err
		}
		resp, err := w.client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNoContent {
				return nil
			}
			return errors.New("invalid owned writer readiness response")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		if err = w.electLocked(); err != nil || w.dispatch != nil {
			return err
		}
	}
}

func (w *Writer) electLocked() error {
	if w.lock == nil {
		return os.ErrClosed
	}
	if w.dispatch != nil {
		return nil
	}
	info, err := os.Stat(w.path)
	if err != nil {
		return err
	}
	if !os.SameFile(info, w.identity) {
		return errors.New("owned database replaced during election")
	}
	if err = syscall.Flock(int(w.lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	} else if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			syscall.Flock(int(w.lock.Fd()), syscall.LOCK_UN)
		}
	}()
	if err = os.Remove(w.socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", w.socket)
	if err != nil {
		return err
	}
	dispatch, stop, err := w.start(w.path)
	if err != nil {
		ln.Close()
		return err
	}
	if dispatch == nil || stop == nil {
		ln.Close()
		if stop != nil {
			stop()
		}
		return errors.New("incomplete owned writer startup")
	}
	w.dispatch, w.stop, w.listener = dispatch, stop, ln
	w.server = &http.Server{BaseContext: func(net.Listener) context.Context { return w.ctx }, Handler: http.HandlerFunc(w.serve), ReadTimeout: 30 * time.Second, ReadHeaderTimeout: 5 * time.Second}
	go w.server.Serve(ln)
	ok = true
	return nil
}

type reply struct {
	Result json.RawMessage
	Error  *jsonrpc2.WireError
}

const maxForwardBytes = 16 << 20

func (w *Writer) serve(rw http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/ready" {
		rw.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/call" {
		http.NotFound(rw, r)
		return
	}
	var req Request
	raw, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, maxForwardBytes))
	if err != nil || json.Unmarshal(raw, &req) != nil {
		http.Error(rw, "invalid writer request", http.StatusBadRequest)
		return
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.dispatch == nil {
		http.Error(rw, "writer closed", http.StatusServiceUnavailable)
		return
	}
	if invalid := req.validate(); invalid != nil {
		json.NewEncoder(rw).Encode(reply{Error: invalid})
		return
	}
	result, err := w.dispatch(r.Context(), req)
	out := reply{Result: result}
	if err != nil && !errors.As(err, &out.Error) {
		out.Error = &jsonrpc2.WireError{Code: -32603, Message: err.Error()}
	}
	json.NewEncoder(rw).Encode(out)
}

func (w *Writer) Call(ctx context.Context, req Request) (json.RawMessage, error) {
	if err := req.validate(); err != nil {
		return nil, err
	}
	if w.ctx.Err() != nil {
		return nil, os.ErrClosed
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(w.ctx, cancel)
	defer func() { stop(); cancel() }()

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	w.mu.RLock()
	if w.dispatch == nil {
		w.mu.RUnlock()
		w.mu.Lock()
		err := w.electLocked()
		w.mu.Unlock()
		if err != nil {
			return nil, err
		}
		w.mu.RLock()
	}
	if w.lock == nil {
		w.mu.RUnlock()
		return nil, os.ErrClosed
	}
	if w.dispatch != nil {
		defer w.mu.RUnlock()
		return w.dispatch(ctx, req)
	}
	w.mu.RUnlock()
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxForwardBytes {
		return nil, errors.New("owned forwarding payload too large")
	}
	msg, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://writer/call", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	resp, err := w.client.Do(msg)
	if err != nil {
		return nil, errors.Join(deliveryUnknown(), err)
	}
	defer resp.Body.Close()
	var out reply
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxForwardBytes+1))
	if err != nil || len(body) > maxForwardBytes || resp.StatusCode != 200 || json.Unmarshal(body, &out) != nil {
		return nil, deliveryUnknown()
	}
	if out.Error != nil {
		return nil, out.Error
	}
	return out.Result, nil
}

// Close after cancelling the helper lifetime. Do not unlink the lock file:
// an already-open follower must continue to contend on the same inode.
func (w *Writer) Close() error { return w.close(nil, nil) }

// CloseForRollback checks quiescence once dispatch has stopped, drains the
// agent workers, and publishes the seals under the same election lock.
func (w *Writer) CloseForRollback(check, seal func() error) error {
	if check == nil || seal == nil {
		return errors.New("rollback requires both quiescence check and seal")
	}
	return w.close(check, seal)
}

func (w *Writer) close(check, seal func() error) error {
	w.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lock == nil {
		if seal != nil {
			return os.ErrClosed
		}
		return nil
	}
	var err error
	if w.dispatch != nil {
		w.listener.Close()
		w.server.Close()
		if check != nil {
			err = check()
		}
		w.stop()
		if seal != nil && err == nil {
			err = seal()
		}
		w.dispatch = nil
	} else if seal != nil {
		err = errors.New("rollback must be sealed on the elected writer")
	}
	err = errors.Join(err, w.lock.Close())
	w.lock = nil
	return err
}
