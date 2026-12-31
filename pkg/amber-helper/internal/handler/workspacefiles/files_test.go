package workspacefiles

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "github.com/appleton/amber/pkg/amber-helper/methods"

	"github.com/appleton/amber/pkg/common/identity"
)

type fixture struct {
	t *testing.T
	*Session
	ctx     context.Context
	root    string
	changed chan m.WorkspaceChangedParams
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	const origin = "remote:test/socket"
	f := &fixture{t: t, ctx: m.WithClientOrigin(t.Context(), origin), root: t.TempDir(), changed: make(chan m.WorkspaceChangedParams, 16)}
	s, err := NewSession(f.ctx, origin, identity.Getenv("XDG_DATA_HOME"), filepath.Join(t.TempDir(), "edits"), func(ctx context.Context, method string, p any) {
		assert.Equal(t, m.WorkspaceFilesDidChangeMethod, method)
		select {
		case f.changed <- p.(m.WorkspaceChangedParams):
		case <-ctx.Done():
		}
	})
	require.NoError(t, err)
	f.Session = s
	s.interval = time.Millisecond * 10
	t.Cleanup(s.Close)
	return f
}
func (f *fixture) rpc(method string, p any) (any, error) {
	raw, err := json.Marshal(p)
	require.NoError(f.t, err)
	return f.Call(f.ctx, m.WorkspaceFilesPrefix+method, raw)
}
func (f *fixture) ok(method string, p any) any {
	f.t.Helper()
	out, err := f.rpc(method, p)
	require.NoError(f.t, err)
	return out
}
func (f *fixture) path(path string) m.WorkspaceFilePath {
	return m.WorkspaceFilePath{Root: f.root, Path: path}
}

func TestFilesCRUD(t *testing.T) {
	f := newFixture(t)
	f.ok("create", m.WorkspaceCreateParams{WorkspaceFilePath: f.path("dir"), Directory: true})
	f.ok("create", f.path("dir/empty"))
	assert.True(t, f.ok("exists", f.path("dir/empty")).(m.WorkspaceExistsOutput).Exists)
	f.ok("upload", m.WorkspaceUploadParams{WorkspaceFilePath: f.path("dir/text"), Data: []byte("server text")})
	read := f.ok("read", f.path("dir/text")).(m.WorkspaceReadOutput)
	assert.Equal(t, "server text", read.Content)
	f.ok("upload", m.WorkspaceUploadParams{WorkspaceFilePath: f.path("image"), Data: []byte("GIF89a")})
	image := f.ok("read", m.WorkspaceReadParams{WorkspaceFilePath: f.path("image"), Image: true}).(m.WorkspaceReadOutput)
	assert.Equal(t, "image/gif", image.MimeType)
	assert.Equal(t, "R0lGODlh", image.Data)
	tree := f.ok("list", f.path(".")).(m.WorkspaceListOutput)
	assert.Equal(t, []string{"dir/"}, tree.DeferredDirectories)
	require.Len(t, tree.Entries, 2)
	subtree := f.ok("list", f.path("dir/")).(m.WorkspaceListOutput)
	require.Len(t, subtree.Entries, 2)
	assert.Equal(t, "dir/empty", subtree.Entries[0].RelativePath)
	_, err := f.rpc("move", m.WorkspaceMoveParams{WorkspaceFilePath: f.path("dir/text"), Destination: "dir/empty"})
	require.Error(t, err)
	f.ok("move", m.WorkspaceMoveParams{WorkspaceFilePath: f.path("dir/text"), Destination: "renamed"})
	assert.False(t, f.ok("exists", f.path("dir/text")).(m.WorkspaceExistsOutput).Exists)
	originalDataHome := identity.Getenv("XDG_DATA_HOME")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	result := f.ok("trash", f.path("renamed")).(m.WorkspaceTrashOutput)
	if runtime.GOOS == "linux" {
		assert.Equal(t, filepath.Join(originalDataHome, "Trash", "files"), filepath.Dir(result.RecoveryPath))
	}
	b, err := os.ReadFile(result.RecoveryPath)
	require.NoError(t, err)
	assert.Equal(t, "server text", string(b))
	assert.False(t, f.ok("exists", f.path("renamed")).(m.WorkspaceExistsOutput).Exists)
	_, err = f.rpc("upload", m.WorkspaceUploadParams{WorkspaceFilePath: f.path("dir/empty"), Data: []byte("replacement")})
	require.Error(t, err)
}

