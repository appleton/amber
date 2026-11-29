package acpproxy

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// SessionEventSink stamps, buffers, and fans out live session/update events
// to every connected client (desktop + remotes), and delivers session/load
// replay traffic to only the loading client. Implemented by the handler
// package on top of the remote-access hub and session log; nil when the
// helper runs without multi-client fan-out, in which case the legacy
// notify-the-origin path is used.
type SessionEventSink interface {
	// PublishSessionUpdate delivers a live agent JSON-RPC message to every
	// remote client and (unless skipPrimary) the primary, stamped with the
	// session's next sequence number. originDevice tags events a device
	// already rendered locally (relayed prompt user messages); that device's
	// transport drops the content but keeps the cursor advance.
	PublishSessionUpdate(agentServer, sessionID, originDevice string, skipPrimary bool, message map[string]any) int64
	// NotifyAll delivers an unstamped notification to every connected client.
	// It is reserved for legacy events that cannot be assigned to a session.
	NotifyAll(method string, params any)
	// NotifyClient delivers an unstamped notification to exactly one client.
	NotifyClient(originID string, method string, params any)
	// BeginTurn/EndTurn bracket a prompt turn. EndTurn is delivered through
	// the per-client notification queue (behind the turn's final publishes),
	// so it can arrive after the next turn's BeginTurn; implementations must
	// count matched pairs rather than track a boolean.
	BeginTurn(agentServer, sessionID string)
	EndTurn(agentServer, sessionID string)
	Cursor(agentServer, sessionID string) SessionCursor
}

// SessionCursor is a session's live-event stream position (see the sink's
// session log for semantics).
type SessionCursor struct {
	Epoch      string
	Seq        int64
	TurnActive bool
}

const liveAttachMetaKey = "camber/liveAttach"

// historyCaptureOrigin scopes a session/load whose replay is captured as the
// session's history but delivered to no client (see resumeByCapturingLoad).
// It never collides with a real origin, which are "primary", "control" or
// "remote:..." identifiers.
const historyCaptureOrigin = "\x00history-capture"
const sessionReplayStartedMethod = "camber/acp/session_replay_started"

// SessionReplayStream delivers a live-attach replay's messages in order,
// stopping at emit's first error. The transcript can be far larger than
// memory budgets allow (the sink may read it from disk), so it is streamed
// rather than returned. It must be called exactly once.
type SessionReplayStream func(emit func(message map[string]any) error) error

// Optional sink capability: only complete retained history is safe to present
// as a load response. A missing/evicted snapshot must never cause an active
// agent session to be reloaded as a fallback.
type sessionReplaySink interface {
	MarkSessionHistory(agentServer, sessionID string, complete bool)
	SessionReplay(agentServer, sessionID, originID string) (SessionReplayStream, SessionCursor, bool)
}

// Optional sink capability: drop a throwaway session's retained events so
// config probes do not occupy the bounded session log.
type sessionForgetSink interface {
	ForgetSession(agentServer, sessionID string)
}

// Optional sink capability: capture a session/load's replay as the session's
// history snapshot, so a turn started after the load (e.g. by the control CLI
// on an idle conversation) can still be live-attached with its transcript.
// See remoteaccess.SessionLog.BeginLoadHistory.
type sessionHistoryCaptureSink interface {
	// HasCompleteHistory reports whether a live attach would present the
	// session's whole transcript.
	HasCompleteHistory(agentServer, sessionID string) bool
	BeginLoadHistory(agentServer, sessionID string)
	RecordLoadHistory(agentServer, sessionID string, message map[string]any)
	EndLoadHistory(agentServer, sessionID string, loaded bool)
}

// beginLoadHistory starts capturing a load's replay, or (for sinks without
// capture) marks the session's history incomplete. The returned end must be
// called once the load's scope is released; it finishes the capture on the
// agent's notification queue, behind every replay message the scope routed.
func (h *Handler) beginLoadHistory(client *acpClient, agentServer, sessionID string) func(loaded bool) {
	serverName := normalizeServerName(agentServer)
	sink, ok := h.events.(sessionHistoryCaptureSink)
	if !ok {
		h.markSessionHistory(serverName, sessionID, false)
		return func(bool) {}
	}
	sink.BeginLoadHistory(serverName, sessionID)
	return func(loaded bool) {
		client.asyncNotifications.enqueue(func(_ context.Context, _ string, _ any) {
			sink.EndLoadHistory(serverName, sessionID, loaded)
		}, "", nil)
	}
}

