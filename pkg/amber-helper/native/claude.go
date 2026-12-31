package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"

	"github.com/appleton/amber/pkg/common/identity"
)

// NewClaude runs the installed Claude Code CLI with its normal environment
// and profile. Each live session owns a bidirectional stream-json process.
func NewClaude(host Host, binary string) Driver {
	ctx, cancel := context.WithCancel(context.Background())
	return &claudeDriver{host: host, binary: binary, ctx: ctx, cancel: cancel, sessions: make(map[string]*claudeSession)}
}

type claudeJSON = map[string]any

type claudeDriver struct {
	host     Host
	binary   string
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	sessions map[string]*claudeSession
	work     sync.WaitGroup
}

type claudeParams struct {
	SessionID, Cwd, ConfigID, ModeID, ModelID, MethodID string
	Value                                               any
	AdditionalDirectories                               []string
	MCPServers                                          []claudeMCP
	Prompt                                              []claudeBlock
	ConfigOptions                                       []struct {
		ConfigID string
		Value    any
	}
	Meta struct {
		Probe          bool   `json:"amber/configProbe"`
		TurnID         string `json:"amber/turnId"`
		ExpectedTurnID string `json:"amber/expectedTurnId"`
		ClaudeCode     struct {
			Options            claudeJSON
			EmitRawSDKMessages []struct{ Type string }
		}
	} `json:"_meta"`
}

func (d *claudeDriver) Close() {
	d.mu.Lock()
	d.cancel()
	d.mu.Unlock()
	d.work.Wait()
}

func (d *claudeDriver) Handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	method = identity.Method(method)
	raw = identity.JSON(raw)
	d.mu.Lock()
	if d.ctx.Err() != nil {
		d.mu.Unlock()
		return nil, errors.New("native Claude driver closed")
	}
	d.work.Add(1)
	d.mu.Unlock()
	defer d.work.Done()
	if method == "initialize" {
		return claudeJSON{
			"protocolVersion": 1,
			"_meta":           claudeJSON{"steering": claudeJSON{"supported": true}},
			"agentInfo":       claudeJSON{"name": "amber-claude", "title": "Claude Code", "version": "1"},
			"authMethods":     []claudeJSON{{"type": "terminal", "id": "amber-claude-account", "name": "Sign in to Claude", "args": []string{"auth", "login"}, "_meta": claudeJSON{"command": d.binary}}},
			"agentCapabilities": claudeJSON{
				"loadSession":         true,
				"promptCapabilities":  claudeJSON{"image": true, "embeddedContext": true},
				"mcpCapabilities":     claudeJSON{"http": true, "sse": true},
				"sessionCapabilities": claudeJSON{"resume": claudeJSON{}, "close": claudeJSON{}, "additionalDirectories": claudeJSON{}},
			},
		}, nil
	}
	var p claudeParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, acpsdk.NewInvalidParams(err.Error())
	}
	switch method {
	case "authenticate":
		if p.MethodID != "amber-claude-account" {
			return nil, acpsdk.NewInvalidParams("unknown Claude sign-in method")
		}
		return claudeJSON{}, d.checkAuth(ctx, "")
	case "session/new", "session/resume", "session/load":
		return d.open(ctx, p, method)
	case "_session/steering", "session/close", "session/cancel", "session/prompt", "session/set_config_option", "session/set_mode", "session/set_model":
	default:
		return nil, acpsdk.NewMethodNotFound(method)
	}
	d.mu.Lock()
	s, exists := d.sessions[p.SessionID]
	if exists && s == nil {
		d.mu.Unlock()
		return nil, errors.New("native Claude session is initializing")
	}
	if method == "session/close" {
		delete(d.sessions, p.SessionID)
	}
	d.mu.Unlock()
	if method == "session/close" {
		if s != nil {
			s.close()
		}
		return claudeJSON{}, nil
	}
	if s == nil {
		return nil, errSessionNotFound
	}
	switch method {
	case "session/cancel":
		s.cancelTurn()
		return claudeJSON{}, nil
	case "_session/steering":
		return s.steer(ctx, p.Prompt, p.Meta.ExpectedTurnID)
	case "session/prompt":
		return s.prompt(ctx, p.Prompt, p.Meta.TurnID)
	case "session/set_mode":
		p.ConfigID, p.Value = "mode", p.ModeID
	case "session/set_model":
		p.ConfigID, p.Value = "model", p.ModelID
	}
	return s.configure(ctx, p.ConfigID, p.Value)
}

