// Package remoteterminal owns the PTYs the helper spawns on behalf of remote
// (mobile) clients: a plain shell (or a one-shot setup/teardown command) per
// worktree, with output retained for reconnect backfill. These terminals are
// deliberately separate from the desktop app's integrated terminals — the
// desktop process never sees them, and killing one never touches desktop
// state.
package remoteterminal

import (
	"errors"
	"fmt"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/creack/pty"
	"github.com/google/uuid"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
)

// maxTerminals bounds live PTYs so a misbehaving client cannot fork-bomb the
// helper host through the remote surface.
const maxTerminals = 8

// Shared durable tabs remain visible across devices. Keep a separate host ceiling.
const maxHostTerminals = 2 * maxTerminals

// maxBufferBytes bounds the retained output per terminal used for reconnect
// backfill. Matches the shared UI repository's own replay buffer order of
// magnitude.
const maxBufferBytes = 256 * 1024

const defaultCols, defaultRows = 80, 24

// NotifyFunc delivers a notification to one client connection (the hub's
// NotifyClient).
type NotifyFunc func(originID string, method string, params any)

var ErrNotFound = errors.New("remoteterminal: no such terminal")

// Manager tracks the live remote terminals. All methods are safe for
// concurrent use.
type Manager struct {
	notify          NotifyFunc
	configuredShell string
	daemon          bool
	originalXDG     map[string]string

	mu        sync.Mutex
	terminals map[string]*terminal
}

type terminal struct {
	creatorDevice string
	owner         string // private login PTYs live only for this authenticated connection
	id            string
	cwd           string
	title         string
	createdAt     string
	worktreePath  string

	mu          sync.Mutex
	ptmx        *os.File
	cmd         *exec.Cmd
	done        chan struct{}
	writeMu     sync.Mutex
	waiting     bool // protected by mu; PID can be recycled after Wait starts
	subscribers map[string]struct{}
	// buf retains the trailing output; bufStart is the absolute byte offset
	// of buf[0] and seq the offset just past the end. utf8Tail holds back an
	// incomplete multi-byte sequence split across PTY reads so every emitted
	// chunk (and the buffer itself) stays valid UTF-8 for JSON transport.
	buf      []byte
	bufStart int64
	seq      int64
	utf8Tail []byte
	exited   bool
	exitCode *int
}

func NewManager(notify NotifyFunc) *Manager {
	return &Manager{notify: notify, terminals: map[string]*terminal{}}
}

// ConfigureDaemon restores the service account environment for interactive terminals.
func (m *Manager) ConfigureDaemon(originalXDG map[string]string, shell string) {
	m.daemon = true
	m.configuredShell = shell
	m.originalXDG = originalXDG
}

func (m *Manager) Create(origin string, params methods.RemoteTerminalCreateParams) (methods.RemoteTerminalTab, error) {
	return m.create(origin, params, nil)
}

func (m *Manager) CreateLogin(origin string, params methods.RemoteTerminalCreateParams, cmd *exec.Cmd) (methods.RemoteTerminalTab, error) {
	if !strings.HasPrefix(origin, "remote:") || cmd == nil {
		return methods.RemoteTerminalTab{}, errors.New("login requires a paired connection and a provider command")
	}
	return m.create(origin, params, cmd)
}

