package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/amber/pkg/common/identity"
)

func TestClaudeProbe(t *testing.T) {
	d, h, dir := claudeFixture(t)
	var info acpsdk.InitializeResponse
	claudeHandle(t, d, "initialize", claudeJSON{}, &info)
	require.NotNil(t, info.AgentInfo)
	assert.Equal(t, "amber-claude", info.AgentInfo.Name)
	require.Len(t, info.AuthMethods, 1)
	require.NotNil(t, info.AuthMethods[0].Terminal)
	assert.Equal(t, d.(*claudeDriver).binary, info.AuthMethods[0].Terminal.Meta["command"])
	assert.True(t, info.AgentCapabilities.PromptCapabilities.EmbeddedContext)
	assert.NotNil(t, info.AgentCapabilities.SessionCapabilities.Resume)
	assert.NotNil(t, info.AgentCapabilities.SessionCapabilities.Close)
	params := claudeJSON{"cwd": dir, "_meta": claudeJSON{"amber/configProbe": true}, "mcpServers": []claudeJSON{{"name": "never", "command": "unused"}}}
	var result acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", params, &result)
	assert.NotEmpty(t, result.ConfigOptions)
	claudeHandle(t, d, "session/close", claudeJSON{"sessionId": result.SessionId}, nil)
	t.Chdir(dir)
	login := claudeJSON{"methodId": "amber-claude-account"}
	claudeHandle(t, d, "authenticate", login, nil)
	t.Setenv("AMBER_FAKE_AUTH", `{"loggedIn":false,"apiProvider":"firstParty"}`)
	raw, err := json.Marshal(params)
	require.NoError(t, err)
	_, err = d.Handle(t.Context(), "session/new", raw)
	var rpc *acpsdk.RequestError
	require.ErrorAs(t, err, &rpc)
	assert.Equal(t, -32000, rpc.Code)
	_, err = d.Handle(t.Context(), "authenticate", json.RawMessage(`{"methodId":"amber-claude-account"}`))
	require.ErrorAs(t, err, &rpc)
	assert.Equal(t, -32000, rpc.Code)
	t.Setenv("AMBER_FAKE_AUTH", `{"loggedIn":false,"apiProvider":"bedrock"}`)
	claudeHandle(t, d, "session/new", params, &result)
	t.Setenv("AMBER_FAKE_AUTH", `{}`)
	_, err = d.Handle(t.Context(), "session/new", raw)
	require.ErrorContains(t, err, "Claude auth status")
	log := claudeLog(t, dir)
	assert.Equal(t, 6, strings.Count(log, "auth status\n"))
	assert.Equal(t, 2, strings.Count(log, "--safe-mode --no-session-persistence --strict-mcp-config"))
	assert.Empty(t, h.transcript())
	assert.NotContains(t, log, `"type":"user"`)
	assert.Contains(t, log, `--settings {"disableAllHooks":true}`)
	assert.NotContains(t, log, "unused")
	assert.NotContains(t, log, "--session-id")
	assert.NotContains(t, log, "--resume")
	assert.NotContains(t, log, "--allow-dangerously-skip-permissions")
	require.NotEmpty(t, result.ConfigOptions)
	require.NotNil(t, result.ConfigOptions[0].Select)
	require.NotNil(t, result.ConfigOptions[0].Select.Options.Ungrouped)
	models := *result.ConfigOptions[0].Select.Options.Ungrouped
	require.Len(t, models, 2)
	effort, ok := models[0].Meta[modelEffortKey].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "default", effort["currentValue"])
	assert.Equal(t, "Default", models[0].Name)
	assert.Nil(t, models[0].Description)
	assert.Equal(t, acpsdk.SessionConfigValueId("opus"), models[1].Value)
	assert.Equal(t, "Opus 5.5", models[1].Name)
	require.NotNil(t, models[1].Description)
	assert.Equal(t, "Opus 5.5 · Complex tasks", *models[1].Description)
}

func TestClaudePickerNames(t *testing.T) {
	for _, tc := range []struct {
		model claudeModel
		want  string
	}{
		{claudeModel{DisplayName: "Fable", Description: "Fable 5.2 · Complex tasks"}, "Fable 5.2"},
		{claudeModel{DisplayName: "Claude Sonnet (1M context)", ResolvedModel: "claude-sonnet-4-6[1m]"}, "Claude Sonnet 4.6 (1M context)"},
		{claudeModel{DisplayName: "Opus 5", ResolvedModel: "claude-opus-5"}, "Opus 5"},
		{claudeModel{DisplayName: "Haiku", ResolvedModel: "claude-haiku-5-20260101"}, "Haiku 5"},
		{claudeModel{DisplayName: "Default (recommended)", ResolvedModel: "claude-opus-5"}, "Default (recommended)"},
		{claudeModel{DisplayName: "Work", ResolvedModel: "claude-opus-5"}, "Work"},
		{claudeModel{Value: "custom-id"}, "custom-id"},
	} {
		assert.Equal(t, tc.want, tc.model.pickerName())
	}
}

