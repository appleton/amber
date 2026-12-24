package handler

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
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

func authorizeRemoteAgentSettings(method string, raw json.RawMessage) error {
	switch method {
	case methods.ACPNavSetAgentServersMethod, methods.ACPNavInstallAgentServerMethod:
		return conversationError(methods.ConversationReasonForbidden)
	case methods.AppInstallAgentServerMethod, methods.AppUpdateAgentServerMethod,
		methods.AppSaveCustomAgentServerMethod, methods.AppRemoveAgentServerMethod,
		methods.ConversationAgentRestartMethod:
		var request methods.AppInstallAgentServerParams
		if err := json.Unmarshal(raw, &request); err != nil {
			return primaryInvalid()
		}
		if request.Config != nil {
			return conversationError(methods.ConversationReasonForbidden)
		}
	}
	return nil
}

// projectRemoteAgentSettings runs at the wire boundary so store mutations can
// use complete definitions without serializing credentials to remote clients.
func projectRemoteAgentSettings(method string, result any) (any, error) {
	switch method {
	case methods.ACPNavListAgentServersMethod:
		return projectRemoteAgentResult(result, func(state *methods.ACPNavAgentServersState) {
			*state = remoteAgentServers(*state)
		})
	case methods.AppInstallAgentServerMethod:
		return projectRemoteAgentResult(result, func(out *methods.AppInstallAgentServerOutput) {
			out.State = remoteAgentServers(out.State)
			out.Config = remoteAgentConfig(out.Config)
		})
	case methods.AppRemoveAgentServerMethod:
		return projectRemoteAgentResult(result, func(out *methods.AppRemoveAgentServerOutput) {
			out.State = remoteAgentServers(out.State)
		})
	case methods.AppSetDefaultAgentServerMethod, methods.AppSetAgentDefaultConfigOptionMethod:
		return projectRemoteAgentResult(result, func(out *methods.AppAgentServersOutput) {
			out.State = remoteAgentServers(out.State)
		})
	default:
		return result, nil
	}
}

func projectRemoteAgentResult[T any](result any, project func(*T)) (any, error) {
	out, ok := result.(T)
	if !ok {
		// The elected writer returns a serialized response.
		raw, ok := result.(json.RawMessage)
		if !ok || json.Unmarshal(raw, &out) != nil {
			return nil, conversationError(methods.ConversationReasonUnsupported)
		}
	}
	project(&out)
	return out, nil
}

func remoteAgentServers(state methods.ACPNavAgentServersState) methods.ACPNavAgentServersState {
	state.AgentServers = maps.Clone(state.AgentServers)
	for name, cfg := range state.AgentServers {
		state.AgentServers[name] = remoteAgentConfig(cfg)
	}
	return state
}

func remoteAgentConfig(cfg methods.ACPAgentServerConfig) methods.ACPAgentServerConfig {
	cfg.Env = nil
	if cfg.Type != "registry" {
		cfg.Command = ""
		cfg.Args = nil
		cfg.Binary = nil
		return cfg
	}
	cfg.Binary = maps.Clone(cfg.Binary)
	for target, binary := range cfg.Binary {
		binary.Env = nil
		if archive, err := url.Parse(binary.Archive); err == nil {
			archive.User = nil
			archive.RawQuery = ""
			archive.Fragment = ""
			binary.Archive = archive.String()
		} else {
			binary.Archive = ""
		}
		cfg.Binary[target] = binary
	}
	return cfg
}
