package handler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestControlToolsShareAgentServerHandlersAndBroadcastChanges(t *testing.T) {
	h := New()
	h.config = &Config{AssistantHost: "desktop"}
	h.acpNavHandler.SetAgentServerStore(acpnav.NewAssistantConfigAgentServerStore(filepath.Join(t.TempDir(), "assistant.json")))
	var mu sync.Mutex
	var notified []string
	h.remoteHub.SetPrimary(func(_ context.Context, method string, _ any) error {
		mu.Lock()
		defer mu.Unlock()
		notified = append(notified, method)
		return nil
	})

	tools := h.controlTools()
	require.Same(t, h.appAgentServers, tools.AgentServers.Ops, "control actions share the desktop's agent-server mutations and their lock")
	ctx := context.Background()
	saved, err := tools.AgentServers.Ops.Edit(ctx, func(_ methods.ACPNavAgentServersState, set *methods.ACPNavSetAgentServersParams) error {
		set.AgentServers["mine"] = methods.ACPAgentServerConfig{Command: "my-acp"}
		return nil
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "my-acp", saved.AgentServers["mine"].Command)
	listed, err := tools.AgentServers.List(ctx, &methods.ACPNavListAgentServersParams{}, nil)
	require.NoError(t, err)
	assert.Equal(t, "my-acp", listed.AgentServers["mine"].Command)

	mu.Lock()
	defer mu.Unlock()
	assert.Contains(t, notified, methods.ACPNavAgentServersDidChangeMethod)
	assert.Same(t, h.mcpServersHandler, tools.MCPServers)
}

func TestControlToolsListSkillsUsesGivenWorkspaces(t *testing.T) {
	workspace := t.TempDir()
	dir := filepath.Join(workspace, ".camber", "skills", "ship")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: ship\ndescription: Ship it\n---\n"), 0o644))

	skills := New().controlTools().ListSkills([]string{workspace})
	var found bool
	for _, skill := range skills {
		if skill.Name == "ship" {
			found = true
			assert.Equal(t, "workspace", skill.Location)
			assert.Equal(t, dir, skill.DirPath)
		}
	}
	assert.True(t, found, "workspace skill listed")
}

func TestControlToolsDefaultFallsBackAfterLocalAgentRemoval(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assistant.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"default_agent_server": "local",
		"default_agent_server_pinned": true,
		"agent_servers": {"local": {"type": "local"}, "z": {"command": "z-acp"}, "a": {"command": "a-acp"}}
	}`), 0o600))
	h := New()
	h.acpNavHandler.SetAgentServerStore(acpnav.NewAssistantConfigAgentServerStore(path))

	listed, err := h.controlTools().AgentServers.List(t.Context(), &methods.ACPNavListAgentServersParams{}, nil)
	require.NoError(t, err)
	assert.NotContains(t, listed.AgentServers, "local")
	assert.Equal(t, "a", listed.DefaultAgentServer)
	assert.False(t, listed.DefaultAgentServerPinned)

	_, err = h.controlTools().AgentServers.Ops.SetDefaultAgentServer(t.Context(), &methods.AppSetDefaultAgentServerParams{
		AgentServer: "a",
		Pinned:      new(true),
	}, nil)
	require.NoError(t, err)
	updated, err := h.acpNavHandler.SetAgentServers(t.Context(), &methods.ACPNavSetAgentServersParams{
		AgentServers: methods.ACPAgentServers{"z": {Command: "z-acp"}},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, "z", updated.DefaultAgentServer)
	assert.False(t, updated.DefaultAgentServerPinned)
}

func TestRemoteAgentSettingsProjectPrivateConfiguration(t *testing.T) {
	state := methods.ACPNavAgentServersState{
		DefaultAgentServer:       "local",
		DefaultAgentServerPinned: true,
		AgentServers: methods.ACPAgentServers{
			"local": {Type: "custom", Command: "private-local"},
			"mine":  {Type: "custom", Command: "private-command", Args: []string{"private-arg"}, Env: map[string]string{"TOKEN": "private-token"}},
			"registry": {
				Type: "registry", Command: "npx", Args: []string{"-y", "public-package@1.2.3"}, Env: map[string]string{"TOKEN": "private-token"},
				Binary: map[string]methods.ACPAgentServerBinaryDistribution{"linux": {
					Archive: "https://private-user:private-password@example.com/1.2.3.tar.gz?token=private-token",
					Cmd:     "./public-program", Env: map[string]string{"TOKEN": "private-token"},
				}},
			},
		},
	}
	reply, err := json.Marshal(methods.AppInstallAgentServerOutput{State: state, Config: state.AgentServers["registry"]})
	require.NoError(t, err)
	output, err := projectRemoteAgentSettings(methods.AppInstallAgentServerMethod, json.RawMessage(reply))
	require.NoError(t, err)
	redacted := output.(methods.AppInstallAgentServerOutput)
	wire, err := json.Marshal(redacted)
	require.NoError(t, err)
	assert.NotContains(t, string(wire), "private-")
	assert.Contains(t, redacted.State.AgentServers, "local")
	assert.Equal(t, "local", redacted.State.DefaultAgentServer)
	assert.True(t, redacted.State.DefaultAgentServerPinned)
	assert.Equal(t, []string{"-y", "public-package@1.2.3"}, redacted.Config.Args)
	assert.Equal(t, "https://example.com/1.2.3.tar.gz", redacted.Config.Binary["linux"].Archive)
	assert.Equal(t, "private-token", state.AgentServers["registry"].Binary["linux"].Env["TOKEN"])

	assert.Error(t, authorizeRemoteAgentSettings(methods.ACPNavSetAgentServersMethod, json.RawMessage(`{}`)))
	assert.Error(t, authorizeRemoteAgentSettings(methods.AppInstallAgentServerMethod, json.RawMessage(`{"agentServer":"mine","config":{"command":"anything"}}`)))
	assert.NoError(t, authorizeRemoteAgentSettings(methods.ConversationAgentRestartMethod, json.RawMessage(`{"agentServer":"local"}`)))
	assert.NoError(t, authorizeRemoteAgentSettings(methods.AppInstallAgentServerMethod, json.RawMessage(`{"agentServer":"registry"}`)))
}
