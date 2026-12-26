package acpnav

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUnavailableProviderPreservesPinUntilExplicitChange(t *testing.T) {
	ctx := t.Context()
	store := NewAssistantConfigAgentServerStore(filepath.Join(t.TempDir(), "assistant-v2.json"))
	available := false
	store.SetNativeDiscovery(func(name string, _ map[string]string) bool { return name == "codex" || available })
	pinned := true
	original, other := "claude-acp", "codex-native"
	require.NoError(t, store.SetAgentServers(ctx, methods.ACPAgentServers{
		original: {Type: "registry"}, other: {Type: "native", Command: "codex"}, "aaa": {Type: "custom", Command: "other"},
	}, &original, &pinned))
	nav := NewServer()
	nav.SetAgentServerStore(store)
	state, err := nav.ListAgentServers(ctx, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "aaa", state.DefaultAgentServer)
	assert.False(t, state.DefaultAgentServerPinned)
	assert.NotContains(t, state.AgentServers, original)
	for _, explicit := range []bool{false, true} {
		available = false
		var pin *bool
		if explicit {
			pin = &pinned
		}
		require.NoError(t, store.SetAgentServers(ctx, state.AgentServers, &other, pin))
		available = true
		restored, err := nav.ListAgentServers(ctx, nil, nil)
		require.NoError(t, err)
		assert.True(t, restored.DefaultAgentServerPinned)
		if explicit {
			assert.Equal(t, other, restored.DefaultAgentServer)
		} else {
			assert.Equal(t, original, restored.DefaultAgentServer)
		}
	}
}

func TestNativeDiscoveryFollowsCLIAvailability(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assistant.json")
	store := NewAssistantConfigAgentServerStore(path)
	ctx := t.Context()
	installed := map[string]bool{}
	store.SetNativeDiscovery(func(name string, _ map[string]string) bool { return installed[name] })
	servers, err := store.ListAgentServers(ctx)
	require.NoError(t, err)
	assert.Empty(t, servers)
	assert.NoFileExists(t, path)

	installed["claude"], installed["codex"] = true, true
	servers, err = store.ListAgentServers(ctx)
	require.NoError(t, err)
	require.Len(t, servers, 2)
	assert.Equal(t, "native", servers["claude-native"].Type)
	assert.Equal(t, "codex", servers["codex-native"].Command)
	claude := servers["claude-native"]
	claude.Env = map[string]string{"CLAUDE_CONFIG_DIR": "/private/test"}
	claude.DefaultConfigOptions = map[string]string{"model": "opus"}
	claude.PinnedConfigOptions = []string{"model"}
	servers["claude-native"] = claude
	name, pinned := "claude-native", true
	require.NoError(t, store.SetAgentServers(ctx, servers, &name, &pinned))
	before, err := os.ReadFile(path)
	require.NoError(t, err)

	installed["claude"] = false
	servers, err = store.ListAgentServers(ctx)
	require.NoError(t, err)
	assert.NotContains(t, servers, name)
	assert.Contains(t, servers, "codex-native")
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	servers["other"] = methods.ACPAgentServerConfig{Type: "custom", Command: "other"}
	require.NoError(t, store.SetAgentServers(ctx, servers, nil, nil))

	installed["claude"] = true
	servers, err = store.ListAgentServers(ctx)
	require.NoError(t, err)
	assert.Equal(t, claude, servers[name])
	assert.Contains(t, servers, "other")
	def, err := store.GetDefaultAgentServer(ctx)
	require.NoError(t, err)
	assert.Equal(t, name, def)
	gotPin, err := store.GetDefaultAgentServerPinned(ctx)
	require.NoError(t, err)
	assert.True(t, gotPin)
}

