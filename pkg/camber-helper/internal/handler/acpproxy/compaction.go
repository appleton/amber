package acpproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/appleton/camber/pkg/acp"
	acpsdk "github.com/coder/acp-go-sdk"
)

// The pinned SDK predates standard compaction. Adapt those frames at the SDK
// boundary so they still pass through its ordered notification queue and load
// barrier. The helper forwards the original ACP method and payload to clients.
const compactionTransportMethod = "_camber/standard_compaction"

type standardCompactionNotification struct {
	SessionID string `json:"sessionId"`
	Update    struct {
		Kind    string                `json:"sessionUpdate"`
		ID      string                `json:"compactionId"`
		Status  *string               `json:"status"`
		Content *acpsdk.ContentBlock  `json:"content"`
		Summary []acpsdk.ContentBlock `json:"summary"`
		Error   *string               `json:"error"`
	} `json:"update"`
}

type compactionInitializeWriter struct{ io.Writer }

func (w compactionInitializeWriter) Write(frame []byte) (int, error) {
	if !bytes.Contains(frame, []byte(`"initialize"`)) {
		return w.Writer.Write(frame)
	}
	// The SDK writes a complete, compact JSON-RPC frame in one Write. Decode
	// only initialize requests and retain all existing capability fields.
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(frame, &envelope); err != nil || string(envelope["method"]) != `"initialize"` {
		return w.Writer.Write(frame)
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(envelope["params"], &params); err != nil {
		return 0, err
	}
	capabilities := make(map[string]json.RawMessage)
	if raw := params["clientCapabilities"]; raw != nil && string(raw) != "null" {
		if err := json.Unmarshal(raw, &capabilities); err != nil {
			return 0, err
		}
	}
	session := make(map[string]json.RawMessage)
	if raw := capabilities["session"]; raw != nil && string(raw) != "null" {
		if err := json.Unmarshal(raw, &session); err != nil {
			return 0, err
		}
	}
	session["compaction"] = json.RawMessage(`{}`)
	capabilities["session"], _ = json.Marshal(session)
	params["clientCapabilities"], _ = json.Marshal(capabilities)
	envelope["params"], _ = json.Marshal(params)
	updated, err := json.Marshal(envelope)
	if err != nil {
		return 0, err
	}
	if _, err := w.Writer.Write(append(updated, '\n')); err != nil {
		return 0, err
	}
	return len(frame), nil
}

type compactionNotificationReader struct {
	capture func([]byte) error
	input   *bufio.Reader
	pending bytes.Reader
	err     error
}

func (r *compactionNotificationReader) Read(buf []byte) (int, error) {
	if r.pending.Len() == 0 {
		if r.err != nil {
			return 0, r.err
		}
		frame, err := r.input.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			prefix := bytes.Clone(frame)
			frame, err = r.input.ReadBytes('\n')
			frame = append(prefix, frame...)
		}
		r.err = err
		if len(frame) == 0 {
			return 0, err
		}
		if r.capture != nil {
			if err := r.capture(frame); err != nil {
				r.err = err
				return 0, err
			}
		}
		r.pending.Reset(rewriteCompactionNotification(frame))
	}
	return r.pending.Read(buf)
}

func rewriteCompactionNotification(frame []byte) []byte {
	if !bytes.Contains(frame, []byte(`"compaction_update"`)) &&
		!bytes.Contains(frame, []byte(`"compaction_summary_chunk"`)) {
		return frame
	}
	var message struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
		Params struct {
			Update struct {
				Kind string `json:"sessionUpdate"`
			} `json:"update"`
		} `json:"params"`
	}
	if err := json.Unmarshal(frame, &message); err != nil ||
		message.Method != acpsdk.ClientMethodSessionUpdate || len(message.ID) != 0 {
		return frame
	}
	switch message.Params.Update.Kind {
	case "compaction_update", "compaction_summary_chunk":
		var envelope map[string]json.RawMessage
		if err := json.Unmarshal(frame, &envelope); err != nil {
			return frame
		}
		envelope["method"] = json.RawMessage(`"` + compactionTransportMethod + `"`)
		updated, err := json.Marshal(envelope)
		if err == nil {
			return append(updated, '\n')
		}
	}
	return frame
}

