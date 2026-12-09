package handler

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func (h *CamberHandler) agentVisibleToHost(agent string) bool {
	return h.config != nil && h.config.AssistantHost == "desktop" || acpproxy.NormalizeAgentServerName(agent) != methods.LocalAgentServerName
}

func (h *CamberHandler) acpNavStateForHost(state methods.ACPNavState) methods.ACPNavState {
	if h.config != nil && h.config.AssistantHost == "desktop" {
		return state
	}

	conversations := make([]methods.ACPNavConversation, 0, len(state.Conversations))
	for _, conversation := range state.Conversations {
		if h.agentVisibleToHost(conversation.AgentServer) {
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
	if h.config == nil || h.config.AssistantHost != "desktop" {
		state.AgentServers = maps.Clone(state.AgentServers)
		delete(state.AgentServers, methods.LocalAgentServerName)
	}

	if _, configured := state.AgentServers[state.DefaultAgentServer]; !configured {
		state.DefaultAgentServer = ""
		state.DefaultAgentServerPinned = false
		for _, name := range slices.Sorted(maps.Keys(state.AgentServers)) {
			state.DefaultAgentServer = name
			if name != methods.LocalAgentServerName {
				break
			}
		}
	}
	return state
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
