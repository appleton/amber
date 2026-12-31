package acpnav

import (
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type gitTestStream struct {
	io.Reader
	*io.PipeWriter
}

func (s gitTestStream) CloseWrite() error { return s.Close() }

type reportingGitStream struct {
	gitTestStream
	progress *strings.Builder
}

func (s reportingGitStream) WriteProgress(stage, output string) {
	s.progress.WriteString(stage + ": " + output)
}

type cachedCommitStream struct {
	io.ReadWriter
	closed               bool
	closedBeforeCheckout bool
}

func (s *cachedCommitStream) CloseWrite() error {
	s.closed = true
	return nil
}

func (s *cachedCommitStream) WriteProgress(stage, _ string) {
	if stage == "create" {
		s.closedBeforeCheckout = s.closed
	}
}

func TestCachedCommitReleasesGitSourceBeforeCheckout(t *testing.T) {
	isolationEnv(t)
	root, _ := gitRepo(t, map[string]string{"file": "test"})
	store := isolationStore(t, root)
	project := projectByPath(t, store, cleanPath(root))
	stream := &cachedCommitStream{}
	_, err := store.importGit(t.Context(), methods.ACPNavPrepareGitDestinationParams{
		ProjectID: project.ProjectID, RequestID: uuid.NewString(), Commit: gitOutput(t, root, "rev-parse", "HEAD"), ReportProgress: true,
	}, stream)
	require.NoError(t, err)
	assert.True(t, stream.closedBeforeCheckout)
}

func TestNativeGitTransferShallowCheckout(t *testing.T) {
	isolationEnv(t)
	root, git := gitRepo(t, map[string]string{"file": "test"})
	git(root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "second")
	shallow := filepath.Join(t.TempDir(), "shallow")
	git(root, "clone", "--no-local", "--depth=1", root, shallow)
	store := isolationStore(t, shallow)
	project := projectByPath(t, store, cleanPath(shallow))
	params := methods.ACPNavPrepareGitSourceParams{WorkspaceID: project.WorkspaceID, RequestID: uuid.NewString()}
	_, err := store.gitSource(t.Context(), params)
	require.ErrorContains(t, err, "source checkout is a shallow clone")
	assert.ErrorContains(t, err, "git fetch --unshallow")
	err = fetchGit(t.Context(), shallow, gitOutput(t, root, "rev-parse", "HEAD^"), nil)
	assert.ErrorContains(t, err, "destination checkout is a shallow clone")

	git(shallow, "fetch", "--unshallow")
	src, err := store.gitSource(t.Context(), params)
	require.NoError(t, err)
	assert.Equal(t, gitOutput(t, root, "rev-parse", "HEAD"), src.metadata.Commit)
}

func TestNativeGitTransfer(t *testing.T) {
	isolationEnv(t)
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	root, git := gitRepo(t, map[string]string{"readme": "original"})
	source := isolationStore(t, root)
	project := projectByPath(t, source, cleanPath(root))
	dest, err := Open(ctx, filepath.Join(t.TempDir(), "dest.db"))
	require.NoError(t, err)
	defer dest.Close()
	payload := make([]byte, 1<<20)
	_, err = rand.Read(payload)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "payload"), payload, 0600))
	git(root, "add", "payload")
	commit := func(repo string) {
		git(repo, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "unpublished")
	}
	commit(root)
	first := gitOutput(t, root, "rev-parse", "HEAD")
	id := uuid.NewString()
	params := methods.ACPNavPrepareGitSourceParams{WorkspaceID: project.WorkspaceID, RequestID: id, ExpectedCommit: first}
	src, err := source.gitSource(ctx, params)
	require.NoError(t, err)
	commit(root) // The live branch can advance after Prepare.
	var progress strings.Builder
	prefix := "andy/"
	transfer := func(src gitSource, dst *Store, id, checkoutPath string) (methods.ACPNavProject, int64) {
		t.Helper()
		fromSrc, toDst := io.Pipe()
		fromDst, toSrc := io.Pipe()
		defer fromSrc.Close()
		defer fromDst.Close()
		stop := context.AfterFunc(ctx, func() { fromSrc.CloseWithError(ctx.Err()); fromDst.CloseWithError(ctx.Err()) })
		defer stop()
		var total countGitBytes
		sourceDone := make(chan error, 1)
		go func() {
			_, err := src.serve(ctx, gitTestStream{fromDst, toDst})
			toDst.CloseWithError(err)
			sourceDone <- err
		}()
		out, err := dst.importGit(ctx, methods.ACPNavPrepareGitDestinationParams{BranchPrefix: &prefix, ReportProgress: true, CheckoutPath: checkoutPath, RequestID: id, ProjectID: src.metadata.ProjectID, ProjectName: src.metadata.ProjectName, Commit: src.metadata.Commit}, reportingGitStream{gitTestStream{io.TeeReader(fromSrc, &total), toSrc}, &progress})
		toSrc.CloseWithError(err)
		fromSrc.Close()
		require.NoError(t, err)
		require.NoError(t, <-sourceDone)
		return out, total.Load()
	}
	// A disconnected first attempt must leave the request retryable even
	// though its brand-new main checkout has never been registered.
	dropped := struct {
		io.Reader
		io.Writer
	}{iotest.ErrReader(io.ErrUnexpectedEOF), io.Discard}
	_, err = dest.importGit(ctx, methods.ACPNavPrepareGitDestinationParams{BranchPrefix: &prefix, CheckoutPath: "~/code/my-project", RequestID: id, ProjectID: project.ProjectID, ProjectName: src.metadata.ProjectName, Commit: first}, dropped)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	state, err := dest.List(ctx)
	require.NoError(t, err)
	assert.Empty(t, state.Projects)
	imported, n := transfer(src, dest, id, "~/code/my-project")
	assert.Equal(t, "andy/"+imported.Name, currentBranch(t, imported.Path))
	saved, err := dest.GetWorktreeBranchPrefix(ctx)
	require.NoError(t, err)
	assert.Equal(t, "amber/", saved)
	require.Greater(t, n, int64(len(payload)))
	assert.Contains(t, progress.String(), "Counting objects:")
	assert.Contains(t, progress.String(), "Receiving objects:")
	assert.Contains(t, progress.String(), "create: Creating branch")
	require.NotNil(t, imported.ParentPath)
	assert.Equal(t, filepath.Join(identity.Getenv("HOME"), "code", "my-project"), *imported.ParentPath)
	assert.Equal(t, filepath.Join(identity.Getenv("HOME"), ".amber", "worktrees", "my-project", imported.Name), imported.Path)
	assert.Equal(t, first, gitOutput(t, imported.Path, "rev-parse", "HEAD"))
	replay, err := source.gitSource(ctx, params)
	require.NoError(t, err)
	require.Equal(t, src, replay)
	again, n := transfer(replay, dest, id, "~/code/my-project")
	assert.Equal(t, imported, again)
	assert.Zero(t, n)
	params.ExpectedCommit = gitOutput(t, root, "rev-parse", "HEAD")
	_, err = source.gitSource(ctx, params)
	require.ErrorContains(t, err, "pinned")
	params.RequestID = uuid.NewString()
	params.ExpectedCommit = first
	_, err = source.gitSource(ctx, params)
	require.ErrorContains(t, err, "HEAD changed")
	params.ExpectedCommit = ""
	// Only a remote-tracking ref in the destination knows this large commit.
	_, err = rand.Read(payload)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "payload"), payload, 0600))
	git(root, "add", "payload")
	commit(root)
	destRoot := *imported.ParentPath
	git(destRoot, "fetch", root, "HEAD:refs/remotes/existing/topic")
	commit(root)
	// The network-facing Git process must ignore local transport rewrites.
	git(destRoot, "config", "url.file:///nonexistent.insteadOf", "fd::")
	next, err := source.gitSource(ctx, params)
	require.NoError(t, err)
	_, err = dest.SetProjectSettings(ctx, methods.ACPNavSetProjectSettingsParams{Path: destRoot, SetupScript: "echo amber-progress-test"})
	require.NoError(t, err)
	progress.Reset()
	prefix = "updated/"
	second, n := transfer(next, dest, params.RequestID, "~/code/my-project")
	assert.Equal(t, "updated/"+second.Name, currentBranch(t, second.Path))
	assert.Contains(t, progress.String(), "setup: Running setup")
	assert.Contains(t, progress.String(), "amber-progress-test")
	assert.Less(t, n, int64(32<<10), "should negotiate away the original pack")
	assert.Equal(t, next.metadata.Commit, gitOutput(t, second.Path, "rev-parse", "HEAD"))
	assert.Equal(t, first, gitOutput(t, destRoot, "rev-parse", "HEAD"))
	assert.Empty(t, gitOutput(t, destRoot, "remote"))
	_, err = dest.gitSource(ctx, methods.ACPNavPrepareGitSourceParams{RequestID: uuid.NewString(), WorkspaceID: imported.WorkspaceID})
	require.Error(t, err)
	commit(destRoot)
	backID := uuid.NewString()
	back, err := dest.gitSource(ctx, methods.ACPNavPrepareGitSourceParams{RequestID: backID, WorkspaceID: projectByPath(t, dest, destRoot).WorkspaceID})
	require.NoError(t, err)
	// Linked destinations already have a checkout and send no new path.
	returned, _ := transfer(back, source, backID, "")
	assert.Equal(t, back.metadata.Commit, gitOutput(t, returned.Path, "rev-parse", "HEAD"))
	assert.Equal(t, next.metadata.Commit, gitOutput(t, root, "rev-parse", "HEAD"))
}

