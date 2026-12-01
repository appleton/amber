package workspacefiles

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	m "github.com/appleton/camber/pkg/camber-helper/methods"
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
	s, err := NewSession(f.ctx, origin, func(ctx context.Context, method string, p any) {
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
	result := f.ok("trash", f.path("renamed")).(m.WorkspaceTrashOutput)
	b, err := os.ReadFile(result.RecoveryPath)
	require.NoError(t, err)
	assert.Equal(t, "server text", string(b))
	assert.False(t, f.ok("exists", f.path("renamed")).(m.WorkspaceExistsOutput).Exists)
	_, err = f.rpc("upload", m.WorkspaceUploadParams{WorkspaceFilePath: f.path("dir/empty"), Data: []byte("replacement")})
	require.Error(t, err)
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
	_, err = NewSession(f.ctx, "primary", nil)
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
			// Absolute links are refused even when they currently point inside the root.
			require.NoError(t, os.Symlink(filepath.Join(f.root, "dotfiles/nvim"), filepath.Join(f.root, ".config/absolute")))
			_, err := f.rpc("read", f.path(".config/absolute/init.lua"))
			require.ErrorContains(t, err, "escapes")
			require.NoError(t, os.Symlink("../../", filepath.Join(f.root, ".config/escape")))
			_, err = f.rpc("read", f.path(".config/escape/outside"))
			require.ErrorContains(t, err, "escapes")
		})
	}
}