func TestClaudeStatusRestoresModeAfterPlanApproval(t *testing.T) {
	t.Setenv("AMBER_FAKE_MODE_STATUS", "1")
	d, h, dir := claudeFixture(t)
	var opened acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", claudeJSON{"cwd": dir}, &opened)
	id := string(opened.SessionId)
	claudeHandle(t, d, "session/set_mode", claudeJSON{"sessionId": id, "modeId": "plan"}, nil)
	before := h.transcript()
	assert.Equal(t, 1, strings.Count(before, `"sessionUpdate":"current_mode_update"`))
	claudeHandle(t, d, "session/prompt", claudeJSON{"sessionId": id, "prompt": []claudeJSON{claudeText("exit plan mode")}}, nil)
	events := strings.TrimPrefix(h.transcript(), before)
	assert.Contains(t, events, `"currentModeId":"default"`)
	assert.Contains(t, events, `"permissionModeChanged":true`)
	assert.Equal(t, 1, strings.Count(events, `"sessionUpdate":"current_mode_update"`))
	assert.Contains(t, events, `"sessionUpdate":"config_option_update"`)
	assert.Equal(t, 1, strings.Count(claudeLog(t, dir), `"subtype":"set_permission_mode"`))
	var response struct{ ConfigOptions []claudeOption }
	claudeHandle(t, d, "session/set_config_option", claudeJSON{"sessionId": id, "configId": "effort", "value": "high"}, &response)
	require.True(t, slices.ContainsFunc(response.ConfigOptions, func(o claudeOption) bool { return o.ID == "mode" && o.CurrentValue == "default" }))
}

func TestClaudeSession(t *testing.T) {
	d, h, dir := claudeFixture(t)
	params := claudeJSON{"cwd": dir, "_meta": claudeJSON{"claudeCode": claudeJSON{
		"options":            claudeJSON{"promptSuggestions": true, "appendSystemPrompt": "project context"},
		"emitRawSDKMessages": []claudeJSON{{"type": "active_goal"}, {"type": "prompt_suggestion"}},
	}}, "mcpServers": []claudeJSON{
		{"name": "local", "command": "fixture", "env": []claudeJSON{{"name": "X", "value": "opaque"}}},
		{"type": "http", "name": "remote", "url": "https://example.invalid", "headers": []claudeJSON{{"name": "X-Key", "value": "test"}}},
	}}
	var opened acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", params, &opened)
	id := string(opened.SessionId)
	require.NoError(t, uuid.Validate(id))
	require.NotEmpty(t, opened.ConfigOptions)
	for _, p := range [][2]string{{"model", "opus"}, {"mode", "plan"}, {"effort", "high"}, {"fast", "on"}, {"agent", "custom"}} {
		claudeHandle(t, d, "session/set_config_option", claudeJSON{"sessionId": id, "configId": p[0], "value": p[1]}, nil)
	}
	var result acpsdk.PromptResponse
	claudeHandle(t, d, "session/prompt", claudeJSON{"sessionId": id, "prompt": []claudeJSON{
		claudeText("fixture"),
		{"type": "resource", "resource": claudeJSON{"uri": "amber://host-context.md", "text": "private context"}},
		{"type": "image", "mimeType": "image/png", "data": "YQ=="},
	}}, &result)
	assert.Equal(t, acpsdk.StopReasonEndTurn, result.StopReason)
	require.NotNil(t, result.Usage)
	assert.Equal(t, 19, result.Usage.TotalTokens)
	claudeHandle(t, d, "session/close", claudeJSON{"sessionId": id}, nil)
	log := claudeLog(t, dir)
	for _, text := range []string{"--session-id " + id, "--permission-prompt-tool stdio", "--include-partial-messages", `"X":"opaque"`, `"X-Key":"test"`, `"promptSuggestions":true`, "project context", `"model":"opus"`, `"mode":"plan"`, `"effortLevel":"high"`, `"fastMode":true`, `"agent":"custom"`, "private context", "amber://host-context.md", `"media_type":"image/png"`, `"behavior":"allow"`, `"command":"pwd"`} {
		assert.Contains(t, log, text)
	}
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, "--mcp-config ") {
			_, path, _ := strings.Cut(line, "--mcp-config ")
			assert.NoFileExists(t, path)
		}
	}
	updates := h.transcript()
	assert.Equal(t, 1, strings.Count(updates, `"text":"hello"`))
	assert.Equal(t, 1, strings.Count(updates, `"text":"thinking"`))
	for _, text := range []string{"agent_thought_chunk", "tool_call", "completed", "usage_update", `"size":200000`, "active_goal", "prompt_suggestion", "available_commands_update", "session/request_permission"} {
		assert.Contains(t, updates, text)
	}
	claudeHandle(t, d, "session/resume", claudeJSON{"sessionId": id, "cwd": dir}, nil)
	assert.Contains(t, claudeLog(t, dir), "--resume "+id)
	claudeHandle(t, d, "session/close", claudeJSON{"sessionId": id}, nil)
}

