package acpnav

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTransferCheckoutIgnoresInheritedGitPaths(t *testing.T) {
	isolationEnv(t)
	checkout, _ := gitRepo(t, map[string]string{"tracked": "checkout"})
	other, git := gitRepo(t, map[string]string{"tracked": "original"})
	store := isolationStore(t, checkout)
	require.NoError(t, os.WriteFile(filepath.Join(other, "tracked"), []byte("staged"), 0600))
	git(other, "add", "tracked")
	require.NoError(t, os.Remove(filepath.Join(checkout, "tracked")))
	t.Run("populate", func(t *testing.T) {
		t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))
		t.Setenv("GIT_WORK_TREE", other)
		require.NoError(t, store.populateTransferCheckout(t.Context(), checkout, 0))
	})
	assert.Equal(t, "staged", gitOutput(t, other, "show", ":tracked"))
	for dir, want := range map[string]string{other: "staged", checkout: "checkout"} {
		data, err := os.ReadFile(filepath.Join(dir, "tracked"))
		require.NoError(t, err)
		assert.Equal(t, want, string(data))
	}
}

func TestWorkspaceIdentityUpgrade(t *testing.T) {
	for _, kind := range []string{"legacy", "owned", "owned-peer"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "private", "nav.db")
			store, err := OpenOwned(ctx, path)
			require.NoError(t, err)
			defer store.Close()
			root := filepath.Join(t.TempDir(), "repo")
			child := root + "-child"
			_, err = store.UpsertProject(ctx, methods.ACPNavUpsertProjectParams{Path: root})
			require.NoError(t, err)
			_, err = store.UpsertProject(ctx, methods.ACPNavUpsertProjectParams{Path: child, ParentPath: &root, IsWorktree: true})
			require.NoError(t, err)
			downSource, err := migrationsFS.ReadFile("migrations/20261209000200_workspace_git_sources.down.sql")
			require.NoError(t, err)
			_, err = store.db.Exec(string(downSource))
			require.NoError(t, err)
			downSetup, err := migrationsFS.ReadFile("migrations/20261209000100_workspace_import_setup.down.sql")
			require.NoError(t, err)
			_, err = store.db.Exec(string(downSetup))
			require.NoError(t, err)
			down, err := migrationsFS.ReadFile("migrations/20261209000000_workspace_transfers.down.sql")
			require.NoError(t, err)
			_, err = store.db.Exec(string(down))
			require.NoError(t, err)
			_, err = store.db.Exec("UPDATE acp_nav_migrations SET version=20260717130000")
			require.NoError(t, err)
			open := Open
			switch kind {
			case "owned":
				open = OpenOwned
			case "owned-peer":
				open = OpenOwnedPeer
			}
			upgraded, err := open(ctx, path)
			require.NoError(t, err)
			parent := projectByPath(t, upgraded, root)
			tree := projectByPath(t, upgraded, child)
			assert.True(t, canonicalUUID(parent.ProjectID))
			assert.True(t, canonicalUUID(parent.WorkspaceID))
			assert.Equal(t, parent.ProjectID, tree.ProjectID)
			assert.NotEqual(t, parent.WorkspaceID, tree.WorkspaceID)
			require.NoError(t, upgraded.Close())
			reopened, err := open(ctx, path)
			require.NoError(t, err)
			defer reopened.Close()
			assert.Equal(t, parent, projectByPath(t, reopened, root))
			assert.Equal(t, tree, projectByPath(t, reopened, child))
		})
	}
}