func TestWriteRejectsStaleEditorContents(t *testing.T) {
	f := newFixture(t)
	f.ok("create", f.path("notes.md"))
	p := map[string]string{
		"root": f.root, "path": "notes.md", "content": "first edit",
		"expectedSha256": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}
	f.ok("write", p)
	p["content"] = "stale edit"
	_, err := f.rpc("write", p)
	require.ErrorContains(t, err, "changed on disk")
	assert.Equal(t, "first edit", f.ok("read", f.path("notes.md")).(m.WorkspaceReadOutput).Content)
}

func TestWriteExistingText(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.root, "script")
	require.NoError(t, os.WriteFile(path, []byte("long original"), 0700))
	p := map[string]string{"root": f.root, "path": "script", "content": "short"}
	f.ok("write", p)
	st, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0700), st.Mode().Perm())
	assert.Equal(t, "short", f.ok("read", f.path("script")).(m.WorkspaceReadOutput).Content)
	require.NoError(t, os.Link(path, filepath.Join(t.TempDir(), "outside")))
	p["content"] = ""
	_, err = f.rpc("write", p)
	require.Error(t, err)
	assert.Equal(t, "short", f.ok("read", f.path("script")).(m.WorkspaceReadOutput).Content)
}

// The native socket budgets six JSON bytes per text byte, plus the RPC envelope.
func TestReadMaximumEscapedText(t *testing.T) {
	f := newFixture(t)
	path := f.path("text")
	f.ok("create", path)
	require.NoError(t, os.Truncate(filepath.Join(f.root, path.Path), MaxFileBytes))
	out := f.ok("read", path).(m.WorkspaceReadOutput)
	require.Len(t, out.Content, MaxFileBytes)
	assert.Equal(t, byte(0), out.Content[MaxFileBytes-1])
	assert.True(t, f.ok("exists", path).(m.WorkspaceExistsOutput).Exists)
}

func TestWorkspaceBounds(t *testing.T) {
	f := newFixture(t)
	outside := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(outside, "secret"), []byte("untouched"), 0600))
	require.NoError(t, os.Symlink(outside, filepath.Join(f.root, "link")))
	for _, method := range []string{"read", "exists", "create", "list", "upload", "trash", "move"} {
		for _, path := range []string{"../secret", "/absolute", "link/secret"} {
			t.Run(method+"/"+path, func(t *testing.T) {
				p := map[string]any{"root": f.root, "path": path}
				if method == "move" {
					p["destination"] = "replace"
				}
				_, err := f.rpc(method, p)
				require.Error(t, err)
			})
		}
	}
	f.ok("create", f.path("source"))
	for _, dst := range []string{"link/fresh", "../fresh", "/absolute"} {
		_, err := f.rpc("move", m.WorkspaceMoveParams{WorkspaceFilePath: f.path("source"), Destination: dst})
		require.Error(t, err)
	}
	require.NoError(t, os.Truncate(filepath.Join(f.root, "source"), MaxFileBytes+1))
	_, err := f.rpc("read", f.path("source"))
	require.ErrorContains(t, err, "20 MiB")
	_, err = f.rpc("upload", m.WorkspaceUploadParams{WorkspaceFilePath: f.path("huge"), Data: make([]byte, MaxFileBytes+1)})
	require.Error(t, err)
	_, err = f.rpc("upload", map[string]string{"path": "file", "root": f.root, "clientPath": "/etc/passwd"})
	require.Error(t, err)
	b, err := os.ReadFile(filepath.Join(outside, "secret"))
	require.NoError(t, err)
	assert.Equal(t, "untouched", string(b))
	_, err = f.Call(context.Background(), m.WorkspaceFilesPrefix+"exists", nil)
	require.Error(t, err)
	_, err = NewSession(f.ctx, "primary", "", "", nil)
	require.Error(t, err)
}

