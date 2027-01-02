package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadCodexSubagent(t *testing.T) {
	d, h, ctx := codexFake(t, "history")
	binary := d.(*codexDriver).binary
	_, _, err := ReadCodexSubagent(ctx, binary, os.Environ(), "another-parent", "child", "")
	require.Error(t, err)
	assert.NotContains(t, h.trace(t), "thread/turns/list")
	updates, next, err := ReadCodexSubagent(ctx, binary, os.Environ(), "parent", "child", "")
	require.NoError(t, err)
	require.Len(t, updates, 1)
	assert.Equal(t, "user_message_chunk", updates[0]["sessionUpdate"])
	require.NotEmpty(t, next)
	updates, next, err = ReadCodexSubagent(ctx, binary, os.Environ(), "parent", "child", next)
	require.NoError(t, err)
	require.Empty(t, next)
	require.Len(t, updates, 1)
	assert.Equal(t, "agent_message_chunk", updates[0]["sessionUpdate"])
	assert.Equal(t, "second", updates[0]["_meta"].(codexObject)["camber/codexTurnId"])
	assert.Equal(t, "completed", updates[0]["_meta"].(codexObject)["camber/codexTurnStatus"])
	assert.Equal(t, "prior answer", updates[0]["content"].(codexObject)["text"])
	log := h.trace(t)
	assert.Equal(t, 2, strings.Count(log, "thread/turns/list"))
	for _, method := range []string{"thread/resume", "thread/start", "turn/start", "account/read"} {
		assert.NotContains(t, log, method)
	}
}

func TestReadNestedCodexSubagent(t *testing.T) {
	d, h, ctx := codexFake(t, "history")
	binary := d.(*codexDriver).binary
	for _, id := range []string{"cycle", "foreign", "mismatch"} {
		_, _, err := ReadCodexSubagent(ctx, binary, os.Environ(), "parent", id, "")
		require.Error(t, err)
	}
	assert.NotContains(t, h.trace(t), "thread/turns/list")
	updates, _, err := ReadCodexSubagent(ctx, binary, os.Environ(), "parent", "grandchild", "")
	require.NoError(t, err)
	require.Len(t, updates, 1)
	assert.Contains(t, h.trace(t), `"threadId":"child"`)
}

func TestCodexHistoryFragmentsOversizedDiff(t *testing.T) {
	diff := strings.Repeat("🪵a", 1<<20)
	raw, err := json.Marshal(codexObject{"type": "fileChange", "id": "large", "changes": []codexObject{{"path": "a.txt", "diff": diff}}})
	require.NoError(t, err)
	var joined strings.Builder
	var skip int
	for {
		history := &codexHistoryHost{remaining: historyPageBytes, skip: skip, nextTurnID: "turn", nextTurnStatus: "inProgress"}
		replay := &codexSession{host: history}
		err := replay.item(&codexTurn{}, raw, true)
		require.NotEmpty(t, history.updates)
		data, marshalErr := json.Marshal(history.updates)
		require.NoError(t, marshalErr)
		assert.LessOrEqual(t, len(data), historyPageBytes)
		for _, item := range history.updates {
			if skip == 0 {
				assert.Equal(t, codexObject{"camber/codexTurnStatus": "inProgress"}, item["_meta"])
			}
			part, ok := item["historyFragment"].(string)
			require.True(t, ok)
			joined.WriteString(part)
			skip++
		}
		if err == nil {
			assert.Equal(t, true, history.updates[len(history.updates)-1]["final"])
			break
		}
		require.ErrorIs(t, err, errHistoryPageFull)
		require.Less(t, skip, 10)
	}
	var restored struct {
		RawOutput struct{ Changes []struct{ Diff string } }
	}
	require.NoError(t, json.Unmarshal([]byte(joined.String()), &restored))
	require.Len(t, restored.RawOutput.Changes, 1)
	assert.Equal(t, diff, restored.RawOutput.Changes[0].Diff)
}

func TestCodexHistorySendsCommandOutputOnce(t *testing.T) {
	history := &codexHistoryHost{remaining: 1024}
	replay := &codexSession{host: history}
	turn := &codexTurn{}
	raw := json.RawMessage(`{"type":"commandExecution","id":"tool","command":"ls","exitCode":0,"aggregatedOutput":"large output"}`)
	require.NoError(t, replay.item(turn, raw, false))
	require.NoError(t, replay.item(turn, raw, true))
	require.Len(t, history.updates, 2)
	encoded, err := json.Marshal(history.updates)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(encoded), "large output"))
	assert.NotContains(t, history.updates[0], "content")
	assert.Equal(t, codexToolText("large output"), history.updates[1]["content"])
	assert.Contains(t, string(encoded), `"exitCode":0`)
}

