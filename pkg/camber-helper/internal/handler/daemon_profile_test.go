package handler

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitDaemonProfile(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "operator's profile")
	require.NoError(t, InitDaemonProfile(profile))
	config := filepath.Join(profile, "assistant.json")
	for path, mode := range map[string]os.FileMode{profile: 0700, config: 0600} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm())
	}
	data, err := os.ReadFile(config)
	require.NoError(t, err)
	assert.True(t, json.Valid(data))
	assert.Contains(t, string(data), "$comment")
	_, err = acpnav.NewAssistantConfigAgentServerStore(config).ListAgentServers(context.Background())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config, []byte("operator content"), 0600))
	require.NoError(t, InitDaemonProfile(profile))
	data, err = os.ReadFile(config)
	require.NoError(t, err)
	assert.Equal(t, "operator content", string(data))
	require.NoError(t, os.Chmod(profile, 0755))
	err = InitDaemonProfile(profile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "0755")
	parent, resolveErr := filepath.EvalSymlinks(filepath.Dir(profile))
	require.NoError(t, resolveErr)
	assert.Contains(t, err.Error(), "chmod 0700 '"+parent+"/operator'\\''s profile'")
}

func TestDaemonKeychainSessionWarning(t *testing.T) {
	yes := func() bool { return true }
	no := func() bool { return false }
	unused := func() bool { require.FailNow(t, "unexpected probe"); return false }
	assert.Empty(t, sessionWarning("linux", unused, unused))
	assert.Empty(t, sessionWarning("darwin", yes, yes))
	for _, hint := range []string{sessionWarning("darwin", no, unused), sessionWarning("darwin", yes, no)} {
		for _, remedy := range []string{"LaunchAgent", "security unlock-keychain", "CLAUDE_CODE_OAUTH_TOKEN", "claude setup-token"} {
			assert.Contains(t, hint, remedy)
		}
	}
}

func TestDaemonConfigPermissions(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "assistant.json")
	_, err := daemonConfigPath(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config, []byte("{}"), 0600))
	require.NoError(t, os.Chmod(config, 0666))
	_, err = daemonConfigPath(config)
	require.Error(t, err)
	require.NoError(t, os.Chmod(config, 0600))
	require.NoError(t, os.Chmod(dir, 0777))
	_, err = daemonConfigPath(config)
	require.Error(t, err)
}
