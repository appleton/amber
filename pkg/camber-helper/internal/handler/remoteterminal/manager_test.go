package remoteterminal

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// notifyRecorder collects the manager's client notifications.
type notifyRecorder struct {
	mu     sync.Mutex
	writes map[string]string // terminalId -> concatenated output
	exits  map[string]int
	events chan struct{}
}

func newNotifyRecorder() *notifyRecorder {
	return &notifyRecorder{
		writes: map[string]string{},
		exits:  map[string]int{},
		events: make(chan struct{}, 256),
	}
}

func (r *notifyRecorder) notify(originID string, method string, params any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch p := params.(type) {
	case methods.RemoteTerminalDidWriteParams:
		r.writes[p.TerminalID] += p.Data
	case methods.RemoteTerminalDidExitParams:
		code := -999
		if p.ExitCode != nil {
			code = *p.ExitCode
		}
		r.exits[p.TerminalID] = code
	}
	select {
	case r.events <- struct{}{}:
	default:
	}
}

func (r *notifyRecorder) output(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.writes[id]
}

func (r *notifyRecorder) exitCode(id string) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	code, ok := r.exits[id]
	return code, ok
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	require.Eventually(t, cond, 10*time.Second, 20*time.Millisecond)
}

func TestCommandOutputAndExit(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	rec := newNotifyRecorder()
	m := NewManager(rec.notify)
	defer func() { _ = m.Close() }()

	tab, err := m.Create("remote:dev/conn1", methods.RemoteTerminalCreateParams{
		Cwd:     t.TempDir(),
		Command: "printf remote-terminal-hello; exit 3",
	})
	require.NoError(t, err)
	require.NotEmpty(t, tab.ID)

	waitFor(t, func() bool {
		_, exited := rec.exitCode(tab.ID)
		return exited
	})
	code, _ := rec.exitCode(tab.ID)
	assert.Equal(t, 3, code)
	assert.Contains(t, rec.output(tab.ID), "remote-terminal-hello")
}

func TestInteractiveWriteEchoAndDelete(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	rec := newNotifyRecorder()
	m := NewManager(rec.notify)
	defer func() { _ = m.Close() }()

	tab, err := m.Create("remote:dev/conn1", methods.RemoteTerminalCreateParams{Cwd: t.TempDir()})
	require.NoError(t, err)

	require.NoError(t, m.Write("remote:dev/conn1", tab.ID, "printf marker-$((40+2))\n"))
	waitFor(t, func() bool { return strings.Contains(rec.output(tab.ID), "marker-42") })

	require.NoError(t, m.Delete("remote:dev/conn1", tab.ID))
	waitFor(t, func() bool {
		_, exited := rec.exitCode(tab.ID)
		return exited
	})
	assert.Empty(t, m.List("remote:dev/conn1"))
	assert.ErrorIs(t, m.Write("remote:dev/conn1", tab.ID, "x"), ErrNotFound)
}

func TestAttachBackfill(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	rec := newNotifyRecorder()
	m := NewManager(rec.notify)
	defer func() { _ = m.Close() }()

	tab, err := m.Create("remote:dev/conn1", methods.RemoteTerminalCreateParams{
		Cwd:     t.TempDir(),
		Command: "printf abcdef",
	})
	require.NoError(t, err)
	waitFor(t, func() bool {
		_, exited := rec.exitCode(tab.ID)
		return exited
	})
	full := rec.output(tab.ID)
	require.Contains(t, full, "abcdef")

	results := m.Attach("remote:dev/conn2", []methods.RemoteTerminalAttachSession{
		{TerminalID: tab.ID, SinceSeq: 0},
		{TerminalID: "missing", SinceSeq: 0},
	})
	require.Len(t, results, 2)

	require.True(t, results[0].Alive)
	assert.Equal(t, full, results[0].Data)
	assert.Equal(t, int64(len(full)), results[0].Seq)
	require.NotNil(t, results[0].ExitCode)
	assert.Equal(t, 0, *results[0].ExitCode)

	// A caught-up client gets no backfill.
	caughtUp := m.Attach("remote:dev/conn2", []methods.RemoteTerminalAttachSession{
		{TerminalID: tab.ID, SinceSeq: results[0].Seq},
	})
	require.Len(t, caughtUp, 1)
	assert.Empty(t, caughtUp[0].Data)

	assert.False(t, results[1].Alive)
}