func TestWorkspaceRevisionAndPinnedExport(t *testing.T) {
	ctx := t.Context()
	isolationEnv(t)
	root, git := gitRepo(t, map[string]string{"tracked": "committed"})
	store := isolationStore(t, root)
	checkout := projectByPath(t, store, cleanPath(root))
	revisionParams := methods.ACPNavWorkspaceRevisionParams{WorkspaceID: checkout.WorkspaceID}

	revision, err := store.WorkspaceRevision(ctx, revisionParams)
	require.NoError(t, err)
	assert.Equal(t, gitOutput(t, root, "branch", "--show-current"), revision.Branch)
	assert.Equal(t, gitOutput(t, root, "rev-parse", "HEAD"), revision.Commit)

	export := methods.ACPNavExportWorkspaceParams{
		RequestID: uuid.NewString(), WorkspaceID: checkout.WorkspaceID, ExpectedCommit: revision.Commit,
	}
	manifest, err := store.ExportWorkspace(ctx, export)
	require.NoError(t, err)
	assert.Equal(t, revision.Commit, manifest.Commit)

	git(root, "checkout", "--detach", "HEAD")
	git(root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "new head")
	detached, err := store.WorkspaceRevision(ctx, revisionParams)
	require.NoError(t, err)
	assert.Empty(t, detached.Branch)
	assert.Equal(t, gitOutput(t, root, "rev-parse", "HEAD"), detached.Commit)

	replay, err := store.ExportWorkspace(ctx, export)
	require.NoError(t, err)
	assert.Equal(t, manifest, replay)

	export.RequestID = uuid.NewString()
	_, err = store.ExportWorkspace(ctx, export)
	require.ErrorContains(t, err, "workspace HEAD changed")
	assert.NoDirExists(t, filepath.Join(store.transferRoot, "pending", export.RequestID))
	export.ExpectedCommit = detached.Commit
	pinned, err := store.ExportWorkspace(ctx, export)
	require.NoError(t, err)
	assert.Equal(t, detached.Commit, pinned.Commit)

	_, err = store.WorkspaceRevision(ctx, methods.ACPNavWorkspaceRevisionParams{WorkspaceID: uuid.NewString()})
	require.Error(t, err)
	for _, path := range []string{t.TempDir(), filepath.Join(root, "subdir")} {
		require.NoError(t, os.MkdirAll(path, 0700))
		project, err := store.UpsertProject(ctx, methods.ACPNavUpsertProjectParams{Path: path})
		require.NoError(t, err)
		_, err = store.WorkspaceRevision(ctx, methods.ACPNavWorkspaceRevisionParams{WorkspaceID: project.WorkspaceID})
		require.Error(t, err)
	}
}

