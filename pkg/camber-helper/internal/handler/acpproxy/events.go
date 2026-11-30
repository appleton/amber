package acpproxy

import (
	"context"
	"fmt"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
)

func activeSessionLoadError() error {
	err := &jsonrpc2.WireError{Code: -32001, Message: "This conversation is still running and cannot be reloaded safely; wait for the turn to finish"}
	err.SetError(map[string]any{"code": "SESSION_ACTIVE"})
	return err
}

func (h *Handler) beginSessionLoad(ctx context.Context, agentServer, sessionID string) (func(), error) {
	key := promptSessionKey{agentServer: agentServer, sessionID: sessionID}
	for {
		h.mu.Lock()
		if _, busy := h.loadDone[key]; !busy {
			if h.promptsInFlight[key] != nil {
				h.mu.Unlock()
				return nil, activeSessionLoadError()
			}
			done := make(chan struct{})
			if h.ownedFrame != nil {
				h.ownedLoads.Store(key, struct{}{})
			}
			h.loadDone[key] = done
			h.mu.Unlock()
			return func() {
				h.mu.Lock()
				if h.ownedFrame != nil {
					h.ownedLoads.Delete(key)
				}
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