func TestNativePreserveUnknownWrapperAndMigrateRegistry(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "assistant.json")
	store := NewAssistantConfigAgentServerStore(path)
	original := methods.ACPAgentServers{
		"codex-acp":  {Type: "custom", Command: "wrapper", Args: []string{"custom"}, Env: map[string]string{"CODEX_HOME": "private"}},
		"claude-acp": {Type: "registry", DefaultConfigOptions: map[string]string{"model": "opus"}, PinnedConfigOptions: []string{"model"}},
	}
	name, pin := "codex-acp", true
	require.NoError(t, store.SetAgentServers(ctx, original, &name, &pin))
	store.SetNativeDiscovery(func(string, map[string]string) bool { return true })
	servers, err := store.ListAgentServers(ctx)
	require.NoError(t, err)
	assert.Equal(t, original["codex-acp"], servers["codex-acp"])
	want := original["claude-acp"]
	want.Type, want.Command = "native", "claude"
	assert.Equal(t, want, servers["claude-acp"])
	assert.Equal(t, "native", servers["codex-native"].Type)
	assert.NotContains(t, servers, "claude-native")
	got, err := store.GetDefaultAgentServer(ctx)
	require.NoError(t, err)
	assert.Equal(t, name, got)
	pinned, err := store.GetDefaultAgentServerPinned(ctx)
	require.NoError(t, err)
	assert.True(t, pinned)
}

func TestNativeCustomCodexMigration(t *testing.T) {
	ctx := t.Context()
	store := NewAssistantConfigAgentServerStore(filepath.Join(t.TempDir(), "assistant.json"))
	old := methods.ACPAgentServerConfig{Type: "custom", Command: "npx", Args: []string{"-y", "@agentclientprotocol/codex-acp@2.6.0"}, Env: map[string]string{"CODEX_HOME": "/test/profile", "CODEX_PATH": "/test/bin/codex"}, DefaultConfigOptions: map[string]string{"fast-mode": "on", "model": "x"}, PinnedConfigOptions: []string{"model", "fast-mode"}}
	name, pin := "codex-acp", true
	require.NoError(t, store.SetAgentServers(ctx, methods.ACPAgentServers{name: old}, &name, &pin))
	store.SetNativeDiscovery(func(name string, env map[string]string) bool {
		return name == "codex" && env["CODEX_PATH"] == "/test/bin/codex"
	})
	agents, err := store.ListAgentServers(ctx)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	next := agents[name]
	assert.Equal(t, "native", next.Type)
	assert.Equal(t, "codex", next.Command)
	assert.Empty(t, next.Args)
	assert.Equal(t, old.Env, next.Env)
	assert.Equal(t, old.PinnedConfigOptions, next.PinnedConfigOptions)
	assert.Equal(t, old.DefaultConfigOptions, next.DefaultConfigOptions)
	id, err := store.GetDefaultAgentServer(ctx)
	require.NoError(t, err)
	assert.Equal(t, name, id)
}

func TestDiscoveryPreservesUnknownConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assistant.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"agent_servers":{"other":{"command":"custom","future":{"key":true}}},"unknown":42}`), 0600))
	s := NewAssistantConfigAgentServerStore(path)
	s.SetNativeDiscovery(func(name string, _ map[string]string) bool { return name == "codex" })
	_, err := s.ListAgentServers(t.Context())
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"future"`)
	assert.Contains(t, string(raw), `"unknown": 42`)
}

