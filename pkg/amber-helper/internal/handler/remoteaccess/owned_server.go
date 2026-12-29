package remoteaccess

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
	"github.com/sourcegraph/jsonrpc2"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
)

const ownedDeviceID = "standalone"

// ConfigureOwnedStreams enables the v2 transport for paired devices. Call
// during helper initialization, before starting the paired listener.
func (s *Server) ConfigureOwnedStreams(streams *OwnedStreamRegistry, capability methods.ConversationCapability) error {
	if streams == nil || !capability.SupportsVersion(methods.ConversationProtocolVersion) || capability.StoreID == "" {
		return errors.New("remoteaccess: paired owned transport requires a registry and v2 store capability")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enabled || s.owned != nil || s.pairedOwned != nil {
		return errors.New("remoteaccess: paired owned transport must be configured once before serving")
	}
	s.pairedOwned = &pairedOwnedTransport{streams: streams, capability: capability}
	return nil
}

func (s *Server) pairedOwnedTransport() *pairedOwnedTransport {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pairedOwned
}

func NewOwnedServer(opts Options, streams *OwnedStreamRegistry, token, webOrigin string) (*Server, error) {
	if streams == nil {
		return nil, errors.New("remoteaccess: standalone server requires a stream registry")
	}
	s, err := NewServer(opts)
	if err != nil {
		return nil, err
	}
	s.owned = &ownedTransport{
		streams: streams, tokenHash: sha256.Sum256([]byte(token)), webOrigin: webOrigin,
	}
	return s, nil
}

// ServeOwned runs the loopback-only standalone surface until ctx is canceled.
func (s *Server) ServeOwned(ctx context.Context, port int) error {
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return err
	}
	httpServer := &http.Server{
		Handler:           s.ownedRoutes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	s.mu.Lock()
	s.listener = listener
	s.httpServer = httpServer
	s.enabled = true
	s.mu.Unlock()

	done := make(chan error, 1)
	go func() { done <- httpServer.Serve(listener) }()
	slog.Info("remoteaccess: serving owned conversations", "addr", listener.Addr().String())

	var serveErr error
	select {
	case <-ctx.Done():
		err = s.Disable()
		serveErr = <-done
	case serveErr = <-done:
		err = s.Disable()
	}
	s.owned.connections.Wait()
	if !errors.Is(serveErr, http.ErrServerClosed) {
		return errors.Join(serveErr, err)
	}
	return err
}

func (s *Server) ownedRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/ws-ticket", s.handleOwnedTicket)
	mux.HandleFunc("OPTIONS /api/ws-ticket", s.handleOwnedTicket)
	mux.HandleFunc("GET /api/ws", s.handleOwnedWS)
	return mux
}

func (s *Server) handleOwnedTicket(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "Origin")
	if !s.owned.allowsOrigin(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", http.MethodPost)
		w.Header().Set("Access-Control-Allow-Headers", "Authorization")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	fields := strings.Fields(r.Header.Get("Authorization"))
	if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") {
		hash := sha256.Sum256([]byte(fields[1]))
		if subtle.ConstantTimeCompare(hash[:], s.owned.tokenHash[:]) == 1 {
			writeJSON(w, http.StatusOK, map[string]string{"ticket": s.auth.createWSTicket(ownedDeviceID), "rpcNamespace": "amber"})
			return
		}
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	http.Error(w, "authentication required", http.StatusUnauthorized)
}

func (s *Server) handleOwnedWS(w http.ResponseWriter, r *http.Request) {
	if !s.owned.allowsOrigin(r) {
		http.Error(w, "origin not allowed", http.StatusForbidden)
		return
	}
	deviceID, ok := s.auth.redeemWSTicket(r.URL.Query().Get("ticket"))
	if !ok || deviceID != ownedDeviceID {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: s.owned.allowsOrigin, HandshakeTimeout: wsWriteTimeout}
	socket, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	s.serveConn(socket, deviceID, s.owned.streams)
}

func ownedMethodAllowed(method string) bool {
	switch method {
	case methods.ConversationListMethod, methods.ConversationSubscribeMethod, methods.ConversationUnsubscribeMethod,
		methods.ConversationSendMethod, methods.ConversationCancelMethod, methods.ConversationRespondMethod:
		return true
	default:
		return false
	}
}

type pairedOwnedTransport struct {
	streams    *OwnedStreamRegistry
	capability methods.ConversationCapability
}

type ownedTransport struct {
	streams     *OwnedStreamRegistry
	tokenHash   [sha256.Size]byte
	webOrigin   string
	connections sync.WaitGroup
}

func (o *ownedTransport) allowsOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	return len(origins) == 0 || (len(origins) == 1 && o.webOrigin != "" && origins[0] == o.webOrigin)
}

type ownedSocketStream struct {
	legacy atomic.Bool
	*websocket.Conn
	writeMu         sync.Mutex
	batchMu         sync.Mutex
	batches         map[string]*pendingBatch
	batchSlots      chan struct{}
	admittedBatches chan struct{}
	payloadReplies  atomic.Int32
	ackIdle         time.Duration
}

func (s *ownedSocketStream) ReadObject(v any) error {
	kind, data, err := s.ReadMessage()
	if err != nil {
		return err
	}
	if kind != websocket.TextMessage {
		return errors.New("expected a WebSocket text message")
	}
	var envelope struct{ Method string }
	if json.Unmarshal(data, &envelope) == nil && strings.HasPrefix(envelope.Method, "camber/") {
		s.legacy.Store(true)
	}
	return json.Unmarshal(identity.JSON(data), v)
}

// jsonrpc2 already decoded the envelope and distinguished requests from replies.
func (s *ownedSocketStream) receiveReply(_ *jsonrpc2.Request, response *jsonrpc2.Response) {
	if response == nil || !strings.HasPrefix(response.ID.Str, "batch:") {
		return
	}
	s.batchMu.Lock()
	defer s.batchMu.Unlock()
	if batch := s.batches[response.ID.Str]; batch != nil {
		select {
		case batch.reply <- response:
		default:
		}
	}
}

type socketRPCLogger struct{}

func (socketRPCLogger) Printf(format string, args ...any) {
	// Our separately tracked batch replies are unknown to jsonrpc2's call table.
	if len(args) == 1 {
		if id, ok := args[0].(jsonrpc2.ID); ok && strings.HasPrefix(id.Str, "batch:") {
			return
		}
	}
	log.Printf(format, args...)
}

func (s *ownedSocketStream) WriteObject(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	timeout := wsWriteTimeout
	// A successful payload read can spend its transfer allowance in the socket
	// write itself, including when a fast producer has filled the TCP buffer.
	if s.payloadReplies.Load() > 0 {
		timeout = payloadReadGrace
	}
	if err := s.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	return s.WriteJSON(identity.ForPeer(v, s.legacy.Load()))
}