func TestCloseForPath(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	rec := newNotifyRecorder()
	m := NewManager(rec.notify)
	defer func() { _ = m.Close() }()

	dir := t.TempDir()
	_, err := m.Create("remote:dev/conn1", methods.RemoteTerminalCreateParams{Cwd: dir})
	require.NoError(t, err)
	require.Len(t, m.List("remote:dev/conn1"), 1)

	m.CloseForPath("remote:dev/conn1", dir)
	assert.Empty(t, m.List("remote:dev/conn1"))
}

func TestCreateRejectsMissingCwd(t *testing.T) {
	rec := newNotifyRecorder()
	m := NewManager(rec.notify)
	_, err := m.Create("origin", methods.RemoteTerminalCreateParams{Cwd: "/definitely/not/a/dir"})
	assert.Error(t, err)
	_, err = m.Create("origin", methods.RemoteTerminalCreateParams{})
	assert.Error(t, err)
}

func TestCompleteUTF8HoldsBackSplitRunes(t *testing.T) {
	var tail []byte
	// "é" is 0xC3 0xA9; split it across two reads.
	first := completeUTF8(&tail, []byte{'a', 0xC3})
	assert.Equal(t, []byte("a"), first)
	assert.Equal(t, []byte{0xC3}, tail)

	second := completeUTF8(&tail, []byte{0xA9, 'b'})
	assert.Equal(t, []byte("éb"), second)
	assert.Empty(t, tail)
}

func TestLocaleEnvDefaultsToUTF8OnlyWhenUnset(t *testing.T) {
	assert.Equal(t, []string{"LANG=en_US.UTF-8"}, localeEnv(nil))
	assert.Equal(t, []string{"LANG=en_US.UTF-8"}, localeEnv([]string{"TERM=xterm-256color", "LANG=", "LANGUAGE=en"}))
	assert.Nil(t, localeEnv([]string{"LANG=de_DE.UTF-8"}))
	assert.Nil(t, localeEnv([]string{"LC_ALL=C"}))
}

func TestSubscribersAndDistinctWorktree(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	writes := make(chan string, 16)
	manager := NewManager(func(origin, method string, params any) {
		if method == methods.RemoteTerminalDidWriteMethod {
			writes <- origin
		}
	})
	defer manager.Close()
	root := t.TempDir()
	tab, err := manager.Create("desktop", methods.RemoteTerminalCreateParams{Cwd: t.TempDir(), WorktreePath: root, Command: "sleep 5"})
	require.NoError(t, err)
	assert.Equal(t, root, tab.WorktreePath)
	attached := manager.Attach("phone", []methods.RemoteTerminalAttachSession{{TerminalID: tab.ID}})
	require.Len(t, attached, 1)
	require.True(t, attached[0].Alive)
	term, err := manager.get("desktop", tab.ID)
	require.NoError(t, err)
	manager.appendAndEmit(term, []byte("one"))
	assert.ElementsMatch(t, []string{"desktop", "phone"}, []string{<-writes, <-writes})
	manager.Detach("phone")
	manager.appendAndEmit(term, []byte("two"))
	assert.Equal(t, "desktop", <-writes)
	result := manager.Attach("phone-again", []methods.RemoteTerminalAttachSession{{TerminalID: tab.ID, SinceSeq: 3}})
	require.Len(t, result, 1)
	assert.Equal(t, "two", result[0].Data)
	manager.CloseForPath("desktop", root)
	assert.Empty(t, manager.List("desktop"))
}

