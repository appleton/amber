package handler

import (
	"context"
	"errors"
	"strings"

	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// setupRemoteTerminal registers the remote worktree terminal methods. They are
// intended for remote (mobile) clients —
// but the primary connection may call them too (useful for debugging).
func setupRemoteTerminal(h *CamberHandler) {
	if h.daemon {
		type loginParams struct {
			methods.RemoteTerminalCreateParams
			AgentServer string `json:"agentServer"`
		}
		registerExtensionMethod(h, JSONRPCOperation{Method: "camber/remoteTerminal/createLogin", Description: "Open a login PTY private to the initiating paired connection"}, func(ctx context.Context, p *loginParams, _ *glsp.Context) (methods.RemoteTerminalCreateOutput, error) {
			origin := methods.ClientOriginFromContext(ctx)
			if !strings.HasPrefix(origin, "remote:") {
				return methods.RemoteTerminalCreateOutput{}, errors.New("login requires a paired connection")
			}
			cmd, err := h.acpProxyHandler.LoginCommand(p.AgentServer)
			if err != nil {
				return methods.RemoteTerminalCreateOutput{}, err
			}
			tab, err := h.remoteTerminals.CreateLogin(origin, p.RemoteTerminalCreateParams, cmd)
			return methods.RemoteTerminalCreateOutput{Tab: tab}, err
		})
	}
	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.RemoteTerminalCreateParams{}.MethodName(),
		Description: methods.RemoteTerminalCreateParams{}.Description(),
	}, h.remoteTerminalCreate)

	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.RemoteTerminalWriteParams{}.MethodName(),
		Description: methods.RemoteTerminalWriteParams{}.Description(),
	}, h.remoteTerminalWrite)

	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.RemoteTerminalResizeParams{}.MethodName(),
		Description: methods.RemoteTerminalResizeParams{}.Description(),
	}, h.remoteTerminalResize)

	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.RemoteTerminalClearParams{}.MethodName(),
		Description: methods.RemoteTerminalClearParams{}.Description(),
	}, h.remoteTerminalClear)

	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.RemoteTerminalDeleteParams{}.MethodName(),
		Description: methods.RemoteTerminalDeleteParams{}.Description(),
	}, h.remoteTerminalDelete)

	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.RemoteTerminalListParams{}.MethodName(),
		Description: methods.RemoteTerminalListParams{}.Description(),
	}, h.remoteTerminalList)

	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.RemoteTerminalCloseForPathParams{}.MethodName(),
		Description: methods.RemoteTerminalCloseForPathParams{}.Description(),
	}, h.remoteTerminalCloseForPath)

	registerExtensionMethod(h, JSONRPCOperation{
		Method:      methods.RemoteTerminalAttachParams{}.MethodName(),
		Description: methods.RemoteTerminalAttachParams{}.Description(),
	}, h.remoteTerminalAttach)
}

func (h *CamberHandler) remoteTerminalCreate(ctx context.Context, params *methods.RemoteTerminalCreateParams, gCtx *glsp.Context) (methods.RemoteTerminalCreateOutput, error) {
	tab, err := h.remoteTerminals.Create(methods.ClientOriginFromContext(ctx), *params)
	if err != nil {
		return methods.RemoteTerminalCreateOutput{}, err
	}
	return methods.RemoteTerminalCreateOutput{Tab: tab}, nil
}

func (h *CamberHandler) remoteTerminalWrite(ctx context.Context, params *methods.RemoteTerminalWriteParams, gCtx *glsp.Context) (methods.RemoteTerminalWriteOutput, error) {
	return methods.RemoteTerminalWriteOutput{}, h.remoteTerminals.Write(methods.ClientOriginFromContext(ctx), params.TerminalID, params.Data)
}

func (h *CamberHandler) remoteTerminalResize(ctx context.Context, params *methods.RemoteTerminalResizeParams, gCtx *glsp.Context) (methods.RemoteTerminalResizeOutput, error) {
	return methods.RemoteTerminalResizeOutput{}, h.remoteTerminals.Resize(methods.ClientOriginFromContext(ctx), params.TerminalID, params.Cols, params.Rows)
}

func (h *CamberHandler) remoteTerminalClear(ctx context.Context, params *methods.RemoteTerminalClearParams, gCtx *glsp.Context) (methods.RemoteTerminalClearOutput, error) {
	return methods.RemoteTerminalClearOutput{}, h.remoteTerminals.Clear(methods.ClientOriginFromContext(ctx), params.TerminalID)
}

func (h *CamberHandler) remoteTerminalDelete(ctx context.Context, params *methods.RemoteTerminalDeleteParams, gCtx *glsp.Context) (methods.RemoteTerminalDeleteOutput, error) {
	return methods.RemoteTerminalDeleteOutput{}, h.remoteTerminals.Delete(methods.ClientOriginFromContext(ctx), params.TerminalID)
}

func (h *CamberHandler) remoteTerminalList(ctx context.Context, params *methods.RemoteTerminalListParams, gCtx *glsp.Context) (methods.RemoteTerminalListOutput, error) {
	return methods.RemoteTerminalListOutput{Tabs: h.remoteTerminals.List(methods.ClientOriginFromContext(ctx))}, nil
}

func (h *CamberHandler) remoteTerminalCloseForPath(ctx context.Context, params *methods.RemoteTerminalCloseForPathParams, gCtx *glsp.Context) (methods.RemoteTerminalCloseForPathOutput, error) {
	h.remoteTerminals.CloseForPath(methods.ClientOriginFromContext(ctx), params.Path)
	return methods.RemoteTerminalCloseForPathOutput{}, nil
}

func (h *CamberHandler) remoteTerminalAttach(ctx context.Context, params *methods.RemoteTerminalAttachParams, gCtx *glsp.Context) (methods.RemoteTerminalAttachOutput, error) {
	results := h.remoteTerminals.Attach(methods.ClientOriginFromContext(ctx), params.Sessions)
	return methods.RemoteTerminalAttachOutput{Sessions: results}, nil
}
