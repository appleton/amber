package control

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// A completed prompt can keep emitting background tool updates after its
// conversation is archived (including by worktree removal). Exercise the
// installed capture hook so wire-error conversion cannot hide the sentinel
// from the elected driver's storage-fault handling.
func TestOwnedCaptureAfterArchive(t *testing.T) {
	s, f := fixture(t)
	ctx := t.Context()
	a := &ownedTestAgent{fakeAgent: f, prompts: make(chan string, 2), release: make(chan struct{}, 2)}
	s.agent = a
	faults := make(chan error, 1)
	require.NoError(t, s.SetupOwnedHost(ctx, &glsp.Context{
		Context: ctx, Notify: func(context.Context, string, any) error { return nil },
	}, func(err error) { faults <- err }))
	t.Cleanup(func() { s.owned.cancel(context.Canceled); s.WaitOwnedTurns() })
	require.NoError(t, s.SeedOwned(ctx, "removed", "test", t.TempDir()))
	// Use a distinct provider binding for the unrelated conversation.
	require.NoError(t, s.SeedOwned(ctx, "unrelated", "other", t.TempDir()))
	send := func(id string) {
		t.Helper()
		_, err := s.OwnedSend(ctx, &methods.ConversationSend{
			ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()},
			Text:                id, Dispatch: "start",
		})
		require.NoError(t, err)
		require.Equal(t, id, receiveReplacement(t, a.prompts))
		a.release <- struct{}{}
		s.WaitOwnedTurns()
	}
	send("removed")
	head, events, err := s.nav.OwnedHeadPage(ctx, "removed", 0, 128)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	require.Equal(t, "turnEnded", events[len(events)-1].Kind)
	_, err = s.nav.ArchiveConversation(ctx, &methods.ACPNavArchiveConversationParams{ConversationID: "removed"}, s.owned.g)
	require.NoError(t, err)
	// Keep the real stale route, as provider notifications can outlive a turn.
	require.Equal(t, "removed", s.owned.routes[sessionKey{"test", "session"}])
	late := json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session","update":{"sessionUpdate":"tool_call_update","toolCallId":"background","status":"completed"}}}`)
	for range 2 {
		require.NoError(t, a.capture("test", "session", late))
	}
	assert.NoError(t, context.Cause(s.owned.ctx))
	assert.Empty(t, faults)
	afterHead, afterEvents, err := s.nav.OwnedInspectPage(ctx, "removed", 0, 128)
	require.NoError(t, err)
	assert.Equal(t, head, afterHead)
	assert.Equal(t, events, afterEvents)

	// A fresh command and its captured output must still complete normally.
	send("unrelated")
	_, unrelatedEvents, err := s.nav.OwnedHeadPage(ctx, "unrelated", 0, 128)
	require.NoError(t, err)
	require.Len(t, unrelatedEvents, 4)
	assert.Equal(t, "acp", unrelatedEvents[2].Kind)
	assert.Equal(t, "turnEnded", unrelatedEvents[3].Kind)
	assert.NoError(t, context.Cause(s.owned.ctx))
	assert.Empty(t, faults)
}