func TestWorkspaceTransferRoundTrip(t *testing.T) {
	ctx := t.Context()
	isolationEnv(t)
	root, git := gitRepo(t, map[string]string{"tracked": "committed"})
	source := isolationStore(t, root)
	child := filepath.Join(t.TempDir(), "detached")
	git(root, "worktree", "add", "--detach", child, "HEAD")
	payload := make([]byte, 3*bundleChunk)
	_, err := rand.Read(payload)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(child, "payload"), payload, 0600))
	git(child, "add", "payload")
	git(child, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-m", "unpublished")
	require.NoError(t, os.WriteFile(filepath.Join(child, "tracked"), []byte("dirty"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(child, "untracked"), []byte("private"), 0600))
	checkout, err := source.UpsertProject(ctx, methods.ACPNavUpsertProjectParams{Path: child})
	require.NoError(t, err)
	t.Setenv("SHELL", "/bin/sh")
	sourceMarker := filepath.Join(t.TempDir(), "source-script-ran")
	t.Setenv("AMBER_TEST_SOURCE_SETUP_MARKER", sourceMarker)
	for _, path := range []string{root, child} {
		_, err := source.SetProjectSettings(ctx, methods.ACPNavSetProjectSettingsParams{
			Path: path, SetupScript: `touch "$AMBER_TEST_SOURCE_SETUP_MARKER"`,
		})
		require.NoError(t, err)
	}
	db := filepath.Join(t.TempDir(), "nav.db")
	dest, err := Open(ctx, db)
	require.NoError(t, err)
	defer dest.Close()
	id := uuid.NewString()
	exp := methods.ACPNavExportWorkspaceParams{RequestID: id, WorkspaceID: checkout.WorkspaceID}
	manifest, err := source.ExportWorkspace(ctx, exp)
	require.NoError(t, err)
	require.Greater(t, manifest.Size, int64(bundleChunk))
	large, err := source.ReadWorkspaceBundle(ctx, methods.ACPNavReadWorkspaceBundleParams{RequestID: id, MaxBytes: 2 * bundleChunk})
	require.NoError(t, err)
	require.Len(t, large.Data, base64.StdEncoding.EncodedLen(2*bundleChunk))
	_, err = dest.WriteWorkspaceBundle(ctx, methods.ACPNavWriteWorkspaceBundleParams{RequestID: id, Data: large.Data})
	require.NoError(t, err)
	_, err = source.ReadWorkspaceBundle(ctx, methods.ACPNavReadWorkspaceBundleParams{RequestID: id, MaxBytes: maxBundleChunk + 1})
	require.Error(t, err)
	assert.Equal(t, gitOutput(t, child, "rev-parse", "HEAD"), manifest.Commit)
	upload := func(src, dst *Store, id string, size int64) {
		t.Helper()
		for offset := int64(0); offset < size; {
			part, err := src.ReadWorkspaceBundle(ctx, methods.ACPNavReadWorkspaceBundleParams{RequestID: id, Offset: offset})
			require.NoError(t, err)
			write := methods.ACPNavWriteWorkspaceBundleParams{RequestID: id, Offset: offset, Data: part.Data}
			next, err := dst.WriteWorkspaceBundle(ctx, write)
			require.NoError(t, err)
			replay, err := dst.WriteWorkspaceBundle(ctx, write)
			require.NoError(t, err)
			assert.Equal(t, next, replay)
			require.Greater(t, next.NextOffset, offset)
			offset = next.NextOffset
		}
	}
	upload(source, dest, id, manifest.Size)
	imp := methods.ACPNavImportWorkspaceParams{RequestID: id, ProjectID: manifest.ProjectID, ProjectName: "../../unsafe", Commit: manifest.Commit, Size: manifest.Size}
	// Duplicate delivery across two database handles.
	peer, err := Open(ctx, db)
	require.NoError(t, err)
	defer peer.Close()
	var wg sync.WaitGroup
	var results [2]methods.ACPNavProject
	var errs [2]error
	for i, s := range []*Store{dest, peer} {
		wg.Go(func() { results[i], errs[i] = s.ImportWorkspace(ctx, imp) })
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, results[0], results[1])
	imported := results[0]
	require.Equal(t, checkout.ProjectID, imported.ProjectID)
	require.NotNil(t, imported.ParentPath)
	assert.Equal(t, filepath.Join(identity.Getenv("HOME"), "projects", "project-"+imp.ProjectID[:8]), *imported.ParentPath)
	assert.Regexp(t, "^[a-z]+-[a-z]+(-[0-9]+)?$", imported.Name)
	assert.Equal(t, imported.Name, filepath.Base(imported.Path))
	assert.NotEqual(t, checkout.WorkspaceID, imported.WorkspaceID)
	assert.Equal(t, manifest.Commit, gitOutput(t, imported.Path, "rev-parse", "HEAD"))
	assert.Equal(t, defaultWorktreeBranchPrefix+imported.Name, gitOutput(t, imported.Path, "branch", "--show-current"))
	assert.NoFileExists(t, filepath.Join(imported.Path, "untracked"))
	data, err := os.ReadFile(filepath.Join(imported.Path, "tracked"))
	require.NoError(t, err)
	assert.Equal(t, "committed", string(data))
	assert.Equal(t, "", gitOutput(t, imported.Path, "status", "--porcelain"))
	assert.NoFileExists(t, sourceMarker)
	require.NotNil(t, imported.ParentPath)
	settings, err := dest.GetProjectSettings(ctx, *imported.ParentPath)
	require.NoError(t, err)
	assert.Empty(t, settings.SetupScript)
	exp.BaseCommit = manifest.Commit
	replay, err := source.ExportWorkspace(ctx, exp)
	require.NoError(t, err)
	assert.Equal(t, manifest, replay)
	_, err = dest.ReleaseWorkspaceBundle(ctx, methods.ACPNavReleaseWorkspaceBundleParams{RequestID: id})
	require.NoError(t, err)
	imp.Size = 0
	retry, err := peer.ImportWorkspace(ctx, imp)
	require.NoError(t, err)
	assert.Equal(t, imported, retry)
	// A legacy receipt with a matching checkout remains idempotent after upgrade.
	_, err = dest.db.ExecContext(ctx, "UPDATE workspace_imports SET params=json_remove(params, '$.marked') WHERE request_id=?", imp.RequestID)
	require.NoError(t, err)
	legacy, err := peer.ImportWorkspace(ctx, imp)
	require.NoError(t, err)
	assert.Equal(t, imported, legacy)
	// Transfer back to the existing source project's checkout, including an
	// incremental bundle based on the commit advertised by the original root.
	base, err := source.WorkspaceBundleBase(ctx, methods.ACPNavWorkspaceBundleBaseParams{ProjectID: checkout.ProjectID})
	require.NoError(t, err)
	assert.Equal(t, gitOutput(t, root, "rev-parse", "HEAD"), base.Commit)
	git(imported.Path, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "return")
	reverseID := uuid.NewString()
	back, err := dest.ExportWorkspace(ctx, methods.ACPNavExportWorkspaceParams{RequestID: reverseID, WorkspaceID: imported.WorkspaceID, BaseCommit: base.Commit})
	require.NoError(t, err)
	upload(dest, source, reverseID, back.Size)
	returned, err := source.ImportWorkspace(ctx, methods.ACPNavImportWorkspaceParams{RequestID: reverseID, ProjectID: back.ProjectID, Commit: back.Commit, ProjectName: back.ProjectName, Size: back.Size})
	require.NoError(t, err)
	require.NotNil(t, returned.ParentPath)
	assert.Equal(t, cleanPath(root), *returned.ParentPath)
	assert.Equal(t, back.Commit, gitOutput(t, returned.Path, "rev-parse", "HEAD"))
	assert.Equal(t, base.Commit, gitOutput(t, root, "rev-parse", "HEAD"))
	id = uuid.NewString()
	zero, err := dest.ExportWorkspace(ctx, methods.ACPNavExportWorkspaceParams{RequestID: id, WorkspaceID: imported.WorkspaceID, BaseCommit: back.Commit})
	require.NoError(t, err)
	require.Zero(t, zero.Size)
	fast, err := source.ImportWorkspace(ctx, methods.ACPNavImportWorkspaceParams{RequestID: id, ProjectID: back.ProjectID, Commit: back.Commit})
	require.NoError(t, err)
	assert.Equal(t, back.Commit, gitOutput(t, fast.Path, "rev-parse", "HEAD"))
	require.NoError(t, dest.RemoveWorktreeSafely(ctx, imported.Path))
	assert.NoDirExists(t, imported.Path)
	require.NotNil(t, imported.ParentPath)
	require.NoError(t, dest.RemoveProject(ctx, *imported.ParentPath))
	state, err := dest.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, state.Projects)
	assert.DirExists(t, *imported.ParentPath, "removing a project from navigation preserves its clone")
}

