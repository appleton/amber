package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
)

type claudeSession struct {
	driver  *claudeDriver
	id      string
	emit    map[string]bool
	ctx     context.Context
	stop    context.CancelFunc
	done    chan struct{}
	exitErr error
	stdin   io.WriteCloser
	writeMu sync.Mutex
	// Owned by the stream reader.
	windowModel string
	windowSize  int

	// Control requests and turns have independent lifetimes. Keep reading
	// the stream while waiting for an answer to an interactive request.
	configureMu sync.Mutex // serializes outgoing changes across control calls
	cfgMu       sync.Mutex // protects config, also updated by the stream reader
	config      claudeConfig
	mu          sync.Mutex
	replies     map[string]chan claudeReply
	calls       map[string]context.CancelFunc
	turn        *claudeTurn
	retired     bool
}

type claudeReply struct {
	Subtype  string
	ID       string `json:"request_id"`
	Error    string
	Response json.RawMessage
}

type claudeTurn struct {
	ctx    context.Context
	cancel context.CancelFunc
	result chan claudeResult
	stream claudeStream
	// Protected by the session mutex. A steer can join the active cycle or
	// start a new one. A result for an interrupted cycle can arrive
	// before Claude starts the queued command. Never wait for idle,
	// which the stream-json CLI need not emit.
	amberID          string
	started, settled bool
	steers           map[string]bool
}

type claudeResult struct {
	response any
	err      error
}

func (s *claudeSession) start(ctx context.Context, p claudeParams, resume bool) error {
	args := []string{"--print", "--verbose", "--input-format", "stream-json", "--output-format", "stream-json"}
	if p.Meta.Probe {
		args = append(args, "--safe-mode", "--no-session-persistence", "--strict-mcp-config",
			"--mcp-config", `{"mcpServers":{}}`, "--settings", `{"disableAllHooks":true}`)
	} else {
		// Enable switching to bypassPermissions only on explicit configuration.
		// The initial mode remains manual even when a profile specifies bypass.
		args = append(args, "--include-partial-messages", "--replay-user-messages",
			"--permission-prompt-tool", "stdio", "--permission-mode", "default", "--allow-dangerously-skip-permissions")
		if resume {
			args = append(args, "--resume", s.id)
		} else {
			args = append(args, "--session-id", s.id)
		}
	}
	for _, dir := range p.AdditionalDirectories {
		if !filepath.IsAbs(dir) {
			return acpsdk.NewInvalidParams("Claude additional directories must be absolute")
		}
		args = append(args, "--add-dir", dir)
	}
	initRequest := claudeJSON{"subtype": "initialize"}
	for key, value := range p.Meta.ClaudeCode.Options {
		switch key {
		case "promptSuggestions", "appendSystemPrompt":
			initRequest[key] = value
		default:
			return acpsdk.NewInvalidParams("unsupported Claude option " + key)
		}
	}
	if len(p.MCPServers) > 0 {
		path, err := claudeMCPFile(p.MCPServers)
		if err != nil {
			return err
		}
		defer os.Remove(path)
		args = append(args, "--mcp-config", path)
	}
	life, stop := context.WithCancel(s.driver.ctx)
	cmd := exec.CommandContext(life, s.driver.binary, args...)
	cmd.Dir = p.Cwd
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stop()
		return err
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		stop()
		stdout.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		stop()
		return fmt.Errorf("start Claude Code: %w", err)
	}
	s.ctx, s.stop, s.stdin, s.done = life, stop, stdin, make(chan struct{})
	s.replies = make(map[string]chan claudeReply)
	s.calls = make(map[string]context.CancelFunc)
	s.driver.work.Go(func() {
		defer close(s.done)
		defer func() {
			s.driver.mu.Lock()
			if s.driver.sessions[s.id] == s {
				delete(s.driver.sessions, s.id)
			}
			s.driver.mu.Unlock()
		}()
		// Descendants may hold pipes open after the CLI exits.
		defer context.AfterFunc(life, func() { stdout.Close(); stdin.Close() })()
		readErr := s.read(stdout)
		stop()
		stdin.Close()
		waitErr := cmd.Wait()
		switch {
		case readErr != nil:
			s.exitErr = readErr
		case waitErr != nil:
			s.exitErr = fmt.Errorf("native Claude Code exited: %w", waitErr)
		default:
			s.exitErr = errors.New("native Claude Code stream closed")
		}
	})
	var info claudeInit
	if err = s.control(ctx, initRequest, &info); err != nil {
		return err
	}
	s.cfgMu.Lock()
	s.config.discover(info)
	s.cfgMu.Unlock()
	if p.Meta.Probe {
		return nil
	}
	for _, item := range p.ConfigOptions {
		if _, err = s.configure(ctx, item.ConfigID, item.Value); err != nil {
			return err
		}
	}
	if len(info.Commands) > 0 {
		commands := []claudeJSON{}
		for _, cmd := range info.Commands {
			c := claudeJSON{"name": cmd.Name, "description": cmd.Description}
			if cmd.ArgumentHint != "" {
				c["input"] = claudeJSON{"hint": cmd.ArgumentHint}
			}
			commands = append(commands, c)
		}
		return s.update(claudeJSON{"sessionUpdate": "available_commands_update", "availableCommands": commands})
	}
	return nil
}