func TestClaudeSystemContextOnCreateAndResume(t *testing.T) {
	d, _, dir := claudeFixture(t)
	meta := claudeJSON{"claudeCode": claudeJSON{"options": claudeJSON{"appendSystemPrompt": "Host and project instructions"}}}
	var opened acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", claudeJSON{"cwd": dir, "_meta": meta}, &opened)
	id := string(opened.SessionId)
	for _, resume := range []bool{false, true} {
		if resume {
			claudeHandle(t, d, "session/resume", claudeJSON{"sessionId": id, "cwd": dir, "_meta": meta}, nil)
		}
		claudeHandle(t, d, "session/prompt", claudeJSON{"sessionId": id, "prompt": []claudeJSON{claudeText("fixture")}}, nil)
		claudeHandle(t, d, "session/close", claudeJSON{"sessionId": id}, nil)
	}
	log := claudeLog(t, dir)
	assert.Equal(t, 2, strings.Count(log, `"appendSystemPrompt":"Host and project instructions"`))
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, `"type":"user"`) {
			assert.NotContains(t, line, "instructions")
			assert.NotContains(t, line, "host-context.md")
		}
	}
}

func TestClaudePermissionAndCancel(t *testing.T) {
	d, h, dir := claudeFixture(t)
	var opened acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", claudeJSON{"cwd": dir}, &opened)
	prompt := claudeJSON{"sessionId": opened.SessionId, "prompt": []claudeJSON{claudeText("fixture")}}
	for _, reply := range []string{"error", "cancelled", "unrecognized", "reject"} {
		h.setReply(reply)
		claudeHandle(t, d, "session/prompt", prompt, nil)
	}
	assert.Equal(t, 4, strings.Count(claudeLog(t, dir), `"behavior":"deny"`))
	h.setReply("wait")
	prompt["prompt"] = []claudeJSON{claudeText("wait for cancellation")}
	raw, err := json.Marshal(prompt)
	require.NoError(t, err)
	done := make(chan claudeResult, 1)
	go func() { r, e := d.Handle(t.Context(), "session/prompt", raw); done <- claudeResult{r, e} }()
	select {
	case <-h.waiting:
	case <-time.After(5 * time.Second):
		t.Fatal("permission was not requested")
	}
	_, err = d.Handle(t.Context(), "session/prompt", raw)
	assert.ErrorContains(t, err, "running prompt")
	reload, err := json.Marshal(claudeJSON{"sessionId": opened.SessionId, "cwd": dir})
	require.NoError(t, err)
	_, err = d.Handle(t.Context(), "session/resume", reload)
	require.ErrorContains(t, err, "still running")
	claudeHandle(t, d, "session/cancel", claudeJSON{"sessionId": opened.SessionId}, nil)
	select {
	case r := <-done:
		require.NoError(t, r.err)
		assert.Equal(t, claudeJSON{"stopReason": "cancelled"}, r.response)
	case <-time.After(5 * time.Second):
		t.Fatal("cancel hung")
	}
	assert.Contains(t, claudeLog(t, dir), `"subtype":"interrupt"`)
	h.setReply("allow-once")
	var result acpsdk.PromptResponse
	claudeHandle(t, d, "session/prompt", claudeJSON{"sessionId": opened.SessionId, "prompt": []claudeJSON{claudeText("after cancel")}}, &result)
	assert.Equal(t, acpsdk.StopReasonMaxTokens, result.StopReason)
	require.NotNil(t, result.Usage)
	assert.Equal(t, 13, result.Usage.TotalTokens)
	assert.NotContains(t, h.transcript(), `"used":13`, "no context window was supplied for this model")
}