func findInstalledWorktree(t *testing.T, repo string, path *string) bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(identity.Getenv("HOME"), ".amber", "worktrees", filepath.Base(repo), "*", "installed"))
	if err != nil || len(files) != 1 {
		return false
	}
	*path = filepath.Dir(files[0])
	return true
}

func TestWorkspaceImportSetupConcurrentRetry(t *testing.T) {
	isolationEnv(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	root, git := gitRepo(t, map[string]string{"tracked": "committed"})
	db := filepath.Join(t.TempDir(), "private", "nav.db")
	dest, err := OpenOwned(ctx, db)
	require.NoError(t, err)
	defer dest.Close()
	params, destination := setupImportProject(t, dest, root, `
		test -f tracked || exit 8
		printf 'run\n' >> "$AMBER_TEST_SETUP_LOG"
		touch installed
		while [ ! -f "$AMBER_TEST_SETUP_RELEASE" ]; do sleep 0.05; done
	`)
	release := filepath.Join(t.TempDir(), "release")
	t.Setenv("AMBER_TEST_SETUP_RELEASE", release)
	peer, err := OpenOwnedPeer(ctx, db)
	require.NoError(t, err)
	defer peer.Close()

	var project methods.ACPNavProject
	done := make(chan error, 1)
	go func() {
		var err error
		project, err = dest.ImportWorkspace(ctx, params)
		done <- err
	}()
	var path string
	require.Eventually(t, func() bool {
		return findInstalledWorktree(t, destination.Path, &path)
	}, 5*time.Second, 20*time.Millisecond)
	path = cleanPath(path)
	inProgress, err := peer.ImportWorkspace(ctx, params)
	require.ErrorContains(t, err, "may still be running")
	assert.Contains(t, err.Error(), path)
	assert.Equal(t, path, inProgress.Path)
	assert.Equal(t, inProgress.WorkspaceID, projectByPath(t, peer, path).WorkspaceID)
	require.NoError(t, os.WriteFile(release, nil, 0600))
	require.NoError(t, <-done)
	replay, err := peer.ImportWorkspace(ctx, params)
	require.NoError(t, err)
	assert.Equal(t, project, replay)
	assert.Equal(t, inProgress, replay)
	assertSetupRanOnce(t)
	verification := methods.ACPNavVerifyWorkspaceImportParams{RequestID: params.RequestID, WorkspaceID: project.WorkspaceID, WorkspacePath: project.Path}
	valid, err := peer.verifyWorkspaceImport(ctx, verification)
	require.NoError(t, err)
	require.True(t, valid)
	require.NoError(t, os.Rename(project.Path, project.Path+".original"))
	_, err = peer.ImportWorkspace(ctx, params)
	require.ErrorContains(t, err, "removed or replaced")
	require.NoError(t, os.Rename(project.Path+".original", project.Path))
	git(destination.Path, "worktree", "move", project.Path, project.Path+".other")
	git(destination.Path, "worktree", "add", "--detach", project.Path, params.Commit)
	valid, err = peer.verifyWorkspaceImport(ctx, verification)
	require.NoError(t, err)
	assert.False(t, valid)
	_, err = peer.ImportWorkspace(ctx, params)
	require.ErrorContains(t, err, "removed or replaced")
	git(destination.Path, "worktree", "remove", project.Path)

	git(root, "init", project.Path)
	replaced, err := peer.ImportWorkspace(ctx, params)
	require.ErrorContains(t, err, "removed or replaced")
	assert.Empty(t, replaced.Path)
	_, err = dest.db.ExecContext(ctx, "DELETE FROM projects WHERE path=?", project.Path)
	require.NoError(t, err)
	stale, err := peer.ImportWorkspace(ctx, params)
	require.ErrorContains(t, err, "removed or replaced")
	assert.Empty(t, stale.Path)
}

func TestWorkspaceImportSetupFailureAndInterruption(t *testing.T) {
	for _, scenario := range []struct {
		name, script, firstError, retryError string
		interrupt                            bool
	}{
		{name: "failed", script: "exit 7", firstError: "exit 7", retryError: "destination setup failed"},
		{name: "interrupted", script: "sleep 60", firstError: "destination setup was interrupted", retryError: "may have been interrupted", interrupt: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			isolationEnv(t)
			ctx := t.Context()
			root, _ := gitRepo(t, map[string]string{"tracked": "committed"})
			db := filepath.Join(t.TempDir(), "nav.db")
			dest, err := Open(ctx, db)
			require.NoError(t, err)
			defer dest.Close()
			params, destination := setupImportProject(t, dest, root, `printf 'run\n' >> "$AMBER_TEST_SETUP_LOG"; touch installed; `+scenario.script)
			var path string

			importCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			var project methods.ACPNavProject
			done := make(chan error, 1)
			go func() {
				var err error
				project, err = dest.ImportWorkspace(importCtx, params)
				done <- err
			}()
			if scenario.interrupt {
				require.Eventually(t, func() bool {
					return findInstalledWorktree(t, destination.Path, &path)
				}, 5*time.Second, 20*time.Millisecond)
				cancel()
			}
			err = <-done
			require.ErrorContains(t, err, scenario.firstError)
			path = project.Path
			require.NotEmpty(t, path)
			assert.Contains(t, err.Error(), path)
			assert.Contains(t, err.Error(), "manually")
			require.Equal(t, path, project.Path)
			require.NoError(t, dest.Close())

			reopened, err := Open(ctx, db)
			require.NoError(t, err)
			defer reopened.Close()
			// A changed destination script and missing upload cannot make a retry
			// replay the attempted setup or recreate the registered checkout.
			_, err = reopened.SetProjectSettings(ctx, methods.ACPNavSetProjectSettingsParams{
				Path: destination.Path, SetupScript: `printf 'rerun\n' >> "$AMBER_TEST_SETUP_LOG"`,
			})
			require.NoError(t, err)
			_, err = reopened.ReleaseWorkspaceBundle(ctx, methods.ACPNavReleaseWorkspaceBundleParams{RequestID: params.RequestID})
			require.NoError(t, err)
			params.Size = 1
			replay, err := reopened.ImportWorkspace(ctx, params)
			require.ErrorContains(t, err, scenario.retryError)
			assert.Contains(t, err.Error(), path)
			assert.Equal(t, project, replay)
			assert.Equal(t, project.WorkspaceID, projectByPath(t, reopened, path).WorkspaceID)
			assert.FileExists(t, filepath.Join(path, "installed"))
			assertSetupRanOnce(t)
			require.NoError(t, os.Rename(path, path+".removed"))
			_, err = reopened.ImportWorkspace(ctx, params)
			require.ErrorContains(t, err, "removed or replaced")
		})
	}
}