func (c *acpClient) enqueueStandardCompaction(params json.RawMessage) error {
	var notification standardCompactionNotification
	if err := json.Unmarshal(params, &notification); err != nil {
		return fmt.Errorf("acpproxy: decode compaction notification: %w", err)
	}
	if notification.SessionID == "" || notification.Update.ID == "" {
		return fmt.Errorf("acpproxy: compaction notification requires sessionId and compactionId")
	}
	update := notification.Update
	var streamText string
	switch update.Kind {
	case "compaction_update":
		if update.Status == nil {
			return fmt.Errorf("acpproxy: compaction update requires status")
		}
	case "compaction_summary_chunk":
		if update.Content == nil {
			return fmt.Errorf("acpproxy: compaction summary chunk requires content")
		}
		if update.Content.Text != nil {
			streamText = update.Content.Text.Text
		}
	default:
		return fmt.Errorf("acpproxy: invalid compaction notification kind")
	}
	if c.handler != nil {
		streamKind := ""
		if streamText != "" {
			streamKind = "compaction:" + update.ID
		}
		c.handler.observeOutputForCallerTokens(c.agentServer, notification.SessionID, streamKind, streamText, params, false)
	}
	c.asyncNotifications.enqueue(func(ctx context.Context, method string, payload any) {
		c.routeSessionEvent(ctx, method, notification.SessionID, payload)
	}, acpsdk.ClientMethodSessionUpdate, params)
	return nil
}

// stdoutForACP keeps the legacy auth sniffer for off and standalone. V2
// delivers ephemeral auth progress from its generation-scoped reader.
func (c *acpClient) stdoutForACP(stdout io.Reader) io.Reader {
	if c.approvalStore().InteractionsEnabled() {
		return stdout
	}
	reader, writer := io.Pipe()
	go scanForAuthUpdates(c.agentServer, reader, c.notify)
	return io.TeeReader(stdout, writer)
}

// interactionReplayIO installs the v2 extension policy before replay staging and
// before the SDK rewrites standard compaction. Both storage routes consume the
// same raw frame, without injecting a session ID into legacy pool compaction.
func (c *acpClient) interactionReplayIO(cache *sessionConfigurationCache, input *bufio.Reader, writer io.Writer) (*ownedReplayTransport, io.Reader, io.Writer) {
	h, agent := c.handler, c.agentServer
	t, reader, out := h.ownedReplayIO(agent, cache, input, writer)
	if !h.approvals.InteractionsEnabled() {
		return t, reader, out
	}
	capture := reader.(*ownedCaptureReader)
	forward := capture.accept
	capture.accept = func(frame []byte) (bool, error) {
		var msg struct {
			JSONRPC, Method string
			ID              json.RawMessage
			Params          struct{ SessionID string }
		}
		if json.Unmarshal(frame, &msg) != nil || msg.JSONRPC != "2.0" || msg.ID != nil {
			return forward(frame)
		}
		switch msg.Method {
		case authenticateUpdateMethod, acp.ExtensionMethodShowMessage, "elicitation/complete":
			g := t.generation
			g.mu.Lock()
			defer g.mu.Unlock()
			cache.mu.Lock()
			defer cache.mu.Unlock()
			if !g.currentLocked() {
				return false, errors.New("owned agent generation has exited")
			}
			if msg.Method == authenticateUpdateMethod {
				if cache.authProgress != nil {
					var message struct{ Params json.RawMessage }
					if json.Unmarshal(frame, &message) == nil && len(message.Params) > 0 {
						cache.authProgress(message.Params)
					}
					return false, nil
				}
				var notification struct{ Params map[string]any }
				if json.Unmarshal(frame, &notification) == nil {
					if notification.Params == nil {
						notification.Params = map[string]any{}
					}
					c.asyncNotifications.enqueue(c.notify, msg.Method, notification.Params)
				}
				return false, nil
			}
			// The SDK handles host notices and URL completion live.
			return true, nil
		case acp.ExtensionMethodElicitation, "elicitation/create", "session/request_permission":
			// Malformed notification in place of a request has no waiter.
			return false, nil
		case acp.ExtensionMethodCompactionUpdate:
			if msg.Params.SessionID != "" {
				return forward(frame)
			}
			session := h.uniquePromptSession(agent)
			if session == "" || t.active.Load() != 0 {
				return false, nil
			}
			g := t.generation
			g.mu.Lock()
			defer g.mu.Unlock()
			cache.mu.Lock()
			defer cache.mu.Unlock()
			if !g.currentLocked() || g.seeding || g.owners[session] == "" {
				return false, nil
			}
			var route ownedEnvelope
			route.Method = msg.Method
			route.Params.SessionID = session
			if h.observeOwnedNotification(agent, &route, frame) {
				return false, nil
			}
			return false, g.capture(h, agent, session, msg.Method, frame)
		default:
			return forward(frame)
		}
	}
	return t, reader, out
}

func (h *Handler) uniquePromptSession(agent string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var session string
	for k := range h.promptsInFlight {
		if k.agentServer != agent {
			continue
		}
		if session != "" {
			return ""
		}
		session = k.sessionID
	}
	return session
}
