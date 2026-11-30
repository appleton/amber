package acpproxy

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnedAgentProbeCommands(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	var transcript []json.RawMessage
	h.SetOwnedCapture(func(_, _ string, raw json.RawMessage) error { transcript = append(transcript, raw); return nil })
	const early = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"probe","update":{"sessionUpdate":"available_commands_update","availableCommands":[{"name":"go","description":"Go"}]}}}` + "\n"
	const real = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"chat","update":{"sessionUpdate":"available_commands_update","availableCommands":[]}}}` + "\n"
	const reply = `{"jsonrpc":"2.0","id":7,"result":{"sessionId":"probe"}}` + "\n"
	const clear = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"probe","update":{"sessionUpdate":"available_commands_update","availableCommands":[]}}}` + "\n"
	for _, tc := range []struct {
		name, post string
		commands   int
	}{{"preReply", "", 1}, {"replaceEmpty", clear, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			transcript = nil
			tr, r, w := h.ownedReplayIO("agent", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(early+real+reply+tc.post)), io.Discard)
			observeOwnedProbeReader(tr, r.(*ownedCaptureReader))
			require.NoError(t, tr.generation.Bind("chat", "owner", func() error { return nil }))
			_, err := io.WriteString(w, `{"jsonrpc":"2.0","method":"session/new","id":7,"params":{"_meta":{"camber/configProbe":true}}}`)
			require.NoError(t, err)
			bytes, err := io.ReadAll(r)
			require.NoError(t, err)
			assert.Equal(t, real+reply, string(bytes))
			require.Len(t, transcript, 1)
			list, changed := tr.generation.ProbeCommands("probe")
			require.NotNil(t, changed)
			require.NotNil(t, list)
			assert.Len(t, list, tc.commands)
			tr.generation.cache.invalidate()
			<-changed
			list, changed = tr.generation.ProbeCommands("probe")
			assert.Nil(t, list)
			assert.Nil(t, changed)
		})
	}
}