func TestWorkspaceImportSetupUpgradeOwnedPeer(t *testing.T) {
	isolationEnv(t)
	ctx := t.Context()
	root, _ := gitRepo(t, map[string]string{"tracked": "committed"})
	db := filepath.Join(t.TempDir(), "private", "nav.db")
	writer, err := OpenOwned(ctx, db)
	require.NoError(t, err)
	defer writer.Close()
	params, destination := setupImportProject(t, writer, root, `printf 'run\n' >> "$AMBER_TEST_SETUP_LOG"`)
	downSource, err := migrationsFS.ReadFile("migrations/20261209000200_workspace_git_sources.down.sql")
	require.NoError(t, err)
	_, err = writer.db.Exec(string(downSource))
	require.NoError(t, err)
	down, err := migrationsFS.ReadFile("migrations/20261209000100_workspace_import_setup.down.sql")
	require.NoError(t, err)
	_, err = writer.db.ExecContext(ctx, string(down))
	require.NoError(t, err)
	_, err = writer.db.ExecContext(ctx, "UPDATE acp_nav_migrations SET version=20261209000000")
	require.NoError(t, err)
	legacy := projectByPath(t, writer, destination.Path)
	legacyParams := params
	legacyParams.RequestID = uuid.NewString()
	original, err := json.Marshal(legacyParams)
	require.NoError(t, err)
	result, err := json.Marshal(legacy)
	require.NoError(t, err)
	// Simulate a receipt written by the previous binary before peer upgrade.
	_, err = writer.db.ExecContext(ctx, "INSERT INTO workspace_imports VALUES(?,?,?)", legacyParams.RequestID, string(original), string(result))
	require.NoError(t, err)

	peer, err := OpenOwnedPeer(ctx, db)
	require.NoError(t, err)
	defer peer.Close()
	replay, err := peer.ImportWorkspace(ctx, legacyParams)
	require.NoError(t, err)
	assert.Equal(t, legacy, replay)
	assert.NoFileExists(t, identity.Getenv("AMBER_TEST_SETUP_LOG"))
	_, err = peer.ImportWorkspace(ctx, params)
	require.NoError(t, err)
	assertSetupRanOnce(t)
	// The already-running old writer can continue inserting receipts.
	_, err = writer.db.ExecContext(ctx, "INSERT INTO workspace_imports VALUES(?,?,?)", uuid.NewString(), string(original), string(result))
	require.NoError(t, err)
}