func TestIgnoredFiles(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, exec.Command("git", "init", "-q", f.root).Run())
	require.NoError(t, os.WriteFile(filepath.Join(f.root, ".gitignore"), []byte("ignored\n"), 0600))
	f.ok("create", f.path("ignored"))
	tree := f.ok("list", f.path(".")).(m.WorkspaceListOutput)
	require.Len(t, tree.Entries, 1)
	assert.Equal(t, ".gitignore", tree.Entries[0].RelativePath)
	assert.Contains(t, tree.GitStatus, m.WorkspaceGitStatus{Path: ".gitignore", Status: "untracked"})
	tree = f.ok("list", m.WorkspaceListParams{WorkspaceFilePath: f.path("."), IncludeGitIgnored: true}).(m.WorkspaceListOutput)
	require.Len(t, tree.Entries, 2)
	assert.True(t, tree.Entries[1].GitIgnored)
}

func TestWatchSocketLifetime(t *testing.T) {
	f := newFixture(t)
	p := m.WorkspaceWatchParams{Root: f.root}
	f.ok("watch", p)
	f.ok("watch", p)
	f.ok("create", f.path("created"))
	select {
	case event := <-f.changed:
		assert.Contains(t, event.Changes, m.WorkspaceChange{Path: filepath.Join(f.root, "created"), Type: 1, Kind: "file"})
	case <-time.After(2 * time.Second):
		require.FailNow(t, "missing workspace notification")
	}
	f.ok("unwatch", p)
	f.ok("watch", p)
	f.Close()
	require.Empty(t, f.watches)
	_, err := f.rpc("watch", p)
	require.Error(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "other"), []byte(strings.Repeat("z", 3)), 0600))
	select {
	case <-f.changed:
		require.Fail(t, "notification after disconnect")
	case <-time.After(3 * f.interval):
	}
}

func TestWatchNewRelativeDirectoryLink(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, os.Mkdir(filepath.Join(f.root, "target"), 0700))
	f.ok("watch", m.WorkspaceWatchParams{Root: f.root})
	path := filepath.Join(f.root, "link")
	require.NoError(t, os.Symlink("target", path))
	select {
	case event := <-f.changed:
		assert.Contains(t, event.Changes, m.WorkspaceChange{Path: path, Type: 1, Kind: "directory"})
	case <-time.After(2 * time.Second):
		require.FailNow(t, "missing directory link notification")
	}
}

func TestNestedTreeLinksStayWithinConversationRoot(t *testing.T) {
	for _, scope := range []string{"project", "home"} {
		t.Run(scope, func(t *testing.T) {
			f := newFixture(t)
			require.NoError(t, os.MkdirAll(filepath.Join(f.root, ".config"), 0700))
			require.NoError(t, os.MkdirAll(filepath.Join(f.root, "dotfiles", "nvim"), 0700))
			require.NoError(t, os.WriteFile(filepath.Join(f.root, "dotfiles/nvim/init.lua"), []byte("test"), 0600))
			require.NoError(t, os.Symlink("../dotfiles/nvim", filepath.Join(f.root, ".config/nvim")))
			tree := f.ok("list", f.path(".config")).(m.WorkspaceListOutput)
			require.Len(t, tree.Entries, 1)
			assert.Equal(t, "directory", tree.Entries[0].Kind)
			subtree := f.ok("list", f.path(tree.Entries[0].RelativePath)).(m.WorkspaceListOutput)
			require.Len(t, subtree.Entries, 1)
			assert.Equal(t, ".config/nvim/init.lua", subtree.Entries[0].RelativePath)
			for _, name := range []string{subtree.Entries[0].RelativePath, "dotfiles/nvim/init.lua"} {
				assert.Equal(t, "test", f.ok("read", f.path(name)).(m.WorkspaceReadOutput).Content)
			}
			// Absolute and relative aliases share the same confinement boundary.
			require.NoError(t, os.Symlink(filepath.Join(f.root, "dotfiles/nvim"), filepath.Join(f.root, ".config/absolute")))
			assert.Equal(t, "test", f.ok("read", f.path(".config/absolute/init.lua")).(m.WorkspaceReadOutput).Content)
			require.NoError(t, os.Symlink("../../", filepath.Join(f.root, ".config/escape")))
			_, err := f.rpc("read", f.path(".config/escape/outside"))
			require.ErrorContains(t, err, ".config/escape\" points outside the workspace root")
		})
	}
}

