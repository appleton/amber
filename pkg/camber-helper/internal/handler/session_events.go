package handler

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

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
