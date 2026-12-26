package acpproxy

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeDiscovery(t *testing.T) {
	home := t.TempDir()
	bin := filepath.Join(home, ".local", "bin")
	require.NoError(t, os.MkdirAll(bin, 0700))
	local := filepath.Join(bin, "claude")
	require.NoError(t, os.WriteFile(local, []byte("do not run"), 0700))
	dir := t.TempDir()
	preferred := filepath.Join(dir, "claude")
	require.NoError(t, os.WriteFile(preferred, []byte("do not run"), 0700))
	t.Chdir(dir)
	env := []string{"PATH=.", "HOME=" + home}
	got, ok := nativeExecutable("claude", env)
	require.True(t, ok)
	assert.Equal(t, local, got, "ignore workspace-relative PATH entries")
	env = append(env, "PATH="+dir)
	helper, args, err := nativeLaunch("claude", env, nil)
	require.NoError(t, err)
	assert.True(t, filepath.IsAbs(helper))
	assert.Equal(t, []string{"native-provider", "claude", preferred}, args)
	_, _, err = nativeLaunch("claude", env, []string{"--print"})
	require.ErrorContains(t, err, "arguments")
	_, _, err = nativeLaunch("unknown", env, nil)
	require.ErrorContains(t, err, "unsupported native provider")
}

func TestNativeLogin(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		t.Run(provider, func(t *testing.T) {
			dir := t.TempDir()
			executable := filepath.Join(dir, provider)
			p := claudeProcessWithStatusOutput("")
			p.initResp.AgentInfo.Name = "amber-" + provider
			helper, err := os.Executable()
			require.NoError(t, err)
			p.cmd.Args = []string{helper, "native-provider", provider, executable}
			p.cmd.Dir = dir
			p.cmd.Env = []string{"HOME=" + dir}
			h := &Handler{procs: map[string]*process{provider: p}}
			login, err := h.LoginCommand(provider)
			require.NoError(t, err)
			assert.Equal(t, dir, login.Dir)
			assert.Contains(t, login.Env, "HOME="+dir)
			if provider == "codex" {
				assert.Equal(t, []string{executable, "login", "--device-auth"}, login.Args)
			} else {
				assert.Equal(t, []string{executable, "auth", "login", "--claudeai"}, login.Args)
			}
			p.cmd.Args[1] = "something-else"
			_, err = h.LoginCommand(provider)
			require.Error(t, err)
		})
	}
}

func TestNativeExecutableOverride(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "my-codex")
	require.NoError(t, os.WriteFile(exe, []byte("fixture"), 0700))
	env := []string{"CODEX_PATH=" + exe, "CODEX_HOME=" + dir}
	_, args, err := nativeLaunch("codex", env, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"native-provider", "codex", exe}, args)
	_, _, err = nativeLaunch("codex", append(env, "CODEX_PATH=./other"), nil)
	require.Error(t, err)
}

func TestNativeLaunchAliasRequiresConfirmedMigration(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		key, alias := provider+"-acp", provider+"-native"
		work := AgentServerConfig{Type: "native", Command: provider, Env: map[string]string{"HOME": "/work"}}
		configured := map[string]AgentServerConfig{key: work}
		assert.NotContains(t, NormalizeAgentServers(configured), alias)
		work.NativePreviewAlias = true
		configured[key] = work
		assert.Equal(t, work, NormalizeAgentServers(configured)[alias])
		personal := AgentServerConfig{Type: "native", Command: provider, Env: map[string]string{"HOME": "/personal"}}
		configured[alias] = personal
		assert.Equal(t, personal, NormalizeAgentServers(configured)[alias])
	}
}

func TestNativeClaudeKeepsProfileEnvironment(t *testing.T) {
	t.Setenv("CAMBER_SKIP_LOGIN_SHELL", "1")
	t.Setenv("CLAUDE_CODE_USE_BEDROCK", "1")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "synthetic")
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "parent")
	t.Setenv("CLAUDE_AGENT_SDK_TEST", "1")
	for _, cfg := range []startConfig{{native: true, binary: "claude"}, {native: true, binary: "codex"}, {binary: "wrapper"}} {
		env, err := buildProcessEnv(cfg)
		require.NoError(t, err)
		for _, key := range []string{"CLAUDECODE", "CLAUDE_CODE_ENTRYPOINT", "CLAUDE_AGENT_SDK_TEST"} {
			assert.Empty(t, envValue(env, key))
		}
		if cfg.binary == "claude" {
			assert.Equal(t, "1", envValue(env, "CLAUDE_CODE_USE_BEDROCK"))
			assert.Equal(t, "synthetic", envValue(env, "CLAUDE_CODE_OAUTH_TOKEN"))
		} else {
			assert.Empty(t, envValue(env, "CLAUDE_CODE_USE_BEDROCK"))
			assert.Empty(t, envValue(env, "CLAUDE_CODE_OAUTH_TOKEN"))
		}
	}
	env, err := buildProcessEnv(startConfig{native: true, binary: "claude", env: map[string]string{"CLAUDE_CODE_USE_BEDROCK": "0"}})
	require.NoError(t, err)
	assert.Equal(t, "0", envValue(env, "CLAUDE_CODE_USE_BEDROCK"))
}