func TestWorkspaceLinkChainsAndConcurrentSwap(t *testing.T) {
	f := newFixture(t)
	outside := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.WriteFile(outside, []byte("outside"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "safe"), []byte("inside"), 0600))
	alias := filepath.Join(f.root, "alias")
	link := filepath.Join(f.root, "link")
	require.NoError(t, os.Symlink("link", alias))
	require.NoError(t, os.Symlink(filepath.Join(f.root, "safe"), link))
	assert.Equal(t, "inside", f.ok("read", f.path("alias")).(m.WorkspaceReadOutput).Content)
	swap := func(target string) error {
		next := link + ".next"
		if err := os.Symlink(target, next); err != nil {
			return err
		}
		return os.Rename(next, link)
	}
	require.NoError(t, swap("alias"))
	_, err := f.rpc("read", f.path("alias"))
	require.ErrorContains(t, err, "resolve symlink")
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 300; i++ {
			target := outside
			if i%2 == 0 {
				target = filepath.Join(f.root, "safe")
			}
			if err := swap(target); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := 0; i < 300; i++ {
		result, err := f.rpc("read", f.path("alias"))
		if err == nil {
			assert.Equal(t, "inside", result.(m.WorkspaceReadOutput).Content)
		}
	}
	require.NoError(t, <-done)
}
func TestWorkspaceWatchListedDirectories(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, os.Mkdir(filepath.Join(f.root, "expanded"), 0700))
	blocked := filepath.Join(f.root, "private")
	require.NoError(t, os.Mkdir(blocked, 0))
	t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
	w := f.ok("watch", m.WorkspaceWatchParams{Root: f.root}).(m.WorkspaceWatchOutput)
	assert.False(t, w.Partial)
	tree := f.ok("list", f.path(".")).(m.WorkspaceListOutput)
	require.Len(t, tree.Entries, 2)
	if os.Geteuid() != 0 {
		assert.True(t, tree.Entries[1].Inaccessible)
	}
	f.ok("create", f.path("expanded/hidden"))
	select {
	case event := <-f.changed:
		require.FailNowf(t, "unexpected nested notification", "%v", event)
	case <-time.After(3 * f.interval):
	}
	f.ok("list", f.path("expanded"))
	f.ok("create", f.path("expanded/new"))
	require.Eventually(t, func() bool {
		select {
		case e := <-f.changed:
			for _, v := range e.Changes {
				if v.Path == filepath.Join(f.root, "expanded/new") {
					return true
				}
			}
		default:
		}
		return false
	}, time.Second, time.Millisecond)
	for i := 0; i < maxWatchDirs; i++ {
		f.listed(f.root, strconv.Itoa(i))
	}
	assert.True(t, f.ok("watch", m.WorkspaceWatchParams{Root: f.root}).(m.WorkspaceWatchOutput).Partial)
}

func TestInitialWatchReturnsBoundedPartialSnapshot(t *testing.T) {
	f := newFixture(t)
	for i := 0; i <= maxWatchEntries; i++ {
		require.NoError(t, os.WriteFile(filepath.Join(f.root, strconv.Itoa(i)), nil, 0600))
	}
	f.interval = time.Hour
	result := f.ok("watch", m.WorkspaceWatchParams{Root: f.root}).(m.WorkspaceWatchOutput)
	assert.True(t, result.Partial)
}

func TestWorkspaceWatchUsesPreviouslyListedAbsoluteAlias(t *testing.T) {
	f := newFixture(t)
	realDir := filepath.Join(f.root, "dotfiles")
	require.NoError(t, os.Mkdir(realDir, 0700))
	require.NoError(t, os.Symlink(realDir, filepath.Join(f.root, "alias")))
	f.ok("list", f.path("alias"))
	f.ok("watch", m.WorkspaceWatchParams{Root: f.root})
	f.ok("create", f.path("alias/new"))
	require.Eventually(t, func() bool {
		select {
		case event := <-f.changed:
			for _, entry := range event.Changes {
				if entry.Path == filepath.Join(f.root, "alias/new") {
					return true
				}
			}
		default:
		}
		return false
	}, time.Second, time.Millisecond)
	assert.True(t, f.ok("exists", f.path("alias/new")).(m.WorkspaceExistsOutput).Exists)
	content := "edited"
	f.ok("write", m.WorkspaceWriteParams{WorkspaceFilePath: f.path("alias/new"), Content: &content})
	f.ok("move", m.WorkspaceMoveParams{WorkspaceFilePath: f.path("alias/new"), Destination: "alias/moved"})
	got := f.ok("trash", f.path("alias/moved")).(m.WorkspaceTrashOutput)
	data, err := os.ReadFile(got.RecoveryPath)
	require.NoError(t, err)
	assert.Equal(t, content, string(data))
}