func (s *claudeSession) close() {
	// Give the CLI a chance to flush the transcript and stop its MCP servers.
	timer := time.AfterFunc(time.Second, s.stop)
	defer timer.Stop()
	s.stdin.Close()
	<-s.done
}

func (s *claudeSession) send(value any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := json.NewEncoder(s.stdin).Encode(value); err != nil {
		return fmt.Errorf("write Claude Code stream: %w", err)
	}
	return nil
}

func (s *claudeSession) control(ctx context.Context, request claudeJSON, result any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	const timeout = 30 * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	id := uuid.NewString()
	reply := make(chan claudeReply, 1)
	s.mu.Lock()
	s.replies[id] = reply
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.replies, id); s.mu.Unlock() }()
	// Keep startup and permission writes immediately cancellable. A caller
	// abandoning a model change must not kill an unrelated running prompt.
	tuning := request["subtype"] == "set_model" || request["subtype"] == "apply_flag_settings"
	var stopWatchdog func() bool
	if tuning {
		stopWatchdog = time.AfterFunc(timeout, s.stop).Stop
	} else {
		stopWatchdog = context.AfterFunc(ctx, s.stop)
	}
	err := s.send(claudeJSON{"type": "control_request", "request_id": id, "request": request})
	stopWatchdog()
	if err != nil {
		return err
	}
	select {
	case r := <-reply:
		if r.Subtype != "success" {
			return fmt.Errorf("native Claude %s: %s", request["subtype"], r.Error)
		}
		if result != nil && len(r.Response) > 0 {
			return json.Unmarshal(r.Response, result)
		}
		return nil
	case <-ctx.Done():
		// A late reply could mean the CLI applied the change. Let the
		// current turn finish, then resume with confirmed settings. Never
		// continue with an unknown permission mode.
		if tuning {
			s.retireAfterTurn()
		} else {
			s.stop()
		}
		return ctx.Err()
	case <-s.done:
		return s.exitErr
	}
}

func (s *claudeSession) retireAfterTurn() {
	s.mu.Lock()
	s.retired = true
	idle := s.turn == nil
	s.mu.Unlock()
	if idle {
		s.stop()
	}
}

func (s *claudeSession) prompt(ctx context.Context, blocks []claudeBlock, amberID string) (any, error) {
	content, err := claudeContent(blocks)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	// Signal a definite pre-write failure so Amber can resume once.
	// Never retry an ambiguous failure after handing a prompt to the CLI.
	if s.retired || s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, errSessionNotFound
	}
	if s.turn != nil {
		s.mu.Unlock()
		return nil, errors.New("native Claude session already has a running prompt")
	}
	turnCtx, cancel := context.WithCancel(ctx)
	t := &claudeTurn{amberID: amberID, ctx: turnCtx, cancel: cancel, result: make(chan claudeResult, 1), stream: claudeStream{session: s}}
	s.turn = t
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.turn = nil
		retired := s.retired
		s.mu.Unlock()
		cancel()
		if retired {
			s.close()
		}
	}()
	// Drain the interrupted result before accepting a new prompt. Bound
	// blocked writes and unresponsive processes even during cancellation.
	finished := make(chan struct{})
	defer close(finished)
	defer context.AfterFunc(turnCtx, func() {
		select {
		case <-time.After(3 * time.Second):
			s.stop()
		case <-finished:
		}
	})()
	if err = s.send(claudeJSON{"type": "user", "message": claudeJSON{"role": "user", "content": content}, "session_id": s.id, "parent_tool_use_id": nil}); err != nil {
		return nil, err
	}
	s.mu.Lock()
	t.started = true
	s.mu.Unlock()
	select {
	case r := <-t.result:
		if turnCtx.Err() == nil {
			return r.response, r.err
		}
	case <-s.done:
		if turnCtx.Err() == nil {
			select {
			case r := <-t.result:
				return r.response, r.err
			default:
				return nil, s.exitErr
			}
		}
	case <-turnCtx.Done():
		_ = s.send(claudeJSON{"type": "control_request", "request_id": uuid.NewString(), "request": claudeJSON{"subtype": "interrupt", "cancel_queued": true}})
		select {
		case <-t.result:
		case <-s.done:
		}
	}
	return claudeJSON{"stopReason": "cancelled"}, nil
}