func TestClaudeCancelledSettingDuringTurn(t *testing.T) {
	for _, id := range []string{"model", "effort", "mode"} {
		t.Run(id, func(t *testing.T) {
			t.Setenv("AMBER_FAKE_HOLD_SETTINGS", "1")
			d, h, dir := claudeFixture(t)
			var opened acpsdk.NewSessionResponse
			claudeHandle(t, d, "session/new", claudeJSON{"cwd": dir}, &opened)
			raw, err := json.Marshal(claudeJSON{"sessionId": opened.SessionId, "prompt": []claudeJSON{claudeText("await steer")}})
			require.NoError(t, err)
			done := make(chan claudeResult, 1)
			go func() { r, e := d.Handle(t.Context(), "session/prompt", raw); done <- claudeResult{r, e} }()
			require.Eventually(t, func() bool { return strings.Contains(h.transcript(), "initial") }, 5*time.Second, 5*time.Millisecond)

			value := map[string]string{"model": "opus", "effort": "high", "mode": "plan"}[id]
			request, err := json.Marshal(claudeJSON{"sessionId": opened.SessionId, "configId": id, "value": value})
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			set := make(chan error, 1)
			go func() { _, e := d.Handle(ctx, "session/set_config_option", request); set <- e }()
			require.Eventually(t, func() bool { return strings.Contains(claudeLog(t, dir), `"`+value+`"`) }, 5*time.Second, 5*time.Millisecond)
			cancel()
			require.ErrorIs(t, <-set, context.Canceled)
			if id != "mode" {
				claudeHandle(t, d, "_session/steering", claudeJSON{"sessionId": opened.SessionId, "prompt": []claudeJSON{claudeText("follow-up")}}, nil)
			}
			select {
			case r := <-done:
				if id == "mode" {
					require.Error(t, r.err, "an unconfirmed permission change must stop the session")
				} else {
					require.NoError(t, r.err)
					assert.Equal(t, claudeJSON{"stopReason": "end_turn"}, r.response)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("prompt hung after cancelled setting")
			}
			_, err = d.Handle(t.Context(), "session/prompt", raw)
			require.ErrorIs(t, err, errSessionNotFound, "resume before using unconfirmed settings")
		})
	}
}

func TestClaudeSteer(t *testing.T) {
	d, h, dir := claudeFixture(t)
	var opened acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", claudeJSON{"cwd": dir}, &opened)
	steer := claudeJSON{"sessionId": opened.SessionId, "prompt": []claudeJSON{claudeText("follow-up")}}
	var status struct{ Outcome string }
	claudeHandle(t, d, "_session/steering", steer, &status)
	assert.Equal(t, "promptRequired", status.Outcome)
	raw, err := json.Marshal(claudeJSON{"sessionId": opened.SessionId, "prompt": []claudeJSON{claudeText("await steer")}})
	require.NoError(t, err)
	done := make(chan claudeResult, 1)
	go func() { r, e := d.Handle(t.Context(), "session/prompt", raw); done <- claudeResult{r, e} }()
	require.Eventually(t, func() bool { return strings.Contains(h.transcript(), "initial") }, 5*time.Second, 5*time.Millisecond)
	claudeHandle(t, d, "_session/steering", steer, &status)
	require.Equal(t, "injected", status.Outcome)
	select {
	case r := <-done:
		require.NoError(t, r.err)
		assert.Equal(t, claudeJSON{"stopReason": "end_turn"}, r.response)
		assert.Contains(t, h.transcript(), "continuation")
	case <-time.After(5 * time.Second):
		t.Fatal("steered turn hung")
	}
}

func TestClaudeErrors(t *testing.T) {
	d, _, dir := claudeFixture(t)
	t.Setenv("AMBER_FAKE_INIT_ERROR", "1")
	raw, err := json.Marshal(claudeJSON{"cwd": dir, "sessionId": uuid.NewString()})
	require.NoError(t, err)
	_, err = d.Handle(t.Context(), "session/resume", raw)
	require.ErrorContains(t, err, "resume_target_not_found")
	t.Setenv("AMBER_FAKE_INIT_ERROR", "")
	var opened acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", claudeJSON{"cwd": dir}, &opened)
	raw, err = json.Marshal(claudeJSON{"sessionId": opened.SessionId, "prompt": []claudeJSON{claudeText("auth failure")}})
	require.NoError(t, err)
	_, err = d.Handle(t.Context(), "session/prompt", raw)
	var rpc *acpsdk.RequestError
	require.ErrorAs(t, err, &rpc)
	assert.Equal(t, -32000, rpc.Code)
}

func TestClaudeUnsupported(t *testing.T) {
	d, _, dir := claudeFixture(t)
	var opened acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", claudeJSON{"cwd": dir}, &opened)
	for method, params := range map[string]claudeJSON{
		"session/prompt":            {"prompt": []claudeJSON{{"type": "audio"}}},
		"session/set_config_option": {"configId": "unknown", "value": "x"},
		"session/set_mode":          {"modeId": "invalid"},
		"session/load":              {"sessionId": "bad-id"},
		"session/resume":            {"sessionId": "--bad"},
		"session/new":               {"cwd": dir, "mcpServers": []claudeJSON{{"name": "test", "type": "acp"}}},
	} {
		if params["sessionId"] == nil {
			params["sessionId"] = opened.SessionId
		}
		raw, err := json.Marshal(params)
		require.NoError(t, err)
		_, err = d.Handle(t.Context(), method, raw)
		assert.Error(t, err, method)
	}
}

func claudeFixture(t *testing.T) (Driver, *claudeHostFixture, string) {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "claude")
	exe, err := os.Executable()
	require.NoError(t, err)
	t.Setenv("AMBER_FAKE_CLAUDE", exe)
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("AMBER_FAKE_AUTH", "")
	require.NoError(t, os.WriteFile(binary, []byte("#!/bin/sh\nexec \"$AMBER_FAKE_CLAUDE\" -test.run '^TestClaudeChild$' -- \"$@\"\n"), 0700))
	h := &claudeHostFixture{reply: "allow-once", waiting: make(chan struct{})}
	d := NewClaude(h, binary)
	t.Cleanup(d.Close)
	return d, h, dir
}