func TestCodexHistoryPageResumesInsideTurn(t *testing.T) {
	first := &codexHistoryHost{remaining: 160, nextTurnID: "one"}
	replay := &codexSession{host: first}
	require.NoError(t, replay.chunk("agent_message_chunk", "a", "First"))
	require.ErrorIs(t, replay.chunk("agent_message_chunk", "b", "Second"), errHistoryPageFull)
	require.Len(t, first.updates, 1)
	page, skip, err := parseHistoryCursor("1:provider:next")
	require.NoError(t, err)
	assert.Equal(t, "provider:next", page)
	second := &codexHistoryHost{remaining: 160, skip: skip, nextTurnID: "one"}
	replay.host = second
	require.NoError(t, replay.chunk("agent_message_chunk", "a", "First"))
	require.NoError(t, replay.chunk("agent_message_chunk", "b", "Second"))
	require.Len(t, second.updates, 1)
	assert.Equal(t, "b", second.updates[0]["messageId"])
	assert.NotContains(t, second.updates[0], "_meta")
	_, _, err = parseHistoryCursor("-1:bad")
	require.Error(t, err)

}

func TestCodexInitializeProbeAndAuth(t *testing.T) {
	d, h, ctx := codexFake(t, "probe")
	var init acpsdk.InitializeResponse
	codexDecode(t, codexHandle(t, d, ctx, "initialize", `{"protocolVersion":1}`), &init)
	require.NotNil(t, init.AgentInfo)
	assert.Equal(t, "amber-codex", init.AgentInfo.Name)
	require.Len(t, init.AuthMethods, 1)
	require.NotNil(t, init.AuthMethods[0].Terminal)
	assert.Equal(t, d.(*codexDriver).binary, init.AuthMethods[0].Terminal.Meta["command"])
	assert.True(t, init.AgentCapabilities.PromptCapabilities.EmbeddedContext)
	assert.True(t, init.AgentCapabilities.McpCapabilities.Http)
	assert.NotNil(t, init.AgentCapabilities.SessionCapabilities.Resume)
	assert.NotNil(t, init.AgentCapabilities.SessionCapabilities.Close)
	assert.NoFileExists(t, h.log)
	probe := `{"_meta":{"camber/configProbe":true},"mcpServers":[{"name":"never","command":"do-not-run"}]}`
	var result acpsdk.NewSessionResponse
	codexDecode(t, codexHandle(t, d, ctx, "session/new", probe), &result)
	assert.NotEmpty(t, result.SessionId)
	require.NotEmpty(t, result.ConfigOptions)
	require.NotNil(t, result.ConfigOptions[0].Select)
	assert.Equal(t, acpsdk.SessionConfigValueId("b"), result.ConfigOptions[0].Select.CurrentValue)
	require.NotNil(t, result.ConfigOptions[0].Select.Options.Ungrouped)
	models := *result.ConfigOptions[0].Select.Options.Ungrouped
	require.Len(t, models, 2)
	require.Contains(t, models[0].Meta, modelEffortKey)
	assert.Nil(t, models[0].Meta[modelEffortKey])
	require.Contains(t, models[0].Meta, "camber/modelSpeed")
	assert.Nil(t, models[0].Meta["camber/modelSpeed"])
	speed, ok := models[1].Meta["camber/modelSpeed"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "fast-mode", speed["id"])
	assert.Len(t, speed["options"], 2)
	effort, ok := models[1].Meta[modelEffortKey].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "low", effort["currentValue"])
	assert.Equal(t, "a", models[0].Name)
	assert.Nil(t, models[0].Description)
	assert.Equal(t, acpsdk.SessionConfigValueId("b"), models[1].Value)
	assert.Equal(t, "Model B", models[1].Name)
	require.NotNil(t, models[1].Description)
	assert.Equal(t, "Everyday tasks", *models[1].Description)
	id := string(result.SessionId)
	codexHandle(t, d, ctx, "session/set_config_option", `{"sessionId":"`+id+`","configId":"model","value":"a"}`)
	_, err := d.Handle(ctx, "session/prompt", json.RawMessage(`{"sessionId":"`+id+`","prompt":[{"type":"text","text":"probe"}]}`))
	require.Error(t, err)
	codexHandle(t, d, ctx, "session/close", `{"sessionId":"`+id+`"}`)
	log := h.trace(t)
	assert.NotContains(t, log, "thread/")
	assert.NotContains(t, log, "do-not-run")
	assert.Contains(t, log, "account/read")
	const login = `{"methodId":"camber-codex-device"}`
	codexHandle(t, d, ctx, "authenticate", login)
	t.Setenv("AMBER_CODEX_FAKE", "logged-out")
	_, err = d.Handle(ctx, "authenticate", json.RawMessage(login))
	var authErr *acpsdk.RequestError
	require.ErrorAs(t, err, &authErr)
	assert.Equal(t, -32000, authErr.Code)
	for _, params := range []string{probe, `{}`} {
		_, err = d.Handle(ctx, "session/new", json.RawMessage(params))
		var rpc *acpsdk.RequestError
		require.ErrorAs(t, err, &rpc)
		assert.Equal(t, -32000, rpc.Code)
	}
	assert.NotContains(t, h.trace(t), "thread/")
}

