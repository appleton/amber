package control

import (
	"context"

	"errors"

	"github.com/appleton/camber/pkg/acp"
	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/tliron/glsp"
)

type ownedMCPAgent interface {
	MCPSettings(context.Context, *methods.ACPMCPSettingsParams, *glsp.Context) (*methods.ACPMCPSettingsOutput, error)
	MCPSetServerDisabled(context.Context, *methods.ACPMCPSetServerDisabledParams, *glsp.Context) (*methods.ACPMCPSetServerDisabledOutput, error)
	MCPAuthenticate(context.Context, *methods.ACPMCPAuthenticateParams, *glsp.Context) (*methods.ACPMCPAuthenticateOutput, error)
	MCPDeleteSecrets(context.Context, *methods.ACPMCPDeleteSecretsParams, *glsp.Context) (*methods.ACPMCPDeleteSecretsOutput, error)
	MCPSetInputVariable(context.Context, *methods.ACPMCPSetInputVariableParams, *glsp.Context) (*methods.ACPMCPSetInputVariableOutput, error)
}

func (d *OwnedSettings) MCPSettings(ctx context.Context, p methods.ConversationMCPSettings) (*methods.ConversationMCPSettingsResult, error) {
	release, err := d.s.lockConversation(ctx, p.ConversationID)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := checkOwnedSource(ctx); err != nil {
		return nil, err
	}
	t, err := d.targetLocked(ctx, p.ConversationID, "", p.ConversationID)
	if err != nil {
		return nil, err
	}
	a, ok := d.s.agent.(ownedMCPAgent)
	if !ok || !t.open.State.Capabilities.MCP {
		return nil, ownedError("UNSUPPORTED", "Agent does not advertise MCP settings")
	}
	unlock, err := d.reserveAgent(ctx, t.view.AgentServer)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := checkOwnedSource(ctx); err != nil {
		return nil, err
	}
	if !d.currentTarget(&t) {
		return nil, ownedError("STALE_REVISION", "Agent session changed")
	}
	return a.MCPSettings(ctx, &methods.ACPMCPSettingsParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: t.view.AgentServer}, MCPSettingsRequest: acp.MCPSettingsRequest{SessionID: acpsdk.SessionId(t.view.SessionID)}}, d.s.owned.g)
}

func (d *OwnedSettings) MCPChange(ctx context.Context, p methods.ConversationMCPChange) (methods.ConversationAck, error) {
	if err := d.validateAction(&p); err != nil {
		return methods.ConversationAck{}, err
	}
	digest, err := d.sensitiveDigest(p)
	if err != nil {
		return methods.ConversationAck{}, err
	}
	return d.mutate(ctx, p.ConversationCommand, "mcpChange", "", p.ConversationID, digest, func(t settingTarget) (settingsProjection, error) {
		a, ok := d.s.agent.(ownedMCPAgent)
		if !ok || !t.open.State.Capabilities.MCP {
			return nil, ownedError("UNSUPPORTED", "Agent does not advertise MCP settings")
		}
		agent := methods.ACPAgentServerParams{AgentServer: t.view.AgentServer}
		id := acpsdk.SessionId(t.view.SessionID)
		o := p.Operation
		g := d.s.owned.g
		var err error
		switch o.Type {
		case "setServerDisabled":
			_, err = a.MCPSetServerDisabled(ctx, &methods.ACPMCPSetServerDisabledParams{ACPAgentServerParams: agent, MCPSetServerDisabledRequest: acp.MCPSetServerDisabledRequest{SessionID: id, ServerName: *o.ServerName, Disabled: *o.Disabled}}, g)
		case "deleteSecrets":
			_, err = a.MCPDeleteSecrets(ctx, &methods.ACPMCPDeleteSecretsParams{ACPAgentServerParams: agent, MCPDeleteSecretsRequest: acp.MCPDeleteSecretsRequest{SessionID: id, ServerID: *o.ServerID, ServerURL: *o.ServerURL}}, g)
		case "authenticate":
			_, err = a.MCPAuthenticate(ctx, &methods.ACPMCPAuthenticateParams{ACPAgentServerParams: agent, MCPAuthenticateRequest: acp.MCPAuthenticateRequest{SessionID: id, ServerID: *o.ServerID, ServerURL: *o.ServerURL, ServerName: *o.ServerName}}, g)
		case "setInputVariable":
			_, err = a.MCPSetInputVariable(ctx, &methods.ACPMCPSetInputVariableParams{ACPAgentServerParams: agent, MCPSetInputVariableRequest: acp.MCPSetInputVariableRequest{SessionID: id, ServerID: *o.ServerID, ServerURL: *o.ServerURL, VariableName: *o.VariableName, Value: *o.Value}}, g)
		default:
			return nil, invalidOwned("Unknown MCP operation")
		}
		var wire *jsonrpc2.WireError
		if errors.As(err, &wire) {
			return nil, &jsonrpc2.WireError{Code: wire.Code, Message: "Agent rejected MCP operation"}
		}
		return nil, err
	})
}

// RefreshConnectors records the current leg before attempting an idle reload.
// Retry with requested=false on turn settlement, outside the conversation lock.
func (d *OwnedSettings) RefreshConnectors(ctx context.Context, id string, requested bool) (bool, error) {
	release, err := d.s.lockConversation(ctx, id)
	if err != nil {
		return false, err
	}
	defer release()
	if err := checkOwnedSource(ctx); err != nil {
		return false, err
	}
	b, _, err := d.s.nav.OwnedImportBinding(ctx, id)
	if err != nil || b == nil {
		return false, err
	}
	key := "ownedConnectorRefresh/" + id
	if requested {
		if err = d.s.nav.WriteControlState(ctx, key, b.LegID); err != nil {
			return false, err
		}
	}
	var leg string
	if err = d.s.nav.ReadControlState(ctx, key, &leg); err != nil || leg == "" {
		return false, err
	}
	if leg != b.LegID {
		return false, d.s.nav.DeleteControlState(ctx, key)
	}
	v, err := d.s.view(ctx, id, d.s.owned.g)
	if err != nil {
		return false, err
	}
	if _, busy := d.s.owned.live.Load(id); busy || ownedBusy(v) {
		return false, nil
	}
	d.mu.Lock()
	delete(d.warm, id)
	d.mu.Unlock()
	_, err = d.openLocked(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, id)
	if err != nil {
		return false, err
	}
	return true, d.s.nav.DeleteControlState(ctx, key)
}