func claudeHandle(t *testing.T, d Driver, method string, p any, out any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	result, err := d.Handle(ctx, method, raw)
	require.NoError(t, err)
	if out != nil {
		data, err := json.Marshal(result)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, out))
	}
}

func claudeLog(t *testing.T, dir string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "log"))
	require.NoError(t, err)
	return string(b)
}

type claudeHostFixture struct {
	mu      sync.Mutex
	log     strings.Builder
	reply   string
	waiting chan struct{}
}

func (h *claudeHostFixture) transcript() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.log.String()
}
func (h *claudeHostFixture) Notify(method string, p any) error {
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if method == "session/update" {
		var n acpsdk.SessionNotification
		if err = json.Unmarshal(raw, &n); err != nil {
			return err
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	fmt.Fprintln(&h.log, method, string(raw))
	return nil
}

func (h *claudeHostFixture) setReply(value string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reply = value
}

func (h *claudeHostFixture) Call(ctx context.Context, method string, p any, out any) error {
	if err := h.Notify(method, p); err != nil {
		return err
	}
	h.mu.Lock()
	reply := h.reply
	h.mu.Unlock()
	switch reply {
	case "error":
		return errors.New("host disconnected")
	case "wait":
		close(h.waiting)
		<-ctx.Done()
		return ctx.Err()
	case "cancelled":
		return json.Unmarshal([]byte(`{"outcome":{"outcome":"cancelled"}}`), out)
	}
	return json.Unmarshal([]byte(fmt.Sprintf(`{"outcome":{"outcome":"selected","optionId":%q}}`, reply)), out)
}

// TestClaudeChild is a stream-json fixture run in a separate process.
func TestClaudeChild(t *testing.T) {
	if identity.Getenv("AMBER_FAKE_CLAUDE") == "" {
		return
	}
	args := os.Args[slices.Index(os.Args, "--")+1:]
	log, err := os.OpenFile(filepath.Join(identity.Getenv("CLAUDE_CONFIG_DIR"), "log"), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
	require.NoError(t, err)
	fmt.Fprintln(log, strings.Join(args, " "))
	if args[0] == "auth" {
		if auth := identity.Getenv("AMBER_FAKE_AUTH"); auth != "" {
			fmt.Println(auth)
			os.Exit(1)
		}
		fmt.Println(`{"loggedIn":true}`)
		os.Exit(0)
	}
	if i := slices.Index(args, "--mcp-config"); i >= 0 && !slices.Contains(args, "--safe-mode") {
		data, err := os.ReadFile(args[i+1])
		require.NoError(t, err)
		fmt.Fprintln(log, string(data))
	}
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		fmt.Fprintln(log, sc.Text())
		var m claudeMessage
		require.NoError(t, json.Unmarshal(sc.Bytes(), &m))
		switch m.Type {
		case "control_request":
			if identity.Getenv("AMBER_FAKE_INIT_ERROR") != "" {
				fmt.Println(`{"type":"result","subtype":"error_during_execution","startup_failure_reason":"resume_target_not_found","is_error":true}`)
				os.Exit(1)
			}
			if m.Request.Subtype == "interrupt" {
				fmt.Println(`{"type":"result","subtype":"success"}`)
				continue
			}
			if m.Request.Subtype != "initialize" && identity.Getenv("AMBER_FAKE_HOLD_SETTINGS") != "" {
				continue
			}
			if m.Request.Subtype == "set_permission_mode" && identity.Getenv("AMBER_FAKE_MODE_STATUS") != "" {
				fmt.Println(`{"type":"system","subtype":"status","permissionMode":"plan"}`)
			}
			fmt.Println(`{"type":"system","subtype":"ui_invalidate","event":"models"}`)
			fmt.Printf(`{"type":"control_response","response":{"request_id":%q,"subtype":"success","response":{"models":[{"value":"opus","displayName":"Opus","resolvedModel":"claude-opus-5-5","description":"Opus 5.5 · Complex tasks","supportsFastMode":true,"supportedEffortLevels":["high"]}],"agents":[{"name":"custom"}],"commands":[{"name":"compact"}]}}}`+"\n", m.RequestID)
		case "user":
			switch {
			case strings.Contains(sc.Text(), "exit plan mode"):
				fmt.Println(`{"type":"system","subtype":"status","parent_tool_use_id":"child","permissionMode":"acceptEdits"}
{"type":"system","subtype":"status","status":null,"permissionMode":"default"}
{"type":"system","subtype":"status","permissionMode":"manual"}
{"type":"result","subtype":"success"}`)
				continue
			case strings.Contains(sc.Text(), "wait for cancellation"):
				fmt.Println(`{"type":"control_request","request_id":"pending","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"b","input":{"command":"pwd"}}}`)
				continue
			case strings.Contains(sc.Text(), "after cancel"):
				fmt.Println(`{"type":"stream_event","event":{"type":"message_start","message":{"model":"opus","usage":{"input_tokens":9}}}}
{"type":"stream_event","event":{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":4}}}
{"type":"result","subtype":"success"}`)
				continue
			case strings.Contains(sc.Text(), "await steer"):
				fmt.Println(`{"type":"assistant","message":{"content":[{"type":"text","text":"initial"}]}}`)
				continue
			case strings.Contains(sc.Text(), "follow-up"):
				fmt.Printf(`{"type":"result","subtype":"success","stop_reason":"max_tokens"}
{"type":"command_lifecycle","state":"started","command_uuid":%q}
{"type":"user","uuid":%q,"message":{"content":"follow-up"}}
{"type":"assistant","message":{"content":[{"type":"text","text":"continuation"}]}}
{"type":"result","subtype":"success","stop_reason":"end_turn"}
{"type":"command_lifecycle","state":"completed","command_uuid":%q}
`, m.UUID, m.UUID, m.UUID)
				continue
			case strings.Contains(sc.Text(), "auth failure"):
				fmt.Println(`{"type":"assistant","error":"authentication_failed","message":{"content":[{"type":"text","text":"Sign in"}]}}
{"type":"result","subtype":"success","is_error":true}`)
				continue
			}
			fmt.Println(`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"thinking"}}}
{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"hello"}}}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"thinking"},{"type":"text","text":"hello"},{"type":"tool_use","id":"a","name":"Bash","input":{"command":"pwd"}}]}}
{"type":"control_request","request_id":"p","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"a","input":{"command":"pwd"}}}`)
		case "control_response":
			if m.Response.ID == "pending" {
				continue
			} // The interrupt settles this turn.
			fmt.Println(`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"a","content":"ok"}]}}
{"type":"active_goal","value":null}
{"type":"prompt_suggestion","suggestion":"more"}
{"type":"result","subtype":"success","result":"hello","usage":{"input_tokens":10,"output_tokens":4,"cache_read_input_tokens":3,"cache_creation_input_tokens":2},"modelUsage":{"opus":{"contextWindow":200000}}}`)
		}
	}
	os.Exit(0)
}

func TestClaudeLoadLegacySession(t *testing.T) {
	d, h, dir := claudeFixture(t)
	id := uuid.NewString()
	project := filepath.Join(dir, "projects", "-original-project")
	require.NoError(t, os.MkdirAll(project, 0700))
	data := `{"type":"user","uuid":"u","message":{"content":"question<context ref=\"amber://host-context.md\">private"}}
{"type":"assistant","uuid":"discard","parentUuid":"u","message":{"content":"discarded"}}
{"type":"assistant","uuid":"a","parentUuid":"u","message":{"content":[{"type":"tool_use","id":"call","name":"Read","input":{"file_path":"a"}}]}}
{"type":"user","uuid":"r","parentUuid":"a","message":{"content":[{"type":"tool_result","tool_use_id":"call","content":"tool result"}]}}
{"type":"user","uuid":"b","parentUuid":"r","message":{"content":[{"type":"text","text":"follow up"},{"type":"image","source":{"media_type":"image/png","data":"YQ=="}}]}}
{"type":"assistant","uuid":"c","parentUuid":"b","message":{"content":[{"type":"text","text":"answer"}]}}
{"type":"assistant","uuid":"side","parentUuid":"c","isSidechain":true,"message":{"content":"subthread"}}`
	require.NoError(t, os.WriteFile(filepath.Join(project, id+".jsonl"), []byte(data), 0600))
	claudeHandle(t, d, "session/load", claudeJSON{"sessionId": id, "cwd": dir}, nil)
	log := claudeLog(t, dir)
	assert.Contains(t, log, "--resume "+id)
	assert.NotContains(t, log, "--session-id")
	history := h.transcript()
	for _, want := range []string{"question", "tool_call", "tool result", "follow up", "image/png", "answer"} {
		assert.Contains(t, history, want)
	}
	for _, hidden := range []string{"private", "discarded", "subthread", "amber://"} {
		assert.NotContains(t, history, hidden)
	}
	claudeHandle(t, d, "session/close", claudeJSON{"sessionId": id}, nil)
}

func TestClaudeMissingHistoryNeverStartsReplacement(t *testing.T) {
	d, _, dir := claudeFixture(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "projects"), 0700))
	id := uuid.NewString()
	raw, err := json.Marshal(claudeJSON{"sessionId": id, "cwd": dir})
	require.NoError(t, err)
	_, err = d.Handle(t.Context(), "session/load", raw)
	require.ErrorContains(t, err, "transcript not found")
	assert.NotContains(t, claudeLog(t, dir), "--session-id")
	claudeHandle(t, d, "session/resume", claudeJSON{"sessionId": id, "cwd": dir}, nil)
}

