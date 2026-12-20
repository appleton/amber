package neovim

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestImmediateWatchAfterInput(t *testing.T) {
	if _, err := Executable(); err != nil {
		t.Skip("nvim is not installed")
	}
	root := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"} {
		t.Setenv(key, root)
	}
	t.Setenv("VIMINIT", "")
	t.Setenv("EXINIT", "")
	path := filepath.Join(root, "example.txt")
	require.NoError(t, os.WriteFile(path, []byte("initial\n"), 0600))
	manager := NewManager()
	t.Cleanup(manager.CloseAll)
	ctx := context.Background()
	opened, err := manager.Open(ctx, methods.NeovimOpenParams{Path: path})
	require.NoError(t, err)
	for i := 1; i <= 20; i++ {
		keys := "x"
		if i == 1 {
			keys = "ix"
		}
		require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: keys}))
		state, err := manager.Watch(ctx, methods.NeovimWatchParams{ID: opened.ID})
		require.NoError(t, err)
		require.NotNil(t, state)
		require.True(t, state.Modified)
		require.NotNil(t, state.Contents)
		require.Equal(t, strings.Repeat("x", i)+"initial\n", *state.Contents)
	}
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "<Esc>g"}))
	session, err := manager.get(opened.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool { mode, err := session.client.Mode(); return err == nil && mode.Blocking }, time.Second, 10*time.Millisecond)
	state, err := manager.Watch(ctx, methods.NeovimWatchParams{ID: opened.ID, Reattach: true})
	require.NoError(t, err)
	require.NotNil(t, state)
	require.True(t, state.Modified)
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "<Esc>"}))
}