func (m *Manager) create(origin string, params methods.RemoteTerminalCreateParams, login *exec.Cmd) (methods.RemoteTerminalTab, error) {
	if params.Cwd == "" {
		return methods.RemoteTerminalTab{}, errors.New("remoteterminal: cwd is required")
	}
	if info, err := os.Stat(params.Cwd); err != nil || !info.IsDir() {
		return methods.RemoteTerminalTab{}, fmt.Errorf("remoteterminal: cwd is not a directory: %s", params.Cwd)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	limit, hostLimit := maxTerminals, maxHostTerminals
	if m.daemon && login == nil {
		limit--
		hostLimit--
	}
	device, _, _ := strings.Cut(origin, "/")
	deviceCount := 0
	for _, tab := range m.terminals {
		if tab.creatorDevice == device {
			deviceCount++
		}
	}
	if deviceCount >= limit || len(m.terminals) >= hostLimit {
		// Exited terminals are only kept around for attach/exit-code display;
		// evict them before refusing a new shell.
		for id, t := range m.terminals {
			t.mu.Lock()
			exited := t.exited
			t.mu.Unlock()
			if exited {
				delete(m.terminals, id)
				if t.creatorDevice == device {
					deviceCount--
				}
			}
		}
	}
	if len(m.terminals) >= hostLimit {
		return methods.RemoteTerminalTab{}, fmt.Errorf("remoteterminal: too many terminals (host max %d)", hostLimit)
	}
	if deviceCount >= limit {
		return methods.RemoteTerminalTab{}, fmt.Errorf("remoteterminal: too many terminals (max %d)", limit)
	}

	shell := loginShell()
	if m.daemon {
		shell, _ = m.terminalShell()
	}
	var cmd *exec.Cmd
	if login != nil {
		cmd = login
	} else if params.Command != "" {
		program := shell
		if m.daemon {
			switch filepath.Base(shell) {
			case "sh", "bash", "zsh", "ksh", "dash":
			default:
				program = "/bin/sh"
			}
		}
		cmd = exec.Command(program, "-lc", params.Command)
	} else if m.daemon {
		cmd = exec.Command(shell, "-il")
	} else {
		cmd = exec.Command(shell, "-l")
	}
	if login == nil {
		cmd.Dir = params.Cwd
		cmd.Env = os.Environ()
	}
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	cmd.Env = append(cmd.Env, localeEnv(cmd.Env)...)
	if m.daemon && login == nil {
		cmd.Env = m.terminalEnv(cmd.Env, shell)
	}
	if login == nil {
		for k, v := range params.Env {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}

	cols, rows := params.Cols, params.Rows
	if cols <= 0 {
		cols = defaultCols
	}
	if rows <= 0 {
		rows = defaultRows
	}
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return methods.RemoteTerminalTab{}, fmt.Errorf("remoteterminal: start shell: %w", err)
	}

	// creack/pty returns a blocking master. Give Go a nonblocking descriptor
	// so Close and write deadlines can interrupt a stalled terminal.
	master, err := pollableMaster(ptmx)
	_ = ptmx.Close()
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return methods.RemoteTerminalTab{}, err
	}
	worktreePath := params.WorktreePath
	if worktreePath == "" {
		worktreePath = params.Cwd
	}
	t := &terminal{creatorDevice: device,
		id:           uuid.NewString(),
		cwd:          params.Cwd,
		worktreePath: worktreePath,
		title:        filepath.Base(params.Cwd),
		createdAt:    time.Now().UTC().Format(time.RFC3339),
		ptmx:         master,
		done:         make(chan struct{}),
		cmd:          cmd,
		subscribers:  map[string]struct{}{origin: {}},
	}

	if login != nil {
		t.owner = origin
	}
	m.terminals[t.id] = t

	go m.readLoop(t)
	return t.tab(), nil
}

func pollableMaster(master *os.File) (*os.File, error) {
	fd, err := unix.FcntlInt(master.Fd(), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err = unix.SetNonblock(fd, true); err != nil {
		unix.Close(fd)
		return nil, err
	}
	file := os.NewFile(uintptr(fd), master.Name())
	if err = file.SetWriteDeadline(time.Time{}); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (t *terminal) write(data string) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	if err := t.ptmx.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return err
	}
	_, err := t.ptmx.WriteString(data)
	return err
}

