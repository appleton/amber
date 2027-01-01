package acpnav

import (
	"strings"
	"testing"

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
		assert.Empty(t, out["missing"])
		return out["chat"]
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
	assert.Equal(t, "Test passed", preview())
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
	add("turnEnded", `{"turnId":"three","status":"completed"}`)
	assert.Equal(t, "All tests passed.", preview())
	_, err := s.store.db.Exec("UPDATE conversations SET archived=1 WHERE id='chat'")
	require.NoError(t, err)
	assert.Empty(t, preview())
}