func TestNativeDiscoveryIgnoresPreviousDisableAndPreservesCustomAgent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assistant.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"native_providers_seen":{"codex":true},"agent_servers":{"claude-native":{"type":"custom","command":"wrapper"}}}`), 0600))
	store := NewAssistantConfigAgentServerStore(path)
	store.SetNativeDiscovery(func(string, map[string]string) bool { return true })
	got, err := store.ListAgentServers(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "codex", got["codex-native"].Command)
	assert.Equal(t, "wrapper", got["claude-native"].Command)
}

func TestNativeUpgradeKeepsAdapterConfigCacheForDowngrade(t *testing.T) {
	ctx := t.Context()
	server := newTestServer(t, ctx)
	store := NewAssistantConfigAgentServerStore(filepath.Join(t.TempDir(), "assistant.json"))
	server.SetAgentServerStore(store)
	const id = "codex-acp"
	require.NoError(t, store.SetAgentServers(ctx, methods.ACPAgentServers{id: {Type: "registry"}}, nil, nil))
	req := &methods.ACPNavGetConfigCacheParams{AgentServer: id}
	_, err := server.UpsertConfigCache(ctx, &methods.ACPNavUpsertConfigCacheParams{AgentServer: id, AgentInfo: []byte(`{"name":"legacy"}`)}, nil)
	require.NoError(t, err)
	store.SetNativeDiscovery(func(name string, _ map[string]string) bool { return name == "codex" })
	state, err := server.GetConfigCache(ctx, req, nil)
	require.NoError(t, err)
	assert.Nil(t, state.Entry)
	state, err = server.UpsertConfigCache(ctx, &methods.ACPNavUpsertConfigCacheParams{AgentServer: id, AgentInfo: []byte(`{"name":"native"}`)}, nil)
	require.NoError(t, err)
	require.NotNil(t, state.Entry)
	assert.Equal(t, id, state.Entry.AgentServer)
	old, err := server.store.GetConfigCache(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, old)
	assert.JSONEq(t, `{"name":"legacy"}`, string(old.AgentInfo))
}

func TestUpgradeRejectsSymlinkToOriginal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assistant.json")
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", path)
	store := DesktopConfigStore()
	const original = `{"agent_servers":{"claude-acp":{"type":"registry"}}}`
	require.NoError(t, os.WriteFile(path, []byte(original), 0600))
	require.NoError(t, os.Symlink(path, store.path))
	store.SetNativeDiscovery(func(string, map[string]string) bool { return true })
	_, err := store.ListAgentServers(t.Context())
	require.ErrorContains(t, err, "points to original")
	got, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, original, string(got))
}

func TestDirectClaudeAdapterMigration(t *testing.T) {
	for _, exe := range []string{"claude-agent-acp", "claude-code-acp"} {
		t.Run(exe, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "assistant.json")
			s := NewAssistantConfigAgentServerStore(path)
			old := methods.ACPAgentServerConfig{Type: "custom", Command: "/opt/bin/" + exe, Env: map[string]string{"CLAUDE_CONFIG_DIR": "/profile"}}
			require.NoError(t, s.SetAgentServers(t.Context(), methods.ACPAgentServers{"claude-acp": old}, nil, nil))
			s.SetNativeDiscovery(func(command string, _ map[string]string) bool { return command == "claude" })
			got, err := s.ListAgentServers(t.Context())
			require.NoError(t, err)
			require.Len(t, got, 1)
			assert.Equal(t, "native", got["claude-acp"].Type)
			assert.Equal(t, old.Env, got["claude-acp"].Env)
			assert.False(t, got["claude-acp"].NativePreviewAlias)
			old.Args = []string{"--custom"}
			assert.False(t, knownAdapter("claude", old))
		})
	}
}

func TestNativeAliasClearedBeforeFilteringUnavailableProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assistant.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"agent_servers":{"codex-acp":{"command":"codex","type":"native","native_preview_alias":true,"env":{"CODEX_HOME":"work"}},"codex-native":{"type":"native","command":"codex","env":{"CODEX_HOME":"personal"}}}}`), 0600))
	s := NewAssistantConfigAgentServerStore(path)
	s.SetNativeDiscovery(func(command string, env map[string]string) bool {
		return command == "codex" && env["CODEX_HOME"] == "work"
	})
	for range 2 {
		got, err := s.ListAgentServers(t.Context())
		require.NoError(t, err)
		require.Len(t, got, 1)
		assert.Equal(t, "work", got["codex-acp"].Env["CODEX_HOME"])
		assert.False(t, got["codex-acp"].NativePreviewAlias)
	}
	s.SetNativeDiscovery(func(command string, _ map[string]string) bool { return command == "codex" })
	both, err := s.ListAgentServers(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "personal", both["codex-native"].Env["CODEX_HOME"])
}

func TestNativeProfilesRetainMissingPath(t *testing.T) {
	store := NewAssistantConfigAgentServerStore(filepath.Join(t.TempDir(), "assistant-v2.json"))
	nav := NewServer()
	nav.SetAgentServerStore(store)
	_, err := nav.NativeProfiles()
	require.Error(t, err)
	store.SetNativeDiscovery(func(string, map[string]string) bool { return false })
	require.NoError(t, store.SetAgentServers(t.Context(), methods.ACPAgentServers{"codex-native": {Type: "native", Command: "codex", Env: map[string]string{"CODEX_PATH": "/private/missing"}}}, nil, nil))
	available, err := nav.AgentServers(t.Context())
	require.NoError(t, err)
	assert.Empty(t, available)
	raw, err := nav.NativeProfiles()
	require.NoError(t, err)
	assert.Equal(t, "/private/missing", raw["codex-native"].Env["CODEX_PATH"])
}