func setupImportProject(t *testing.T, dest *Store, root, script string) (methods.ACPNavImportWorkspaceParams, methods.ACPNavProject) {
	t.Helper()
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("AMBER_TEST_SETUP_LOG", filepath.Join(t.TempDir(), "setup.log"))
	project, err := dest.UpsertProject(t.Context(), methods.ACPNavUpsertProjectParams{Path: root})
	require.NoError(t, err)
	_, err = dest.SetProjectSettings(t.Context(), methods.ACPNavSetProjectSettingsParams{Path: project.Path, SetupScript: script})
	require.NoError(t, err)
	return methods.ACPNavImportWorkspaceParams{
		RequestID: uuid.NewString(),
		ProjectID: project.ProjectID,
		Commit:    gitOutput(t, project.Path, "rev-parse", "HEAD"),
	}, project
}

func assertSetupRanOnce(t *testing.T) {
	t.Helper()
	data, err := os.ReadFile(identity.Getenv("AMBER_TEST_SETUP_LOG"))
	require.NoError(t, err)
	assert.Equal(t, "run\n", string(data))
}

func TestWorkspaceTransferRejectsInvalidChunks(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "nav.db"))
	require.NoError(t, err)
	defer store.Close()
	id := uuid.NewString()
	write := func(id string, offset int64, data string) error {
		_, err := store.WriteWorkspaceBundle(ctx, methods.ACPNavWriteWorkspaceBundleParams{RequestID: id, Offset: offset, Data: data})
		return err
	}
	require.Error(t, write("../outside", 0, "YQ=="))
	require.Error(t, write(id, 0, "!"))
	require.Error(t, write(id, 5, "YQ=="))
	require.Error(t, write(id, maxBundle, "YQ=="))
	require.NoError(t, write(id, 0, "YQ=="))
	require.Error(t, write(id, 0, "Yg=="))
	require.NoError(t, write(id, 1, "Yg=="))
	for i := 1; i < maxPendingBundles; i++ {
		require.NoError(t, write(uuid.NewString(), 0, "YQ=="))
	}
	require.Error(t, write(uuid.NewString(), 0, "YQ=="))
	_, err = store.ReleaseWorkspaceBundle(ctx, methods.ACPNavReleaseWorkspaceBundleParams{RequestID: id})
	require.NoError(t, err)
	require.NoError(t, write(uuid.NewString(), 0, "YQ=="))
}