// hasCompleteHistory reports whether the sink retains the session's whole
// transcript; sinks without history capture never do.
func (h *Handler) hasCompleteHistory(agentServer, sessionID string) bool {
	sink, ok := h.events.(sessionHistoryCaptureSink)
	return ok && sink.HasCompleteHistory(normalizeServerName(agentServer), sessionID)
}

// recordLoadHistory adds one load-scoped message to the load's capture.
func (h *Handler) recordLoadHistory(agentServer, sessionID string, message map[string]any) {
	if sink, ok := h.events.(sessionHistoryCaptureSink); ok {
		sink.RecordLoadHistory(normalizeServerName(agentServer), sessionID, message)
	}
}

func (h *Handler) markSessionHistory(agentServer, sessionID string, complete bool) {
	if sink, ok := h.events.(sessionReplaySink); ok {
		sink.MarkSessionHistory(normalizeServerName(agentServer), sessionID, complete)
	}
}

// trackProbeSession remembers a config-probe session so its updates bypass the
// session log.
func (h *Handler) trackProbeSession(agentServer, sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.probeSessions == nil {
		h.probeSessions = map[promptSessionKey]struct{}{}
	}
	h.probeSessions[promptSessionKey{agentServer: normalizeServerName(agentServer), sessionID: sessionID}] = struct{}{}
}

// isProbeSession reports whether the session is an open config probe.
func (h *Handler) isProbeSession(agentServer, sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.probeSessions[promptSessionKey{agentServer: normalizeServerName(agentServer), sessionID: sessionID}]
	return ok
}

// releaseProbeSession untracks a closed config-probe session. Probe updates
// never enter the session log (see probeGate), so the queued ForgetSession is
// only a safety net for a stray entry. It rides the agent's notification queue
// so it lands behind anything the probe emitted before closing. Non-probe
// sessions only lose their gate bookkeeping.
func (h *Handler) releaseProbeSession(agentServer, sessionID string) {
	serverName := normalizeServerName(agentServer)
	key := promptSessionKey{agentServer: serverName, sessionID: sessionID}
	h.mu.Lock()
	_, probe := h.probeSessions[key]
	delete(h.probeSessions, key)
	client := h.clients[serverName]
	h.mu.Unlock()
	if client != nil && !probe {
		client.forgetSeen(sessionID)
	}
	sink, ok := h.events.(sessionForgetSink)
	if !probe || !ok {
		return
	}
	if client == nil {
		sink.ForgetSession(serverName, sessionID)
		return
	}
	client.asyncNotifications.enqueue(func(_ context.Context, _ string, _ any) {
		sink.ForgetSession(serverName, sessionID)
	}, "", nil)
}

func activeSessionLoadError() error {
	err := &jsonrpc2.WireError{Code: -32001, Message: "This conversation is still running and cannot be reloaded safely; wait for the turn to finish"}
	err.SetError(map[string]any{"code": "SESSION_ACTIVE"})
	return err
}