func (d *claudeDriver) open(ctx context.Context, p claudeParams, method string) (any, error) {
	resume := method != "session/new"
	if !filepath.IsAbs(d.binary) {
		return nil, errors.New("native Claude executable path must be absolute")
	}
	if resume {
		if _, err := uuid.Parse(p.SessionID); err != nil || len(p.SessionID) != 36 || p.Meta.Probe {
			return nil, acpsdk.NewInvalidParams("expected native Claude session UUID")
		}
	} else {
		p.SessionID = uuid.NewString()
	}
	if err := d.checkAuth(ctx, p.Cwd); err != nil {
		return nil, err
	}
	s := &claudeSession{driver: d, id: p.SessionID, emit: map[string]bool{}, config: newClaudeConfig()}
	if p.Meta.Probe {
		// Ask the installed CLI for account-specific models without loading
		// workspace hooks, attaching connectors, or opening a transcript.
		probe := claudeParams{Cwd: p.Cwd}
		probe.Meta.Probe = true
		err := s.start(ctx, probe, false)
		if s.stop != nil {
			s.close()
		}
		if err != nil {
			return nil, fmt.Errorf("native Claude model discovery: %w", err)
		}
		return s.configResponse(), nil
	}
	for _, m := range p.Meta.ClaudeCode.EmitRawSDKMessages {
		switch m.Type {
		case "prompt_suggestion", "active_goal":
			s.emit[m.Type] = true
		default:
			return nil, acpsdk.NewInvalidParams("unsupported Claude SDK message " + m.Type)
		}
	}
	d.mu.Lock()
	// A connector refresh must restart the idle CLI with the new MCP
	// arguments. A prompt holding an old pointer may not start after this.
	old, exists := d.sessions[s.id]
	if exists {
		if old == nil || !resume {
			d.mu.Unlock()
			return nil, errors.New("native Claude session already opening")
		}
		old.mu.Lock()
		if old.turn != nil {
			old.mu.Unlock()
			d.mu.Unlock()
			return nil, acpsdk.NewInvalidRequest("Claude turn is still running")
		}
		old.retired = true
		old.mu.Unlock()
	}
	d.sessions[s.id] = nil
	d.mu.Unlock()
	if old != nil {
		old.close()
	}
	err := s.start(ctx, p, resume)
	if err == nil && method == "session/load" {
		err = s.replay(ctx)
	}
	d.mu.Lock()
	response := s.configResponse()
	if resume {
		delete(response, "sessionId")
	}
	if d.ctx.Err() != nil {
		err = context.Canceled
	} else if err == nil && s.ctx.Err() != nil {
		err = errors.New("native Claude session exited during startup")
	}
	if err != nil {
		delete(d.sessions, s.id)
	} else {
		d.sessions[s.id] = s
	}
	d.mu.Unlock()
	if err != nil {
		if s.stop != nil {
			s.close()
		}
		return nil, err
	}
	return response, nil
}

func (d *claudeDriver) checkAuth(ctx context.Context, cwd string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	defer context.AfterFunc(d.ctx, cancel)()
	cmd := exec.CommandContext(ctx, d.binary, "auth", "status")
	cmd.Dir = cwd
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var status struct {
		LoggedIn    *bool
		APIProvider string
	}
	// A logged-out first-party profile exits nonzero with a valid document.
	if json.Unmarshal(out, &status) != nil || status.LoggedIn == nil {
		if err != nil {
			return fmt.Errorf("native Claude auth status: %w", err)
		}
		return errors.New("native Claude auth status did not report loggedIn")
	}
	if !*status.LoggedIn && (status.APIProvider == "" || status.APIProvider == "firstParty") {
		return claudeAuthRequired()
	}
	return nil
}

func claudeAuthRequired() error {
	return acpsdk.NewAuthRequired(map[string]string{"message": "Log in to Claude to start a session."})
}