func TestWriteThroughParentLinkRefusesFinalLink(t *testing.T) {
	f := newFixture(t)
	f.ok("create", m.WorkspaceCreateParams{WorkspaceFilePath: f.path("dir"), Directory: true})
	f.ok("create", f.path("dir/target"))
	require.NoError(t, os.Symlink("dir", filepath.Join(f.root, "alias")))
	require.NoError(t, os.Symlink("target", filepath.Join(f.root, "dir/link")))
	p := map[string]string{"root": f.root, "path": "alias/target", "content": "keep"}
	f.ok("write", p)
	p["path"], p["content"] = "alias/link", "changed"
	_, err := f.rpc("write", p)
	assert.Error(t, err)
	assert.Equal(t, "keep", f.ok("read", f.path("dir/target")).(m.WorkspaceReadOutput).Content)
}

func TestWorkspaceGitDisablesFSMonitor(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, exec.Command("git", "init", f.root).Run())
	require.NoError(t, exec.Command("git", "-C", f.root, "config", "core.fsmonitor", "true").Run())
	out, err := workspaceGit(t.Context(), "-C", f.root, "config", "--get", "core.fsmonitor").Output()
	require.NoError(t, err)
	assert.Equal(t, "false", strings.TrimSpace(string(out)))
}

func TestRecoverInterruptedEdit(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		f := newFixture(t)
		path := filepath.Join(f.root, "file")
		original := []byte("a long original")
		updated := []byte("new")
		require.NoError(t, os.WriteFile(path, original, 0600))
		target, err := os.OpenFile(path, os.O_RDWR, 0)
		require.NoError(t, err)
		info, err := target.Stat()
		require.NoError(t, err)
		st := info.Sys().(*syscall.Stat_t)
		sec, ns := birthTime(target, st)
		e := pendingEdit{Root: f.root, Path: "file", Device: uint64(st.Dev), Inode: st.Ino, BirthSec: sec, BirthNsec: ns, Original: original, Updated: updated}
		dir, err := f.journal.lock(true)
		require.NoError(t, err)
		require.NoError(t, f.journal.stage(dir, e))
		_, err = target.WriteAt(updated, 0)
		require.NoError(t, err)
		require.NoError(t, target.Close())
		require.NoError(t, dir.Close())
		if replaced {
			require.NoError(t, os.Rename(path, path+".old"))
			require.NoError(t, os.WriteFile(path, []byte("replacement"), 0600))
		}
		require.NoError(t, RecoverEdits(string(f.journal)))
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		if replaced {
			assert.Equal(t, "replacement", string(got))
		} else if sec != 0 {
			assert.Equal(t, "new", string(got))
		} else {
			backups, err := filepath.Glob(filepath.Join(string(f.journal), "unresolved-*"))
			require.NoError(t, err)
			require.Len(t, backups, 1)
		}
	}
}

func TestWorkspaceStatusIgnoresRequiredFilter(t *testing.T) {
	f := newFixture(t)
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", f.root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q")
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "file"), []byte("old"), 0600))
	git("add", "file")
	require.NoError(t, os.WriteFile(filepath.Join(f.root, ".gitattributes"), []byte("file filter=fixture\n"), 0600))
	git("config", "filter.fixture.required", "true")
	git("config", "filter.fixture.clean", "false")
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "file"), []byte("modified"), 0600))
	tree := f.ok("list", f.path(".")).(m.WorkspaceListOutput)
	require.NotEmpty(t, tree.GitStatus)
}

func TestExpiredRecoveryCopies(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	for _, name := range []string{"unresolved-old", "unresolved-recent", "other"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0600))
	}
	old := time.Now().Add(-31 * 24 * time.Hour)
	for _, name := range []string{"unresolved-old", "other"} {
		require.NoError(t, os.Chtimes(filepath.Join(dir, name), old, old))
	}
	require.NoError(t, RecoverEdits(dir))
	require.NoFileExists(t, filepath.Join(dir, "unresolved-old"))
	require.FileExists(t, filepath.Join(dir, "unresolved-recent"))
	require.FileExists(t, filepath.Join(dir, "other"))
}