func TestClaudeRefreshAndRecoverExitedSession(t *testing.T) {
	d, _, dir := claudeFixture(t)
	var opened acpsdk.NewSessionResponse
	claudeHandle(t, d, "session/new", claudeJSON{"cwd": dir}, &opened)
	id := string(opened.SessionId)
	params := claudeJSON{"sessionId": id, "cwd": dir, "mcpServers": []claudeJSON{{"name": "fresh", "command": "new-connector"}}}
	claudeHandle(t, d, "session/resume", params, nil)
	assert.Contains(t, claudeLog(t, dir), "new-connector")
	driver := d.(*claudeDriver)
	driver.mu.Lock()
	s := driver.sessions[id]
	driver.mu.Unlock()
	require.NotNil(t, s)
	s.stop()
	<-s.done
	prompt := claudeJSON{"sessionId": id, "prompt": []claudeJSON{claudeText("fixture")}}
	raw, err := json.Marshal(prompt)
	require.NoError(t, err)
	_, err = d.Handle(t.Context(), "session/prompt", raw)
	require.ErrorContains(t, err, "session not found")
	claudeHandle(t, d, "session/resume", params, nil)
	claudeHandle(t, d, "session/prompt", prompt, nil)
	log := claudeLog(t, dir)
	assert.Equal(t, 1, strings.Count(log, "--session-id "+id))
	assert.Equal(t, 2, strings.Count(log, "--resume "+id))
	assert.Equal(t, 1, strings.Count(log, `"text":"fixture"`))
}