func (m *Manager) Write(origin, id string, data string) error {
	t, err := m.get(origin, id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	exited := t.exited
	t.mu.Unlock()
	if exited {
		return nil
	}
	return t.write(data)
}

func (m *Manager) Resize(origin, id string, cols, rows int) error {
	t, err := m.get(origin, id)
	if err != nil {
		return err
	}
	if cols <= 0 || rows <= 0 {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.exited {
		return nil
	}
	return pty.Setsize(t.ptmx, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
}

// Clear drops the retained buffer (the client already reset its own copy) and
// asks the shell to repaint the prompt.
func (m *Manager) Clear(origin, id string) error {
	t, err := m.get(origin, id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.buf = nil
	t.bufStart = t.seq
	exited := t.exited
	ptmx := t.ptmx
	t.mu.Unlock()
	if !exited {
		// Deliver the Ctrl+L off this request: a shell still sourcing its rc
		// files has the PTY in canonical mode with echo, and the kernel would
		// echo the byte as a literal `^L`. Waiting until the line editor
		// flips the PTY to raw mode makes it a silent clear-screen instead.
		// The buffer was already dropped above, so callers need not wait for
		// the repaint.
		//
		// This goroutine may outlive the terminal: kill() closes this same
		// *os.File, so a Write (or the termios ioctl inside waitForRawMode)
		// racing a delete fails with ErrClosed rather than touching a reused
		// fd — Go's runtime refcounts the fd through the os.File.
		go func() {
			waitForRawMode(ptmx, 2*time.Second)
			_ = t.write("\x0c")
		}()
	}
	return nil
}

func (m *Manager) Delete(origin, id string) error {
	m.mu.Lock()
	t := m.terminals[id]
	if t != nil && t.owner != "" && t.owner != origin {
		m.mu.Unlock()
		return ErrNotFound
	}
	delete(m.terminals, id)
	m.mu.Unlock()
	if t == nil {
		return nil
	}
	t.kill()
	return nil
}

// CloseForPath kills every terminal at or beneath path (a worktree, or a
// project and all its worktrees).
func (m *Manager) CloseForPath(origin, path string) {
	// An empty or root path would produce prefix "/" and match every
	// terminal; no legitimate caller closes "everything by path".
	if strings.TrimSuffix(path, "/") == "" {
		return
	}
	prefix := strings.TrimSuffix(path, "/") + "/"
	m.mu.Lock()
	var doomed []*terminal
	for id, t := range m.terminals {
		if t.owner != "" && t.owner != origin {
			continue
		}
		if t.worktreePath == path || strings.HasPrefix(t.worktreePath+"/", prefix) {
			doomed = append(doomed, t)
			delete(m.terminals, id)
		}
	}
	m.mu.Unlock()
	for _, t := range doomed {
		t.kill()
	}
}

func (m *Manager) List(origin string) []methods.RemoteTerminalTab {
	m.mu.Lock()
	defer m.mu.Unlock()
	tabs := make([]methods.RemoteTerminalTab, 0, len(m.terminals))
	for _, t := range m.terminals {
		if t.owner == "" || t.owner == origin {
			tabs = append(tabs, t.tab())
		}
	}
	return tabs
}

// Attach re-subscribes a reconnected client and backfills the output it
// missed. Terminals the manager no longer has come back Alive:false.
func (m *Manager) Attach(origin string, sessions []methods.RemoteTerminalAttachSession) []methods.RemoteTerminalAttachResult {
	seen := make(map[string]bool)
	results := make([]methods.RemoteTerminalAttachResult, 0, min(len(sessions), maxHostTerminals))
	for _, s := range sessions {
		if len(results) >= maxHostTerminals {
			break
		}
		if seen[s.TerminalID] {
			continue
		}
		seen[s.TerminalID] = true
		t, err := m.get(origin, s.TerminalID)
		if err != nil {
			results = append(results, methods.RemoteTerminalAttachResult{TerminalID: s.TerminalID})
			continue
		}
		t.mu.Lock()
		t.subscribers[origin] = struct{}{}
		result := methods.RemoteTerminalAttachResult{
			TerminalID: s.TerminalID,
			Alive:      true,
			Seq:        t.seq,
			ExitCode:   t.exitCode,
		}
		switch {
		case s.SinceSeq >= t.seq:
			// Nothing missed.
		case s.SinceSeq >= t.bufStart:
			result.Data = string(t.buf[s.SinceSeq-t.bufStart:])
		default:
			result.Data = string(t.buf)
			result.Truncated = true
		}
		t.mu.Unlock()
		results = append(results, result)
	}
	return results
}

// Detach ends private login PTYs and removes subscriptions to durable shells.
func (m *Manager) Detach(origin string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, t := range m.terminals {
		if t.owner == origin && origin != "" {
			delete(m.terminals, id)
			t.kill()
			continue
		}
		t.mu.Lock()
		delete(t.subscribers, origin)
		t.mu.Unlock()
	}
}

// Close kills every terminal; used on helper shutdown.
func (m *Manager) Close() error {
	m.mu.Lock()
	doomed := make([]*terminal, 0, len(m.terminals))
	for id, t := range m.terminals {
		doomed = append(doomed, t)
		delete(m.terminals, id)
	}
	m.mu.Unlock()
	for _, t := range doomed {
		t.kill()
	}
	return nil
}

func (m *Manager) get(origin, id string) (*terminal, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.terminals[id]
	if t == nil || t.owner != "" && t.owner != origin {
		return nil, ErrNotFound
	}
	return t, nil
}

// readLoop pumps PTY output into the retained buffer and streams it to the
// subscribed client, then reports the exit.
func (m *Manager) readLoop(t *terminal) {
	defer close(t.done)
	chunk := make([]byte, 8192)
	for {
		n, err := t.ptmx.Read(chunk)
		if n > 0 {
			m.appendAndEmit(t, chunk[:n])
		}
		if err != nil {
			break
		}
	}

	t.mu.Lock()
	t.waiting = true
	t.mu.Unlock()
	err := t.cmd.Wait()
	exitCode := 0
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		exitCode = exitErr.ExitCode()
	} else if err != nil {
		exitCode = -1
	}

	t.mu.Lock()
	t.exited = true
	t.exitCode = &exitCode
	_ = t.ptmx.Close()
	defer t.mu.Unlock()
	for subscriber := range t.subscribers {
		m.notify(subscriber, methods.RemoteTerminalDidExitMethod, methods.RemoteTerminalDidExitParams{
			TerminalID: t.id,
			ExitCode:   &exitCode,
		})
	}
}

func (m *Manager) appendAndEmit(t *terminal, raw []byte) {
	t.mu.Lock()
	data := completeUTF8(&t.utf8Tail, raw)
	if len(data) == 0 {
		t.mu.Unlock()
		return
	}
	t.buf = append(t.buf, data...)
	t.seq += int64(len(data))
	if overflow := len(t.buf) - maxBufferBytes; overflow > 0 {
		trim := runeAlignedTrim(t.buf, overflow)
		t.buf = t.buf[trim:]
		t.bufStart += int64(trim)
	}
	params := methods.RemoteTerminalDidWriteParams{
		TerminalID: t.id,
		Data:       string(data),
		Seq:        t.seq,
	}
	// Emit under the lock so per-terminal Seq ordering matches delivery order
	// (the hub enqueue is non-blocking).
	for subscriber := range t.subscribers {
		m.notify(subscriber, methods.RemoteTerminalDidWriteMethod, params)
	}
	t.mu.Unlock()
}

func (t *terminal) tab() methods.RemoteTerminalTab {
	t.mu.Lock()
	defer t.mu.Unlock()
	return methods.RemoteTerminalTab{
		ID:           t.id,
		Title:        t.title,
		Cwd:          t.cwd,
		WorktreePath: t.worktreePath,
		CreatedAt:    t.createdAt,
		ExitCode:     t.exitCode,
	}
}

func (t *terminal) kill() {
	// Interactive shells forward HUP to their jobs. Give the shell time to
	// do that before closing its controlling PTY and forcing termination.
	if t.signalJobs(syscall.SIGHUP) == nil {
		select {
		case <-t.done:
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
	_ = t.signalJobs(syscall.SIGKILL)
	t.mu.Lock()
	defer t.mu.Unlock()
	_ = t.ptmx.Close()
}

// PTY children start a new session and process group. A non-interactive
// shell can leave jobs in this group. Only address it by PID while the
// child is unreaped, so a recycled PID can never target an unrelated job.
func (t *terminal) signalJobs(sig syscall.Signal) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.waiting {
		return t.cmd.Process.Signal(sig)
	}
	return syscall.Kill(-t.cmd.Process.Pid, sig)
}

func (m *Manager) terminalShell() (string, string) {
	if m.configuredShell != "" {
		return m.configuredShell, "--terminal-shell"
	}
	return daemonLoginShell()
}

func daemonLoginShell() (string, string) {
	if shell := accountLoginShell(); shell != "" {
		return shell, "account database"
	}
	if shell := identity.Getenv("SHELL"); filepath.IsAbs(shell) {
		if _, err := exec.LookPath(shell); err == nil {
			return shell, "SHELL"
		}
	}
	if runtime.GOOS == "darwin" {
		return "/bin/zsh", "platform default"
	}
	return "/bin/sh", "platform default"
}

func (m *Manager) terminalEnv(entries []string, shell string) []string {
	env := entries[:0]
	for _, entry := range entries {
		name, _, _ := strings.Cut(entry, "=")
		if _, overridden := m.originalXDG[name]; !overridden {
			env = append(env, entry)
		}
	}
	entries = env
	for k, v := range m.originalXDG {
		if v != "" {
			entries = append(entries, k+"="+v)
		}
	}
	entries = append(entries, "SHELL="+shell)
	if account, err := user.Current(); err == nil {
		entries = append(entries, "USER="+account.Username, "LOGNAME="+account.Username)
		if !filepath.IsAbs(identity.Getenv("HOME")) || identity.Getenv("HOME") == "/" {
			entries = append(entries, "HOME="+account.HomeDir)
		}
	}
	return entries
}

// TerminalDiagnostics reports the pre-startup environment of a new interactive tab.
func (m *Manager) TerminalDiagnostics() map[string]any {
	login, loginSource := daemonLoginShell()
	shell, source := m.terminalShell()
	env := map[string]string{}
	for _, entry := range m.terminalEnv(os.Environ(), shell) {
		key, value, _ := strings.Cut(entry, "=")
		env[key] = value
	}
	visible := map[string]any{"TERM": "xterm-256color"}
	for _, key := range []string{"HOME", "USER", "PATH", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_DIRS", "XDG_DATA_DIRS", "XDG_RUNTIME_DIR"} {
		visible[key] = nil
		if v, ok := env[key]; ok {
			visible[key] = v
		}
	}
	return map[string]any{"loginShell": login, "loginShellSource": loginSource, "argv": []string{shell, "-il"}, "shellSource": source, "environment": visible, "pathSource": "daemon launch environment, before interactive login scripts"}
}

func loginShell() string {
	if shell := identity.Getenv("SHELL"); shell != "" {
		return shell
	}
	return "/bin/sh"
}

// localeEnv returns a LANG entry to append when env carries no locale at all.
// A GUI-launched helper inherits launchd's environment, which has none, and
// locale-aware programs (pagers especially) then treat multibyte UTF-8 output
// as binary and mangle it into <E2><94><82>-style byte escapes (PE-2444).
func localeEnv(env []string) []string {
	for _, entry := range env {
		if strings.HasPrefix(entry, "LANG=") || strings.HasPrefix(entry, "LC_ALL=") {
			if entry != "LANG=" && entry != "LC_ALL=" {
				return nil
			}
		}
	}
	return []string{"LANG=en_US.UTF-8"}
}

// completeUTF8 joins the held-back tail with raw and returns the longest
// prefix that ends on a complete UTF-8 sequence, storing the remainder back
// into tail for the next read.
func completeUTF8(tail *[]byte, raw []byte) []byte {
	data := append(*tail, raw...)
	keep := len(data)
	for keep > 0 && keep > len(data)-utf8.UTFMax {
		r, size := utf8.DecodeLastRune(data[:keep])
		if r != utf8.RuneError || size > 1 {
			break
		}
		// The last byte is not a complete sequence; if it could be the start
		// or middle of one, hold it back. A plain invalid byte passes through.
		b := data[keep-1]
		if b < 0x80 {
			break
		}
		keep--
	}
	*tail = append([]byte(nil), data[keep:]...)
	return data[:keep]
}

// runeAlignedTrim widens trim so the buffer never restarts mid-sequence.
func runeAlignedTrim(buf []byte, trim int) int {
	for trim < len(buf) && buf[trim]&0xC0 == 0x80 {
		trim++
	}
	return trim
}