func (s *claudeSession) cancelTurn() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turn != nil {
		s.turn.cancel()
	}
}

func (s *claudeSession) update(update claudeJSON) error {
	return s.driver.host.Notify("session/update", claudeJSON{"sessionId": s.id, "update": update})
}

func (s *claudeSession) read(stdout io.Reader) error {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(nil, 64<<20)
	for scanner.Scan() {
		if len(scanner.Bytes()) == 0 {
			continue
		}
		var msg claudeMessage
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			return fmt.Errorf("decode Claude Code stream: %w", err)
		}
		s.mu.Lock()
		turn := s.turn
		s.mu.Unlock()
		switch msg.Type {
		case "system":
			if msg.Subtype == "status" && msg.Parent == "" && msg.PermissionMode != "" {
				if err := s.observeMode(msg.PermissionMode); err != nil {
					return err
				}
			}
		case "control_response":
			s.mu.Lock()
			if ch := s.replies[msg.Response.ID]; ch != nil {
				select {
				case ch <- msg.Response:
				default:
				}
			}
			s.mu.Unlock()
		case "control_request":
			if err := s.interactive(turn, msg); err != nil {
				return err
			}
		case "control_cancel_request":
			s.mu.Lock()
			if cancel := s.calls[msg.RequestID]; cancel != nil {
				cancel()
			}
			s.mu.Unlock()
		case "prompt_suggestion", "active_goal":
			if s.emit[msg.Type] {
				if err := s.driver.host.Notify("_claude/sdkMessage", claudeJSON{"sessionId": s.id, "message": json.RawMessage(scanner.Text())}); err != nil {
					return err
				}
			}
		case "result":
			if turn == nil {
				if msg.StartupFailure == "gateway_signin_required" || msg.StartupFailure == "org_signin_ended" {
					return claudeAuthRequired()
				}
				if msg.StartupFailure != "" {
					return fmt.Errorf("native Claude Code startup failed: %s", msg.StartupFailure)
				}
				if msg.IsError {
					return fmt.Errorf("native Claude Code initialization failed: %s %v", msg.Subtype, msg.Errors)
				}
				continue
			}
			resp, err := turn.stream.finish(msg)
			s.mu.Lock()
			r := claudeResult{resp, err}
			if len(turn.steers) == 0 || turn.ctx.Err() != nil {
				turn.settleLocked(r)
			} else {
				// Do not carry a discarded cycle's stop reason into its successor.
				turn.stream = claudeStream{session: s}
			}
			s.mu.Unlock()
		default:
			if turn == nil {
				continue
			}
			s.mu.Lock()
			if msg.Type == "user" && turn.steers[msg.UUID] {
				delete(turn.steers, msg.UUID)
			}
			if msg.Type == "command_lifecycle" && msg.State == "started" {
				delete(turn.steers, msg.CommandUUID)
			}
			s.mu.Unlock()
			if err := turn.stream.handle(msg); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func (t *claudeTurn) settleLocked(r claudeResult) {
	if !t.settled {
		t.settled = true
		t.result <- r
	}
}

func (s *claudeSession) steer(ctx context.Context, blocks []claudeBlock, expected string) (any, error) {
	content, err := claudeContent(blocks)
	if err != nil {
		return nil, err
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	s.mu.Lock()
	t := s.turn
	if t == nil || t.settled || t.ctx.Err() != nil {
		s.mu.Unlock()
		return claudeJSON{"outcome": "promptRequired"}, nil
	}
	if !t.started || (expected != "" && t.amberID != expected) {
		s.mu.Unlock()
		return claudeJSON{"outcome": "failed"}, nil
	}
	id := uuid.NewString()
	priority := "now"
	if len(s.calls) > 0 {
		priority = "later"
	}
	if t.steers == nil {
		t.steers = map[string]bool{}
	}
	t.steers[id] = true
	s.mu.Unlock()
	defer context.AfterFunc(ctx, s.stop)()
	if err = s.send(claudeJSON{"type": "user", "uuid": id, "priority": priority, "session_id": s.id, "parent_tool_use_id": nil, "message": claudeJSON{"role": "user", "content": content}}); err != nil {
		s.stop()
		return nil, err
	}
	return claudeJSON{"outcome": "injected"}, nil
}
