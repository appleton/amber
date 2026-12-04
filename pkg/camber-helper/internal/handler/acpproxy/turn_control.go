package acpproxy

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
)

// ReserveWorkspace excludes new session bindings while a caller snapshots and
// removes the workspace. Already-started session setup must finish first;
// existing sessions are protected separately with ReserveIdleSession.
func (h *Handler) ReserveWorkspace(ctx context.Context, path string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path = CanonicalWorkspace(path)
	if path == "" {
		return nil, &jsonrpc2.WireError{Code: -32602, Message: "Workspace path is required"}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for existing := range h.reservedWorkspaces {
		if WithinWorkspace(existing, path) || WithinWorkspace(path, existing) {
			return nil, workspaceBusyError()
		}
	}
	for cwd, count := range h.workspaceSessionCalls {
		if count > 0 && WithinWorkspace(path, cwd) {
			return nil, workspaceBusyError()
		}
	}
	if h.reservedWorkspaces == nil {
		h.reservedWorkspaces = make(map[string]struct{})
	}
	h.reservedWorkspaces[path] = struct{}{}
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			delete(h.reservedWorkspaces, path)
		})
	}, nil
}

// ReserveIdleSession atomically excludes prompt starts while a caller changes
// settings or removes session resources. Callers must release the reservation
// on every exit path; overlapping operations fail rather than sharing it.
func (h *Handler) ReserveIdleSession(ctx context.Context, agentServer, sessionID string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := promptSessionKey{agentServer: normalizeServerName(agentServer), sessionID: sessionID}
	h.mu.Lock()
	_, reserved := h.idleSessions[key]
	if reserved || h.promptsInFlight[key] != nil {
		h.mu.Unlock()
		err := &jsonrpc2.WireError{Code: -32001, Message: "Conversation is busy; wait for its current operation to finish"}
		err.SetError(map[string]any{"code": "CONVERSATION_BUSY"})
		return nil, err
	}
	if h.idleSessions == nil {
		h.idleSessions = make(map[promptSessionKey]struct{})
	}
	h.idleSessions[key] = struct{}{}
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			delete(h.idleSessions, key)
		})
	}, nil
}

// CurrentTurn identifies the actual helper-owned turn, including prompts from
// desktop or remote surfaces. Recently completed turns remain visible while
// retained by the existing bounded idempotency cache.
func (h *Handler) CurrentTurn(agentServer, sessionID string) (id, status string, ok bool) {
	key := promptSessionKey{agentServer: normalizeServerName(agentServer), sessionID: sessionID}
	h.mu.Lock()
	defer h.mu.Unlock()
	if turn := h.promptsInFlight[key]; turn != nil {
		return turn.turnID, "running", true
	}
	for i := len(h.finishedTurnOrder) - 1; i >= 0; i-- {
		turn := h.finishedTurns[h.finishedTurnOrder[i]]
		if turn == nil || turn.key != key {
			continue
		}
		status := "completed"
		if turn.err != nil {
			status = "failed"
		} else if turn.cancelled {
			status = "cancelled"
		}
		return turn.turnID, status, true
	}
	return "", "", false
}

func (h *Handler) beginWorkspaceSession(cwd string) (func(), error) {
	return h.beginWorkspacePaths([]string{CanonicalWorkspace(cwd)})
}

// AdmitWorkspaceBinding protects the paths of a new navigation row until
// removal can find and lock its conversation ID in the navigation snapshot.
func (h *Handler) AdmitWorkspaceBinding(paths ...string) (func(), error) {
	var canonical []string
	for _, path := range paths {
		if path != "" && path != "CHAT" && path != "IDE" {
			canonical = append(canonical, CanonicalWorkspace(path))
		}
	}
	return h.beginWorkspacePaths(canonical)
}