func TestClaudeToolUseSummary(t *testing.T) {
	h := &claudeHostFixture{}
	stream := claudeStream{session: &claudeSession{driver: &claudeDriver{host: h}, id: "session"}}
	for _, line := range []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"a","name":"Read","input":{}},{"type":"tool_use","id":"b","name":"Read","input":{}}]}}`,
		`{"type":"tool_use_summary","summary":"Checked files","preceding_tool_use_ids":["missing","a","b"]}`,
		`{"type":"tool_use_summary","summary":"  ","preceding_tool_use_ids":["b"]}`,
	} {
		var msg claudeMessage
		require.NoError(t, json.Unmarshal([]byte(line), &msg))
		require.NoError(t, stream.handle(msg))
	}
	lines := strings.Split(strings.TrimSpace(h.transcript()), "\n")
	require.Len(t, lines, 4)
	assert.Contains(t, lines[2], `"toolCallId":"a"`)
	assert.Contains(t, lines[3], `"toolCallId":"b"`)
	for _, line := range lines[2:] {
		assert.Contains(t, line, `"sessionUpdate":"tool_call_update"`)
		assert.Contains(t, line, `"amber/toolActivity":{"id":"a","past":"Checked files"}`)
	}
}

func TestClaudeInterleavedChildStreams(t *testing.T) {
	h := &claudeHostFixture{}
	stream := claudeStream{session: &claudeSession{driver: &claudeDriver{host: h}, id: "session"}}
	for _, line := range []string{
		`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"root","name":"Agent","input":{"description":"test"}}]}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"main"}}}`,
		`{"type":"stream_event","parent_tool_use_id":"root","event":{"type":"message_start"}}`,
		`{"type":"stream_event","parent_tool_use_id":"root","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"child"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"main"}]}}`,
		`{"type":"assistant","parent_tool_use_id":"root","message":{"content":[{"type":"text","text":"child"},{"type":"thinking","thinking":"thought"},{"type":"tool_use","id":"nested","name":"Task","input":{}}]}}`,
		`{"type":"user","parent_tool_use_id":"root","message":{"content":[{"type":"tool_result","tool_use_id":"nested","content":"completed"}]}}`,
	} {
		var msg claudeMessage
		require.NoError(t, json.Unmarshal([]byte(line), &msg))
		require.NoError(t, stream.handle(msg))
	}
	lines := strings.Split(strings.TrimSpace(h.transcript()), "\n")
	require.Len(t, lines, 6)
	assert.Contains(t, lines[0], `"subagent":true`)
	assert.Contains(t, lines[0], `"toolName":"Agent"`)
	assert.Contains(t, lines[1], `"text":"main"`)
	assert.NotContains(t, lines[1], "parentToolUseId")
	assert.Contains(t, lines[2], `"text":"child"`)
	for _, line := range lines[2:] {
		assert.Contains(t, line, `"claudeCode":{"parentToolUseId":"root"`)
	}
	assert.Contains(t, lines[4], `"subagent":true`)
}

