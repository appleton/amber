package acpnav

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/adrg/xdg"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/appleton/camber/pkg/common/userconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStorageMigrationPreservesManagedGitWorktreeAndNavigation(t *testing.T) {
	root, legacy, current := storageMigrationFixture(t)
	checkout := filepath.Join(root, "checkout")
	require.NoError(t, os.Mkdir(checkout, 0o700))
	git := func(path string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", path}, args...)...)
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return string(output)
	}
	git(checkout, "init", "--quiet")
	git(checkout, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "--quiet", "-m", "Initial")
	oldWorktree, newWorktree := filepath.Join(legacy, "worktrees", "fixture"), filepath.Join(current, "worktrees", "fixture")
	require.NoError(t, os.MkdirAll(filepath.Dir(oldWorktree), 0o700))
	git(checkout, "worktree", "add", "--quiet", "-b", "fixture", oldWorktree)
	path := filepath.Join(root, "nav.db")
	store, err := Open(t.Context(), path)
	require.NoError(t, err)
	_, err = store.UpsertProject(t.Context(), methods.ACPNavUpsertProjectParams{Path: oldWorktree, Name: "saved worktree"})
	require.NoError(t, err)
	require.NoError(t, store.UpsertConversation(t.Context(), methods.ACPNavConversation{
		ID: "saved-chat", WorkspacePath: oldWorktree, Cwd: oldWorktree, AgentServer: "fixture", SessionID: "saved-session", WorkingDirectories: []string{oldWorktree, checkout},
	}))
	metadata, err := json.Marshal(map[string]string{"historic_path": oldWorktree})
	require.NoError(t, err)
	_, err = store.db.ExecContext(t.Context(), `UPDATE conversations SET metadata_json=? WHERE id='saved-chat'`, string(metadata))
	require.NoError(t, err)
	require.NoError(t, store.Close())
	require.NoError(t, userconfig.PrepareStorage())
	for range 2 {
		store, err = Open(t.Context(), path)
		require.NoError(t, err)
		// A lookup using either spelling reaches the same stored project key.
		_, err := store.GetProjectSettings(t.Context(), oldWorktree)
		require.NoError(t, err)
		_, err = store.GetProjectSettings(t.Context(), newWorktree)
		require.NoError(t, err)
		var workspace, cwd, directories, savedMetadata string
		require.NoError(t, store.db.QueryRowContext(t.Context(), `SELECT workspace_path,cwd,working_directories_json,metadata_json FROM conversations WHERE id='saved-chat'`).Scan(&workspace, &cwd, &directories, &savedMetadata))
		canonical, err := filepath.EvalSymlinks(newWorktree)
		require.NoError(t, err)
		assert.Equal(t, canonical, workspace)
		assert.Equal(t, canonical, cwd)
		var dirs []string
		require.NoError(t, json.Unmarshal([]byte(directories), &dirs))
		require.Len(t, dirs, 2)
		assert.Equal(t, canonical, dirs[0])
		assert.Equal(t, checkout, dirs[1])
		assert.JSONEq(t, string(metadata), savedMetadata, "user metadata is not path-rewritten")
		assert.Empty(t, git(newWorktree, "status", "--porcelain"))
		assert.Empty(t, git(oldWorktree, "status", "--porcelain"))
		require.NoError(t, store.Close())
	}
	store, err = Open(t.Context(), path)
	require.NoError(t, err)
	defer store.Close()
	created, err := store.CreateWorktree(t.Context(), checkout, "fresh")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(root, ".amber", "worktrees", "checkout", "fresh"), created.Path)
	assert.Empty(t, git(oldWorktree, "status", "--porcelain"))
	assert.Empty(t, git(newWorktree, "status", "--porcelain"))
}

func TestStoragePathCollisionRollsBackWithoutOverwritingProjects(t *testing.T) {
	root, legacy, current := storageMigrationFixture(t)
	oldProject, newProject := filepath.Join(legacy, "project"), filepath.Join(current, "project")
	require.NoError(t, os.MkdirAll(oldProject, 0o700))
	path := filepath.Join(root, "nav.db")
	store, err := Open(t.Context(), path)
	require.NoError(t, err)
	defer store.Close()
	for _, project := range []string{oldProject, newProject} {
		_, err = store.UpsertProject(t.Context(), methods.ACPNavUpsertProjectParams{Path: project, Name: project})
		require.NoError(t, err)
	}
	require.NoError(t, userconfig.PrepareStorage())
	reopened, err := Open(t.Context(), path)
	require.ErrorContains(t, err, "without overwriting")
	assert.Nil(t, reopened)
	var count int
	require.NoError(t, store.db.QueryRowContext(t.Context(), `SELECT count(*) FROM projects`).Scan(&count))
	assert.Equal(t, 2, count)
}

func storageMigrationFixture(t *testing.T) (root, legacy, current string) {
	t.Helper()
	root = t.TempDir()
	var err error
	root, err = filepath.EvalSymlinks(root)
	require.NoError(t, err)
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	previous := xdg.StateHome
	xdg.StateHome = filepath.Join(root, "state")
	t.Cleanup(func() { xdg.StateHome = previous })
	return root, filepath.Join(xdg.StateHome, "poolside"), filepath.Join(xdg.StateHome, "amber")
}
