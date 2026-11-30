package acpproxy

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	acpsdk "github.com/coder/acp-go-sdk"
)

// Each instance belongs to one pair of process pipes. The SDK may deliver its
// reply to the caller after stdout has already started reading the next frame.
type ownedReplayTransport struct {
	generation *OwnedCaptureGeneration
	mu         sync.Mutex                        // admission of probes vs loads
	seed       atomic.Pointer[ownedPendingProbe] // generation-scoped session/new stdout barrier
	newID      string                            // session/new has no known session ID before this reply
	probe      *ownedPendingProbe
	probeIDs   sync.Map // process-local IDs, retired on close
	active     atomic.Int64
	hasProbes  atomic.Bool
	sessions   sync.Map // session ID -> *ownedReplayAttempt
	requests   sync.Map // outgoing JSON-RPC ID -> *ownedReplayAttempt
}

type ownedReplayAttempt struct {
	sanitizer         *OwnedSanitizer
	tails             map[string]string
	config            sessionConfigurationCache // provisional until publication
	session, method   string
	title             string
	done              chan struct{}
	mu                sync.Mutex
	id                string
	replied, finished bool
	stage             func(json.RawMessage) error
	err               error
}

func (h *Handler) ownedReplayIO(agent string, cache *sessionConfigurationCache, input *bufio.Reader, writer io.Writer) (*ownedReplayTransport, io.Reader, io.Writer) {
	reader := h.ownedProcessReader(agent, cache, input).(*ownedCaptureReader)
	generation, _ := h.OwnedGeneration(agent)
	t := &ownedReplayTransport{generation: generation}
	generation.mu.Lock()
	generation.seedTransport = true
	generation.mu.Unlock()
	reader.transport = t
	forward := reader.accept
	reader.accept = func(frame []byte) (bool, error) {
		if generation.debug != nil {
			generation.debug.Record(agent, generation.id, "incoming", "", frame)
		}
		if t.active.Load() == 0 && !t.hasProbes.Load() {
			return forward(frame)
		}
		// The ordinary reader checks this before live capture. Replay and
		// probe frames can be consumed here without reaching that reader.
		generation.mu.Lock()
		cache.mu.Lock()
		current := generation.currentLocked()
		cache.mu.Unlock()
		generation.mu.Unlock()
		if !current {
			return false, errors.New("owned agent generation has exited")
		}
		var msg ownedEnvelope
		if json.Unmarshal(frame, &msg) == nil && msg.JSONRPC == "2.0" {
			if handled, err := t.probeFrame(&msg, frame, reader, forward); handled {
				return false, err
			}
			if msg.Method != "" && msg.ID == nil {
				if _, probe := t.probeIDs.Load(msg.Params.SessionID); probe {
					return false, nil
				}
			}
			if msg.Method == "" && msg.ID != nil {
				t.endNew(string(msg.ID))
				t.onReply(string(msg.ID))
			} else if v, ok := t.sessions.Load(msg.Params.SessionID); ok {
				a := v.(*ownedReplayAttempt)
				if a.consume(h, agent, &msg, frame) {
					return false, nil
				}
			}
		}
		return forward(frame)
	}
	return t, reader, ownedReplayWriter{writer, t}
}

type ownedReplayWriter struct {
	io.Writer
	transport *ownedReplayTransport
}

func (w ownedReplayWriter) Write(frame []byte) (int, error) {
	if g := w.transport.generation; g != nil && g.debug != nil {
		var conversation string
		if seed := g.seedOwner.Load(); seed != nil {
			conversation = *seed
		}
		g.debug.Record(g.agent, g.id, "outgoing", conversation, frame)
	}
	if w.transport.active.Load() == 0 && !bytes.Contains(frame, []byte(`"session/new"`)) {
		return w.Writer.Write(frame)
	}
	var msg ownedEnvelope
	if json.Unmarshal(frame, &msg) == nil && msg.ID != nil {
		if msg.Method == "session/new" {
			var req struct {
				Params struct {
					Meta map[string]any `json:"_meta"`
				}
			}
			if err := json.Unmarshal(frame, &req); err != nil {
				return 0, err
			}
			if err := w.transport.onNew(string(msg.ID), isConfigProbeSession(req.Params.Meta)); err != nil {
				return 0, err
			}
		}
		if v, ok := w.transport.sessions.Load(msg.Params.SessionID); ok {
			a := v.(*ownedReplayAttempt)
			a.mu.Lock()
			if a.id == "" && a.method == msg.Method {
				a.id = string(msg.ID)
				w.transport.requests.Store(a.id, a)
			}
			a.mu.Unlock()
		}
	}
	return w.Writer.Write(frame)
}