func (h *Handler) beginWorkspacePaths(paths []string) (func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for workspace := range h.reservedWorkspaces {
		for _, path := range paths {
			if WithinWorkspace(workspace, path) {
				return nil, workspaceBusyError()
			}
		}
	}
	if h.workspaceSessionCalls == nil {
		h.workspaceSessionCalls = make(map[string]int)
	}
	for _, path := range paths {
		h.workspaceSessionCalls[path]++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			for _, path := range paths {
				h.workspaceSessionCalls[path]--
				if h.workspaceSessionCalls[path] == 0 {
					delete(h.workspaceSessionCalls, path)
				}
			}
		})
	}, nil
}

// CanonicalWorkspace resolves the longest existing prefix and retains the missing suffix.
func CanonicalWorkspace(path string) string {
	if path == "" || path == "CHAT" || path == "IDE" {
		return path
	}
	if absolute, err := filepath.Abs(path); err == nil {
		path = absolute
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = diskWorkspacePath(resolved)
	} else {
		// Keep aliases such as /var -> /private/var stable after teardown
		// removes the final path components but still holds its reservation.
		for parent := filepath.Dir(path); ; parent = filepath.Dir(parent) {
			if resolved, err := filepath.EvalSymlinks(parent); err == nil {
				suffix, _ := filepath.Rel(parent, path)
				path = filepath.Join(diskWorkspacePath(resolved), suffix)
				break
			}
			if parent == filepath.Dir(parent) {
				break
			}
		}
	}
	if runtime.GOOS == "windows" {
		path = strings.ToLower(path)
	}
	return filepath.Clean(path)
}

// WithinWorkspace reports containment of canonical paths. An unknown cwd blocks removal.
func WithinWorkspace(workspace, cwd string) bool {
	// Missing cwd is unknown, so exclude it conservatively during teardown.
	if cwd == "" {
		return true
	}
	relative, err := filepath.Rel(workspace, cwd)
	if err == nil && relative != ".." && !filepath.IsAbs(relative) &&
		!strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return true
	}
	return withinFoldedWorkspace(workspace, cwd)
}

func workspaceBusyError() error {
	err := &jsonrpc2.WireError{Code: -32001, Message: "Workspace has an operation in progress; wait for it to finish"}
	err.SetError(map[string]any{"code": "WORKSPACE_BUSY"})
	return err
}

func (h *Handler) promptBusyError(agentServer, sessionID string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := promptSessionKey{agentServer: normalizeServerName(agentServer), sessionID: sessionID}
	code, message := "CONVERSATION_BUSY", "Conversation is busy with a turn or session operation; retry after it finishes"
	if _, loading := h.loadDone[key]; loading {
		code, message = "SESSION_LOADING", "Conversation history is loading; retry after loading finishes"
	} else if h.promptsInFlight[key] != nil {
		message = "a turn is already running in this conversation; wait for it to finish or stop it first"
	}
	err := &jsonrpc2.WireError{Code: -32001, Message: message}
	err.SetError(map[string]any{"code": code})
	return err
}

// acquireTurnControl validates and reserves the live turn atomically. Holding
// this lease keeps completeTurn from releasing the session to the next prompt,
// without holding Handler.mu across an agent RPC or a status-store write.
func (h *Handler) acquireTurnControl(agentServer, sessionID, expected string) (func(), error) {
	key := promptSessionKey{agentServer: normalizeServerName(agentServer), sessionID: sessionID}
	h.mu.Lock()
	turn := h.promptsInFlight[key]
	if expected != "" && (turn == nil || turn.turnID != expected) {
		h.mu.Unlock()
		err := &jsonrpc2.WireError{Code: -32001, Message: "The requested turn is no longer running in this conversation"}
		err.SetError(map[string]any{"code": "TURN_MISMATCH"})
		return nil, err
	}
	if turn == nil {
		h.mu.Unlock()
		return func() {}, nil
	}
	turn.controlPending++
	h.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			defer h.mu.Unlock()
			turn.controlPending--
			signalSteerStateChangedLocked(turn)
		})
	}, nil
}

func expectedTurnID(meta map[string]any) string {
	id, _ := meta["camber/expectedTurnId"].(string)
	return id
}
