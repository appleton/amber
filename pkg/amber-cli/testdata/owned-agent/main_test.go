package main

import (
	"bytes"
	"encoding/json"
	"io"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFixtureHistoryModes(t *testing.T) {
	for _, tc := range []struct {
		name      string
		persisted bool
	}{
		{name: "stateless"},
		{name: "persisted", persisted: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			history := ""
			if tc.persisted {
				history = filepath.Join(t.TempDir(), "history")
			}
			start := func(output io.Writer) *fixture {
				agent := &fixture{history: history, sessions: make(map[string]*session), output: json.NewEncoder(output)}
				if tc.persisted {
					require.NoError(t, agent.loadHistory())
				}
				return agent
			}

			var live bytes.Buffer
			agent := start(&live)
			newSession := request{Method: "session/new", ID: json.RawMessage("1")}
			newSession.Params.Cwd = "/fixture-workspace"
			agent.open(t.Context(), newSession)
			assert.JSONEq(t, `{"jsonrpc":"2.0","id":1,"result":{"sessionId":"session-1"}}`, live.String())
			live.Reset()

			// A host-injected prompt block must not enter the fixture history.
			require.NoError(t, agent.prompt(t.Context(), "session-1", []json.RawMessage{
				json.RawMessage(`{"type":"text","text":"fixture hello"}`),
				json.RawMessage(`{"type":"text","text":"synthetic private input"}`),
			}, &turn{}))
			deltas := live.String()
			assert.Contains(t, deltas, "Fixture first.")
			assert.Contains(t, deltas, "Fixture final.")

			var replay bytes.Buffer
			restarted := start(&replay)
			load := request{Method: "session/load", ID: json.RawMessage("2")}
			load.Params.SessionID = "session-1"
			restarted.open(t.Context(), load)
			if tc.persisted {
				// Check that load genuinely replays history. The attach test
				// expects the helper to suppress this same replay on restore.
				assert.Contains(t, replay.String(), "user_message_chunk")
				assert.Contains(t, replay.String(), deltas)
				assert.NotContains(t, replay.String(), "synthetic private input")
				assert.Contains(t, replay.String(), `"result":{}`)
			} else {
				assert.Contains(t, replay.String(), "fixture history unavailable")
			}
			replay.Reset()
			restarted.open(t.Context(), newSession)
			wantID := "session-1"
			if tc.persisted {
				wantID = "session-2"
			}
			assert.Contains(t, replay.String(), `"sessionId":"`+wantID+`"`)
		})
	}
}
