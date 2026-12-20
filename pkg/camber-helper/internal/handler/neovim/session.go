package neovim

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/neovim/go-client/nvim"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const maxFileBytes = 5 << 20
const commandTimeout = 3 * time.Second

//go:embed session.lua
var bootstrap string

// Manager keeps sessions on the helper host, independent of transport
// connections. The unguessable session ID is the capability used to reattach.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*session
	done     bool
}

func NewManager() *Manager {
	return &Manager{sessions: make(map[string]*session)}
}

func Executable() (string, error) {
	return exec.LookPath("nvim")
}

func (m *Manager) Open(ctx context.Context, params methods.NeovimOpenParams) (methods.NeovimOpenOutput, error) {
	if err := validateFile(params.Path); err != nil {
		return methods.NeovimOpenOutput{}, err
	}
	binary, err := Executable()
	if err != nil {
		return methods.NeovimOpenOutput{}, errors.New("neovim is unavailable on the workspace host")
	}

	dir := filepath.Dir(params.Path)
	if params.Root != "" {
		if info, err := os.Stat(params.Root); err == nil && info.IsDir() {
			dir = params.Root
		}
	}
	procCtx, cancel := context.WithCancel(context.Background())
	stopStartup := context.AfterFunc(ctx, cancel)
	defer stopStartup()
	client, err := nvim.NewChildProcess(
		nvim.ChildProcessCommand(binary),
		nvim.ChildProcessContext(procCtx),
		nvim.ChildProcessDir(dir),
		nvim.ChildProcessArgs("--embed", "--headless", "-i", "NONE", "-n", "--", params.Path),
		nvim.ChildProcessServe(false),
		nvim.ChildProcessLogf(func(format string, args ...any) {
			slog.Debug("neovim editor RPC", "message", fmt.Sprintf(format, args...))
		}),
	)
	if err != nil {
		cancel()
		return methods.NeovimOpenOutput{}, err
	}

	s := &session{
		client: client, cancel: cancel, changed: make(chan struct{}),
		done: make(chan struct{}),
	}
	go func() {
		_ = client.Serve()
		s.finish(s.reap())
		close(s.done)
	}()
	if err := client.RegisterHandler("camber_editor_state", s.update); err != nil {
		s.close()
		return methods.NeovimOpenOutput{}, err
	}
	if err := client.RegisterHandler("camber_editor_exit", s.prepareExit); err != nil {
		s.close()
		return methods.NeovimOpenOutput{}, err
	}
	var state methods.NeovimSnapshot
	if err := client.ExecLua(bootstrap, &state, client.ChannelID(), params.Path, maxFileBytes, params.Line); err != nil {
		s.close()
		return methods.NeovimOpenOutput{}, fmt.Errorf("start Neovim editor: %w", err)
	}
	if !stopStartup() {
		s.close()
		return methods.NeovimOpenOutput{}, ctx.Err()
	}
	if state.Contents == nil {
		s.close()
		return methods.NeovimOpenOutput{}, errors.New("neovim did not open the requested file")
	}
	s.update(state)

	id := uuid.NewString()
	m.mu.Lock()
	if m.done {
		m.mu.Unlock()
		s.close()
		return methods.NeovimOpenOutput{}, errors.New("editor manager is closed")
	}
	m.sessions[id] = s
	m.mu.Unlock()
	go func() {
		<-s.done
		// Keep the final state available through in-flight requests and a remote reconnect.
		time.AfterFunc(5*time.Minute, func() { m.Close(id) })
	}()
	return methods.NeovimOpenOutput{ID: id, State: s.snapshot(0)}, nil
}