type countGitBytes struct{ atomic.Int64 }

func (c *countGitBytes) Write(p []byte) (int, error) { c.Add(int64(len(p))); return len(p), nil }

func TestNativeGitSourceRejectsDifferentCheckout(t *testing.T) {
	isolationEnv(t)
	root, git := gitRepo(t, map[string]string{"a": "a"})
	store := isolationStore(t, root)
	child := filepath.Join(t.TempDir(), "child")
	git(root, "worktree", "add", "--detach", child, "HEAD")
	p, err := store.UpsertProject(t.Context(), methods.ACPNavUpsertProjectParams{Path: child})
	require.NoError(t, err)
	// Simulate legacy metadata incorrectly identifying a linked checkout as a root.
	_, err = store.db.Exec("UPDATE projects SET parent_path=NULL, is_worktree=0,project_id=? WHERE workspace_id=?", uuid.NewString(), p.WorkspaceID)
	require.NoError(t, err)
	_, err = store.gitSource(t.Context(), methods.ACPNavPrepareGitSourceParams{WorkspaceID: p.WorkspaceID, RequestID: uuid.NewString()})
	require.Error(t, err)
	assert.ErrorContains(t, err, "main checkout")
}

func TestLinkedGitDestinationMustStillExist(t *testing.T) {
	isolationEnv(t)
	root, git := gitRepo(t, map[string]string{"file": "test"})
	store := isolationStore(t, root)
	git(root, "branch", "amber/existing")
	t.Setenv("GIT_DIR", t.TempDir())
	assert.True(t, localBranchExists(t.Context(), root, "amber/existing"))
	_, err := store.importGit(t.Context(), methods.ACPNavPrepareGitDestinationParams{
		RequireExisting: true, ProjectID: uuid.NewString(), RequestID: uuid.NewString(), Commit: strings.Repeat("1", 40),
	}, &cachedCommitStream{})
	require.ErrorContains(t, err, "no longer registered")
}
