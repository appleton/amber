package handler

import (
	"context"
	"errors"
	"runtime"

	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpproxy"
	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/tliron/glsp"
)

func (h *AmberHandler) localProfiles(ctx context.Context) (methods.ACPAgentServers, error) {
	if runtime.GOOS != "darwin" || h.daemon || h.serveOptions != nil || h.tcpTransport || h.desktopOwned.Load() == nil || methods.ClientOriginFromContext(ctx) != methods.PrimaryClientOrigin || identity.Getenv("AMBER_NATIVE_PROVIDERS") == "0" {
		return nil, conversationError(methods.ConversationReasonForbidden)
	}
	return h.acpNavHandler.NativeProfiles()
}

func (h *AmberHandler) checkNativeProviders(ctx context.Context, _ *methods.ACPNavCheckNativeProvidersParams, _ *glsp.Context) (methods.ACPNavNativeProvidersState, error) {
	profiles, err := h.localProfiles(ctx)
	if err != nil {
		return methods.ACPNavNativeProvidersState{}, err
	}
	return methods.ACPNavNativeProvidersState{Offers: acpproxy.NativeOffers(ctx, profiles)}, nil
}

func (h *AmberHandler) installNativeProvider(ctx context.Context, req *methods.NativeProviderOffer, _ *glsp.Context) (methods.ACPNavInstallAgentServerOutput, error) {
	var out methods.ACPNavInstallAgentServerOutput
	if req == nil {
		return out, errors.New("missing CLI request")
	}
	profiles, err := h.localProfiles(ctx)
	if err != nil {
		return out, err
	}
	if err = acpproxy.InstallNativeProvider(ctx, profiles, *req); err != nil {
		return out, err
	}
	if _, err = h.acpNavHandler.AgentServers(ctx); err != nil {
		return out, err
	}
	h.notifyAgentServersChanged()
	out.Installed = true
	return out, nil
}
