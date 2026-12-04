package acpproxy

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestOwnedDebugCaptureScopesAndCorrelation(t *testing.T) {
	h := NewHandler(nil, nil, nil)
	h.EnableOwnedCallerTokens()
	var notifications []string
	d := NewOwnedDebug(h, func(endpoint string, change methods.ConversationDebugDidChange) {
		notifications = append(notifications, endpoint+"/"+change.CaptureID)
	})
	chat := "draft"
	target := methods.ConversationDebugTarget{AgentServer: "agent", ConversationID: &chat}
	s, err := d.SetCapture("one", methods.ConversationDebugSetCapture{ConversationDebugTarget: target, Enabled: true}, "", "")
	require.NoError(t, err)
	second, err := d.SetCapture("two", methods.ConversationDebugSetCapture{ConversationDebugTarget: target, Enabled: false}, "", "")
	require.NoError(t, err)
	require.NotEqual(t, s.CaptureID, second.CaptureID)
	params := acpsdk.NewSessionRequest{Cwd: "/root", McpServers: []acpsdk.McpServer{
		{Http: &acpsdk.McpServerHttpInline{Name: "http", Type: "http", Headers: []acpsdk.HttpHeader{{Name: "Authorization", Value: "Bearer http-private"}}}},
		{Stdio: &acpsdk.McpServerStdio{Name: "stdio", Command: "test", Env: []acpsdk.EnvVariable{{Name: "CUSTOM", Value: "env-private"}}}},
	}}
	setup, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "session/new", "params": params})
	require.NoError(t, err)
	d.Record("agent", "1", "outgoing", chat, setup)
	d.Record("agent", "obsolete", "incoming", "", json.RawMessage(`{"jsonrpc":"2.0","id":1,"result":{"sessionId":"stale"}}`))
	d.Record("agent", "1", "incoming", "", json.RawMessage(`{"jsonrpc":"2.0","id":1,"result":{"sessionId":"s","token":"ordinary"}}`))
	d.Record("agent", "1", "incoming", "", ownedDebugTestChunk("s", "before binding"))
	d.Bind("agent", chat, "1", "s")
	d.Record("agent", "1", "incoming", "", ownedDebugTestChunk("other", "another session"))
	d.Record("agent", "obsolete", "incoming", "", ownedDebugTestChunk("s", "old process"))
	token := h.CallerToken(chat)
	d.Record("agent", "1", "outgoing", "", json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"s","prompt":[{"type":"resource","resource":{"uri":"camber://host-context.md","text":"`+token+`"}}]}}`))
	// Opposite-direction requests can reuse request IDs.
	d.Record("agent", "1", "incoming", "", json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"elicitation/create","params":{"sessionId":"s","schema":{"type":"object","properties":{"secret":{"type":"string","format":"password","default":"hidden-default"},"name":{"type":"string","default":"shown"}}}}}`))
	d.Record("agent", "1", "outgoing", "", json.RawMessage(`{"jsonrpc":"2.0","id":1,"result":{"content":{"secret":"hidden-answer"}}}`))
	d.Record("agent", "1", "incoming", "", json.RawMessage(`{"jsonrpc":"2.0","id":1,"result":{"stopReason":"end_turn"}}`))
	limit := 2
	target.CaptureID = &s.CaptureID
	pageParams := methods.ConversationDebugRead{ConversationDebugTarget: target, Limit: &limit}
	page, err := d.Read("one", pageParams)
	require.NoError(t, err)
	require.Len(t, page.Entries, 2)
	assert.Equal(t, "request", page.Entries[0].Type)
	assert.Equal(t, "session/new", page.Entries[1].Method)
	assert.JSONEq(t, `{"sessionId":"s","token":"[redacted]"}`, string(page.Entries[1].Params))
	require.NotNil(t, page.NextCursor)
	oldCursor := page.NextCursor
	_, err = d.Read("two", pageParams)
	require.ErrorIs(t, err, ErrOwnedDebugTarget)
	var entries []methods.ConversationDebugEntry
	entries = append(entries, page.Entries...)
	for page.NextCursor != nil {
		pageParams.Cursor = page.NextCursor
		page, err = d.Read("one", pageParams)
		require.NoError(t, err)
		entries = append(entries, page.Entries...)
	}
	require.Len(t, entries, 6)
	assert.Equal(t, "session/prompt", entries[2].Method)
	assert.Equal(t, "elicitation/create", entries[4].Method)
	assert.Equal(t, "session/prompt", entries[5].Method)
	raw, err := json.Marshal(entries)
	require.NoError(t, err)
	for _, private := range []string{token, "http-private", "env-private", "hidden-answer", "hidden-default", "old process", "another session", "before binding"} {
		assert.NotContains(t, string(raw), private)
	}
	assert.Contains(t, string(raw), "shown")
	assert.Contains(t, string(raw), controlHostContextURI)
	for _, n := range notifications {
		assert.Equal(t, "one/"+s.CaptureID, n)
	}
	_, err = d.Clear("one", target)
	require.NoError(t, err)
	pageParams.Cursor = oldCursor
	_, err = d.Read("one", pageParams)
	require.ErrorIs(t, err, ErrOwnedDebugCursor)
	d.DropEndpoint("one")
	_, err = d.Read("one", pageParams)
	require.ErrorIs(t, err, ErrOwnedDebugTarget)
}

