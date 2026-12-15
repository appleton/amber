package handler

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func (h *CamberHandler) ACPNavListAgentServers(ctx context.Context, req *methods.ACPNavListAgentServersParams, gCtx *glsp.Context) (methods.ACPNavAgentServersState, error) {
	return h.acpNavHandler.ListAgentServers(ctx, req, gCtx)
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
	return state, err
}

// invalidateFileSearchAfterACPNavChange is acpnav's projects-changed hook, so
// every project change (desktop, mobile or control action) refreshes search.
func (h *CamberHandler) invalidateFileSearchAfterACPNavChange() {
	if h.fileSearchHandler != nil {
		h.fileSearchHandler.Invalidate()
	}
}
