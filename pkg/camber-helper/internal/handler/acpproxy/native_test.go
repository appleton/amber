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