func TestWorkspaceBundlesShareStagingSpace(t *testing.T) {
	ctx := t.Context()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "nav.db"))
	require.NoError(t, err)
	defer store.Close()
	id := uuid.NewString()
	write := func(id string, offset int64) error {
		_, err := store.WriteWorkspaceBundle(ctx, methods.ACPNavWriteWorkspaceBundleParams{RequestID: id, Offset: offset, Data: "YQ=="})
		return err
	}
	require.NoError(t, write(id, 0))
	file := filepath.Join(store.transferRoot, "pending", id, "in.bundle")
	const oldLimit = 256 << 20
	require.NoError(t, os.Truncate(file, oldLimit))
	require.NoError(t, write(id, oldLimit))

	other := uuid.NewString()
	require.NoError(t, write(other, 0))
	require.NoError(t, os.Truncate(file, maxBundle-1))
	require.ErrorContains(t, write(other, 1), "insufficient workspace transfer space")
	require.NoError(t, write(other, 0), "replaying a chunk needs no additional space")
	_, err = store.ReleaseWorkspaceBundle(ctx, methods.ACPNavReleaseWorkspaceBundleParams{RequestID: id})
	require.NoError(t, err)
	require.NoError(t, write(other, 1))
}

func TestWorkspaceIndependentClones(t *testing.T) {
	isolationEnv(t)
	ctx := t.Context()
	repo, git := gitRepo(t, map[string]string{"tracked": "same origin"})
	store := isolationStore(t, repo)
	clone := filepath.Join(t.TempDir(), "copy")
	git(repo, "clone", "--quiet", repo, clone)
	independent, err := store.UpsertProject(ctx, methods.ACPNavUpsertProjectParams{Path: clone})
	require.NoError(t, err)
	root := projectByPath(t, store, cleanPath(repo))
	assert.NotEqual(t, root.ProjectID, independent.ProjectID)
	assert.NotEqual(t, root.WorkspaceID, independent.WorkspaceID)
}

func TestCheckoutDestination(t *testing.T) {
	isolationEnv(t)
	for _, path := range []string{"~/../other", "~/projects/.git", "relative/path", "/a/.git/b", "/", "/a/../b"} {
		_, err := checkoutDestination(methods.ACPNavImportWorkspaceParams{CheckoutPath: path})
		assert.Error(t, err, path)
	}
	path, err := checkoutDestination(methods.ACPNavImportWorkspaceParams{ProjectName: ".dotfiles"})
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(identity.Getenv("HOME"), "projects", ".dotfiles"), path)
}

