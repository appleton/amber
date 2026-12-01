package remoteaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestControlPollPagesWithoutLosingEvents(t *testing.T) {
	l := NewSessionLog()
	start := l.ControlCursor("agent", "session")
	for i := 0; i < 8; i++ {
		l.Publish("agent", "session", map[string]any{"text": strings.Repeat("a", 100000)})
	}
	cursor := start
	count := 0
	pages := 0
	for {
		page, err := l.Poll("agent", "session", cursor)
		require.NoError(t, err)
		require.False(t, page.ResetRequired)
		count += len(page.Events)
		pages++
		cursor = page.NextCursor
		if !page.HasMore {
			break
		}
	}
	assert.Equal(t, 8, count)
	assert.Greater(t, pages, 1)
}

func TestRemoteClientsCannotInvokeLocalControl(t *testing.T) {
	assert.False(t, MethodAllowed("camber/control/dispatch"))
	assert.False(t, MethodAllowed("camber/control/handshake"))
	assert.True(t, MethodAllowed("camber/conversation/sendBlocks"))
}
func TestControlPollBindsSessionAndEpoch(t *testing.T) {
	l := NewSessionLog()
	cursor := l.ControlCursor("agent", "session")
	_, err := l.Poll("agent", "other", cursor)
	require.ErrorContains(t, err, "different conversation")
	restarted := NewSessionLog()
	page, err := restarted.Poll("agent", "session", cursor)
	require.NoError(t, err)
	assert.True(t, page.ResetRequired)
}
func TestControlPollBoundsCompletedTurn(t *testing.T) {
	l := NewSessionLog()
	start := l.ControlCursor("agent", "session")
	l.Publish("agent", "session", map[string]any{"text": "A"})
	end := l.ControlCursor("agent", "session")
	l.Publish("agent", "session", map[string]any{"text": "B"})
	l.BeginTurn("agent", "session")
	page, err := l.PollBetween("agent", "session", start, end)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	assert.Equal(t, end, page.NextCursor)
	assert.False(t, page.TurnActive)
}
func TestControlPollReportsEvictionAndPreservesSnapshotSuffix(t *testing.T) {
	l := NewSessionLog()
	cursor := l.ControlCursor("agent", "session")
	for i := 0; i < sessionLogBufferCap+2; i++ {
		l.Publish("agent", "session", map[string]any{"text": "a"})
	}
	page, err := l.Poll("agent", "session", cursor)
	require.NoError(t, err)
	assert.True(t, page.ResetRequired)
	assert.Empty(t, page.Events)
	snapshot, err := l.Poll("agent", "session", "")
	require.NoError(t, err)
	assert.True(t, snapshot.ResetRequired)
	assert.NotEmpty(t, snapshot.Events)
}

func TestControlPollRedactsBeforeTruncating(t *testing.T) {
	const token = "SECRETTOKEN0123456789ABCDEF"
	// The token straddles the point where reduction cuts a text field, so
	// redacting only the reduced output would leave its prefix behind.
	text := strings.Repeat("a", controlTextCap-10) + token + strings.Repeat("b", 3*controlEventCap)
	l := NewSessionLog()
	start := l.ControlCursor("agent", "session")
	l.Publish("agent", "session", map[string]any{"text": text})
	prefix := token[:10]

	unredacted, err := l.PollBetween("agent", "session", start, "")
	require.NoError(t, err)
	require.Len(t, unredacted.Events, 1)
	require.Equal(t, 1, unredacted.ReducedEvents)
	raw, err := json.Marshal(unredacted.Events[0])
	require.NoError(t, err)
	require.Contains(t, string(raw), prefix, "the cut lands inside the token")
	require.NotContains(t, string(raw), token)

	redact := func(data []byte) []byte { return bytes.ReplaceAll(data, []byte(token), []byte("[redacted]")) }
	page, err := l.PollBetweenRedacted("agent", "session", start, "", redact)
	require.NoError(t, err)
	require.Len(t, page.Events, 1)
	assert.Equal(t, 1, page.ReducedEvents)
	raw, err = json.Marshal(page.Events[0])
	require.NoError(t, err)
	assert.NotContains(t, string(raw), prefix)
	assert.Contains(t, string(raw), "[redacted]")
	assert.Contains(t, string(raw), `"_camber":{`)
	assert.LessOrEqual(t, len(raw), controlEventCap)
}

func TestDaemonControlLongPoll(t *testing.T) {
	dir := t.TempDir()
	stop, err := StartDaemonControl(t.Context(), dir, "instance", "test", func(ctx context.Context, _ json.RawMessage) (any, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(30 * time.Second):
			return "unchanged", nil
		}
	})
	require.NoError(t, err)
	defer stop()
	c, err := net.Dial("unix", filepath.Join(dir, "cli.sock"))
	require.NoError(t, err)
	defer c.Close()
	require.NoError(t, c.SetDeadline(time.Now().Add(40*time.Second)))
	_, err = c.Write([]byte(`{"jsonrpc":"2.0","id":1,"instanceId":"instance","method":"camber/control/dispatch"}` + "\n"))
	require.NoError(t, err)
	var out struct{ Result string }
	require.NoError(t, json.NewDecoder(c).Decode(&out))
	assert.Equal(t, "unchanged", out.Result)
}
