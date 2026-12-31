package workspacegit

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	maxMessageBytes = 64 << 10
	gitIdleTimeout  = 5 * time.Minute
	pingInterval    = 25 * time.Second
	readTimeout     = 90 * time.Second
	writeTimeout    = 30 * time.Second
)

type stream struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	socket *websocket.Conn
	input  chan []byte

	readMu   sync.Mutex
	buffered []byte
	readEOF  bool

	writeMu  sync.Mutex
	writeEOF bool

	activityMu   sync.Mutex
	lastActivity time.Time
}

func serveStream(parent context.Context, socket *websocket.Conn, idleTimeout time.Duration, run func(context.Context, io.ReadWriter) (any, error)) {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	defer socket.Close()
	closeOnCancel := context.AfterFunc(ctx, func() { _ = socket.Close() })
	defer closeOnCancel()

	s := &stream{
		ctx: ctx, cancel: cancel, socket: socket,
		input: make(chan []byte, 1), lastActivity: time.Now(),
	}
	socket.SetReadLimit(maxMessageBytes)
	_ = socket.SetReadDeadline(time.Now().Add(readTimeout))
	socket.SetPongHandler(func(string) error {
		return socket.SetReadDeadline(time.Now().Add(readTimeout))
	})
	if ctx.Err() != nil {
		return
	}
	go s.receive()
	go s.ping()
	go s.watchIdle(idleTimeout)

	result, err := run(ctx, s)
	if s.CloseWrite() != nil {
		return
	}
	if s.writeMessage(websocket.TextMessage, encodeStatus(result, err)) == nil {
		_ = socket.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(writeTimeout))
	}
}

// Read supplies Git bytes independently of the socket reader so cancellation
// can unblock Git even after the peer half-closes.
func (s *stream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()

	if err := context.Cause(s.ctx); err != nil {
		return 0, err
	}
	if s.readEOF {
		return 0, io.EOF
	}
	if len(s.buffered) == 0 {
		select {
		case <-s.ctx.Done():
			return 0, context.Cause(s.ctx)
		case data := <-s.input:
			if len(data) == 0 {
				s.readEOF = true
				return 0, io.EOF
			}
			s.buffered = data
		}
	}
	n := copy(p, s.buffered)
	s.buffered = s.buffered[n:]
	return n, nil
}

func (s *stream) Write(p []byte) (int, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if s.writeEOF {
		return 0, io.ErrClosedPipe
	}
	written := 0
	for len(p) > 0 {
		n := min(len(p), maxMessageBytes)
		if err := s.writeMessageLocked(websocket.BinaryMessage, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// CloseWrite half-closes the outbound Git stream. It is safe to call again.
func (s *stream) CloseWrite() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if s.writeEOF {
		return context.Cause(s.ctx)
	}
	s.writeEOF = true
	return s.writeMessageLocked(websocket.BinaryMessage, nil)
}

// WriteProgress is opt-in for newer clients. Text frames stay on the desktop
// side of the relay and can follow Git EOF while checkout or setup is running.
func (s *stream) WriteProgress(stage, output string) {
	for len(output) > 0 {
		// Leave room for JSON escaping even for binary terminal output.
		n := min(len(output), maxMessageBytes/8)
		for n < len(output) && n > 0 && output[n]&0xc0 == 0x80 {
			n--
		}
		if n == 0 {
			n = min(len(output), maxMessageBytes/8)
		}
		payload, _ := json.Marshal(map[string]string{"stage": stage, "output": output[:n]})
		if s.writeMessage(websocket.TextMessage, payload) != nil {
			return
		}
		s.recordActivity()
		output = output[n:]
	}
}

func (s *stream) writeMessage(kind int, payload []byte) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.writeMessageLocked(kind, payload)
}

func (s *stream) writeMessageLocked(kind int, payload []byte) error {
	if err := context.Cause(s.ctx); err != nil {
		return err
	}
	_ = s.socket.SetWriteDeadline(time.Now().Add(writeTimeout))
	err := s.socket.WriteMessage(kind, payload)
	if err != nil {
		s.cancel(err)
	} else if kind == websocket.BinaryMessage {
		s.recordActivity()
	}
	return err
}

func (s *stream) receive() {
	var eof bool
	for {
		kind, data, err := s.socket.ReadMessage()
		if err != nil {
			s.cancel(err)
			return
		}
		if kind != websocket.BinaryMessage || eof {
			s.cancel(errors.New("invalid workspace Git stream message"))
			return
		}
		eof = len(data) == 0
		_ = s.socket.SetReadDeadline(time.Now().Add(readTimeout))
		s.recordActivity()
		if !s.deliver(data) {
			return
		}
		// Keep reading after Git EOF to detect socket closure and process
		// ping/pong while the callback finishes.
	}
}

func (s *stream) deliver(data []byte) bool {
	timer := time.NewTimer(readTimeout)
	defer timer.Stop()

	select {
	case s.input <- data:
		return true
	case <-s.ctx.Done():
		return false
	case <-timer.C:
		s.cancel(errors.New("workspace Git callback stopped reading"))
		return false
	}
}

func (s *stream) ping() {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.socket.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
				s.cancel(err)
				return
			}
		}
	}
}

func (s *stream) recordActivity() {
	s.activityMu.Lock()
	s.lastActivity = time.Now()
	s.activityMu.Unlock()
}

// Git activity has its own deadline. WebSocket pong responses keep the
// connection alive but cannot keep an abandoned callback running.
func (s *stream) watchIdle(timeout time.Duration) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-timer.C:
			s.activityMu.Lock()
			remaining := time.Until(s.lastActivity.Add(timeout))
			if remaining <= 0 {
				s.cancel(errors.New("workspace Git stream idle timeout"))
			}
			s.activityMu.Unlock()
			if remaining <= 0 {
				return
			}
			timer.Reset(remaining)
		}
	}
}

func encodeStatus(result any, err error) []byte {
	if err != nil {
		body, _ := json.Marshal(struct {
			Error string `json:"error"`
		}{err.Error()})
		if len(body) <= maxMessageBytes {
			return body
		}
		return []byte(`{"error":"workspace Git stream failed"}`)
	}
	body, err := json.Marshal(struct {
		Result any `json:"result"`
	}{result})
	if err != nil || len(body) > maxMessageBytes {
		return []byte(`{"error":"invalid workspace Git stream result"}`)
	}
	return body
}