func TestSessionEditsAndMirrorsWindowOptions(t *testing.T) {
	if _, err := Executable(); err != nil {
		t.Skip("nvim is not installed")
	}
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("XDG_DATA_HOME", root)
	t.Setenv("XDG_CACHE_HOME", root)
	t.Setenv("XDG_STATE_HOME", root)
	t.Setenv("NVIM_APPNAME", "camber-test")
	t.Setenv("VIMINIT", "")
	t.Setenv("EXINIT", "")
	config := filepath.Join(root, "camber-test")
	require.NoError(t, os.Mkdir(config, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(config, "init.lua"), []byte(`
vim.o.number = true
vim.o.relativenumber = true
vim.o.guicursor = "n-v:block,i:ver30,r:hor25"
`), 0600))
	path := filepath.Join(root, "example.txt")
	require.NoError(t, os.WriteFile(path, []byte("first\nsecond\n"), 0600))

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	manager := NewManager()
	t.Cleanup(manager.CloseAll)
	opened, err := manager.Open(ctx, methods.NeovimOpenParams{Path: path, Line: 2})
	require.NoError(t, err)
	require.NotNil(t, opened.State.Contents)
	assert.Equal(t, "first\nsecond\n", *opened.State.Contents)
	assert.True(t, opened.State.Number)
	assert.True(t, opened.State.Relative)
	assert.Equal(t, "block", opened.State.CursorStyle)
	assert.Equal(t, 2, opened.State.Cursor.Line)

	state := opened.State
	wait := func(predicate func(methods.NeovimSnapshot) bool) {
		t.Helper()
		for !predicate(state) {
			next, err := manager.Watch(ctx, methods.NeovimWatchParams{ID: opened.ID, Revision: state.Revision})
			require.NoError(t, err)
			require.NotNil(t, next)
			state = *next
		}
	}
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "I"}))
	wait(func(s methods.NeovimSnapshot) bool { return s.Mode == "i" })
	assert.Equal(t, "ver30", state.CursorStyle)
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "alpha <Esc>"}))
	wait(func(s methods.NeovimSnapshot) bool {
		return s.Modified && s.Mode == "n" && s.Contents != nil && *s.Contents == "first\nalpha second\n"
	})
	assert.Equal(t, 2, state.Cursor.Line)
	assert.Equal(t, "block", state.CursorStyle)
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "R"}))
	wait(func(s methods.NeovimSnapshot) bool { return s.Mode == "R" })
	assert.Equal(t, "hor25", state.CursorStyle)
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "<Esc>"}))
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: ":set nonumber<CR>"}))
	wait(func(s methods.NeovimSnapshot) bool { return !s.Number && s.Relative })

	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "save"}))
	wait(func(s methods.NeovimSnapshot) bool { return !s.Modified })
	file, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "first\nalpha second\n", string(file))
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "undo"}))
	wait(func(s methods.NeovimSnapshot) bool {
		return s.Modified && s.Contents != nil && *s.Contents == "first\nsecond\n"
	})
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "redo"}))
	wait(func(s methods.NeovimSnapshot) bool { return !s.Modified })

	// A pending character command must never consume a save or history action as keys.
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "f"}))
	session, err := manager.get(opened.ID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		mode, err := session.client.Mode()
		return err == nil && mode.Blocking
	}, time.Second, 10*time.Millisecond)
	for _, action := range []string{"save", "undo", "redo"} {
		require.ErrorContains(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: action}), "finish or cancel")
	}
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "s"}))
	require.Eventually(t, func() bool {
		mode, err := session.client.Mode()
		return err == nil && !mode.Blocking
	}, time.Second, 10*time.Millisecond)
	snapshot := session.snapshot(0)
	assert.False(t, snapshot.Modified)
	require.NotNil(t, snapshot.Contents)
	assert.Equal(t, "first\nalpha second\n", *snapshot.Contents)

	require.NoError(t, os.WriteFile(path, []byte("external\n"), 0600))
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "dd"}))
	wait(func(s methods.NeovimSnapshot) bool { return s.Modified })
	for range 2 {
		previous := 0
		if state.CommandError != nil {
			previous = state.CommandError.Sequence
		}
		require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: ":wq<CR>"}))
		wait(func(s methods.NeovimSnapshot) bool {
			return s.Mode == "n" && s.CommandError != nil && s.CommandError.Sequence > previous &&
				strings.Contains(s.CommandError.Message, "changed on disk")
		})
		assert.Contains(t, state.CommandError.Message, "changed on disk")
		assert.True(t, state.Modified)
		assert.False(t, state.Exited)
	}
	require.ErrorContains(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "save"}), "changed on disk")
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: ":q!<CR>"}))
	wait(func(s methods.NeovimSnapshot) bool { return s.Exited })
	assert.Empty(t, state.Error)
	file, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "external\n", string(file))
	manager.Close(opened.ID)

	opened, err = manager.Open(ctx, methods.NeovimOpenParams{Path: path})
	require.NoError(t, err)
	state = opened.State
	require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "Iupdated <Esc>:wq<CR>"}))
	wait(func(s methods.NeovimSnapshot) bool { return s.Exited })
	assert.Empty(t, state.Error)
	assert.False(t, state.Modified)
	require.NotNil(t, state.Contents)
	assert.Equal(t, "updated external\n", *state.Contents)
	file, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "updated external\n", string(file))
	manager.Close(opened.ID)

	// Both an empty file and a nonempty file without EOL get a separator on write.
	for _, original := range []string{"", "hello"} {
		require.NoError(t, os.WriteFile(path, []byte(original), 0600))
		opened, err = manager.Open(ctx, methods.NeovimOpenParams{Path: path})
		require.NoError(t, err)
		state = opened.State
		require.NotNil(t, state.Contents)
		assert.Equal(t, original, *state.Contents)
		require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "input", Text: "A!<Esc>"}))
		wait(func(s methods.NeovimSnapshot) bool { return s.Mode == "n" && s.Modified })
		require.NoError(t, manager.Action(ctx, methods.NeovimActionParams{ID: opened.ID, Action: "save"}))
		wait(func(s methods.NeovimSnapshot) bool {
			return !s.Modified && s.Contents != nil && *s.Contents == original+"!\n"
		})
		file, err = os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, string(file), *state.Contents)
		manager.Close(opened.ID)
	}
}
