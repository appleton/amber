package acpproxy

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnedIngressSplitCallerTokenAndCLIExport(t *testing.T) {
	h := NewHandler(nil, nil, nil)
	legacy := h.CallerToken("before-enable")
	assert.NotContains(t, legacy, ownedCallerTokenPrefix)
	h.EnableOwnedCallerTokens()
	token := h.CallerToken("owner")
	require.True(t, strings.HasPrefix(token, ownedCallerTokenPrefix))
	s := h.NewOwnedSanitizer()
	chunks := []string{"prefix " + token[:3], token[3:17], token[17:26], token[26:] + " suffix"}
	durable := ownedIngressReassemble(t, h, s, chunks, true)
	assert.NotContains(t, durable, token)
	assert.Contains(t, durable, "prefix ")
	assert.Contains(t, durable, " suffix")
	_, ok := h.ResolveCallerToken(token)
	assert.False(t, ok)
	assert.NotContains(t, string(h.RedactCallerTokens([]byte("cli error "+token))), token)

	// Replay the exact provider chunks in a fresh helper with an empty
	// token registry. The marker also protects exact CLI exports.
	restart := NewHandler(nil, nil, nil)
	restart.EnableOwnedCallerTokens()
	replayed := ownedIngressReassemble(t, restart, restart.NewOwnedSanitizer(), chunks, false)
	assert.Equal(t, durable, replayed)
	assert.Equal(t, "export [redacted]", string(restart.RedactCallerTokens([]byte("export "+token))))
	assert.Contains(t, string(NewHandler(nil, nil, nil).RedactCallerTokens([]byte(token))), token,
		"legacy behavior remains exact registry matching")
}

func TestOwnedIngressImportCredentialFieldsAndUnknownData(t *testing.T) {
	h := NewHandler(nil, nil, nil)
	s := h.NewOwnedSanitizer()
	frame := json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"user_message_chunk","content":{"type":"text","text":"visible <context ref=\"camber://host-context.md\">old private token</context>"}}},"unknown":{"wide":9007199254740993}}`)
	clean, err := s.Notification("import", "s", "", frame)
	require.NoError(t, err)
	assert.Contains(t, string(clean), "9007199254740993")
	assert.Contains(t, string(clean), "visible")
	assert.NotContains(t, string(clean), "old private token")

	structured := json.RawMessage(`{"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"user_message_chunk","content":{"type":"resource","resource":{"uri":"camber://host-context.md","text":"retired token","extension":true}}}}}`)
	clean, err = s.Notification("import", "s", "", structured)
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "retired token")
	assert.Contains(t, string(clean), "camber://host-context.md")
	assert.Contains(t, string(clean), `"extension":true`)
	ordinary := json.RawMessage(`{ "unknown": 9007199254740993, "content": "unchanged" }`)
	clean, err = s.Notification("import", "s", "", ordinary)
	require.NoError(t, err)
	assert.Equal(t, ordinary, clean)
	rpc := json.RawMessage(`{"method":"_poolside/mcp/set_input_variable","params":{"sessionId":"s","value":"unset credential","serverName":"host"}}`)
	clean, err = s.Notification("import", "s", "", rpc)
	require.NoError(t, err)
	assert.NotContains(t, string(clean), "unset credential")
	assert.Contains(t, string(clean), "serverName")

	chunks := []string{"real <camber-system-instructions>", "older token after the opening chunk", "</camber-system-", "instructions> prompt"}
	joined := ownedIngressReassemble(t, h, s, chunks, false)
	assert.Equal(t, "real  prompt", joined)
}

func ownedIngressReassemble(t *testing.T, h *Handler, s *OwnedSanitizer, chunks []string, observe bool) string {
	t.Helper()
	var out strings.Builder
	for _, chunk := range chunks {
		raw := ownedDebugTestChunk("s", chunk)
		if observe {
			h.observeOutputForCallerTokens("agent", "s", "message", chunk, raw, false)
		}
		clean, err := s.Notification("gen", "s", "", raw)
		require.NoError(t, err)
		var frame struct {
			Params struct {
				Update struct{ Content struct{ Text string } }
			}
		}
		require.NoError(t, json.Unmarshal(clean, &frame))
		out.WriteString(frame.Params.Update.Content.Text)
	}
	return out.String()
}

func TestOwnedCredentialShapes(t *testing.T) {
	for _, raw := range []string{`{"env":{"SOME_NAME":"fixture-secret"}}`, `{"headers":{"X-Custom":"fixture-secret"}}`, `{"bearerToken":"fixture-secret","privateKey":"fixture-secret","secret":"fixture-secret"}`, `{"url":"https://name:fixture-secret@example.com/path?access_token=fixture-secret"}`, `{"text":"endpoint https://example.com/path?token=fixture-secret failed"}`} {
		var v any
		require.NoError(t, json.Unmarshal([]byte(raw), &v))
		safe, _ := (&OwnedSanitizer{debug: true}).sanitizeOwnedValue(v, nil)
		data, err := json.Marshal(safe)
		require.NoError(t, err)
		require.NotContains(t, string(data), "fixture-secret")
	}
}

func TestStoredTranscriptPreservesToolArgumentsAndText(t *testing.T) {
	s := (&Handler{}).NewOwnedSanitizer()
	for _, raw := range []string{
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"t1","title":"press","rawInput":{"key":"Enter","sort_key":"name","primaryKey":["id"],"nextPageToken":"abc"}}}}`,
		`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Run git clone ssh://git@github.com/org/repo.git then open https://maps.googleapis.com/maps/api/js?key=YOUR_KEY&v=weekly"}}}}`,
		"{\"jsonrpc\":\"2.0\",\"method\":\"session/update\",\"params\":{\"sessionId\":\"s\",\"update\":{\"sessionUpdate\":\"tool_call_update\",\"toolCallId\":\"t1\",\"content\":[{\"type\":\"diff\",\"path\":\"/w/a.ts\",\"oldText\":\"\",\"newText\":\"const r = await fetch(`https://${HOST}/api/users?id=${id}`);\\nconst u = 'https://example.com/cb?state=1&token=' + t;\"}]}}}",
	} {
		clean, err := s.Notification("agent", "s", "session/update", json.RawMessage(raw))
		require.NoError(t, err)
		assert.Equal(t, raw, string(clean))
	}
}

func TestDebugURLFragments(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"https://example.test/#camberDeviceToken=fixture", "https://example.test/"},
		{"https://example.test/#section-2", "https://example.test/#section-2"},
		{"https://example.test/?token=secret#section-2", "https://example.test/#section-2"},
	} {
		assert.Equal(t, tc.want, redactOwnedURL(tc.raw))
	}
}