func TestCodexModelLabels(t *testing.T) {
	for _, tc := range []struct{ id, displayName, want string }{
		{"gpt-6.3-astra", "GPT-6.3-Astra", "GPT-6.3 Astra"},
		{"gpt-6.2-sol", "GPT-6.2-Sol", "GPT-6.2 Sol"},
		{"gpt-6.1-terra", "GPT-6.1 Terra", "GPT-6.1 Terra"},
		{"gpt-6-luna", "GPT-6-Luna", "GPT-6 Luna"},
		{"gpt-5-codex-mini", "GPT-5-Codex-Mini", "GPT-5 Codex-Mini"},
		{"gpt-5", "GPT-5", "GPT-5"},
		{"custom", "Custom-GPT-5-Test", "Custom-GPT-5-Test"},
		{"gpt-6-test", "gpt-6-test", "gpt-6-test"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			c := codexConfig{model: tc.id, models: []codexModel{{ID: tc.id, DisplayName: tc.displayName}}}
			var result acpsdk.NewSessionResponse
			codexDecode(t, c.snapshot(), &result)
			require.NotEmpty(t, result.ConfigOptions)
			model := result.ConfigOptions[0].Select
			require.NotNil(t, model)
			require.NotNil(t, model.Options.Ungrouped)
			choices := *model.Options.Ungrouped
			require.Len(t, choices, 1)
			assert.Equal(t, tc.want, choices[0].Name)
			assert.Equal(t, acpsdk.SessionConfigValueId(tc.id), choices[0].Value)
			assert.Equal(t, choices[0].Value, model.CurrentValue)
		})
	}
}

func TestCodexThreadAndStreaming(t *testing.T) {
	d, h, ctx := codexFake(t, "normal")
	var session acpsdk.NewSessionResponse
	codexDecode(t, codexHandle(t, d, ctx, "session/new", `{"mcpServers":[{"name":"stdio","command":"example","args":["run"],"env":[{"name":"KEY","value":"abc"}]},{"type":"http","name":"remote","url":"https://example.invalid","headers":[{"name":"X-Test","value":"123"}]}]}`), &session)
	assert.Equal(t, acpsdk.SessionId("native"), session.SessionId)
	for _, selection := range []string{`"model","value":"b"`, `"reasoning_effort","value":"high"`, `"fast-mode","value":"on"`, `"collaboration_mode","value":"plan"`} {
		codexHandle(t, d, ctx, "session/set_config_option", `{"sessionId":"native","configId":`+selection+`}`)
	}
	codexHandle(t, d, ctx, "session/set_mode", `{"sessionId":"native","modeId":"workspace-write"}`)
	for _, p := range []string{`{"sessionId":"native","configId":"mode","value":"unsupported"}`, `{"sessionId":"native","configId":"unknown","value":"b"}`} {
		_, err := d.Handle(ctx, "session/set_config_option", json.RawMessage(p))
		require.Error(t, err)
	}
	_, err := d.Handle(ctx, "session/prompt", json.RawMessage(`{"sessionId":"native","prompt":[{"type":"audio"}]}`))
	require.Error(t, err)
	var response acpsdk.PromptResponse
	codexDecode(t, codexHandle(t, d, ctx, "session/prompt", `{"sessionId":"native","prompt":[{"type":"text","text":"hello"},{"type":"resource","resource":{"uri":"camber://host-context.md","text":"origin"}},{"type":"image","mimeType":"image/png","data":"YWJj"}]}`), &response)
	assert.Equal(t, acpsdk.StopReasonEndTurn, response.StopReason)
	require.NotNil(t, response.Usage)
	assert.Equal(t, 17, response.Usage.TotalTokens)
	updates := h.events()
	for _, kind := range []string{"agent_message_chunk", "agent_thought_chunk", "tool_call", "tool_call_update", "usage_update", "plan", "config_option_update", "current_mode_update"} {
		assert.Contains(t, updates, `"sessionUpdate":"`+kind+`"`)
	}
	assert.Equal(t, 1, strings.Count(updates, "answer"))
	assert.NotContains(t, updates, "foreign")
	log := h.trace(t)
	for _, v := range []string{`"env":{"KEY":"abc"}`, `"http_headers":{"X-Test":"123"}`, "camber://host-context.md", "origin", "data:image/png;base64,YWJj", `"model":"actual-b"`, `"effort":"high"`, `"mode":"plan"`, `"serviceTier":"fast"`, `"type":"workspaceWrite"`, `"decision":"decline"`, `"code":-32601`} {
		assert.Contains(t, log, v)
	}
	codexHandle(t, d, ctx, "session/close", `{"sessionId":"native"}`)
	codexHandle(t, d, ctx, "session/resume", `{"sessionId":"native"}`)
	assert.Contains(t, h.trace(t), `"method":"thread/resume"`)
	assert.Contains(t, h.trace(t), `"excludeTurns":true`)
}

