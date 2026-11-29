package acpproxy

import (
	"bytes"
	"encoding/json"
	"io"

	acpsdk "github.com/coder/acp-go-sdk"
)

// SetOwnedCapture installs the synchronous stdio tap before starting any agent.
func (h *Handler) SetOwnedCapture(capture func(agent, session string, frame json.RawMessage) error) {
	h.ownedFrame = capture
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
		}
		h.mu.Unlock()
	}
	return n, nil
}
