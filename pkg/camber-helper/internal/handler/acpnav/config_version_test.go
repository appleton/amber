package acpnav

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUpgradeKeepsOriginalAndStableBindings(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "assistant.json")
	next := filepath.Join(dir, "assistant-v2.json")
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", old)
	t.Setenv("AMBER_NATIVE_PROVIDERS", "1")
	before := []byte(`{"$schema":"` + previousAssistantConfigSchemaURL + `","agent_servers":{
	"codex-acp":{"command":"npx","args":["-y","@agentclientprotocol/codex-acp@2.6.0"],"env":{"CODEX_HOME":"/work"},"future":42},
	"codex-native":{"type":"native","command":"codex","env":{"CODEX_HOME":"/work"},"default_config_options":{"model":"new"}},
	"claude-acp":{"type":"registry","pinned_config_options":["mode"]},
	"claude-native":{"type":"native","command":"claude"},
	"other":{"command":"wrapper"}
	},"default_agent_server":"codex-native","default_agent_server_pinned":true,"future_setting":99}`)
	require.NoError(t, os.WriteFile(old, before, 0644))
	assert.Equal(t, old, SharedConfigStore().path)
	assert.NoFileExists(t, next)
	s := DesktopConfigStore()
	s.SetNativeDiscovery(func(string, map[string]string) bool { return true })
	ctx := t.Context()
	agents, err := s.ListAgentServers(ctx)
	require.NoError(t, err)
	require.Len(t, agents, 3)
	assert.True(t, agents["codex-acp"].NativePreviewAlias)
	assert.True(t, agents["claude-acp"].NativePreviewAlias)
	assert.Equal(t, "native", agents["codex-acp"].Type)
	assert.Equal(t, "new", agents["codex-acp"].DefaultConfigOptions["model"])
	assert.Equal(t, "/work", agents["codex-acp"].Env["CODEX_HOME"])
	assert.Empty(t, agents["codex-acp"].Args)
	assert.Equal(t, "native", agents["claude-acp"].Type)
	assert.Equal(t, []string{"mode"}, agents["claude-acp"].PinnedConfigOptions)
	assert.Equal(t, "wrapper", agents["other"].Command)
	def, err := s.GetDefaultAgentServer(ctx)
	require.NoError(t, err)
	assert.Equal(t, "codex-acp", def)
	pin, err := s.GetDefaultAgentServerPinned(ctx)
	require.NoError(t, err)
	assert.True(t, pin)
	after, err := os.ReadFile(old)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	info, err := os.Stat(next)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
	content, err := os.ReadFile(next)
	require.NoError(t, err)
	assert.Contains(t, string(content), assistantConfigSchemaURL)
	assert.Contains(t, string(content), `"future": 42`)
	assert.Contains(t, string(content), `"future_setting": 99`)
	assert.NotContains(t, string(content), "npx")
	assert.Equal(t, next, SharedConfigStore().path)
	require.NoError(t, os.WriteFile(old, []byte("{}"), 0600))
	reopened := DesktopConfigStore()
	reopened.SetNativeDiscovery(func(string, map[string]string) bool { return true })
	got, err := reopened.ListAgentServers(ctx)
	require.NoError(t, err)
	assert.Equal(t, agents, got)
	again, err := os.ReadFile(next)
	require.NoError(t, err)
	assert.Equal(t, content, again)
}

func TestInvalidUpgradeCanBeRetried(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assistant.json")
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", path)
	s := DesktopConfigStore()
	for _, bad := range []string{"{", "null", `{"agent_servers":42}`} {
		require.NoError(t, os.WriteFile(path, []byte(bad), 0600))
		_, err := s.ListAgentServers(t.Context())
		require.True(t, IsAssistantConfigParseError(err))
		assert.ErrorContains(t, err, path)
		assert.NoFileExists(t, s.path)
	}
	require.NoError(t, os.WriteFile(path, []byte(`{"agent_servers":{"other":{"command":"test"}}}`), 0600))
	got, err := s.ListAgentServers(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "test", got["other"].Command)
}

func TestUpgradeKeepsSeparateProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "assistant.json")
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", path)
	require.NoError(t, os.WriteFile(path, []byte(`{"agent_servers":{"codex-acp":{"type":"registry","env":{"CODEX_HOME":"work"}},"codex-native":{"type":"native","command":"codex","env":{"CODEX_HOME":"personal"}}}}`), 0600))
	s := DesktopConfigStore()
	s.SetNativeDiscovery(func(provider string, _ map[string]string) bool { return provider == "codex" })
	got, err := s.ListAgentServers(t.Context())
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "work", got["codex-acp"].Env["CODEX_HOME"])
	assert.Equal(t, "personal", got["codex-native"].Env["CODEX_HOME"])
	s.SetNativeDiscovery(func(_ string, env map[string]string) bool { return env["CODEX_HOME"] == "work" })
	visible, err := s.ListAgentServers(t.Context())
	require.NoError(t, err)
	assert.NotContains(t, visible, "codex-native")
	assert.False(t, visible["codex-acp"].NativePreviewAlias)
}

func TestMergePreviewPreferences(t *testing.T) {
	for _, def := range []string{"claude-native", "codex-native", "codex-acp"} {
		t.Run(def, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "assistant-v2.json")
			require.NoError(t, os.WriteFile(p, []byte(`{"default_agent_server":"`+def+`","agent_servers":{
  "claude-native":{"type":"native","command":"claude"},
  "codex-acp":{"type":"registry","default_config_options":{"model":"last","reasoning_effort":"high","fast-mode":"on"},"pinned_config_options":["reasoning_effort","fast-mode"]},
  "codex-native":{"type":"native","command":"codex","default_config_options":{"model":"star","fast-mode":"off","mode":"agent-full-access"},"pinned_config_options":["model","fast-mode"]}
  }}`), 0600))
			for range 2 {
				s := NewAssistantConfigAgentServerStore(p)
				s.SetNativeDiscovery(func(string, map[string]string) bool { return true })
				m, err := s.ListAgentServers(t.Context())
				require.NoError(t, err)
				require.NotContains(t, m, "codex-native")
				c := m["codex-acp"]
				assert.ElementsMatch(t, []string{"model", "reasoning_effort", "fast-mode"}, c.PinnedConfigOptions)
				assert.Equal(t, "star", c.DefaultConfigOptions["model"])
				assert.Equal(t, "high", c.DefaultConfigOptions["reasoning_effort"])
				if def == "codex-native" {
					assert.Equal(t, "off", c.DefaultConfigOptions["fast-mode"])
				} else {
					assert.Equal(t, "on", c.DefaultConfigOptions["fast-mode"])
					assert.NotContains(t, c.DefaultConfigOptions, "mode")
				}
			}
		})
	}
}
