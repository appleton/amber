package acpproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	acpsdk "github.com/coder/acp-go-sdk"
)

// SetOwnedCapture installs the synchronous stdio tap before starting any agent.
func (h *Handler) SetOwnedCapture(capture func(agent, session string, frame json.RawMessage) error) {
	h.ownedFrame = capture
}

func (h *Handler) SetOwnedSeedCapture(fn func(string, string, json.RawMessage) error) {
	h.ownedSeedFrame = fn
}

type ownedEnvelope struct {
	JSONRPC string
	ID      json.RawMessage
	Method  string
	Params  struct {
		SessionID string
		Update    json.RawMessage
	}
}

func (h *Handler) captureOwnedFrame(agent string, frame []byte) error {
	var msg ownedEnvelope
	if json.Unmarshal(frame, &msg) != nil || msg.JSONRPC != "2.0" || msg.ID != nil || msg.Method == "" || msg.Params.SessionID == "" {
		return nil
	}
	if h.observeOwnedNotification(agent, &msg, frame) {
		return nil
	}
	if g, err := h.OwnedGeneration(agent); err == nil {
		return g.capture(h, agent, msg.Params.SessionID, msg.Method, frame)
	}
	return h.ownedFrame(agent, msg.Params.SessionID, frame)
}

// observeOwnedNotification inspects original bytes before either staging or
// forwarding. It returns true for suppressed restore replay.
func (h *Handler) observeOwnedNotification(agent string, msg *ownedEnvelope, frame []byte) bool {
	var update struct {
		SessionUpdate string
		CompactionID  string
		Content       struct{ Text string }
	}
	// Routing depends only on the envelope. An unknown update shape still
	// belongs in the ledger even when its content cannot be inspected.
	_ = json.Unmarshal(msg.Params.Update, &update)
	// A separate window avoids counting the same chunk twice when the SDK
	// subsequently delivers its typed notification.
	stream := ""
	if update.Content.Text != "" {
		stream = "owned/" + update.SessionUpdate + "/" + update.CompactionID
	}
	h.observeOutputForCallerTokens(agent, msg.Params.SessionID, stream, update.Content.Text, frame, false)
	_, replay := h.ownedLoads.Load(promptSessionKey{agentServer: agent, sessionID: msg.Params.SessionID})
	return replay
}

// The SDK writes one JSON-RPC frame at a time. Signal after the complete
// prompt has reached stdin so an expected-turn cancel cannot overtake it.
type ownedPromptWriter struct {
	io.Writer
	client *acpClient
}

func (w ownedPromptWriter) Write(frame []byte) (int, error) {
	n, err := w.Writer.Write(frame)
	if err != nil || n != len(frame) || !bytes.Contains(frame, []byte(`"session/prompt"`)) {
		return n, err
	}
	var msg struct {
		Method string
		Params struct{ SessionID string }
	}
	if json.Unmarshal(frame, &msg) == nil && msg.Method == acpsdk.AgentMethodSessionPrompt {
		h := w.client.handler
		h.mu.Lock()
		if t := h.promptsInFlight[promptSessionKey{agentServer: w.client.agentServer, sessionID: msg.Params.SessionID}]; t != nil {
			close(t.promptWritten)
			key := ownedWriteKey{t.key, t.turnID}
			if notice, ok := h.ownedLoads.LoadAndDelete(key); ok {
				close(notice.(chan struct{}))
			}
		}
		h.mu.Unlock()
	}
	return n, nil
}

// WaitOwnedPromptWritten covers the interval between durable v2 admission
// and Prompt registering the proxy turn. Once registered, the writer signals
// only after the complete frame reached the same process's stdin.
func (h *Handler) WaitOwnedPromptWritten(ctx context.Context, agent, session, expected string, returned <-chan struct{}) error {
	key := promptSessionKey{agentServer: normalizeServerName(agent), sessionID: session}
	notice := make(chan struct{})
	gate := ownedWriteKey{key, expected}
	h.mu.Lock()
	turn := h.promptsInFlight[key]
	if turn != nil && turn.turnID == expected {
		notice = turn.promptWritten
	} else {
		h.ownedLoads.Store(gate, notice)
	}
	h.mu.Unlock()
	defer h.ownedLoads.CompareAndDelete(gate, notice)
	select {
	case <-notice:
		return nil
	case <-returned:
		return errors.New("target prompt has settled")
	case <-ctx.Done():
		return ctx.Err()
	}
}

type ownedWriteKey struct {
	key  promptSessionKey
	turn string
}