func (m *Manager) Watch(ctx context.Context, params methods.NeovimWatchParams) (*methods.NeovimSnapshot, error) {
	s, err := m.get(params.ID)
	if err != nil {
		return nil, err
	}
	// nvim_input acknowledges enqueueing keys. A regular (non-fast) Lua
	// request runs on the editor loop after queued input. Long polls can
	// continue to use the cached snapshot without another round trip.
	if params.Revision == 0 && !params.Reattach && !s.snapshot(0).Exited {
		syncCtx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		err = runRPC(syncCtx, func() error {
			return s.client.ExecLua("camber_editor_sync()", nil)
		})
		if err != nil && !s.snapshot(0).Exited {
			return nil, err
		}
	}
	s.mu.Lock()
	if s.state.Revision != params.Revision || s.state.Exited {
		state := s.stateFor(params.TextVersion)
		s.mu.Unlock()
		return &state, nil
	}
	changed := s.changed
	s.mu.Unlock()

	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	select {
	case <-changed:
		state := s.snapshot(params.TextVersion)
		return &state, nil
	case <-timer.C:
		return nil, nil
	case <-s.done:
		state := s.snapshot(params.TextVersion)
		return &state, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *Manager) Action(ctx context.Context, params methods.NeovimActionParams) error {
	s, err := m.get(params.ID)
	if err != nil {
		return err
	}
	s.actions.Lock()
	defer s.actions.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if s.snapshot(0).Exited {
		return errors.New("neovim has exited")
	}
	switch params.Action {
	case "input":
		if len(params.Text) > 8192 {
			return errors.New("neovim input is too long")
		}
		_, err = s.client.Input(params.Text)
		return err
	case "paste":
		return runRPC(ctx, func() error {
			ok, err := s.client.Paste(params.Text, true, -1)
			if err == nil && !ok {
				return errors.New("neovim cancelled the paste")
			}
			return err
		})
	case "cursor":
		if params.Cursor == nil || params.Cursor.Line < 1 || params.Cursor.Byte < 0 {
			return errors.New("invalid editor position")
		}
		return runRPC(ctx, func() error {
			return s.client.SetWindowCursor(0, [2]int{params.Cursor.Line, params.Cursor.Byte})
		})
	case "save", "undo", "redo":
		return s.command(ctx, params.Action)
	default:
		return errors.New("unknown editor action")
	}
}

func (m *Manager) Close(id string) {
	m.mu.Lock()
	s := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if s != nil {
		s.close()
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	m.done = true
	sessions := m.sessions
	m.sessions = nil
	m.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
}

type session struct {
	client  *nvim.Nvim
	cancel  context.CancelFunc
	done    chan struct{}
	reaped  sync.Once
	waitErr error

	actions   sync.Mutex
	mu        sync.Mutex
	state     methods.NeovimSnapshot
	exitState *methods.NeovimSnapshot
	changed   chan struct{}
}

func (s *session) close() {
	s.cancel()
	_ = s.reap()
}

func (s *session) reap() error {
	s.reaped.Do(func() {
		s.waitErr = s.client.Close()
		s.cancel()
	})
	return s.waitErr
}

func (s *session) prepareExit(state methods.NeovimSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.exitState = &state
}

func (s *session) finish(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.state
	state.Contents = nil
	if s.exitState != nil && s.exitState.Cursor.Line != 0 {
		state = *s.exitState
	}
	if err == nil && s.exitState != nil {
		state.Error = ""
	} else {
		state.Error = "Neovim exited unexpectedly."
	}
	state.Exited = true
	state.CommandLine = ""
	s.updateLocked(state)
}

func (s *session) command(ctx context.Context, action string) error {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	return runRPC(ctx, func() error {
		mode, err := s.client.Mode()
		if err != nil {
			return err
		}
		if mode.Blocking || strings.HasPrefix(mode.Mode, "c") {
			return errors.New("finish or cancel the current Neovim command first")
		}
		var message string
		if err := s.client.ExecLua("return camber_editor_command(...)", &message, action, deadline.UnixMilli()); err != nil {
			return err
		}
		if message != "" {
			return errors.New(message)
		}
		return nil
	})
}

func (s *session) update(state methods.NeovimSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Exited {
		return
	}
	s.updateLocked(state)
}

func (s *session) updateLocked(state methods.NeovimSnapshot) {
	if state.Error != "" && state.Cursor.Line == 0 {
		message := state.Error
		state = s.state
		state.Error = message
		state.Contents = nil
	}
	state.TextVersion = s.state.TextVersion
	if state.Contents == nil {
		state.Contents = s.state.Contents
	} else if len(*state.Contents) > maxFileBytes || !utf8.ValidString(*state.Contents) {
		if !state.Exited {
			state.Error = "The buffer exceeds Camber’s UTF-8 text file limit"
		}
		state.Contents = s.state.Contents
	} else {
		state.TextVersion++
	}
	state.Revision = s.state.Revision + 1
	s.state = state
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *session) snapshot(textVersion int) methods.NeovimSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateFor(textVersion)
}

func (s *session) stateFor(textVersion int) methods.NeovimSnapshot {
	state := s.state
	if state.TextVersion == textVersion {
		state.Contents = nil
	}
	return state
}

func (m *Manager) get(id string) (*session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[id]; s != nil {
		return s, nil
	}
	return nil, errors.New("neovim editor session is no longer available")
}

func runRPC(ctx context.Context, call func() error) error {
	done := make(chan error, 1)
	go func() { done <- call() }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func validateFile(path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("editor path must be absolute")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxFileBytes {
		return errors.New("neovim requires a regular text file of at most 5 MiB")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	contents, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return err
	}
	if len(contents) > maxFileBytes || !utf8.Valid(contents) || bytes.Contains(contents, []byte{0}) {
		return errors.New("neovim requires a UTF-8 text file of at most 5 MiB")
	}
	return nil
}
