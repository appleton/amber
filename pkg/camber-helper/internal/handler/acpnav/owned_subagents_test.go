package acpnav

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnedCodexSubagentStates(t *testing.T) {
	s, _ := newTurnPageTestServer(t)
	_, err := s.store.db.Exec("UPDATE conversations SET session_id='parent' WHERE id='chat'")
	require.NoError(t, err)
	require.NoError(t, s.OwnedWrite(t.Context(), "chat", func(tx *OwnedTx) error {
		update := func(body string) {
			t.Helper()
			projectTestEvent(t, tx, "acp", json.RawMessage(`{"method":"session/update","params":{"sessionId":"parent","update":`+body+`}}`), false)
		}
		check := func(want map[string]string) {
			t.Helper()
			c, err := tx.projectionConversation()
			require.NoError(t, err)
			var metadata struct{ Subagents []ownedSubagent }
			require.NoError(t, json.Unmarshal([]byte(c.metadata), &metadata))
			got := map[string]string{}
			for _, item := range metadata.Subagents {
				got[item.Title] = item.Status
			}
			assert.Equal(t, want, got)
			assert.NotContains(t, c.metadata, "secret")
		}
		projectTestEvent(t, tx, "turnStarted", json.RawMessage(`{"turnId":"one"}`), false)
		update(`{"sessionUpdate":"tool_call","toolCallId":"spawn","_meta":{"codex":{"collaboration":{"tool":"spawnAgent","receiverThreadIds":["a"]}}}}`)
		update(`{"sessionUpdate":"tool_call","toolCallId":"start","_meta":{"codex":{"subagent":{"threadId":"a","activity":"started","path":["root","alpha"]}}}}`)
		check(map[string]string{"alpha": "running"})
		update(`{"sessionUpdate":"tool_call_update","toolCallId":"spawn","rawInput":{"agentsStates":{"a":{"status":"completed","message":"secret"},"b":{"status":"running"}}}}`)
		update(`{"sessionUpdate":"tool_call","toolCallId":"other","_meta":{"codex":{"subagent":{"threadId":"b","activity":"started","path":"/root/beta"}}}}`)
		update(`{"sessionUpdate":"tool_call","toolCallId":"third","_meta":{"codex":{"subagent":{"threadId":"c","activity":"started","path":"/root/gamma"}}}}`)
		check(map[string]string{"alpha": "completed", "beta": "running", "gamma": "running"})
		projectTestEvent(t, tx, "turnEnded", json.RawMessage(`{"turnId":"one","status":"completed"}`), false)
		check(map[string]string{"alpha": "completed", "beta": "running", "gamma": "completed"})
		projectTestEvent(t, tx, "turnStarted", json.RawMessage(`{"turnId":"two"}`), false)
		update(`{"sessionUpdate":"tool_call","toolCallId":"follow","_meta":{"codex":{"subagent":{"threadId":"c","activity":"interacted"}}}}`)
		check(map[string]string{"alpha": "completed", "beta": "running", "gamma": "running"})
		projectTestEvent(t, tx, "turnEnded", json.RawMessage(`{"turnId":"two","status":"interrupted"}`), false)
		check(map[string]string{"alpha": "completed", "beta": "running", "gamma": "interrupted"})
		projectTestEvent(t, tx, "turnStarted", json.RawMessage(`{"turnId":"three"}`), false)
		update(`{"sessionUpdate":"tool_call","toolCallId":"retry","_meta":{"codex":{"subagent":{"threadId":"c","activity":"interacted"}}}}`)
		projectTestEvent(t, tx, "turnEnded", json.RawMessage(`{"turnId":"three","status":"failed"}`), false)
		check(map[string]string{"alpha": "completed", "beta": "running", "gamma": "interrupted"})
		return nil
	}))
}
