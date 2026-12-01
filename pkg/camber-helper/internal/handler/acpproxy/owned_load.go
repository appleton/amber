package acpproxy

import (
	"context"
	"encoding/json"
	"errors"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// OwnedLoadParams describes a trusted driver's attempt to open a known binding.
// Begin starts fresh private staging for each candidate. Stage is synchronous
// on the raw reader. Publish commits storage and installs the driver's live
// route. Callbacks must not re-enter the proxy. The caller owns cleanup of any
// unpublished staging, including a failed last attempt.
type OwnedLoadParams struct {
	methods.ACPLoadSessionParams
	ConversationID    string
	FallbackCwds      []string
	Restore           bool // prefer resume and suppress all historical notifications
	LoadTitle         bool // get metadata supplied only by a full load
	InitializeRequest *acpsdk.InitializeRequest
	Begin             func(cwd string) error
	Stage             func(json.RawMessage) error
	Publish           func(OwnedLoadResult) error
}

type OwnedLoadResult struct {
	acpsdk.LoadSessionResponse
	Cwd     string
	Resumed bool
	Title   string
}

// OwnedLoadSession acquires the idle reservation itself. It pins one process,
// connection and capability snapshot across all candidate directories.
func (h *Handler) OwnedLoadSession(ctx context.Context, p OwnedLoadParams, gCtx *glsp.Context) (*OwnedLoadResult, error) {
	if h.ownedFrame == nil || p.SessionId == "" || p.ConversationID == "" || p.Publish == nil || (!p.Restore && (p.Begin == nil || p.Stage == nil)) {
		return nil, errors.New("incomplete owned load request")
	}
	agent := normalizeServerName(p.AgentServer)
	session := string(p.SessionId)
	if isConfigProbeSession(p.Meta) {
		return nil, errors.New("config probe cannot become an owned session")
	}
	release, err := h.ReserveIdleSession(ctx, agent, session)
	if err != nil {
		return nil, err
	}
	defer release()
	if h.isClosed() {
		return nil, errors.New("ACP proxy closed")
	}
	proc, err := h.ensureStarted(ctx, gCtx, agent, p.InitializeRequest)
	if err != nil {
		return nil, err
	}
	if h.isClosed() {
		return nil, errors.Join(errors.New("ACP proxy closed"), proc.stop())
	}
	if err := h.preflightAgentServerForSession(ctx, gCtx, agent, proc); err != nil {
		return nil, err
	}
	proc.mu.Lock()
	t, conn := proc.ownedReplay, proc.conn
	if t == nil || conn == nil || proc.initResp == nil {
		proc.mu.Unlock()
		return nil, errors.New("owned agent unavailable")
	}
	caps := proc.initResp.AgentCapabilities
	proc.mu.Unlock()

	gen := t.generation
	gen.mu.Lock()
	conflict := gen.retired || gen.seeding || (gen.owners[session] != "" && gen.owners[session] != p.ConversationID)
	gen.mu.Unlock()
	if conflict {
		return nil, errors.New("owned agent binding unavailable")
	}
	var calls []string
	if p.Restore && (!p.LoadTitle || !caps.LoadSession) && caps.SessionCapabilities.Resume != nil {
		calls = append(calls, acpsdk.AgentMethodSessionResume)
	}
	if caps.LoadSession {
		calls = append(calls, acpsdk.AgentMethodSessionLoad)
	}
	if len(calls) == 0 {
		return nil, preserveACPError("owned session history unavailable", &acpsdk.RequestError{Code: -32601, Message: "agent does not support the requested session history operation"})
	}

	req := p.LoadSessionRequest
	req.McpServers = append([]acpsdk.McpServer{}, req.McpServers...)
	unavailable := h.injectUserMCPServers(ctx, proc, agent, req.Meta, &req.McpServers)
	_, client := h.processFor(agent, gCtx)
	var lastErr error
	seen := map[string]bool{}
	for _, cwd := range append([]string{p.Cwd}, p.FallbackCwds...) {
		if cwd == "" || seen[cwd] {
			continue
		}
		seen[cwd] = true
		req.Cwd = cwd
		// Resume is the initial fast path. Once it is rejected, keep the
		// loader's normal ordered cwd fallback for agents that support load.
		if len(seen) > 1 && len(calls) > 1 {
			calls = calls[1:]
		}
		for _, method := range calls {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			releaseWorkspace, err := h.beginWorkspaceSession(cwd)
			if err != nil {
				return nil, err
			}
			result, retry, err := h.ownedLoadAttempt(ctx, client, conn, t, req, p, method)
			releaseWorkspace()
			if err == nil {
				proc.mu.Lock()
				if proc.conn == conn {
					proc.adoptSessionLocked(req.SessionId, false)
					proc.promptRuntimeErr = nil
				}
				proc.mu.Unlock()
				notifySessionResolved(ctx, gCtx, agent, session, req.McpServers, unavailable)
				return result, nil
			}
			if !retry {
				return nil, err
			}
			lastErr = err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("no working directory available to load the session")
	}
	return nil, lastErr
}

func (h *Handler) ownedLoadAttempt(ctx context.Context, client *acpClient, conn *acpsdk.ClientSideConnection, t *ownedReplayTransport, req acpsdk.LoadSessionRequest, p OwnedLoadParams, method string) (*OwnedLoadResult, bool, error) {
	session := string(req.SessionId)
	stage := p.Stage
	if p.Restore {
		stage = nil
	}
	attempt, err := t.begin(session, method, stage)
	if err != nil {
		return nil, false, err
	}
	defer t.finish(attempt)
	if p.Begin != nil {
		if err := p.Begin(req.Cwd); err != nil {
			return nil, false, err
		}
	}
	result := OwnedLoadResult{Cwd: req.Cwd, Resumed: method == acpsdk.AgentMethodSessionResume}
	if result.Resumed {
		var resp acpsdk.ResumeSessionResponse
		resp, err = conn.ResumeSession(ctx, acpsdk.ResumeSessionRequest(req))
		result.LoadSessionResponse = acpsdk.LoadSessionResponse(resp)
	} else {
		result.LoadSessionResponse, err = conn.LoadSession(ctx, req)
	}

	// The SDK waits through the reply's notification watermark. The tap has
	// synchronously staged every matching pre-reply frame. Drain the helper
	// notification queue as well before making the binding observable.
	attempt.mu.Lock()
	stageErr, replied := attempt.err, attempt.replied
	result.Title = attempt.title
	attempt.mu.Unlock()
	if stageErr != nil {
		return nil, false, stageErr
	}
	if err != nil {
		var rpcErr *acpsdk.RequestError
		retry := replied && ctx.Err() == nil && errors.As(err, &rpcErr)
		if retry {
			data, _ := rpcErr.Data.(map[string]any)
			if p.Restore && rpcErr.Code == -32002 && data["sessionId"] == session {
				retry = false
			} else {
				retry = data["code"] != "SESSION_ACTIVE" && data["code"] != "CONVERSATION_BUSY"
			}
		}
		return nil, retry, preserveACPError("owned "+method, err)
	}
	if !replied {
		return nil, false, errors.New("unwitnessed owned load reply")
	}
	// Resume can deliver current configuration before the reply. A full load
	// replays historical settings and, like SessionLoader.loadExisting,
	// takes its current model and modes from the load reply alone.
	options, modes, _ := attempt.config.snapshot(session)
	if result.Resumed && result.ConfigOptions == nil && len(options) > 0 {
		if err := json.Unmarshal(options, &result.ConfigOptions); err != nil {
			return nil, false, err
		}
	}
	if result.Resumed && result.Modes == nil && len(modes) > 0 {
		if err := json.Unmarshal(modes, &result.Modes); err != nil {
			return nil, false, err
		}
	}
	if err := client.waitForSessionUpdates(ctx); err != nil {
		return nil, false, err
	}
	gen := t.generation
	err = gen.Bind(session, p.ConversationID, func() error {
		if gen.seeding {
			return errors.New("owned agent seed in progress")
		}
		if err := p.Publish(result); err != nil {
			return err
		}
		delete(gen.cache.sessions, session)
		gen.cache.captureLocked(session, result.ConfigOptions, result.Modes)
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return &result, false, nil
}