func TestDaemonAccountShellSeesLoginConfiguration(t *testing.T) {
	home := t.TempDir()
	config := filepath.Join(home, "config")
	cwd := filepath.Join(home, "project")
	require.NoError(t, os.MkdirAll(config, 0700))
	require.NoError(t, os.Mkdir(cwd, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(config, "user-init"), []byte("config-loaded"), 0600))
	shell := filepath.Join(home, "fish")
	require.NoError(t, os.WriteFile(shell, []byte(`#!/bin/sh
printf '%s\n' "$1" "$SHELL" "$HOME" "$USER" "$LOGNAME" "$TERM" "$LANG" "$PWD"
cat "$XDG_CONFIG_HOME/user-init"
`), 0700))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("USER", "wrong-user")
	t.Setenv("LOGNAME", "wrong-name")
	t.Setenv("LANG", "")
	t.Setenv("LC_ALL", "")
	rec := newNotifyRecorder()
	m := NewManager(rec.notify)
	defer m.Close()
	m.ConfigureDaemon(map[string]string{"XDG_CONFIG_HOME": config}, shell)
	tab, err := m.Create("remote:one", methods.RemoteTerminalCreateParams{Cwd: cwd})
	require.NoError(t, err)
	waitFor(t, func() bool { _, ok := rec.exitCode(tab.ID); return ok })
	output := rec.output(tab.ID)
	for _, want := range []string{"-il", shell, home, cwd, "xterm-256color", "en_US.UTF-8", "config-loaded"} {
		assert.Contains(t, output, want)
	}
	assert.NotContains(t, output, "wrong-")
}

func TestInteractiveFishLoadsPrivateUserConfig(t *testing.T) {
	fish, err := exec.LookPath("fish")
	if err != nil {
		t.Skip("fish is not installed")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "profile", "config"))
	config := filepath.Join(home, "account-config")
	require.NoError(t, os.MkdirAll(filepath.Join(config, "fish"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(config, "fish", "config.fish"), []byte(`
if status is-interactive; and status is-login
    set -gx PATH "$HOME/private-bin" $PATH
    printf 'login fish path=%s\n' $PATH[1]
end
`), 0600))
	rec := newNotifyRecorder()
	m := NewManager(rec.notify)
	defer m.Close()
	m.ConfigureDaemon(map[string]string{"XDG_CONFIG_HOME": config}, fish)
	tab, err := m.Create("remote:one", methods.RemoteTerminalCreateParams{Cwd: home})
	require.NoError(t, err)
	waitFor(t, func() bool { return strings.Contains(rec.output(tab.ID), "login fish path="+home+"/private-bin") })
}

func TestDaemonLoginShellProfiles(t *testing.T) {
	for _, name := range []string{"bash", "zsh", "fish"} {
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if err != nil {
				t.Skipf("%s not installed", name)
			}
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("ZDOTDIR", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "daemon", "config"))
			config := filepath.Join(home, ".config", "fish")
			write := func(path, content string) {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
				require.NoError(t, os.WriteFile(path, []byte(content), 0600))
			}
			switch name {
			case "bash":
				write(filepath.Join(home, ".bash_profile"), "[[ $- == *i* ]] && shopt -q login_shell && echo loaded-$TERM")
			case "zsh":
				write(filepath.Join(home, ".zshrc"), "[[ -o login && -o interactive ]] && echo loaded-$TERM")
			case "fish":
				write(filepath.Join(config, "conf.d", "test.fish"), "set -g confd_loaded yes")
				write(filepath.Join(config, "functions", "test_marker.fish"), "function test_marker; echo loaded-$TERM; end")
				seed := exec.Command(shell, "-c", "set -U camber_profile_test ok")
				seed.Env = append(os.Environ(), "XDG_CONFIG_HOME="+filepath.Dir(config))
				require.NoError(t, seed.Run())
				write(filepath.Join(config, "config.fish"), "if status is-interactive; and status is-login; and test \"$confd_loaded\" = yes; and test \"$camber_profile_test\" = ok; test_marker; end")
			}
			rec := newNotifyRecorder()
			m := NewManager(rec.notify)
			defer m.Close()
			m.ConfigureDaemon(map[string]string{"XDG_CONFIG_HOME": ""}, shell)
			tab, err := m.Create("remote:test", methods.RemoteTerminalCreateParams{Cwd: home})
			require.NoError(t, err)
			waitFor(t, func() bool { return strings.Contains(rec.output(tab.ID), "loaded-xterm-256color") })
		})
	}
}