func TestCodexCompletionBeforeDisconnect(t *testing.T) {
	// Deliver both frames and EOF before the caller resumes from Write.
	// Repeat to exercise both ready branches of the RPC and turn selects.
	for range 32 {
		s := &codexSession{id: "thread"}
		s.rpc = codexRPC{stdin: codexFinalReply{s}, pending: map[string]chan codexFrame{}, done: make(chan struct{})}
		result, err := s.prompt(t.Context(), codexParams{Prompt: []codexBlock{{Type: "text", Text: "hello"}}})
		require.NoError(t, err)
		require.Equal(t, acpsdk.StopReasonEndTurn, result.(acpsdk.PromptResponse).StopReason)
	}
}

type codexFinalReply struct{ session *codexSession }

func (p codexFinalReply) Close() error { return nil }

func (p codexFinalReply) Write(b []byte) (int, error) {
	s := p.session
	s.rpc.err = s.read(strings.NewReader(`{"id":1,"result":{"turn":{"id":"t"}}}
{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"t","status":"completed"}}}
`))
	s.disconnected = true
	s.active.cancel()
	close(s.rpc.done)
	return len(b), nil
}

func TestCodexResumeRefusalKeepsOriginalThread(t *testing.T) {
	d, h, ctx := codexFake(t, "missing")
	for _, method := range []string{"session/resume", "session/load"} {
		_, err := d.Handle(ctx, method, json.RawMessage(`{"sessionId":"native"}`))
		require.ErrorContains(t, err, "original thread unavailable")
	}
	log := h.trace(t)
	assert.Equal(t, 2, strings.Count(log, `"method":"thread/resume"`))
	assert.NotContains(t, log, `"method":"thread/start"`)
	assert.NotContains(t, log, `"method":"turn/start"`)
}

func TestCodexImport(t *testing.T) {
	d, h, ctx := codexFake(t, "import")
	codexHandle(t, d, ctx, "session/load", `{"sessionId":"native","cwd":"/","additionalDirectories":["/tmp"]}`)
	events := h.events()
	assert.Contains(t, events, "user_message_chunk")
	assert.Contains(t, events, "prior question")
	assert.NotContains(t, events, "private origin")
	assert.Contains(t, events, "prior answer")
	assert.Contains(t, h.trace(t), `"runtimeWorkspaceRoots":["/","/tmp"]`)
	assert.Contains(t, h.trace(t), `"cursor":"next"`)
	codexHandle(t, d, ctx, "_poolside/rename_session", `{"sessionId":"native","title":"New title"}`)
	assert.Contains(t, h.events(), "New title")
	codexHandle(t, d, ctx, codexGoalControl, `{"sessionId":"native","action":"pause"}`)
	assert.Contains(t, h.events(), codexGoalControl)
	codexHandle(t, d, ctx, "session/close", `{"sessionId":"native"}`)
	codexHandle(t, d, ctx, "session/resume", `{"sessionId":"native"}`)
	assert.Equal(t, 1, strings.Count(h.events(), "prior answer"))
}