func TestImportRejectsConflictingCheckout(t *testing.T) {
	isolationEnv(t)
	ctx := t.Context()
	repo, _ := gitRepo(t, map[string]string{"tracked": "original"})
	store := isolationStore(t, repo)
	checkout := projectByPath(t, store, cleanPath(repo))
	p := methods.ACPNavImportWorkspaceParams{RequestID: uuid.NewString(), ProjectID: checkout.ProjectID, CheckoutPath: "~/different", Commit: gitOutput(t, repo, "rev-parse", "HEAD")}
	_, err := store.ImportWorkspace(ctx, p)
	require.ErrorContains(t, err, "project already registered")
	state, err := store.List(ctx)
	require.NoError(t, err)
	require.Len(t, state.Projects, 1)
	assert.Equal(t, checkout.Path, state.Projects[0].Path)
}

func TestImportLeavesExistingCheckoutAlone(t *testing.T) {
	isolationEnv(t)
	ctx := t.Context()
	repo, _ := gitRepo(t, map[string]string{"untouched": "mine"})
	store, err := Open(ctx, filepath.Join(t.TempDir(), "nav.db"))
	require.NoError(t, err)
	defer store.Close()
	p := methods.ACPNavImportWorkspaceParams{RequestID: uuid.NewString(), ProjectID: uuid.NewString(), CheckoutPath: repo, Commit: gitOutput(t, repo, "rev-parse", "HEAD")}
	for range 2 {
		_, err = store.ImportWorkspace(ctx, p)
		require.ErrorContains(t, err, "already exists")
	}
	p.CheckoutPath = "~/other"
	_, err = store.ImportWorkspace(ctx, p)
	require.ErrorContains(t, err, "another import")
	state, err := store.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, state.Projects)
	assert.FileExists(t, filepath.Join(repo, "untouched"))
}

func TestResumePublishedRootAfterSourceAdvances(t *testing.T) {
	isolationEnv(t)
	ctx := t.Context()
	repo, git := gitRepo(t, map[string]string{"tracked": "original"})
	store, err := Open(ctx, filepath.Join(t.TempDir(), "nav.db"))
	require.NoError(t, err)
	defer store.Close()
	parent := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(parent, alias))
	dest := filepath.Join(alias, "checkout")
	p := methods.ACPNavImportWorkspaceParams{RequestID: uuid.NewString(), ProjectID: uuid.NewString(), CheckoutPath: dest, Commit: gitOutput(t, repo, "rev-parse", "HEAD")}
	git(repo, "clone", repo, dest)
	require.NoError(t, os.WriteFile(filepath.Join(dest, ".git", "amber-import"), []byte(p.RequestID), 0600))
	prior, err := json.Marshal(importPlan{ACPNavImportWorkspaceParams: p, Root: dest})
	require.NoError(t, err)
	_, err = store.db.Exec("INSERT INTO workspace_imports(request_id,params,result) VALUES(?,?, '')", p.RequestID, string(prior))
	require.NoError(t, err)
	git(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "next")
	p.RequestID = uuid.NewString()
	p.Commit = gitOutput(t, repo, "rev-parse", "HEAD")
	foreign := p
	foreign.RequestID = uuid.NewString()
	foreign.ProjectID = uuid.NewString()
	_, err = store.ImportWorkspace(ctx, foreign)
	require.ErrorContains(t, err, "already exists")
	project, err := store.importWorkspace(ctx, p, 0, false, func(_ context.Context, dir string) error {
		git(dir, "fetch", repo, p.Commit)
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, p.Commit, gitOutput(t, project.Path, "rev-parse", "HEAD"))
	assert.NotEqual(t, p.Commit, gitOutput(t, dest, "rev-parse", "HEAD"))
	replay, err := store.ImportWorkspace(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, project.WorkspaceID, replay.WorkspaceID)
	require.NoError(t, store.RemoveProject(ctx, dest))
	p.RequestID = uuid.NewString()
	_, err = store.ImportWorkspace(ctx, p)
	require.ErrorContains(t, err, "already exists")
}
