package handler

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func (h *CamberHandler) ACPNavList(ctx context.Context, req *methods.ACPNavListParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	return h.acpNavHandler.List(ctx, req, gCtx)
}

func (h *CamberHandler) acpNavStateForHost(state methods.ACPNavState) methods.ACPNavState {
	if h.config != nil && h.config.AssistantHost == "desktop" {
		return state
	}

	conversations := make([]methods.ACPNavConversation, 0, len(state.Conversations))
	for _, conversation := range state.Conversations {
		if acpproxy.NormalizeAgentServerName(conversation.AgentServer) != methods.LocalAgentServerName {
			conversations = append(conversations, conversation)
		}
	}
	state.Conversations = conversations
	return state
}

func (h *CamberHandler) ACPNavListAgentServers(ctx context.Context, req *methods.ACPNavListAgentServersParams, gCtx *glsp.Context) (methods.ACPNavAgentServersState, error) {
	state, err := h.acpNavHandler.ListAgentServers(ctx, req, gCtx)
	if err != nil {
		return methods.ACPNavAgentServersState{}, err
	}
	return h.agentServersForHost(state), nil
}

func (h *CamberHandler) agentServersForHost(state methods.ACPNavAgentServersState) methods.ACPNavAgentServersState {
	if h.config != nil && h.config.AssistantHost == "desktop" {
		return state
	}

	agentServers := make(methods.ACPAgentServers, len(state.AgentServers))
	for name, cfg := range state.AgentServers {
		if name != methods.LocalAgentServerName {
			agentServers[name] = cfg
		}
	}
	state.AgentServers = agentServers
	if state.DefaultAgentServer == methods.LocalAgentServerName {
		state.DefaultAgentServer = acpproxy.DefaultAgentServerName
	}
	return state
}

func (h *CamberHandler) ACPNavUpsertProject(ctx context.Context, req *methods.ACPNavUpsertProjectParams, gCtx *glsp.Context) (methods.ACPNavProject, error) {
	return h.acpNavHandler.UpsertProject(ctx, req, gCtx)
}

func (h *CamberHandler) ACPNavPrepareWorktree(ctx context.Context, req *methods.ACPNavPrepareWorktreeParams, gCtx *glsp.Context) (methods.ACPNavProject, error) {
	// Prepare reserves a name in memory only — no DB or filesystem change,
	// so the file-search cache does not need to be invalidated here.
	return h.acpNavHandler.PrepareWorktree(ctx, req, gCtx)
}

func (h *CamberHandler) ACPNavReleasePreparedWorktree(ctx context.Context, req *methods.ACPNavReleasePreparedWorktreeParams, gCtx *glsp.Context) (methods.ACPNavReleasePreparedWorktreeOutput, error) {
	return h.acpNavHandler.ReleasePreparedWorktree(ctx, req, gCtx)
}

func (h *CamberHandler) ACPNavCreateWorktree(ctx context.Context, req *methods.ACPNavCreateWorktreeParams, gCtx *glsp.Context) (methods.ACPNavProject, error) {
	return h.acpNavHandler.CreateWorktree(ctx, req, gCtx)
}

func (h *CamberHandler) ACPNavRemoveProject(ctx context.Context, req *methods.ACPNavRemoveProjectParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	return h.acpNavHandler.RemoveProject(ctx, req, gCtx)
}

func (h *CamberHandler) ACPNavRemoveWorktree(ctx context.Context, req *methods.ACPNavRemoveWorktreeParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	mode := h.desktopOwned.Load()
	origin := methods.ClientOriginFromContext(ctx)
	if mode == nil || (origin != methods.PrimaryClientOrigin && !strings.HasPrefix(origin, "remote:")) {
		return methods.ACPNavState{}, conversationError(methods.ConversationReasonForbidden)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return methods.ACPNavState{}, err
	}
	source := h.globalSource(ctx, origin, "navigation", mode.instance, "")
	reply, err := mode.writer.Call(ctx, ownedwriter.Request{Source: source, Method: methods.ACPNavRemoveWorktreeMethod, Params: raw})
	if err != nil {
		return methods.ACPNavState{}, err
	}
	var state methods.ACPNavState
	err = json.Unmarshal(reply, &state)
	return h.acpNavStateForHost(state), err
}

// invalidateFileSearchAfterACPNavChange is acpnav's projects-changed hook, so
// every project change (desktop, mobile or control action) refreshes search.
func (h *CamberHandler) invalidateFileSearchAfterACPNavChange() {
	if h.fileSearchHandler != nil {
		h.fileSearchHandler.Invalidate()
	}
}