func TestCodexPermissionAndCancellation(t *testing.T) {
	d, h, ctx := codexFake(t, "blocking")
	codexHandle(t, d, ctx, "session/new", `{}`)
	codexHandle(t, d, ctx, "session/set_mode", `{"sessionId":"native","modeId":"agent-full-access"}`)
	done := make(chan error, 1)
	go func() {
		out, err := d.Handle(ctx, "session/prompt", json.RawMessage(`{"sessionId":"native","prompt":[{"type":"text","text":"start"}]}`))
		if err == nil {
			assert.Equal(t, acpsdk.StopReasonCancelled, out.(acpsdk.PromptResponse).StopReason)
		}
		done <- err
	}()
	select {
	case <-h.called:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	_, err := d.Handle(ctx, "session/prompt", json.RawMessage(`{"sessionId":"native","prompt":[{"type":"text","text":"busy"}]}`))
	require.Error(t, err)
	before := h.events()
	for method, params := range map[string]string{
		"session/set_mode":          `{"sessionId":"native","modeId":"read-only"}`,
		"session/set_config_option": `{"sessionId":"native","configId":"mode","value":"read-only"}`,
		"session/resume":            `{"sessionId":"native"}`,
		"session/load":              `{"sessionId":"native"}`,
	} {
		_, err = d.Handle(ctx, method, json.RawMessage(params))
		require.ErrorContains(t, err, "turn")
	}
	assert.Equal(t, before, h.events())
	assert.Contains(t, h.trace(t), "dangerFullAccess")
	codexHandle(t, d, ctx, "_session/steering", `{"sessionId":"native","prompt":[{"type":"text","text":"steer"}]}`)
	codexHandle(t, d, ctx, "session/cancel", `{"sessionId":"native"}`)
	require.NoError(t, <-done)
	assert.Contains(t, h.trace(t), `"expectedTurnId":"turn"`)
	assert.Contains(t, h.trace(t), `"method":"turn/interrupt"`)
	codexHandle(t, d, ctx, "session/set_mode", `{"sessionId":"native","modeId":"read-only"}`)
	assert.Contains(t, h.events(), `"currentModeId":"read-only"`)
}

func TestCodexApprovalAndErrors(t *testing.T) {
	for _, scenario := range []string{"accept", "failed", "disconnect"} {
		t.Run(scenario, func(t *testing.T) {
			d, h, ctx := codexFake(t, scenario)
			codexHandle(t, d, ctx, "session/new", `{}`)
			_, err := d.Handle(ctx, "session/prompt", json.RawMessage(`{"sessionId":"native","prompt":[{"type":"text","text":"start"}]}`))
			switch scenario {
			case "accept":
				require.NoError(t, err)
				assert.Contains(t, h.trace(t), `"decision":"accept"`)
			case "failed":
				require.ErrorContains(t, err, "fake turn failed")
			case "disconnect":
				require.ErrorContains(t, err, "disconnected")
			}
		})
	}
}

func TestCodexApprovalScope(t *testing.T) {
	h := &codexTestHost{scenario: "accept", called: make(chan struct{}, 4)}
	turn := &codexTurn{id: "turn", ctx: t.Context(), ready: make(chan struct{})}
	close(turn.ready)
	s := &codexSession{host: h, id: "native", active: turn}
	for _, tc := range []struct{ method, params, want string }{
		{"item/fileChange/requestApproval", `{"threadId":"native","turnId":"turn","itemId":"item"}`, `{"decision":"accept"}`},
		{"item/permissions/requestApproval", `{"threadId":"native","turnId":"turn","itemId":"item","permissions":{"network":{"enabled":true}}}`, `{"permissions":{"network":{"enabled":true}},"scope":"turn"}`},
		{"item/permissions/requestApproval", `{"threadId":"native","turnId":"old","itemId":"item","permissions":{"network":{"enabled":true}}}`, `{"permissions":{},"scope":"turn"}`},
		{"item/commandExecution/requestApproval", `{"threadId":"native","turnId":"turn","itemId":"item","availableDecisions":["decline","cancel"]}`, `{"decision":"decline"}`},
		{"item/commandExecution/requestApproval", `{"threadId":"native","itemId":"item"}`, `{"decision":"decline"}`},
		{"item/commandExecution/requestApproval", `{"threadId":"foreign","turnId":"turn","itemId":"item"}`, `{"decision":"decline"}`},
	} {
		result, err := s.answer(t.Context(), turn, codexFrame{Method: tc.method, Params: json.RawMessage(tc.params)})
		require.Nil(t, err)
		data, marshalErr := json.Marshal(result)
		require.NoError(t, marshalErr)
		assert.JSONEq(t, tc.want, string(data))
	}
	assert.Len(t, h.called, 3, "show decline and cancel even when approval is unavailable")
}

func TestCodexUnsupported(t *testing.T) {
	d, h, ctx := codexFake(t, "normal")
	_, err := d.Handle(ctx, "session/delete", json.RawMessage(`{"sessionId":"unknown"}`))
	var rpc *acpsdk.RequestError
	require.ErrorAs(t, err, &rpc)
	assert.Equal(t, -32601, rpc.Code)
	_, err = d.Handle(ctx, "session/new", json.RawMessage(`{"mcpServers":[{"name":"stream","type":"sse","url":"https://example.invalid"}]}`))
	require.ErrorAs(t, err, &rpc)
	assert.Equal(t, -32602, rpc.Code)
	assert.NoFileExists(t, h.log)
}

type codexTestHost struct {
	log, scenario string
	called        chan struct{}
	mu            sync.Mutex
	updates       []string
}

func (h *codexTestHost) Notify(method string, params any) error {
	if method != "session/update" {
		return errors.New("unexpected notification")
	}
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var update acpsdk.SessionNotification
	if err = json.Unmarshal(data, &update); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.updates = append(h.updates, string(data))
	return nil
}
func (h *codexTestHost) events() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.updates, "\n")
}
func (h *codexTestHost) Call(ctx context.Context, method string, params any, result any) error {
	if method != "session/request_permission" {
		return errors.New("unexpected request")
	}
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var req acpsdk.RequestPermissionRequest
	if err = json.Unmarshal(data, &req); err != nil {
		return err
	}
	h.called <- struct{}{}
	switch h.scenario {
	case "blocking":
		<-ctx.Done()
		return ctx.Err()
	case "accept":
		return json.Unmarshal([]byte(`{"outcome":{"outcome":"selected","optionId":"allow-once"}}`), result)
	default:
		return errors.New("permission unavailable")
	}
}

func (h *codexTestHost) trace(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(h.log)
	require.NoError(t, err)
	return string(b)
}

