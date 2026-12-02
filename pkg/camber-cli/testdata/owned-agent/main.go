// owned-agent is a deterministic ACP process for helper and desktop tests.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type object = map[string]any

// Call contains only synthetic identity and request metadata. Prompt content,
// client metadata and permission answers are never written to the counter.
type Call struct {
	Method    string `json:"method"`
	SessionID string `json:"sessionId,omitempty"`
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		SessionID string            `json:"sessionId"`
		Cwd       string            `json:"cwd"`
		Meta      map[string]any    `json:"_meta"`
		ConfigID  string            `json:"configId"`
		Value     string            `json:"value"`
		Prompt    []json.RawMessage `json:"prompt"`
	} `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
}

type session struct {
	ReadOnly bool     `json:"readOnly,omitempty"`
	Cwd      string   `json:"cwd"`
	Updates  []object `json:"updates"`
	filename string   // original fixture file for a pre-seeded legacy ID
}

type turn struct {
	cancel   context.CancelFunc
	approval chan request
}

type fixture struct {
	counter      *os.File
	history      string
	gates        string
	earlyNew     bool
	authProgress bool
	claude       bool
	scenario     *scenario
	output       *json.Encoder
	outputMu     sync.Mutex
	mu           sync.Mutex
	next         int
	sessions     map[string]*session
	active       map[string]*turn
	replies      map[string]chan request
	workers      sync.WaitGroup
}

func main() {
	counterPath := flag.String("counter", "", "Append-only JSONL request counter (required)")
	history := flag.String("history-dir", "", "Persist transcript and session IDs in this directory")
	gates := flag.String("gate-dir", "", "Directory holding optional file barriers")
	earlyNew := flag.Bool("early-new", false, "Emit a session update before the session/new reply")
	script := flag.String("scenario", "", "Run an opt-in strict parity case")
	flag.Parse()
	if err := run(*counterPath, *history, *gates, *earlyNew, *script); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(counterPath, history, gates string, earlyNew bool, script string) error {
	if counterPath == "" {
		return errors.New("--counter is required")
	}
	f := &fixture{
		history: history, gates: gates, earlyNew: earlyNew,
		output: json.NewEncoder(os.Stdout), sessions: make(map[string]*session),
		active: make(map[string]*turn), replies: make(map[string]chan request),
	}
	if gates != "" {
		_, err := os.Stat(filepath.Join(gates, "auth-progress.enabled"))
		f.authProgress = err == nil
		_, err = os.Stat(filepath.Join(gates, "claude.enabled"))
		f.claude = err == nil
	}
	if history != "" {
		if err := f.loadHistory(); err != nil {
			return err
		}
	}
	counter, err := os.OpenFile(counterPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer counter.Close()
	f.counter = counter
	if script != "" {
		f.scenario, err = loadScenario(script, counterPath)
		if err != nil {
			return err
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		f.workers.Wait()
	}()
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		var req request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			return err
		}
		if req.Method == "" {
			f.mu.Lock()
			if pending := f.replies[string(req.ID)]; pending != nil {
				delete(f.replies, string(req.ID))
				pending <- req
			}
			f.mu.Unlock()
			continue
		}
		if err := json.NewEncoder(counter).Encode(Call{req.Method, req.Params.SessionID}); err != nil {
			return err
		}
		if err := counter.Sync(); err != nil {
			return err
		}
		if f.scenario != nil {
			if err := f.dispatchScenario(ctx, req, scanner.Bytes()); err != nil {
				return err
			}
		} else {
			f.handle(ctx, req)
		}
	}
	return scanner.Err()
}

func (f *fixture) handle(ctx context.Context, req request) {
	id := req.Params.SessionID
	switch req.Method {
	case "initialize":
		auth := []any{}
		if f.authProgress {
			auth = append(auth, object{"type": "agent", "id": "fixture-login", "name": "Fixture login"})
		}
		name := "owned-parity"
		sessionCaps := object{"list": object{}}
		if f.claude {
			name = "@agentclientprotocol/claude-agent-acp"
			sessionCaps["close"] = object{}
		}
		f.reply(req, object{
			"protocolVersion": 1,
			"agentInfo":       object{"name": name, "title": "Owned Parity Fixture", "version": "1"},
			"agentCapabilities": object{
				"loadSession":         f.history != "",
				"promptCapabilities":  object{"embeddedContext": f.configFixture()},
				"_meta":               object{"camber/mcp_settings": f.configFixture()},
				"sessionCapabilities": sessionCaps,
			},
			"authMethods": auth,
		})
	case "authenticate":
		if !f.authProgress {
			f.fail(req, -32601, "unsupported fixture method: "+req.Method)
			return
		}
		f.workers.Go(func() {
			f.write(object{"method": "authenticate/update", "params": object{"message": "scoped fixture login"}})
			if err := f.barrier(ctx, "authenticate"); err == nil {
				f.reply(req, object{})
			}
		})
	case "_poolside/mcp/settings", "_poolside/mcp/set_server_disabled":
		f.mu.Lock()
		known := f.sessions[id] != nil
		f.mu.Unlock()
		if !f.configFixture() || !known {
			f.fail(req, -32602, "MCP settings need an open fixture session")
			return
		}
		if req.Method == "_poolside/mcp/settings" {
			f.reply(req, object{"mcpServers": []object{}, "allowCustomMCPServers": true, "hasLocalMCPServers": true, "localMCPServerNames": []string{"fixture"}})
		} else {
			f.reply(req, object{})
		}
	case "session/set_config_option":
		if f.configFixture() {
			f.reply(req, object{"configOptions": fixtureOptions(req.Params.ConfigID, req.Params.Value)})
			return
		}
		f.fail(req, -32601, "unsupported fixture method")
	case "session/close":
		f.mu.Lock()
		delete(f.sessions, id)
		f.mu.Unlock()
		f.reply(req, object{})
	case "session/new", "session/load":
		f.workers.Go(func() { f.open(ctx, req) })
	case "session/list":
		f.mu.Lock()
		defer f.mu.Unlock()
		sessions := make([]object, 0, len(f.sessions))
		for n := 1; n <= f.next; n++ {
			sid := fmt.Sprintf("session-%d", n)
			if s := f.sessions[sid]; s != nil && (req.Params.Cwd == "" || s.Cwd == req.Params.Cwd) {
				row := object{"sessionId": sid, "cwd": s.Cwd}
				if s.ReadOnly {
					row["_meta"] = object{"camber/read_only": true}
				}
				sessions = append(sessions, row)
			}
		}
		f.reply(req, object{"sessions": sessions})
	case "session/prompt":
		f.mu.Lock()
		if f.sessions[id] == nil || f.active[id] != nil {
			f.mu.Unlock()
			f.fail(req, -32602, "unknown session or prompt already active")
			return
		}
		promptCtx, cancel := context.WithCancel(ctx)
		t := &turn{cancel: cancel, approval: make(chan request, 1)}
		f.active[id] = t
		f.mu.Unlock()
		f.workers.Go(func() {
			defer cancel()
			err := f.prompt(promptCtx, id, req.Params.Prompt, t)
			f.mu.Lock()
			defer f.mu.Unlock()
			delete(f.active, id)
			switch {
			case promptCtx.Err() != nil:
				f.reply(req, object{"stopReason": "cancelled"})
			case err != nil:
				f.fail(req, -32603, err.Error())
			default:
				f.reply(req, object{"stopReason": "end_turn"})
			}
		})
	case "session/cancel":
		f.mu.Lock()
		if t := f.active[id]; t != nil {
			t.cancel()
		}
		f.mu.Unlock()
		f.reply(req, object{})
	case "_session/steering":
		f.mu.Lock()
		t := f.active[id]
		f.mu.Unlock()
		if t == nil {
			f.reply(req, object{"outcome": "promptRequired"})
			return
		}
		f.workers.Go(func() {
			if err := f.barrier(ctx, "steer-outcome"); err != nil {
				return
			}
			f.reply(req, object{"outcome": "injected"})
		})
	default:
		f.fail(req, -32601, "unsupported fixture method: "+req.Method)
	}
}

func (f *fixture) open(ctx context.Context, req request) {
	if req.Method == "session/new" {
		if f.configFixture() && filepath.Base(req.Params.Cwd) == "command-project" {
			code, _ := req.Params.Meta["claudeCode"].(map[string]any)
			options, _ := code["options"].(map[string]any)
			instructions, _ := options["appendSystemPrompt"].(string)
			if !strings.Contains(instructions, "Camber Assistant version: ") || !strings.Contains(instructions, "<project-instructions>\nFixture project instructions\n</project-instructions>") || req.Params.Meta["useHostContext"] != nil {
				f.fail(req, -32602, "missing helper-derived command context")
				return
			}
		}
		f.mu.Lock()
		f.next++
		id := fmt.Sprintf("session-%d", f.next)
		f.sessions[id] = &session{Cwd: req.Params.Cwd}
		err := f.saveLocked(id)
		f.mu.Unlock()
		if err != nil {
			f.fail(req, -32603, err.Error())
			return
		}
		if f.earlyNew {
			f.update(id, chunk("agent_message_chunk", "Fixture before new reply.", "early-new"))
		}
		if f.barrier(ctx, "new-reply") == nil {
			out := object{"sessionId": id}
			if f.configFixture() {
				out["configOptions"] = fixtureOptions("", "")
			}
			f.reply(req, out)
		}
		return
	}

	id := req.Params.SessionID
	f.mu.Lock()
	s := f.sessions[id]
	var updates []object
	if s != nil {
		updates = append(updates, s.Updates...)
	}
	f.mu.Unlock()
	if f.history == "" || s == nil {
		f.fail(req, -32602, "fixture history unavailable")
		return
	}
	for i, update := range updates {
		f.update(id, update)
		if f.gates != "" {
			if _, err := os.Stat(filepath.Join(f.gates, "load-auth.required")); err == nil {
				f.fail(req, -32000, "Authentication required")
				return
			}
		}
		if i == 0 && f.barrier(ctx, "load-replay") != nil {
			return
		}
	}
	f.reply(req, object{})
}

func (f *fixture) prompt(ctx context.Context, id string, blocks []json.RawMessage, t *turn) error {
	if err := f.barrier(ctx, "prompt-received"); err != nil {
		return err
	}
	messageID := fmt.Sprintf("fixture-user-%d", f.transcriptLength(id))
	scenario := "fixture hello"
	for _, block := range blocks {
		var content struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(block, &content); err != nil {
			return err
		}
		if content.Type == "text" && (content.Text == "fixture approval" || content.Text == "fixture long approval") {
			scenario = content.Text
		}
	}
	// Replay synthetic test input only. The client may add private context to
	// the actual prompt, even when the visible composer contains fixture text.
	if f.history != "" {
		if err := f.record(id, chunk("user_message_chunk", scenario, messageID), false); err != nil {
			return err
		}
	}

	replyID := "reply-" + messageID
	if err := f.record(id, chunk("agent_message_chunk", "Fixture first.", replyID), true); err != nil {
		return err
	}
	if err := f.barrier(ctx, "first-delta"); err != nil {
		return err
	}
	if scenario == "fixture long approval" {
		for i := 1; i <= 130; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := f.record(id, chunk("agent_message_chunk", fmt.Sprintf(" %03d", i), replyID), true); err != nil {
				return err
			}
		}
	}
	if scenario != "fixture hello" {
		tool := object{"toolCallId": "fixture-tool", "title": "Fixture permission", "kind": "other", "status": "pending"}
		if err := f.record(id, object{
			"sessionUpdate": "tool_call", "toolCallId": tool["toolCallId"],
			"title": tool["title"], "kind": tool["kind"], "status": tool["status"],
		}, true); err != nil {
			return err
		}
		if err := f.permission(ctx, id, replyID, tool, t.approval); err != nil {
			return err
		}
		if err := f.record(id, object{
			"sessionUpdate": "tool_call_update", "toolCallId": tool["toolCallId"], "status": "completed",
		}, true); err != nil {
			return err
		}
	}
	if err := f.record(id, chunk("agent_message_chunk", " Fixture final.", replyID), true); err != nil {
		return err
	}
	return f.barrier(ctx, "terminal-reply")
}

func (f *fixture) permission(ctx context.Context, id, replyID string, tool object, response chan request) error {
	requestID, err := json.Marshal(id + ":" + replyID + ":permission")
	if err != nil {
		return err
	}
	key := string(requestID)
	f.mu.Lock()
	f.replies[key] = response
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		delete(f.replies, key)
		f.mu.Unlock()
	}()
	f.write(object{"method": "session/request_permission", "id": json.RawMessage(requestID), "params": object{
		"sessionId": id, "toolCall": tool, "options": []object{
			{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
			{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
		},
	}})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case result := <-response:
		if len(result.Error) > 0 {
			return errors.New("fixture permission request failed")
		}
		var selection struct {
			Outcome struct {
				Outcome  string `json:"outcome"`
				OptionID string `json:"optionId"`
			} `json:"outcome"`
		}
		if err := json.Unmarshal(result.Result, &selection); err != nil {
			return err
		}
		if selection.Outcome.Outcome == "cancelled" {
			// The client can close the card while processing session/cancel.
			// Keep the prompt active until the cancel notification arrives.
			<-ctx.Done()
			return ctx.Err()
		}
		if selection.Outcome.Outcome != "selected" {
			return errors.New("invalid fixture permission outcome")
		}
		return f.record(id, chunk("agent_message_chunk", " Permission "+selection.Outcome.OptionID+".", replyID), true)
	}
}

func (f *fixture) transcriptLength(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sessions[id].Updates)
}

func (f *fixture) record(id string, update object, live bool) error {
	f.mu.Lock()
	s := f.sessions[id]
	s.Updates = append(s.Updates, update)
	err := f.saveLocked(id)
	f.mu.Unlock()
	if err == nil && live {
		f.update(id, update)
	}
	return err
}

func chunk(kind, text, messageID string) object {
	return object{
		"sessionUpdate": kind, "content": object{"type": "text", "text": text},
		"messageId": messageID, "_meta": object{"fixture": object{"original": true}},
	}
}

func (f *fixture) update(id string, update object) {
	f.write(object{"method": "session/update", "params": object{"sessionId": id, "update": update}})
}

func (f *fixture) reply(req request, result object) {
	if len(req.ID) != 0 {
		f.write(object{"id": req.ID, "result": result})
	}
}

func (f *fixture) fail(req request, code int, message string) {
	if len(req.ID) != 0 {
		f.write(object{"id": req.ID, "error": object{"code": code, "message": message}})
	}
}

func (f *fixture) write(message object) {
	message["jsonrpc"] = "2.0"
	f.outputMu.Lock()
	defer f.outputMu.Unlock()
	// A closed stdout means the client is gone. The stdin loop exits on EOF.
	_ = f.output.Encode(message)
}

func (f *fixture) barrier(ctx context.Context, name string) error {
	if f.gates == "" {
		return nil
	}
	hold := filepath.Join(f.gates, name+".hold")
	if _, err := os.Stat(hold); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(f.gates, name+".reached"), nil, 0o600); err != nil {
		return err
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(hold); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (f *fixture) loadHistory() error {
	if err := os.MkdirAll(f.history, 0o700); err != nil {
		return err
	}
	files, err := os.ReadDir(f.history)
	if err != nil {
		return err
	}
	for _, file := range files {
		var n int
		id := strings.TrimSuffix(file.Name(), ".json")
		if _, err := fmt.Sscanf(id, "session-%d", &n); err != nil || n < 1 || file.Name() != fmt.Sprintf("session-%d.json", n) {
			if !strings.HasSuffix(file.Name(), ".session.json") {
				continue
			}
			id = strings.TrimSuffix(file.Name(), ".session.json")
		}
		data, err := os.ReadFile(filepath.Join(f.history, file.Name()))
		if err != nil {
			return err
		}
		var s session
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		s.filename = file.Name()
		f.sessions[id] = &s
		f.next = max(f.next, n)
	}
	return nil
}

func (f *fixture) saveLocked(id string) error {
	if f.history == "" {
		return nil
	}
	file, err := os.CreateTemp(f.history, ".history-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(f.sessions[id])
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	name := f.sessions[id].filename
	if name == "" {
		name = id + ".json"
	}
	return os.Rename(file.Name(), filepath.Join(f.history, name))
}

func (f *fixture) configFixture() bool {
	if f.gates == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(f.gates, "config.enabled"))
	return err == nil
}

func fixtureOptions(id, value string) []object {
	model, mode := "small", "ask"
	if id == "model" {
		model = value
	} else if id == "mode" {
		mode = value
	}
	options := []object{
		{"id": "model", "type": "select", "category": "model", "name": "Model", "currentValue": model, "options": []object{{"value": "small", "name": "Small"}, {"value": "large", "name": "Large"}}},
		{"id": "mode", "type": "select", "category": "mode", "name": "Mode", "currentValue": mode, "options": []object{{"value": "ask", "name": "Ask"}, {"value": "bypassPermissions", "name": "Bypass permissions"}}},
	}
	if model == "small" {
		options = append(options, object{"id": "smallOnly", "name": "Small model option", "type": "boolean", "currentValue": false})
	}
	return options
}
