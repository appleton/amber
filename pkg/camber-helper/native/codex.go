package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
)

// NewCodex uses the installed CLI's own profile and authentication.
func NewCodex(host Host, binary string) Driver {
	ctx, cancel := context.WithCancel(context.Background())
	return &codexDriver{host: host, binary: binary, ctx: ctx, cancel: cancel, sessions: make(map[string]*codexSession)}
}

type codexDriver struct {
	host     Host
	binary   string
	ctx      context.Context
	cancel   context.CancelFunc
	mu       sync.Mutex
	opening  sync.WaitGroup
	sessions map[string]*codexSession
}

type codexSession struct {
	host     Host
	rpc      codexRPC
	mu       sync.Mutex
	id       string
	config   codexConfig
	probe    bool
	active   *codexTurn
	requests map[string]context.CancelFunc
}

type codexParams struct {
	SessionID, Cwd, ConfigID, ModeID, ModelID, Action, Title, MethodID string
	ConfigOptions                                                      []struct {
		ConfigID string
		Value    any
	}
	Value                 any
	Meta                  codexObject `json:"_meta"`
	Prompt                []codexBlock
	McpServers            []codexServer
	AdditionalDirectories []string
}

const codexGoalControl = "_codex/session/goal_control"

func (d *codexDriver) Handle(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var p codexParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, acpsdk.NewInvalidParams(err.Error())
		}
	}
	d.mu.Lock()
	if d.ctx.Err() != nil {
		d.mu.Unlock()
		return nil, errors.New("native Codex driver closed")
	}
	s := d.sessions[p.SessionID]
	switch method {
	case "session/new", "session/resume", "session/load":
		if method != "session/new" && s != nil {
			select {
			case <-s.rpc.done:
			default:
				d.mu.Unlock()
				return nil, acpsdk.NewInvalidRequest("Codex thread already open")
			}
		}
		d.opening.Add(1)
	case "authenticate":
		d.opening.Add(1)
	case "session/close":
		delete(d.sessions, p.SessionID)
	}
	d.mu.Unlock()
	switch method {
	case "authenticate":
		defer d.opening.Done()
		if p.MethodID != "camber-codex-device" {
			return nil, acpsdk.NewInvalidParams("unknown Codex sign-in method")
		}
		// A previously opened app-server may cache the old credentials.
		// Read the account in a fresh process without opening a thread.
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		defer context.AfterFunc(d.ctx, cancel)()
		check := &codexSession{host: d.host, probe: true, requests: make(map[string]context.CancelFunc)}
		if err := check.start(d.binary, ""); err != nil {
			return nil, err
		}
		defer check.rpc.close()
		return codexObject{}, check.initialize(ctx)
	case "initialize":
		return codexObject{
			"protocolVersion": acpsdk.ProtocolVersionNumber,
			"agentInfo":       codexObject{"name": "amber-codex", "title": "Codex", "version": "1"},
			"_meta":           codexObject{"steering": codexObject{"supported": true}},
			"authMethods":     []codexObject{{"type": "terminal", "id": "camber-codex-device", "name": "Sign in with device code", "args": []string{"login", "--device-auth"}, "_meta": codexObject{"command": d.binary}}},
			"agentCapabilities": codexObject{
				"loadSession":         true,
				"_meta":               codexObject{"rename_session": true},
				"sessionCapabilities": codexObject{"resume": codexObject{}, "close": codexObject{}, "additionalDirectories": codexObject{}},
				"promptCapabilities":  codexObject{"image": true, "embeddedContext": true},
				"mcpCapabilities":     codexObject{"http": true},
			},
		}, nil
	case "session/new", "session/resume", "session/load":
		defer d.opening.Done()
		return d.open(ctx, p, method)
	case "session/close":
		if s != nil && !s.probe {
			s.rpc.close()
		}
		return codexObject{}, nil
	case "session/set_config_option", "session/set_mode", "session/set_model", "session/prompt", "session/cancel", "_session/steering", codexGoalControl, "_poolside/rename_session":
		if s == nil {
			return nil, acpsdk.NewInvalidParams("unknown Codex session")
		}
	default:
		return nil, acpsdk.NewMethodNotFound(method)
	}
	if method == "session/set_mode" || method == "session/set_config_option" || method == "session/set_model" {
		if method == "session/set_mode" {
			p.ConfigID, p.Value = "mode", p.ModeID
		}
		if method == "session/set_model" {
			p.ConfigID, p.Value = "model", p.ModelID
		}
		return s.configure(p.ConfigID, p.Value)
	}
	if s.probe {
		return nil, acpsdk.NewInvalidParams("configuration probe has no Codex thread")
	}
	switch method {
	case "session/cancel":
		return codexObject{}, s.interrupt(ctx)
	case "_session/steering":
		return s.steer(ctx, p)
	case codexGoalControl:
		return codexObject{}, s.goal(ctx, p.Action)
	case "_poolside/rename_session":
		return codexObject{}, s.rpc.call(ctx, "thread/name/set", codexObject{"threadId": s.id, "name": p.Title}, nil)
	default:
		return s.prompt(ctx, p)
	}
}

func (d *codexDriver) Close() {
	d.mu.Lock()
	d.cancel()
	sessions := d.sessions
	d.sessions = nil
	d.mu.Unlock()
	var wg sync.WaitGroup
	for _, s := range sessions {
		if !s.probe {
			wg.Go(s.rpc.close)
		}
	}
	d.opening.Wait()
	wg.Wait()
}

