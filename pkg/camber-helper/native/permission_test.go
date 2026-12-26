package native

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodexApprovalChoices(t *testing.T) {
	const command = "item/commandExecution/requestApproval"
	h := &claudeHostFixture{}
	var p codexRequest
	require.NoError(t, json.Unmarshal([]byte(`{"availableDecisions":["acceptForSession",{"acceptWithExecpolicyAmendment":{"execpolicy_amendment":["git","status"]}},{"applyNetworkPolicyAmendment":{"network_policy_amendment":{"host":"example.org","action":"deny"}}},"decline","cancel"]}`), &p))
	opts := codexChoices(command, p)
	require.Len(t, opts, 5)
	assert.Equal(t, "reject_always", opts[2].Kind)
	for id, want := range map[string]any{"allow-once": nil, "allow-session": "acceptForSession", "policy-1": p.AvailableDecisions[1], "policy-2": p.AvailableDecisions[2], "cancel-turn": "cancel", "error": nil, "cancelled": nil, "policy-6": nil} {
		h.setReply(id)
		assert.Equal(t, want, selectPermission(t.Context(), h, "id", nil, opts))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.setReply("allow-session")
	assert.Nil(t, selectPermission(ctx, h, "id", nil, opts))
	assert.Equal(t, "session", selectPermission(t.Context(), h, "id", nil, codexChoices("item/permissions/requestApproval", codexRequest{})))
	assert.Empty(t, codexChoices(command, codexRequest{AvailableDecisions: []any{}}))
}

func TestClaudePermissionSuggestions(t *testing.T) {
	h := &claudeHostFixture{reply: "policy-0"}
	s := &claudeSession{id: "id", driver: &claudeDriver{host: h}}
	var r claudeRequest
	require.NoError(t, json.Unmarshal([]byte(`{"tool_name":"Bash","tool_use_id":"a","input":{"command":"git status"},"permission_suggestions":[{"type":"addRules","behavior":"allow","rules":[{"toolName":"Bash","ruleContent":"git status"}],"destination":"localSettings"}]}`), &r))
	require.Len(t, r.Suggestions, 1)
	answer := s.permission(t.Context(), r)
	require.NotNil(t, answer)
	assert.Equal(t, r.Suggestions, answer["updatedPermissions"])
	assert.Equal(t, r.Input, answer["updatedInput"])
	h.setReply("allow-once")
	assert.NotContains(t, s.permission(t.Context(), r), "updatedPermissions")
	h.setReply("policy-0")
	r.SuppressAlwaysAllow = true
	assert.Nil(t, s.permission(t.Context(), r))
	r.SuppressAlwaysAllow = false
	r.Suggestions[0]["destination"] = "unknown"
	assert.Nil(t, s.permission(t.Context(), r))
}