// attachLiveSession replays on the same queue as live publishes. The reset
// marker discards any updates the loading UI saw before this snapshot; updates
// after it arrive after replay, exactly once, without scoping them away from
// other clients or calling session/load on the agent.
func (h *Handler) attachLiveSession(ctx context.Context, serverName string, req acpsdk.LoadSessionRequest, client *acpClient) (*acpsdk.LoadSessionResponse, bool, error) {
	h.mu.Lock()
	active := h.promptsInFlight[promptSessionKey{agentServer: serverName, sessionID: string(req.SessionId)}] != nil
	h.mu.Unlock()
	if !active {
		return nil, false, nil
	}
	sink, ok := h.events.(sessionReplaySink)
	if !ok || req.Meta[liveAttachMetaKey] != true {
		return nil, true, activeSessionLoadError()
	}
	options, modes, known := h.SessionConfiguration(serverName, string(req.SessionId))
	if !known {
		return nil, true, activeSessionLoadError()
	}
	response := &acpsdk.LoadSessionResponse{}
	if len(options) > 0 {
		if err := json.Unmarshal(options, &response.ConfigOptions); err != nil {
			return nil, true, err
		}
	}
	if len(modes) > 0 {
		if err := json.Unmarshal(modes, &response.Modes); err != nil {
			return nil, true, err
		}
	}
	done := make(chan error, 1)
	origin := methods.ClientOriginFromContext(ctx)
	client.asyncNotifications.enqueue(func(_ context.Context, _ string, _ any) {
		if err := ctx.Err(); err != nil {
			done <- err
			return
		}
		stream, cursor, complete := sink.SessionReplay(serverName, string(req.SessionId), origin)
		if !complete {
			done <- activeSessionLoadError()
			return
		}
		h.events.NotifyClient(origin, methods.JSONRPCNotifyMethod, bridgeMessage(serverName, map[string]any{
			"jsonrpc": "2.0", "method": sessionReplayStartedMethod,
			"params": map[string]any{"sessionId": req.SessionId},
		}))
		if err := stream(func(message map[string]any) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			h.events.NotifyClient(origin, methods.JSONRPCNotifyMethod, bridgeMessage(serverName, message))
			return nil
		}); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				done <- ctxErr
				return
			}
			// The retained transcript became unreadable mid-replay (a spill
			// file write or read failed). Report the turn as unattachable:
			// the client keeps what it received and silently reloads the
			// conversation once the turn ends.
			slog.Warn("acpproxy: live attach replay failed", "server", serverName, "session_id", req.SessionId, "error", err)
			done <- activeSessionLoadError()
			return
		}
		response.Meta = map[string]any{
			liveAttachMetaKey: true,
			methods.LoadSessionCursorMetaKey: map[string]any{
				"epoch": cursor.Epoch, "seq": cursor.Seq, "turnActive": cursor.TurnActive,
			},
		}
		done <- nil
	}, "", nil)
	select {
	case err := <-done:
		return response, true, err
	case <-ctx.Done():
		return nil, true, ctx.Err()
	}
}

// SetSessionEvents installs the live-event sink. Call once during setup,
// before any traffic.
func (h *Handler) SetSessionEvents(sink SessionEventSink) {
	h.events = sink
}

// beginSessionLoad reserves the session's load slot, serializing overlapping
// session/load calls, and records which client the (unclassifiable) mix of
// replay and live session/update traffic must be scoped to for the duration.
// The returned release must be called after the load's notification flush.
func (h *Handler) beginSessionLoad(ctx context.Context, agentServer, sessionID, originID string) (func(), error) {
	key := promptSessionKey{agentServer: agentServer, sessionID: sessionID}
	for {
		h.mu.Lock()
		if _, busy := h.loadScopes[key]; !busy {
			if h.promptsInFlight[key] != nil {
				h.mu.Unlock()
				return nil, activeSessionLoadError()
			}
			done := make(chan struct{})
			if h.ownedFrame != nil {
				h.ownedLoads.Store(key, struct{}{})
			}
			h.loadScopes[key] = originID
			h.loadDone[key] = done
			h.mu.Unlock()
			return func() {
				h.mu.Lock()
				if h.ownedFrame != nil {
					h.ownedLoads.Delete(key)
				}
				delete(h.loadScopes, key)
				delete(h.loadDone, key)
				h.mu.Unlock()
				close(done)
			}, nil
		}
		wait := h.loadDone[key]
		h.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, fmt.Errorf("acpproxy: waiting for concurrent session load: %w", ctx.Err())
		}
	}
}

// loadScopeFor reports the client a session's update traffic is currently
// scoped to, if a session/load is in flight.
func (h *Handler) loadScopeFor(agentServer, sessionID string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	origin, ok := h.loadScopes[promptSessionKey{agentServer: agentServer, sessionID: sessionID}]
	return origin, ok
}