func codexFake(t *testing.T, scenario string) (Driver, *codexTestHost, context.Context) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake CLI launcher uses /bin/sh")
	}
	dir := t.TempDir()
	binary := filepath.Join(dir, "codex")
	test, err := os.Executable()
	require.NoError(t, err)
	h := &codexTestHost{scenario: scenario, log: filepath.Join(dir, "trace"), called: make(chan struct{}, 4)}
	t.Setenv("AMBER_CODEX_FAKE", scenario)
	t.Setenv("AMBER_CODEX_LOG", h.log)
	t.Setenv("AMBER_CODEX_TEST", test)
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	require.NoError(t, os.WriteFile(binary, []byte(`#!/bin/sh
[ "$#" -eq 1 ] && [ "$1" = app-server ] || exit 2
exec "$AMBER_CODEX_TEST" -test.run '^TestCodexFakeCLI$'
`), 0700))
	d := NewCodex(h, binary)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	t.Cleanup(d.Close)
	return d, h, ctx
}
func codexDecode(t *testing.T, v, out any) {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(data, out))
}
func codexHandle(t *testing.T, d Driver, ctx context.Context, method, p string) any {
	t.Helper()
	out, err := d.Handle(ctx, method, json.RawMessage(p))
	require.NoError(t, err)
	return out
}

// TestCodexFakeCLI is re-executed by the fake CLI launcher. The fixture never
// launches a real provider or needs credentials.
func TestCodexActivity(t *testing.T) {
	d, h, ctx := codexFake(t, "activity")
	codexHandle(t, d, ctx, "session/new", `{}`)
	codexHandle(t, d, ctx, "session/prompt", `{"sessionId":"native","prompt":[{"type":"text","text":"hello"}]}`)
	log := h.trace(t)
	assert.Contains(t, log, `"dynamicTools":[`)
	assert.Contains(t, log, `"name":"update_running_summary"`)
	assert.Contains(t, log, `"success":true`)
	events := h.events()
	assert.NotContains(t, events, codexActivityTool)
	assert.NotContains(t, events, `"toolCallId":"heading"`)
	assert.Equal(t, 2, strings.Count(events, `"camber/toolActivity":{"id":"heading","summary":"Checking auth","past":"Checked auth"}`))
	assert.Contains(t, events, `"toolCallId":"later"`)
}

func TestCodexActivityReplay(t *testing.T) {
	d, h, ctx := codexFake(t, "activity")
	codexHandle(t, d, ctx, "session/load", `{"sessionId":"native","cwd":"/"}`)
	assert.NotContains(t, h.trace(t), "dynamicTools")
	assert.NotContains(t, h.events(), codexActivityTool)
	assert.Equal(t, 2, strings.Count(h.events(), toolActivityKey))
}

func TestCodexActivityValidation(t *testing.T) {
	for _, args := range []string{`{}`, `{"past":"Checked"}`, `{"summary":"Checking","past":"a\nb"}`, `{"summary":"Checking","past":"` + strings.Repeat("a", 51) + `"}`} {
		assert.Nil(t, codexActivity("id", json.RawMessage(args)))
	}
}