func TestOwnedDebugPromotedPrompt(t *testing.T) {
	d := NewOwnedDebug(NewHandler(nil, nil, nil), nil)
	id := "chat"
	target := methods.ConversationDebugTarget{ConversationID: &id, AgentServer: "agent"}
	_, err := d.SetCapture("desktop", methods.ConversationDebugSetCapture{ConversationDebugTarget: target, Enabled: true}, "g", "s")
	require.NoError(t, err)
	_, previous := WithOwnedDebugTurn(t.Context(), nil)
	end := func() {
		d.Record("agent", "g", "incoming", "", json.RawMessage(`{"method":"camber/acp/turn_ended","params":{"sessionId":"s"}}`))
	}
	previous.captureEnd(end)
	d.prompts.Store(debugPromptKey{"g", "s"}, &debugPrompt{[]acpsdk.ContentBlock{acpsdk.TextBlock("queued")}, previous})
	d.Record("agent", "g", "outgoing", "", json.RawMessage(`{"id":2,"method":"session/prompt","params":{"sessionId":"s","prompt":[{"type":"text","text":"queued"},{"type":"resource","resource":{"uri":"camber://host-context.md","text":"helper origin"}}]}}`))
	previous.Publish()
	d.Record("agent", "g", "incoming", "", ownedDebugTestChunk("s", "response"))
	page, err := d.Read("desktop", methods.ConversationDebugRead{ConversationDebugTarget: target})
	require.NoError(t, err)
	require.Len(t, page.Entries, 3)
	assert.JSONEq(t, `{"sessionId":"s","prompt":[{"type":"text","text":"queued"}]}`, string(page.Entries[0].Params))
	assert.Equal(t, methods.ACPTurnEndedMethod, page.Entries[1].Method)
	assert.Equal(t, "session/update", page.Entries[2].Method)
}

func TestOwnedDebugAgentBudgets(t *testing.T) {
	h := NewHandler(nil, nil, nil)
	d := NewOwnedDebug(h, nil)
	id := "chat"
	target := methods.ConversationDebugTarget{AgentServer: "agent", ConversationID: &id}
	_, err := d.SetCapture("one", methods.ConversationDebugSetCapture{ConversationDebugTarget: target, Enabled: true}, "gen", "s")
	require.NoError(t, err)
	for i := range ownedDebugCorrelations + 1 {
		d.Record("agent", "gen", "outgoing", "", json.RawMessage(fmt.Sprintf(`{"id":%d,"method":"initialize"}`, i)))
	}
	a := d.agents["agent"]
	assert.Len(t, a.requests, ownedDebugCorrelations)
	assert.Nil(t, a.requests[ownedDebugRPCKey{generation: "gen", direction: "outgoing", id: "0"}])
	frame := ownedDebugTestChunk("s", strings.Repeat(" ", ownedDebugPageBytes))
	d.Record("agent", "gen", "incoming", "", frame)
	d.Record("agent", "gen", "incoming", "", frame)
	page, err := d.Read("one", methods.ConversationDebugRead{ConversationDebugTarget: target})
	require.NoError(t, err)
	require.Len(t, page.Entries, 2)
	encoded, err := json.Marshal(page)
	require.NoError(t, err)
	require.LessOrEqual(t, len(encoded), ownedDebugPageBytes)
	require.Contains(t, string(page.Entries[0].Params), "truncated")
	one := 1
	p := methods.ConversationDebugRead{ConversationDebugTarget: target, Limit: &one}
	page, err = d.Read("one", p)
	require.NoError(t, err)
	require.NotNil(t, page.NextCursor)
	p.Cursor = page.NextCursor
	next, err := d.Read("one", p)
	require.NoError(t, err)
	require.Len(t, next.Entries, 1)
	assert.Greater(t, next.Entries[0].Ordinal, page.Entries[0].Ordinal)
	assert.Nil(t, next.NextCursor)
	over := &ownedDebugEntry{capture: d.lookup("one", target), bytes: ownedDebugAgentBytes, seq: 9}
	a.bytes += over.bytes
	over.agentNode = a.entries.PushBack(over)
	over.captureNode = over.capture.entries.PushBack(over)
	d.Record("agent", "gen", "incoming", "", ownedDebugTestChunk("s", "triggers quota eviction"))
	require.LessOrEqual(t, a.bytes, ownedDebugAgentBytes)
	d.DropProcess("agent", "gen")
	assert.Empty(t, a.requests)
}

func TestOwnedOrdinaryStreamsDoNotExhaustRedaction(t *testing.T) {
	h := NewHandler(nil, nil, nil)
	s := h.NewOwnedSanitizer()
	for i := range maxLeakWindows + 1 {
		raw := ownedDebugTestChunk(fmt.Sprint(i), "ordinary response.")
		clean, err := s.Notification("agent", "", "", raw)
		require.NoError(t, err)
		require.Equal(t, raw, clean)
	}
	h.EnableOwnedCallerTokens()
	token := h.CallerToken("chat")
	assert.NotContains(t, ownedIngressReassemble(t, h, s, []string{token[:5], token[5:]}, false), token)
}

func ownedDebugTestChunk(session, text string) json.RawMessage {
	msg, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
			"sessionId": session, "update": map[string]any{
				"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": text},
			},
		},
	})
	return msg
}