func TestClaudeImportAcrossCompactions(t *testing.T) {
	d, h, dir := claudeFixture(t)
	id := uuid.NewString()
	project := filepath.Join(dir, "projects", "-project")
	require.NoError(t, os.MkdirAll(project, 0700))
	data := `{"type":"user","uuid":"a","message":{"content":"first question"}}
{"type":"assistant","uuid":"b","parentUuid":"a","message":{"content":"first answer"}}
{"type":"assistant","uuid":"discarded","parentUuid":"a","message":{"content":"not selected"}}
{"type":"system","subtype":"compact_boundary","uuid":"c","parentUuid":null,"logicalParentUuid":"b"}
{"type":"user","uuid":"d","parentUuid":"c","isCompactSummary":true,"message":{"content":"first summary"}}
{"type":"assistant","uuid":"e","parentUuid":"d","message":{"content":"middle answer"}}
{"type":"system","subtype":"compact_boundary","uuid":"f","logicalParentUuid":"missing","compactMetadata":{"preservedSegment":{"tailUuid":"e"}}}
{"type":"user","isMeta":true,"isCompactSummary":true,"uuid":"g","parentUuid":"f","message":{"content":[{"type":"text","text":"second summary"}]}}
{"type":"assistant","uuid":"h","parentUuid":"g","message":{"content":"latest answer"}}`
	require.NoError(t, os.WriteFile(filepath.Join(project, id+".jsonl"), []byte(data), 0600))
	claudeHandle(t, d, "session/load", claudeJSON{"sessionId": id, "cwd": dir}, nil)
	history := h.transcript()
	assert.NotContains(t, history, "not selected")
	assert.Equal(t, 1, strings.Count(history, "user_message_chunk"))
	assert.Equal(t, 2, strings.Count(history, "compaction_update"))
	for _, msg := range []string{"first question", "first answer", "first summary", "middle answer", "second summary", "latest answer"} {
		_, rest, ok := strings.Cut(history, msg)
		require.True(t, ok, msg)
		history = rest
	}
}