func TestCodexFakeCLI(t *testing.T) {
	scenario := os.Getenv("AMBER_CODEX_FAKE")
	if scenario == "" {
		return
	}
	trace, err := os.OpenFile(os.Getenv("AMBER_CODEX_LOG"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	require.NoError(t, err)
	defer trace.Close()
	out := json.NewEncoder(os.Stdout)
	send := func(frame codexObject) { require.NoError(t, out.Encode(frame)) }
	notify := func(method string, params codexObject) {
		if params["threadId"] == nil {
			params["threadId"] = "native"
		}
		send(codexObject{"method": method, "params": params})
	}
	finish := func(status string) {
		notify("turn/completed", codexObject{"turn": codexObject{"id": "turn", "status": status}})
	}
	heading := codexObject{"type": "dynamicToolCall", "id": "heading", "tool": "update_running_summary", "arguments": codexObject{"summary": "Checking auth", "past": "Checked auth"}}
	activityItems := []codexObject{heading, {"type": "commandExecution", "id": "first", "command": "one"}, {"type": "commandExecution", "id": "second", "command": "two"}}
	scan := bufio.NewScanner(os.Stdin)
	for scan.Scan() {
		_, err = trace.WriteString(scan.Text() + "\n")
		require.NoError(t, err)
		var f codexFrame
		require.NoError(t, json.Unmarshal(scan.Bytes(), &f))
		reply := func(result any) { send(codexObject{"id": f.ID, "result": result}) }
		switch f.Method {
		case "initialize", "turn/steer":
			reply(codexObject{})
		case "initialized":
		case "account/read":
			var account any
			if scenario == "normal" {
				account = codexObject{"type": "chatgpt"}
			}
			reply(codexObject{"requiresOpenaiAuth": scenario == "logged-out" || account != nil, "account": account})
		case "model/list":
			reply(json.RawMessage(`{"data":[{"id":"a","isDefault":true},{"id":"b","model":"actual-b","displayName":"Model B","description":"Everyday tasks","additionalSpeedTiers":["fast"],"supportedReasoningEfforts":[{"reasoningEffort":"low"},{"reasoningEffort":"high"}],"defaultReasoningEffort":"low"}]}`))
		case "config/read":
			reply(json.RawMessage(`{"config":{"model":"b"}}`))
		case "thread/start", "thread/resume":
			if scenario == "missing" {
				send(codexObject{"id": f.ID, "error": codexObject{"code": -32602, "message": "original thread unavailable"}})
				continue
			}
			reply(json.RawMessage(`{"thread":{"id":"native"},"model":"a","sandbox":{"type":"readOnly"}}`))
		case "thread/name/set":
			notify("thread/name/updated", codexObject{"threadName": "New title"})
			reply(codexObject{})
		case "thread/goal/set":
			notify("thread/goal/updated", codexObject{"goal": codexObject{"status": "paused", "objective": "sample"}})
			reply(codexObject{})
		case "thread/read":
			var p struct{ ThreadID string }
			require.NoError(t, json.Unmarshal(f.Params, &p))
			parent := map[string]string{"child": "parent", "grandchild": "child", "cycle": "cycle"}[p.ThreadID]
			if p.ThreadID == "mismatch" {
				p.ThreadID, parent = "other", "parent"
			}
			reply(codexObject{"thread": codexObject{"id": p.ThreadID, "parentThreadId": parent}})
		case "thread/turns/list":
			if scenario == "activity" {
				reply(codexObject{"data": []codexObject{{"items": activityItems}, {"items": activityItems[1:]}}})
				continue
			}
			if strings.Contains(string(f.Params), `"cursor"`) {
				reply(json.RawMessage(`{"data":[{"id":"second","status":"completed","items":[{"type":"agentMessage","id":"a","text":"prior answer"}]}]}`))
			} else {
				reply(json.RawMessage(`{"data":[{"items":[{"type":"userMessage","id":"u","content":[{"type":"text","text":"prior question"},{"type":"text","text":"<context ref=\"camber://host-context.md\">private origin</context>"}]}]}],"nextCursor":"next"}`))
			}
		case "turn/start":
			reply(json.RawMessage(`{"turn":{"id":"turn","status":"inProgress"}}`))
			if scenario == "activity" {
				notify("item/started", codexObject{"item": heading})
				send(codexObject{"method": "item/tool/call", "id": "heading", "params": codexObject{"threadId": "native", "turnId": "turn", "callId": "heading", "tool": heading["tool"], "arguments": heading["arguments"]}})
				continue
			}
			if scenario == "disconnect" {
				return
			}
			if scenario == "failed" {
				notify("error", codexObject{"error": codexObject{"message": "fake turn failed"}})
				finish("failed")
				continue
			}
			notify("item/agentMessage/delta", codexObject{"threadId": "other", "itemId": "msg", "delta": "foreign"})
			notify("item/reasoning/summaryTextDelta", codexObject{"itemId": "reason", "delta": "think"})
			notify("item/agentMessage/delta", codexObject{"itemId": "msg", "delta": "answer"})
			notify("item/completed", codexObject{"item": codexObject{"id": "msg", "type": "agentMessage", "text": "answer"}})
			notify("item/started", codexObject{"item": codexObject{"id": "cmd", "type": "commandExecution", "command": "sample"}})
			send(codexObject{"method": "item/commandExecution/requestApproval", "id": "approval", "params": codexObject{"threadId": "native", "turnId": "turn", "command": "sample", "itemId": "cmd"}})
		case "turn/interrupt":
			reply(codexObject{})
			finish("interrupted")
		case "":
			if scenario == "activity" {
				notify("item/completed", codexObject{"item": heading})
				for _, item := range activityItems[1:] {
					notify("item/started", codexObject{"item": item})
					notify("item/completed", codexObject{"item": item})
				}
				notify("item/agentMessage/delta", codexObject{"itemId": "msg", "delta": "done"})
				notify("item/started", codexObject{"item": codexObject{"type": "commandExecution", "id": "later", "command": "later"}})
				finish("completed")
				continue
			}
			if scenario == "blocking" {
				continue
			}
			if string(f.ID) == `"approval"` {
				send(codexObject{"method": "unsupported", "id": 99, "params": codexObject{}})
				continue
			}
			notify("item/completed", codexObject{"item": codexObject{"id": "cmd", "type": "commandExecution", "command": "sample", "status": "completed", "aggregatedOutput": "done"}})
			notify("turn/plan/updated", codexObject{"plan": []codexObject{{"step": "verify", "status": "completed"}}})
			notify("thread/tokenUsage/updated", codexObject{"tokenUsage": codexObject{"last": codexObject{"totalTokens": 17}, "modelContextWindow": 100}})
			finish("completed")
		default:
			send(codexObject{"id": f.ID, "error": acpsdk.NewMethodNotFound(f.Method)})
		}
	}
}

func TestCodexRefreshReplacesIdleSession(t *testing.T) {
	d, h, ctx := codexFake(t, "normal")
	codexHandle(t, d, ctx, "session/new", `{}`)
	for _, method := range []string{"session/resume", "session/load"} {
		codexHandle(t, d, ctx, method, `{"sessionId":"native","mcpServers":[{"name":"changed","command":"new-connector"}]}`)
	}
	trace := h.trace(t)
	assert.Equal(t, 1, strings.Count(trace, `"method":"thread/start"`))
	assert.Equal(t, 2, strings.Count(trace, `"method":"thread/resume"`))
	assert.Equal(t, 2, strings.Count(trace, "new-connector"))
	codexHandle(t, d, ctx, "session/prompt", `{"sessionId":"native","prompt":[{"type":"text","text":"after refresh"}]}`)
}

func TestCodexApprovalBeforeTurnStart(t *testing.T) {
	for _, id := range []string{"previous", "current"} {
		t.Run(id, func(t *testing.T) {
			h := &codexTestHost{scenario: "accept", called: make(chan struct{}, 1)}
			turn := &codexTurn{ctx: t.Context(), ready: make(chan struct{})}
			s := &codexSession{host: h, id: "native", active: turn}
			done := make(chan any, 1)
			go func() {
				got, _ := s.answer(t.Context(), turn, codexFrame{Method: "item/fileChange/requestApproval", Params: json.RawMessage(`{"threadId":"native","turnId":"` + id + `","itemId":"item"}`)})
				done <- got
			}()
			select {
			case <-h.called:
				t.Fatal("presented an unverified approval")
			case <-time.After(20 * time.Millisecond):
			}
			s.mu.Lock()
			turn.id = "current"
			close(turn.ready)
			s.mu.Unlock()
			select {
			case result := <-done:
				if id == "previous" {
					assert.Equal(t, codexObject{"decision": "decline"}, result)
					assert.Empty(t, h.called)
				} else {
					assert.Equal(t, codexObject{"decision": "accept"}, result)
				}
			case <-time.After(time.Second):
				t.Fatal("approval blocked")
			}
		})
	}
}

func TestCodexRetryKeepsTurnActiveWithoutTranscriptEvents(t *testing.T) {
	h := &codexTestHost{}
	turn := &codexTurn{id: "turn"}
	s := &codexSession{host: h, id: "native", active: turn}
	require.NoError(t, s.event(codexFrame{Method: "error", Params: json.RawMessage(`{"threadId":"native","turnId":"turn","willRetry":true,"error":{"message":"Reconnecting… 1/5"}}`)}))
	assert.Empty(t, h.events())
	assert.Empty(t, turn.failure)
	assert.False(t, turn.finished)
	require.NoError(t, s.event(codexFrame{Method: "error", Params: json.RawMessage(`{"threadId":"native","turnId":"turn","willRetry":false,"error":{"message":"Connection lost"}}`)}))
	assert.Equal(t, "Connection lost", turn.failure)
}

func TestCodexModeDescriptions(t *testing.T) {
	snapshot := codexConfig{mode: "permission-profile:work"}.snapshot()
	modes := snapshot["modes"].(codexObject)["availableModes"].([]codexObject)
	options := snapshot["configOptions"].([]codexObject)
	require.NotEmpty(t, options)
	choices := options[len(options)-1]["options"].([]codexObject)
	require.Len(t, modes, 5)
	require.Len(t, choices, len(modes))
	for i, mode := range modes {
		assert.Equal(t, mode["id"], choices[i]["value"])
		if mode["id"] == "permission-profile:work" {
			assert.NotContains(t, mode, "description")
			assert.NotContains(t, choices[i], "description")
			continue
		}
		assert.NotEmpty(t, mode["description"])
		assert.Equal(t, mode["description"], choices[i]["description"])
	}
}

func TestCodexConnectorStartupFailureDoesNotEnterTranscript(t *testing.T) {
	h := &codexTestHost{}
	s := &codexSession{host: h, id: "native"}
	require.NoError(t, s.event(codexFrame{Method: "mcpServer/startupStatus/updated", Params: json.RawMessage(`{"threadId":"native","name":"calendar","status":"failed","error":"unavailable"}`)}))
	assert.Empty(t, h.events())
}

func TestCodexDeadThreadSignalsRestoreBeforeSending(t *testing.T) {
	d, h, ctx := codexFake(t, "normal")
	codexHandle(t, d, ctx, "session/new", "{}")
	s := d.(*codexDriver).sessions["native"]
	require.NotNil(t, s)
	require.NoError(t, s.rpc.cmd.Process.Kill())
	select {
	case <-s.rpc.done:
	case <-ctx.Done():
		require.NoError(t, ctx.Err())
	}
	const prompt = `{"sessionId":"native","prompt":[{"type":"text","text":"new message"}]}`
	_, err := d.Handle(ctx, "session/prompt", json.RawMessage(prompt))
	require.ErrorContains(t, err, "session not found")
	assert.NotContains(t, h.trace(t), "turn/start")
	codexHandle(t, d, ctx, "session/resume", `{"sessionId":"native"}`)
	codexHandle(t, d, ctx, "session/prompt", prompt)
	assert.Equal(t, 1, strings.Count(h.trace(t), "turn/start"))
	codexHandle(t, d, ctx, "session/close", `{"sessionId":"native"}`)
	_, err = d.Handle(ctx, "session/prompt", json.RawMessage(prompt))
	require.ErrorContains(t, err, "session not found")
}
