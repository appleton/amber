// Package workspacegit connects a prepared Git operation to one WebSocket.
package workspacegit

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/net/netutil"
)

const (
	Path = "/api/workspace-git"

	streamHeader     = "X-Amber-Stream"
	claimTimeout     = 2 * time.Minute
	maxStreams       = 32
	localConnLimit   = 8
	handshakeTimeout = 5 * time.Second
)

var streams = newRegistry(claimTimeout, maxStreams)

// Prepare registers a callback and starts its private loopback listener. The
// token may be claimed on the returned port or on the paired remote server.
func Prepare(run func(context.Context, io.ReadWriter) (any, error)) (token string, localPort int, err error) {
	return streams.prepare(run)
}

// Serve accepts a stream claim after the caller authenticates the remote
// request and checks its origin. Canceling the request stops the Git stream.
func Serve(w http.ResponseWriter, r *http.Request) {
	streams.serve(w, r, nil)
}

type registry struct {
	ttl         time.Duration
	idleTimeout time.Duration
	slots       chan struct{}
	mu          sync.Mutex
	pending     map[string]*capability
}

type capability struct {
	run       func(context.Context, io.ReadWriter) (any, error)
	expiresAt time.Time
	listener  net.Listener
	server    *http.Server
	timer     *time.Timer
}

func newRegistry(ttl time.Duration, limit int) *registry {
	return &registry{
		ttl:         ttl,
		idleTimeout: gitIdleTimeout,
		slots:       make(chan struct{}, limit),
		pending:     make(map[string]*capability),
	}
}

func (reg *registry) prepare(run func(context.Context, io.ReadWriter) (any, error)) (string, int, error) {
	if run == nil {
		return "", 0, errors.New("workspace Git stream requires a callback")
	}
	select {
	case reg.slots <- struct{}{}:
	default:
		return "", 0, errors.New("too many workspace Git streams")
	}

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		<-reg.slots
		return "", 0, err
	}
	entry := &capability{
		run:       run,
		listener:  netutil.LimitListener(listener, localConnLimit),
		expiresAt: time.Now().Add(reg.ttl),
	}
	entry.server = &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != listener.Addr().String() || len(r.Header.Values("Origin")) != 0 {
				http.Error(w, "origin not allowed", http.StatusForbidden)
				return
			}
			reg.serve(w, r, entry)
		}),
		ReadHeaderTimeout: handshakeTimeout,
		WriteTimeout:      handshakeTimeout,
		MaxHeaderBytes:    8 << 10,
	}
	entry.server.SetKeepAlivesEnabled(false)

	reg.mu.Lock()
	token := rand.Text()
	for reg.pending[token] != nil {
		token = rand.Text()
	}
	reg.pending[token] = entry
	entry.timer = time.AfterFunc(time.Until(entry.expiresAt), func() { reg.expire(token, entry) })
	reg.mu.Unlock()

	go func() {
		_ = entry.server.Serve(entry.listener)
		reg.expire(token, entry)
	}()
	return token, listener.Addr().(*net.TCPAddr).Port, nil
}

func (reg *registry) expire(token string, entry *capability) {
	reg.mu.Lock()
	if reg.pending[token] != entry {
		reg.mu.Unlock()
		return
	}
	delete(reg.pending, token)
	entry.timer.Stop()
	reg.mu.Unlock()

	_ = entry.listener.Close()
	_ = entry.server.Close()
	<-reg.slots
}

func (reg *registry) claim(token string, local *capability) *capability {
	reg.mu.Lock()
	defer reg.mu.Unlock()

	entry := reg.pending[token]
	if entry == nil || (local != nil && local != entry) || !time.Now().Before(entry.expiresAt) {
		return nil
	}
	delete(reg.pending, token)
	entry.timer.Stop()
	return entry
}

func (reg *registry) serve(w http.ResponseWriter, r *http.Request, local *capability) {
	if r.URL.Path != Path || r.Method != http.MethodGet {
		http.NotFound(w, r)
		return
	}
	if !websocket.IsWebSocketUpgrade(r) {
		http.Error(w, "websocket upgrade required", http.StatusBadRequest)
		return
	}
	tokens := r.Header.Values(streamHeader)
	legacy := r.Header.Values("X-Camber-Stream")
	if len(tokens) == 0 {
		tokens = legacy
	} else if len(legacy) > 0 && (len(tokens) != 1 || len(legacy) != 1 || tokens[0] != legacy[0]) {
		http.Error(w, "ambiguous stream capability", http.StatusUnauthorized)
		return
	}
	if len(tokens) != 1 || tokens[0] == "" {
		http.Error(w, "workspace Git stream capability required", http.StatusUnauthorized)
		return
	}
	if r.Context().Err() != nil {
		http.Error(w, "workspace Git stream unavailable", http.StatusServiceUnavailable)
		return
	}
	entry := reg.claim(tokens[0], local)
	if entry == nil {
		http.Error(w, "workspace Git stream unavailable", http.StatusNotFound)
		return
	}
	defer func() { <-reg.slots }()

	// Stop accepting new connections immediately. Close other accepted HTTP
	// connections once this request has had a chance to hijack its socket.
	_ = entry.listener.Close()
	upgrader := websocket.Upgrader{
		HandshakeTimeout: handshakeTimeout,
		// Local and remote callers check their respective origin policy.
		CheckOrigin: func(*http.Request) bool { return true },
	}
	socket, err := upgrader.Upgrade(w, r, nil)
	_ = entry.server.Close()
	if err != nil {
		return
	}
	serveStream(r.Context(), socket, reg.idleTimeout, entry.run)
}
