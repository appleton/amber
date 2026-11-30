package remoteaccess

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestSessionLog(t *testing.T) *SessionLog {
	t.Helper()
	return NewSessionLog()
}

// A failed load stays private. Both a fresh viewer and a reconnected viewer
// can page through an imported transcript longer than the old replay buffer.
func TestDurableHistoryAcrossLoadAndLiveUpdates(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "profile", "nav.db")
	open := func() *acpnav.Server {
		store, err := acpnav.OpenOwned(ctx, path)
		require.NoError(t, err)
		nav := acpnav.NewServer()
		nav.SetStore(store)
		return nav
	}
	nav := open()
	const id = "chat"
	row := methods.ACPNavConversation{ID: id, AgentServer: "agent", SessionID: "session", Cwd: "/repo", WorkspacePath: "/repo"}
	_, err := nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: row}, nil)
	require.NoError(t, err)
	binding := methods.ConversationBindingIdentity{AgentServer: row.AgentServer, SessionID: row.SessionID, LegID: "current"}
	const total = 4099
	frames := make([]json.RawMessage, total)
	for i := range frames {
		frames[i] = json.RawMessage(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"chunk %d"}}}}`, i))
	}
	start := func() *acpnav.OwnedImport {
		a, err := nav.BeginOwnedImport(ctx, id, binding, 0, false)
		require.NoError(t, err)
		return a
	}
	a := start()
	require.NoError(t, a.Stage(ctx, 0, frames[:1]))
	require.NoError(t, a.Abort(ctx))
	_, _, err = nav.OwnedInspectPage(ctx, id, 0, 128)
	require.ErrorIs(t, err, acpnav.ErrOwnedNotFound)
	a = start()
	for i := 0; i < total; i += 128 {
		require.NoError(t, a.Stage(ctx, int64(i), frames[i:min(i+128, total)]))
	}
	require.NoError(t, a.Promote(ctx, total, row.Cwd, nil, nil))
	head, _, err := nav.OwnedInspectPage(ctx, id, 0, 128)
	require.NoError(t, err)
	require.NoError(t, nav.OwnedWrite(ctx, id, func(tx *acpnav.OwnedTx) error { _, err := tx.Append("acp", frames[0]); return err }))
	require.NoError(t, nav.Close())
	nav = open()
	defer nav.Close()
	_, tail, err := nav.OwnedInspectPage(ctx, id, head, 128)
	require.NoError(t, err)
	require.Len(t, tail, 1)
	assert.JSONEq(t, string(frames[0]), string(tail[0].Data))
	latest, empty, err := nav.OwnedV2Page(ctx, id, head+1, 128)
	require.NoError(t, err)
	assert.Equal(t, head+1, latest)
	assert.Empty(t, empty)
	_, _, err = nav.OwnedV2Page(ctx, id, latest+1, 128)
	require.ErrorIs(t, err, acpnav.ErrOwnedCursorAhead)
	_, _, err = nav.OwnedV2Page(ctx, "missing", 0, 128)
	require.ErrorIs(t, err, acpnav.ErrOwnedNotFound)
	var last int64
	count := 0
	for last < head {
		_, page, err := nav.OwnedInspectPage(ctx, id, last, 128)
		require.NoError(t, err)
		require.NotEmpty(t, page)
		for _, event := range page {
			require.Equal(t, last+1, event.Seq)
			last = event.Seq
			if last <= head && event.Kind == "acp" {
				require.Less(t, count, total)
				require.JSONEq(t, string(frames[count]), string(event.Data))
				count++
			}
		}
	}
	assert.Equal(t, total, count)
}