func TestStalledLoginWriteEndsOnDetach(t *testing.T) {
	m := NewManager(newNotifyRecorder().notify)
	defer m.Close()
	const origin = "remote:device/owner"
	out, err := m.CreateLogin(origin, methods.RemoteTerminalCreateParams{Cwd: t.TempDir()}, exec.Command("/bin/sh", "-c", "stty raw -echo; exec sleep 30"))
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- m.Write(origin, out.ID, strings.Repeat("x", 1<<20)) }()
	time.Sleep(50 * time.Millisecond)
	m.Detach(origin)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("PTY write remained blocked after detach")
	}
	assert.Empty(t, m.List(origin))
}
func TestLoginCapacityReserved(t *testing.T) {
	m := NewManager(newNotifyRecorder().notify)
	m.ConfigureDaemon(nil, "/bin/sh")
	defer m.Close()
	const origin = "remote:device/socket"
	p := methods.RemoteTerminalCreateParams{Cwd: t.TempDir(), Command: "exec sleep 30"}
	for range maxTerminals - 1 {
		_, err := m.Create(origin, p)
		require.NoError(t, err)
	}
	_, err := m.Create(origin, p)
	require.Error(t, err)
	_, err = m.Create("remote:device/second-socket", p)
	require.Error(t, err)
	for range maxTerminals - 1 {
		_, err = m.Create("remote:second-device/socket", p)
		require.NoError(t, err)
	}
	_, err = m.Create("remote:third-device/socket", p)
	require.NoError(t, err)
	_, err = m.Create("remote:third-device/socket", p)
	require.ErrorContains(t, err, "host max 15")
	_, err = m.CreateLogin(origin, p, exec.Command("/bin/sleep", "30"))
	require.NoError(t, err)
	_, err = m.CreateLogin("remote:third-device/socket", p, exec.Command("/bin/sleep", "30"))
	require.ErrorContains(t, err, "host max 16")
}

func TestDeleteHangsUpInteractiveShellJobs(t *testing.T) {
	shell, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("requires zsh")
	}
	dir := t.TempDir()
	m := NewManager(newNotifyRecorder().notify)
	defer m.Close()
	cmd := exec.Command(shell, "-fi")
	cmd.Dir = dir
	const origin = "remote:device/socket"
	tab, err := m.CreateLogin(origin, methods.RemoteTerminalCreateParams{Cwd: dir}, cmd)
	require.NoError(t, err)
	require.NoError(t, m.Write(origin, tab.ID, "(trap 'touch received; exit' HUP; touch ready; sleep 2) &\n"))
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "ready")); return err == nil }, 3*time.Second, 10*time.Millisecond)
	require.NoError(t, m.Delete(origin, tab.ID))
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(dir, "received")); return err == nil }, 3*time.Second, 10*time.Millisecond)
}

func TestRepeatedAttachReturnsSingleBackfill(t *testing.T) {
	m := NewManager(nil)
	m.terminals["one"] = &terminal{id: "one", subscribers: map[string]struct{}{}, buf: []byte("abc"), seq: 3}
	session := methods.RemoteTerminalAttachSession{TerminalID: "one"}
	out := m.Attach("remote:a/1", []methods.RemoteTerminalAttachSession{session, session})
	require.Len(t, out, 1)
	require.Equal(t, "abc", out[0].Data)
}