func (t *ownedReplayTransport) onReply(id string) {
	if v, ok := t.requests.LoadAndDelete(id); ok {
		a := v.(*ownedReplayAttempt)
		a.mu.Lock()
		defer a.mu.Unlock()
		a.replied = true
		if a.finished {
			if t.sessions.CompareAndDelete(a.session, a) {
				t.active.Add(-1)
			}
		}
	}
}

// A cancelled call can still emit replay until its actual reply. Keep a
// discard-only fence for that session, even if the caller retries immediately.
func (t *ownedReplayTransport) finish(a *ownedReplayAttempt) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.finished = true
	a.stage = nil
	if a.replied || a.id == "" {
		if t.sessions.CompareAndDelete(a.session, a) {
			t.active.Add(-1)
		}
	}
	close(a.done)
}

func (a *ownedReplayAttempt) consume(h *Handler, agent string, msg *ownedEnvelope, frame []byte) bool {
	a.mu.Lock()
	if a.replied {
		a.mu.Unlock()
		<-a.done
		return false
	}
	defer a.mu.Unlock()
	if a.id == "" {
		return false
	}
	if msg.ID != nil {
		// Let the generation's normal request fence handle RPC calls.
		return false
	}
	if msg.Method == acpsdk.ClientMethodSessionUpdate && (bytes.Contains(msg.Params.Update, []byte(`"config_option_update"`)) || bytes.Contains(msg.Params.Update, []byte(`"current_mode_update"`))) {
		var update acpsdk.SessionUpdate
		if json.Unmarshal(msg.Params.Update, &update) == nil {
			a.config.observe(a.session, update)
		}
	}
	h.observeOwnedNotification(agent, msg, frame)
	// Restore suppresses transcript replay, but a provider can announce its
	// authoritative title only in the session/load or session/resume snapshot.
	restoreTitle := !a.finished && a.stage == nil && msg.Method == acpsdk.ClientMethodSessionUpdate &&
		bytes.Contains(msg.Params.Update, []byte(`"session_info_update"`))
	if (a.stage != nil || restoreTitle) && a.err == nil {
		var clean json.RawMessage
		if h.approvals != nil && h.approvals.InteractionsEnabled() {
			if a.sanitizer == nil {
				a.sanitizer = h.NewOwnedSanitizer()
			}
			clean, a.err = a.sanitizer.Notification(agent, a.session, msg.Method, frame)
		} else {
			clean, a.err = a.replayFrame(h, msg, frame)
		}
		if a.err == nil && restoreTitle {
			var notification struct {
				Params struct {
					Update struct{ SessionUpdate, Title string }
				}
			}
			if json.Unmarshal(clean, &notification) == nil && notification.Params.Update.SessionUpdate == "session_info_update" {
				if title := sanitizeSessionTitle(notification.Params.Update.Title); title != "" {
					a.title = title
				}
			}
		} else if a.err == nil {
			a.err = a.stage(clean)
		}
	}
	return true
}

func (t *ownedReplayTransport) begin(session, method string, stage func(json.RawMessage) error) (*ownedReplayAttempt, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.probe != nil {
		return nil, errors.New("owned agent has an unresolved config probe")
	}
	if t.newID != "" {
		return nil, errors.New("owned agent is creating a session")
	}
	if _, probe := t.probeIDs.Load(session); probe {
		return nil, errors.New("config probe cannot become an owned session")
	}
	a := &ownedReplayAttempt{session: session, method: method, stage: stage, done: make(chan struct{})}
	if _, busy := t.sessions.LoadOrStore(session, a); busy {
		return nil, errors.New("owned session still draining an earlier request")
	}
	t.active.Add(1)
	return a, nil
}
