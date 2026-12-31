// Package ownedwriter elects the sidecar allowed to dispatch and recover owned
// commands for a physical navigation database.
package ownedwriter

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/amber/pkg/common/identity"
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
	ctx                      context.Context
	cancel                   context.CancelFunc
	mu                       sync.RWMutex
	path, socket, credential string
	socketAlias              string
	legacyPeer               bool
	peerReady                bool
	identity                 os.FileInfo
	lock                     *os.File
	start                    Start
	dispatch                 Dispatch
	stop                     func()
	server                   *http.Server
	listener                 net.Listener
	stopLegacyRefusal        func()
	client                   *http.Client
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
	lock, err := os.OpenFile(path+".owned.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.Background())
	w := &Writer{ctx: lifetime, cancel: cancel, path: path, lock: lock, start: start, identity: info}
	li, err := lock.Stat()
	if err != nil || !li.Mode().IsRegular() || li.Mode().Perm()&0077 != 0 || int(li.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() || li.Sys().(*syscall.Stat_t).Nlink != 1 {
		cancel()
		lock.Close()
		return nil, errors.New("writer lock must be a private regular file")
	}
	if err = w.electLocked(); err == nil && w.dispatch == nil {
		err = w.awaitOwner(w.ctx)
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
func (w *Writer) awaitOwner(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		w.mu.RLock()
		if w.lock == nil {
			w.mu.RUnlock()
			return os.ErrClosed
		}
		if w.dispatch != nil || w.peerReady {
			w.mu.RUnlock()
			return nil
		}
		client, credential := w.client, w.credential
		w.mu.RUnlock()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://writer/ready", nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", credential)
		var resp *http.Response
		if client != nil {
			resp, err = client.Do(req)
		} else {
			err = os.ErrNotExist
		}
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNoContent {
				w.mu.Lock()
				if w.lock == nil {
					w.mu.Unlock()
					return os.ErrClosed
				}
				if w.client == client && w.credential == credential {
					w.legacyPeer = resp.Header.Get("X-Amber-RPC-Namespace") != "amber"
					w.peerReady = true
					w.mu.Unlock()
					return nil
				}
				w.mu.Unlock()
				continue
			}
			// A new owner may have rotated the credential during this probe.
		}
		if w.legacyOwnerRunning(ctx) {
			return fmt.Errorf("an older Amber is running with conversation store %s; quit that Amber instance and restart all instances with the same build", w.path)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		w.mu.Lock()
		err = w.electLocked()
		w.mu.Unlock()
		if err != nil {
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
		var secret [32]byte
		if _, e := w.lock.ReadAt(secret[:], 0); e == nil {
			w.setCredentialLocked(secret[:])
		}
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
	var secret [32]byte
	if _, e := w.lock.ReadAt(secret[:], 0); e == nil {
		// A crashed owner cannot unlink its socket. Only the holder of the
		// election lock retires its private directory.
		stale := w.electionSocket(secret[:])
		dir := filepath.Dir(stale)
		if info, e := os.Lstat(dir); e == nil && info.IsDir() && info.Mode().Perm() == 0700 && int(info.Sys().(*syscall.Stat_t).Uid) == os.Geteuid() {
			_ = os.Remove(stale)
			_ = os.Remove(dir)
		}
	}
	rand.Read(secret[:])
	w.setCredentialLocked(secret[:])
	dir := filepath.Dir(w.socket)
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	defer func() {
		if !ok {
			os.Remove(dir)
		}
	}()
	ln, err := net.Listen("unix", w.socket)
	if err != nil {
		return err
	}
	if err = os.Chmod(w.socket, 0600); err != nil {
		ln.Close()
		return err
	}
	_, legacySocket := w.electionPaths(secret[:])
	alias := filepath.Dir(legacySocket)
	if alias != dir {
		if err = os.Symlink(dir, alias); err != nil {
			ln.Close()
			return err
		}
		w.socketAlias = alias
		defer func() {
			if !ok {
				os.Remove(alias)
			}
		}()
	}
	if _, err = w.lock.WriteAt(secret[:], 0); err != nil {
		ln.Close()
		return err
	}
	stopLegacy := w.refuseLegacyFollowers()
	defer func() {
		if !ok && stopLegacy != nil {
			stopLegacy()
		}
	}()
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
	w.stopLegacyRefusal = stopLegacy
	w.server = &http.Server{BaseContext: func(net.Listener) context.Context { return w.ctx }, Handler: http.HandlerFunc(w.serve), ReadTimeout: 30 * time.Second, ReadHeaderTimeout: 5 * time.Second}
	go w.server.Serve(writerListener{ln})

	ok = true
	return nil
}

func (w *Writer) electionSocket(secret []byte) string {
	primary, legacy := w.electionPaths(secret)
	return identity.ExistingPath(primary, legacy)
}

func (w *Writer) electionPaths(secret []byte) (string, string) {
	stat := w.identity.Sys().(*syscall.Stat_t)
	hash := sha256.New()
	fmt.Fprintf(hash, "%x/%x/", stat.Dev, stat.Ino)
	hash.Write(secret)
	sum := hash.Sum(nil)
	path := func(prefix string) string {
		name := prefix + hex.EncodeToString(sum[:16])
		// macOS limits sockaddr_un.sun_path to 104 bytes.
		local := filepath.Join(filepath.Dir(w.path), name, "rpc")
		if len(local) < 104 {
			return local
		}
		return filepath.Join("/tmp", name, "rpc")
	}
	return path("amber-writer-"), path("camber-writer-")
}

// Bind the short socket path to this election, independently of TMPDIR.
func (w *Writer) setCredentialLocked(secret []byte) {
	credential := hex.EncodeToString(secret)
	if w.credential == credential {
		return
	}
	socket := w.electionSocket(secret)
	w.credential, w.socket = credential, socket
	w.peerReady = false
	w.client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		c, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
		if err == nil && !sameUser(c) {
			c.Close()
			return nil, errors.New("invalid writer peer")
		}
		return c, err
	}}}
}

type writerListener struct{ net.Listener }

func (l writerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if sameUser(c) {
			return c, nil
		}
		c.Close()
	}
}
func sameUser(conn net.Conn) bool {
	c, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	valid := false
	err = raw.Control(func(fd uintptr) { uid, err := peerUID(int(fd)); valid = err == nil && uid == uint32(os.Geteuid()) })
	return err == nil && valid
}

