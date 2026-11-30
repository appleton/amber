package handler

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// sessionEventSink adapts the remote-access hub + session log to acpproxy's
// SessionEventSink: live session/update events are stamped with per-session
// sequence numbers, buffered for cursor resume, and fanned out to every
// connected client; session/load replay traffic is delivered to only the
// loading client.
type sessionEventSink struct {
	log *remoteaccess.SessionLog
	hub *remoteaccess.Hub
}

var _ acpproxy.SessionEventSink = (*sessionEventSink)(nil)

func (s *sessionEventSink) PublishSessionUpdate(agentServer, sessionID, originDevice string, skipPrimary bool, message map[string]any) int64 {
	return s.log.Publish(agentServer, sessionID, originDevice, skipPrimary, message)
}

func (s *sessionEventSink) NotifyClient(originID string, method string, params any) {
	s.hub.NotifyClient(originID, method, params)
}

func (s *sessionEventSink) NotifyAll(method string, params any) {
	s.hub.NotifyAll(method, params)
}

func (s *sessionEventSink) BeginTurn(agentServer, sessionID string) {
	s.log.BeginTurn(agentServer, sessionID)
}

func (s *sessionEventSink) EndTurn(agentServer, sessionID string) {
	s.log.EndTurn(agentServer, sessionID)
}

func (s *sessionEventSink) Cursor(agentServer, sessionID string) acpproxy.SessionCursor {
	info := s.log.Cursor(agentServer, sessionID)
	return acpproxy.SessionCursor{Epoch: info.Epoch, Seq: info.Seq, TurnActive: info.TurnActive}
}

func (s *sessionEventSink) MarkSessionHistory(agentServer, sessionID string, complete bool) {
	s.log.MarkSessionHistory(agentServer, sessionID, complete)
}

func (s *sessionEventSink) HasCompleteHistory(agentServer, sessionID string) bool {
	return s.log.HasCompleteHistory(agentServer, sessionID)
}

func (s *sessionEventSink) BeginLoadHistory(agentServer, sessionID string) {
	s.log.BeginLoadHistory(agentServer, sessionID)
}

func (s *sessionEventSink) RecordLoadHistory(agentServer, sessionID string, message map[string]any) {
	s.log.RecordLoadHistory(agentServer, sessionID, message)
}

func (s *sessionEventSink) EndLoadHistory(agentServer, sessionID string, loaded bool) {
	s.log.EndLoadHistory(agentServer, sessionID, loaded)
}

func (s *sessionEventSink) ForgetSession(agentServer, sessionID string) {
	s.log.ForgetSession(agentServer, sessionID)
}

func (s *sessionEventSink) SessionReplay(agentServer, sessionID, originID string) (acpproxy.SessionReplayStream, acpproxy.SessionCursor, bool) {
	stream, info, ok := s.log.SessionReplay(agentServer, sessionID, originID)
	return acpproxy.SessionReplayStream(stream), acpproxy.SessionCursor{Epoch: info.Epoch, Seq: info.Seq, TurnActive: info.TurnActive}, ok
}

// remoteResume replays buffered live session events after the caller's
// cursors (allowlisted for remote clients; see methods.RemoteResumeMethod).
func (h *CamberHandler) remoteResume(ctx context.Context, params *methods.RemoteResumeParams, gCtx *glsp.Context) (methods.RemoteResumeOutput, error) {
	return h.sessionLog.Resume(methods.ClientOriginFromContext(ctx), params.Sessions), nil
}

// Authentication instructions can include a device code. They live only for
// this endpoint's pending RPC. Keep the most recent updates within a bounded
// budget and flush the final batch before returning the authenticate result.
type ownedAuthMailbox struct {
	mu      sync.Mutex
	pending []json.RawMessage
	bytes   int
}

func (b *ownedAuthMailbox) publish(raw json.RawMessage) {
	const budget = 1 << 20
	if len(raw) > budget {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for len(b.pending) >= 32 || b.bytes+len(raw) > budget {
		b.bytes -= len(b.pending[0])
		b.pending[0] = nil
		b.pending = b.pending[1:]
	}
	b.pending = append(b.pending, raw)
	b.bytes += len(raw)
}
func (b *ownedAuthMailbox) drain() []json.RawMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	pending := b.pending
	b.pending = nil
	b.bytes = 0
	return pending
}

type ownedAuthReply struct {
	Result   methods.ConversationAgentOperationResult
	Progress []json.RawMessage
}

func (h *CamberHandler) authenticateFromEndpoint(ctx, lifetime context.Context, m *desktopConversations, origin string, request ownedwriter.Request) (methods.ConversationAgentOperationResult, error) {
	var result methods.ConversationAgentOperationResult
	p, err := decodeDesktop[methods.ConversationAgentAuthenticate](request.Params)
	if err != nil {
		return result, err
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(lifetime, cancel)
	defer func() { stop(); cancel() }()
	type completion struct {
		reply ownedAuthReply
		err   error
	}
	done := make(chan completion, 1)
	go func() {
		var c completion
		var raw json.RawMessage
		raw, c.err = m.writer.Call(ctx, request)
		if c.err == nil {
			c.err = json.Unmarshal(raw, &c.reply)
		}
		done <- c
	}()
	deliver := func(batch []json.RawMessage) error {
		for _, params := range batch {
			if lifetime.Err() != nil {
				return lifetime.Err()
			}
			if request.Source.Principal == "desktop" {
				payload := map[string]any{"agentServer": p.AgentServer, "message": map[string]any{"jsonrpc": "2.0", "method": "authenticate/update", "params": params}}
				if err := m.primary.notifyEndpoint(lifetime, origin, methods.JSONRPCNotifyMethod, payload); err != nil {
					return err
				}
			} else {
				h.remoteHub.NotifyOwnedAuthProgress(origin, p.AgentServer, params)
			}
		}
		return nil
	}
	poll := request
	poll.Method = "internal/authProgress"
	poll.Params = json.RawMessage("{}")
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case c := <-done:
			if c.err != nil {
				return result, c.err
			}
			return c.reply.Result, deliver(c.reply.Progress)
		case <-tick.C:
			raw, err := m.writer.Call(ctx, poll)
			if err != nil {
				return result, err
			}
			var batch []json.RawMessage
			if err := json.Unmarshal(raw, &batch); err != nil {
				return result, err
			}
			if err := deliver(batch); err != nil {
				return result, err
			}
		}
	}
}
