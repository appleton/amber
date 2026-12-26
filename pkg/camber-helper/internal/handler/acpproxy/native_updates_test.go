package acpproxy

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNativeReleaseManifests(t *testing.T) {
	digest := strings.Repeat("1", 64)
	codex := `{"tag_name":"rust-v0.180.0","assets":[{"name":"codex-aarch64-apple-darwin.tar.gz","digest":"sha256:wrong"},{"name":"codex-package-aarch64-apple-darwin.tar.gz","browser_download_url":"https://example.org","digest":"sha256:` + digest + `"}]}`
	got, err := codexRelease([]byte(codex), "arm64")
	require.NoError(t, err)
	assert.Equal(t, "https://releases.openai.com/codex/releases/0.180.0/codex-package-aarch64-apple-darwin.tar.gz", got.url)
	assert.Equal(t, digest, got.checksum)
	for _, pair := range [][2]string{{digest, ""}, {digest, strings.Repeat("z", 64)}, {"0.180.0", "../other"}, {"0.180.0", "0.181.0-beta.1"}, {"rust-v", ""}} {
		_, err = codexRelease([]byte(strings.ReplaceAll(codex, pair[0], pair[1])), "arm64")
		assert.Error(t, err)
	}
	claude := `{"version":"2.1.333","platforms":{"darwin-x64":{"binary":"claude","checksum":"` + digest + `"}}}`
	got, err = claudeRelease([]byte(claude), "2.1.333", "amd64")
	require.NoError(t, err)
	assert.Equal(t, "https://downloads.claude.ai/claude-code-releases/2.1.333/darwin-x64/claude", got.url)
	_, err = claudeRelease([]byte(claude), "2.1.333", "arm64")
	assert.Error(t, err)
	_, err = claudeRelease([]byte(claude), "2.1.332", "amd64")
	assert.Error(t, err)
}

func TestNativePackageSwitch(t *testing.T) {
	root := t.TempDir()
	stage := func(version string) string {
		dir, err := os.MkdirTemp(root, ".install-*")
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "package", "bin"), 0700))
		if version != "" {
			require.NoError(t, writeClaude(strings.NewReader(version), filepath.Join(dir, "package/bin/claude"), fmt.Sprintf("%x", sha256.Sum256([]byte(version)))))
		}
		return dir
	}
	read := func(link string) string {
		data, err := os.ReadFile(filepath.Join(root, link, "bin/claude"))
		require.NoError(t, err)
		return string(data)
	}
	require.NoError(t, activateNative(root, stage("1"), "1.0.0"))
	bad := filepath.Join(stage(""), "package/bin/claude")
	require.ErrorContains(t, writeClaude(strings.NewReader("invalid"), bad, strings.Repeat("1", 64)), "checksum")
	assert.False(t, isExecutableFile(bad))
	assert.Equal(t, "1", read("current"))
	require.NoError(t, activateNative(root, stage("2"), "2.0.0"))
	assert.Equal(t, "1", read("previous"))
	assert.Equal(t, "2", read("current"))
	require.NoError(t, activateNative(root, stage("3"), "3.0.0"))
	assert.Equal(t, "2", read("previous"))
	assert.Equal(t, "3", read("current"))
	releases, err := filepath.Glob(filepath.Join(root, "release-*"))
	require.NoError(t, err)
	assert.Len(t, releases, 2)
}

func TestNativeOffersProtectProfiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CAMBER_SKIP_LOGIN_SHELL", "1")
	wrapper := filepath.Join(home, "codex")
	marker := filepath.Join(home, "executed")
	require.NoError(t, os.WriteFile(wrapper, []byte("#!/bin/sh\ntouch '"+marker+"'"), 0700))
	profiles := methods.ACPAgentServers{
		"codex-acp":  {Type: "native", Command: "codex", Env: map[string]string{"CODEX_PATH": wrapper}},
		"claude-acp": {Type: "native", Command: "claude", Env: map[string]string{"CLAUDE_PATH": filepath.Join(home, "missing")}},
	}
	assert.Empty(t, NativeOffers(t.Context(), profiles))
	assert.NoFileExists(t, marker)
	for _, req := range []methods.NativeProviderOffer{
		{AgentServer: "claude-acp", Provider: "claude", Action: "install"},
		{AgentServer: "codex-native", Provider: "codex", Action: "install"},
		{AgentServer: "codex-acp", Provider: "codex", Action: "guide"},
		{AgentServer: "unknown", Provider: "../unknown", Action: "install"},
	} {
		require.Error(t, InstallNativeProvider(t.Context(), profiles, req))
	}
	assert.NoFileExists(t, marker)
}

func TestNativeClaudeChannel(t *testing.T) {
	dir := t.TempDir()
	env := []string{"CLAUDE_CONFIG_DIR=" + dir}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"autoUpdatesChannel":"stable"}`), 0600))
	channel, disabled := claudeUpdateSettings(env)
	assert.Equal(t, "stable", channel)
	assert.False(t, disabled)
	_, disabled = claudeUpdateSettings(append(env, "DISABLE_AUTOUPDATER=1"))
	assert.True(t, disabled)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"env":{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC":"1"}}`), 0600))
	_, disabled = claudeUpdateSettings(env)
	assert.True(t, disabled)
}