type reply struct {
	Result json.RawMessage
	Error  *jsonrpc2.WireError
}

const maxForwardBytes = 16 << 20

func (w *Writer) serve(rw http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(w.credential)) != 1 {
		http.Error(rw, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/ready" {
		rw.Header().Set("X-Amber-RPC-Namespace", "amber")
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
	legacy := strings.HasPrefix(req.Method, "camber/")
	req.Method = identity.Method(req.Method)
	req.Params = identity.JSON(req.Params)
	if invalid := req.validate(); invalid != nil {
		json.NewEncoder(rw).Encode(reply{Error: invalid})
		return
	}
	w.mu.RLock()
	if w.dispatch == nil {
		w.mu.RUnlock()
		http.Error(rw, "writer closed", http.StatusServiceUnavailable)
		return
	}
	result, err := func() (json.RawMessage, error) {
		defer w.mu.RUnlock()
		return w.dispatch(r.Context(), req)
	}()
	if legacy {
		result = identity.LegacyJSON(result)
	}
	out := reply{Result: result}
	if err != nil && !errors.As(err, &out.Error) {
		out.Error = &jsonrpc2.WireError{Code: -32603, Message: err.Error()}
	}
	json.NewEncoder(rw).Encode(out)
}

func (w *Writer) Call(ctx context.Context, req Request) (json.RawMessage, error) {
	req.Method = identity.Method(req.Method)
	req.Params = identity.JSON(req.Params)
	result, err := w.call(ctx, req)
	return identity.JSON(result), err
}

func (w *Writer) call(ctx context.Context, req Request) (json.RawMessage, error) {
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
	for w.dispatch == nil {
		w.mu.RUnlock()
		w.mu.Lock()
		err := w.electLocked()
		w.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if err = w.awaitOwner(ctx); err != nil {
			return nil, err
		}
		w.mu.RLock()
		if w.peerReady {
			break
		}
	}
	if w.lock == nil {
		w.mu.RUnlock()
		return nil, os.ErrClosed
	}
	if w.dispatch != nil {
		defer w.mu.RUnlock()
		return w.dispatch(ctx, req)
	}
	client, credential, legacy := w.client, w.credential, w.legacyPeer
	w.mu.RUnlock()
	if client == nil {
		return nil, deliveryUnknown()
	}
	if legacy {
		req.Method = identity.LegacyMethod(req.Method)
		req.Params = identity.LegacyJSON(req.Params)
	}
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
	msg.Header.Set("Authorization", credential)
	resp, err := client.Do(msg)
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
func (w *Writer) Close() error {
	w.cancel()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lock == nil {
		return nil
	}
	if w.dispatch != nil {
		if w.stopLegacyRefusal != nil {
			w.stopLegacyRefusal()
		}
		w.listener.Close()
		if w.socketAlias != "" {
			os.Remove(w.socketAlias)
		}
		os.Remove(filepath.Dir(w.socket))
		w.server.Close()
		w.stop()
		w.dispatch = nil
	}
	err := w.lock.Close()
	w.lock = nil
	return err
}
