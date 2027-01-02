package acpnav

import (
	"fmt"
	"strings"
	"testing"

	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConversationPreviews(t *testing.T) {
	s, add := newTurnPageTestServer(t)
	update := func(body string) {
		add("acp", `{"method":"session/update","params":{"sessionId":"s","update":`+body+`}}`)
	}
	preview := func() string {
		t.Helper()
		out, err := s.ReadConversationPreviews(t.Context(), []string{"chat", "missing"})
		require.NoError(t, err)
		assert.Empty(t, out.Previews["missing"])
		return out.Previews["chat"]
	}
	add("turnStarted", `{"turnId":"one"}`)
	add("userMessage", `{"text":"Private request","commandId":"one","dispatch":"start"}`)
	assert.Empty(t, preview())
	update(`{"sessionUpdate":"agent_message_chunk","messageId":"a","content":{"type":"text","text":"First reply"}}`)
	update(`{"sessionUpdate":"agent_message_chunk","messageId":"b","content":{"type":"text","text":"New "}}`)
	update(`{"sessionUpdate":"agent_message_chunk","messageId":"b","content":{"type":"text","text":"reply.\nMore text."}}`)
	assert.Equal(t, "New reply.\nMore text.", preview())
	update(`{"sessionUpdate":"tool_call","toolCallId":"build","title":"Run tests","rawInput":{"secret":"hidden"}}`)
	assert.Equal(t, "Run tests", preview())
	update(`{"sessionUpdate":"tool_call_update","toolCallId":"build","content":[{"type":"content","content":{"type":"text","text":"Test "}}]}`)
	update(`{"sessionUpdate":"tool_call_update","toolCallId":"build","content":[{"type":"content","content":{"type":"text","text":"passed"}}]}`)
	assert.Equal(t, "Run tests", preview())
	update(`{"sessionUpdate":"agent_message_chunk","_meta":{"claudeCode":{"parentToolUseId":"nested"}},"content":{"type":"text","text":"Child reply"}}`)
	add("turnEnded", `{"turnId":"one","status":"completed"}`)
	assert.Equal(t, "New reply.\nMore text.", preview())
	add("turnStarted", `{"turnId":"two"}`)
	assert.Empty(t, preview())
	update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Start` + strings.Repeat("x", 2000) + `end"}}`)
	assert.True(t, strings.HasSuffix(preview(), "end"))
	add("turnEnded", `{"turnId":"two","status":"completed"}`)
	assert.True(t, strings.HasPrefix(preview(), "Start"))
	add("turnStarted", `{"turnId":"three"}`)
	update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Checking now."}}`)
	update(`{"sessionUpdate":"tool_call","toolCallId":"test","title":"Run tests"}`)
	update(`{"sessionUpdate":"tool_call_update","toolCallId":"test","title":"Run tests"}`)
	assert.Equal(t, "Run tests", preview())
	update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"All tests passed."}}`)
	assert.Equal(t, "All tests passed.", preview())
	add("userMessage", `{"text":"Try again","commandId":"steer","dispatch":"steer"}`)
	update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"After steering."}}`)
	assert.Equal(t, "After steering.", preview())
	add("turnEnded", `{"turnId":"three","status":"completed"}`)
	assert.Equal(t, "After steering.", preview())
	_, err := s.store.db.Exec("UPDATE conversations SET archived=1 WHERE id='chat'")
	require.NoError(t, err)
	assert.Empty(t, preview())
}

func TestConversationPreviewAcrossSteer(t *testing.T) {
	s, add := newTurnPageTestServer(t)
	update := func(body string) {
		add("acp", `{"method":"session/update","params":{"sessionId":"s","update":`+body+`}}`)
	}
	add("turnStarted", `{"turnId":"one"}`)
	update(`{"sessionUpdate":"agent_message_chunk","messageId":"a","content":{"type":"text","text":"Same "}}`)
	add("userMessage", `{"text":"Steer","commandId":"one","dispatch":"steer"}`)
	update(`{"sessionUpdate":"agent_message_chunk","messageId":"a","content":{"type":"text","text":"reply"}}`)
	out, err := s.ReadConversationPreviews(t.Context(), []string{"chat"})
	require.NoError(t, err)
	assert.Equal(t, "Same reply", out.Previews["chat"])

	update(`{"sessionUpdate":"tool_call","toolCallId":"build","title":"Run tests","kind":"execute"}`)
	update(`{"sessionUpdate":"tool_call","toolCallId":"other","title":"Earlier tool"}`)
	add("userMessage", `{"text":"Steer again","commandId":"two","dispatch":"steer"}`)
	update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Still running"}}`)
	update(`{"sessionUpdate":"tool_call_update","toolCallId":"build","status":"in_progress"}`)
	out, err = s.ReadConversationPreviews(t.Context(), []string{"chat"})
	require.NoError(t, err)
	assert.Equal(t, []methods.ConversationPreviewTool{
		{ToolCallID: "build", Title: "Run tests", Kind: "execute", Status: "in_progress"},
	}, out.Tools["chat"])
}

func TestConversationPreviewTools(t *testing.T) {
	s, add := newTurnPageTestServer(t)
	update := func(body string) {
		add("acp", `{"method":"session/update","params":{"sessionId":"s","update":`+body+`}}`)
	}
	tools := func() []methods.ConversationPreviewTool {
		t.Helper()
		out, err := s.ReadConversationPreviews(t.Context(), []string{"chat", "missing"})
		require.NoError(t, err)
		assert.Empty(t, out.Tools["missing"])
		return out.Tools["chat"]
	}
	add("turnStarted", `{"turnId":"one"}`)
	update(`{"sessionUpdate":"tool_call","toolCallId":"a","kind":"read","title":"Read main.go","status":"pending"}`)
	update(`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed"}`)
	update(`{"sessionUpdate":"tool_call","toolCallId":"b","kind":"execute","title":"Run tests","rawInput":{"secret":"hidden"}}`)
	update(`{"sessionUpdate":"tool_call_update","toolCallId":"b","status":"in_progress","content":[{"type":"content","content":{"type":"text","text":"private"}}]}`)
	update(`{"sessionUpdate":"tool_call","toolCallId":"nested","title":"Subagent","_meta":{"claudeCode":{"parentToolUseId":"b"}}}`)
	assert.Equal(t, []methods.ConversationPreviewTool{
		{ToolCallID: "b", Kind: "execute", Title: "Run tests", Status: "in_progress"},
		{ToolCallID: "a", Kind: "read", Title: "Read main.go", Status: "completed"},
	}, tools())
	update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Done."}}`)
	assert.Empty(t, tools())
	for i := 0; i <= maxPreviewTools; i++ {
		update(fmt.Sprintf(`{"sessionUpdate":"tool_call","toolCallId":"id%d","title":"Read file"}`, i))
	}
	recent := tools()
	require.Len(t, recent, maxPreviewTools)
	assert.Equal(t, "id1", recent[len(recent)-1].ToolCallID)
	add("turnEnded", `{"turnId":"one","status":"completed"}`)
	assert.Empty(t, tools())
}
