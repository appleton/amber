package acpproxy

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnedToolCallPreservesOwnerCredential(t *testing.T) {
	h := NewHandler(nil, nil, nil)
	h.approvals = approvals.NewStore()
	h.approvals.EnableInteractions([]byte("test"), func(approvals.OwnedRequest) error { return nil })
	token := h.callerTokenForSession("chat", promptSessionKey{"agent", "s"})
	wire := `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"id","title":"CLI","rawInput":"` + token + `"}}}` + "\n"
	tr, reader, _ := h.ownedReplayIO("agent", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(wire)), io.Discard)
	var captured string
	h.SetOwnedCapture(func(_, _ string, raw json.RawMessage) error { captured = string(raw); return nil })
	require.NoError(t, tr.generation.Bind("s", "chat", func() error { return nil }))
	_, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.Contains(t, captured, "tool_call")
	assert.NotContains(t, captured, token)
	_, ok := h.ResolveCallerToken(token)
	assert.True(t, ok)
}

func TestOwnedInteractionRawNotifications(t *testing.T) {
	const (
		compact  = `{"jsonrpc":"2.0","method":"_poolside/compaction_update","params":{"phase":"start","_meta":{"future":17}}}`
		sdk      = `{"jsonrpc":"2.0","method":"_claude/sdkMessage","params":{"sessionId":"a","message":{"unknown":true}}}`
		standard = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","update":{"sessionUpdate":"compaction_update","status":"started","compactionId":"c"}}}`
		auth     = `{"jsonrpc":"2.0","method":"authenticate/update","params":{"sessionId":"a","message":"login"}}`
		notice   = `{"jsonrpc":"2.0","method":"_poolside/show_message","params":{"sessionId":"a","message":"notice"}}`
		request  = `{"jsonrpc":"2.0","method":"_poolside/elicitation","id":1,"params":{"sessionId":"a"}}`
	)
	for _, tc := range []struct {
		name     string
		sessions []string
		capture  []string
	}{
		{"unique", []string{"a"}, []string{compact, sdk, standard}},
		{"ambiguous", []string{"a", "b"}, []string{sdk, standard}},
		{"no prompt", nil, []string{sdk, standard}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHandler(nil, nil, nil)
			h.approvals = approvals.NewStore()
			h.approvals.EnableInteractions([]byte("test-key"), func(approvals.OwnedRequest) error { return nil })
			for _, session := range tc.sessions {
				h.promptsInFlight[promptSessionKey{"agent", session}] = &activeTurn{}
			}
			h.promptsInFlight[promptSessionKey{"other", "b"}] = &activeTurn{}
			var captured []string
			h.SetOwnedCapture(func(agent, session string, raw json.RawMessage) error {
				assert.Equal(t, "agent", agent)
				assert.Equal(t, "a", session)
				captured = append(captured, strings.TrimSpace(string(raw)))
				return nil
			})
			wire := strings.Join([]string{compact, sdk, standard, auth, notice, request}, "\n") + "\n"
			authUpdates := make(chan map[string]any, 1)
			client := &acpClient{handler: h, agentServer: "agent", notify: func(_ context.Context, method string, params any) {
				assert.Equal(t, authenticateUpdateMethod, method)
				authUpdates <- params.(map[string]any)
			}}
			transport, reader, _ := client.agentReplayIO(&sessionConfigurationCache{}, bufio.NewReader(client.stdoutForACP(strings.NewReader(wire))), io.Discard)
			require.NoError(t, transport.generation.Bind("a", "chat", func() error { return nil }))
			sdkInput, err := io.ReadAll(reader)
			require.NoError(t, err)
			assert.Equal(t, tc.capture, captured)
			assert.Contains(t, string(sdkInput), compactionTransportMethod)
			assert.NotContains(t, string(sdkInput), auth)
			require.NoError(t, client.waitForSessionUpdates(t.Context()))
			require.Len(t, authUpdates, 1)
			assert.Equal(t, "login", (<-authUpdates)["message"])
			assert.Contains(t, string(sdkInput), notice)
			assert.Contains(t, string(sdkInput), request)
		})
	}
}