func (d *codexDriver) open(ctx context.Context, p codexParams, operation string) (any, error) {
	resume := operation != "session/new"
	if !filepath.IsAbs(d.binary) {
		return nil, errors.New("native Codex CLI path must be absolute")
	}
	if resume && p.SessionID == "" {
		return nil, acpsdk.NewInvalidParams("missing sessionId")
	}
	probe := p.Meta["camber/configProbe"] == true
	if probe && resume {
		return nil, acpsdk.NewInvalidParams("cannot resume a config probe")
	}
	params := codexObject{}
	if p.Cwd != "" {
		params["cwd"] = p.Cwd
	}
	if !probe && len(p.AdditionalDirectories) > 0 {
		roots := append([]string{p.Cwd}, p.AdditionalDirectories...)
		for _, path := range roots {
			if !filepath.IsAbs(path) {
				return nil, acpsdk.NewInvalidParams("Codex workspace roots must be absolute")
			}
		}
		params["runtimeWorkspaceRoots"] = roots
	}
	if !probe && len(p.McpServers) > 0 {
		mcp, err := codexMCP(p.McpServers)
		if err != nil {
			return nil, err
		}
		params["config"] = codexObject{"mcp_servers": mcp}
	}
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(d.ctx, cancel)
	defer stop()
	defer cancel()
	s := &codexSession{host: d.host, probe: probe, requests: make(map[string]context.CancelFunc)}
	if err := s.start(d.binary, p.Cwd); err != nil {
		return nil, fmt.Errorf("start Codex: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			s.rpc.close()
		}
	}()
	if err := s.initialize(ctx); err != nil {
		return nil, err
	}
	if err := s.config.loadModels(ctx, &s.rpc); err != nil {
		return nil, err
	}
	var id, title string
	if probe {
		// Even ephemeral threads may start MCP servers and run SessionStart hooks.
		if err := s.config.readProfile(ctx, &s.rpc, params); err != nil {
			return nil, err
		}
		id = "codex-probe-" + uuid.NewString()
	} else {
		method := "thread/start"
		if resume {
			method = "thread/resume"
			params["threadId"] = p.SessionID
			params["excludeTurns"] = true
		}
		var result codexThread
		if err := s.rpc.call(ctx, method, params, &result); err != nil {
			return nil, err
		}
		id = result.Thread.ID
		if id == "" || resume && id != p.SessionID {
			return nil, errors.New("native Codex returned an invalid thread ID")
		}
		s.config.restore(result)
		title = result.Thread.Name
	}
	s.config.normalize()
	for _, opt := range p.ConfigOptions {
		if err := s.config.set(opt.ConfigID, opt.Value); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	s.id = id
	s.mu.Unlock()
	if operation == "session/load" {
		if err := s.replay(ctx); err != nil {
			return nil, err
		}
	}
	if resume && title != "" {
		if err := s.notify(codexObject{"sessionUpdate": "session_info_update", "title": title}); err != nil {
			return nil, err
		}
	}
	response := s.config.snapshot()
	if !resume {
		response["sessionId"] = id
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.ctx.Err(); err != nil {
		return nil, err
	}
	if old := d.sessions[id]; old != nil {
		select {
		case <-old.rpc.done:
		default:
			return nil, errors.New("native Codex thread already open")
		}
	}
	d.sessions[id] = s
	keep = !probe
	return response, nil
}

func (s *codexSession) initialize(ctx context.Context) error {
	params := codexObject{"clientInfo": codexObject{"name": "amber-codex", "title": "Amber", "version": "1"}, "capabilities": codexObject{"experimentalApi": true, "requestAttestation": false}}
	if err := s.rpc.call(ctx, "initialize", params, nil); err != nil {
		return err
	}
	if err := s.rpc.send(codexObject{"method": "initialized", "params": codexObject{}}); err != nil {
		return err
	}
	var auth struct {
		Account            *struct{}
		RequiresOpenaiAuth *bool
	}
	if err := s.rpc.call(ctx, "account/read", codexObject{"refreshToken": false}, &auth); err != nil {
		return err
	}
	if auth.Account == nil && (auth.RequiresOpenaiAuth == nil || *auth.RequiresOpenaiAuth) {
		return acpsdk.NewAuthRequired(nil)
	}
	return nil
}

type codexServer struct {
	Name, Type, Command, URL string
	Args                     []string
	Env, Headers             []struct{ Name, Value string }
}

func codexMCP(servers []codexServer) (codexObject, error) {
	result := codexObject{}
	for _, v := range servers {
		if v.Name == "" || result[v.Name] != nil {
			return nil, acpsdk.NewInvalidParams("missing or duplicate MCP server name")
		}
		switch v.Type {
		case "", "stdio":
			if v.Command == "" {
				return nil, acpsdk.NewInvalidParams("missing MCP command")
			}
			env := map[string]string{}
			for _, e := range v.Env {
				env[e.Name] = e.Value
			}
			result[v.Name] = codexObject{"command": v.Command, "args": append([]string{}, v.Args...), "env": env}
		case "http":
			if v.URL == "" {
				return nil, acpsdk.NewInvalidParams("missing MCP URL")
			}
			headers := map[string]string{}
			for _, h := range v.Headers {
				headers[h.Name] = h.Value
			}
			result[v.Name] = codexObject{"url": v.URL, "http_headers": headers}
		default:
			return nil, acpsdk.NewInvalidParams("unsupported Codex MCP transport: " + v.Type)
		}
	}
	return result, nil
}
