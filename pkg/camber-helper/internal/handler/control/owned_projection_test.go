package control

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestOwnedProjectionControlOverviewAndMarkRead(t *testing.T) {
	d, _, _ := openFixture(t)
	require.NoError(t, d.s.nav.EnableOwnedProjections(t.Context()))
	id := "legacy-native"
	_, err := d.Open(t.Context(), methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	updates := make(chan int64, 16)
	listenerDone := make(chan struct{})
	go func() {
		defer close(listenerDone)
		RunOwnedOverview(ctx, d.s.nav, func(change methods.ConversationOverviewDidChange) {
			updates <- change.Revision
		}, nil)
	}()
	readRevision := func() int64 {
		select {
		case revision := <-updates:
			return revision
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for overview revision")
			return 0
		}
	}
	initial := readRevision()
	const visibleClaim = "desktop:visible"
	require.NoError(t, d.RenewVisibility(ctx, id, visibleClaim, true, false))
	assert.False(t, d.OwnedCompletionViewed(id))
	release, err := d.s.lockConversation(ctx, id)
	require.NoError(t, err)
	require.NoError(t, d.SetVisible(ctx, id, visibleClaim, true))
	assert.True(t, d.OwnedCompletionViewed(id))
	require.NoError(t, d.SetVisible(ctx, id, visibleClaim, false))
	assert.False(t, d.OwnedCompletionViewed(id))
	require.NoError(t, d.s.nav.OwnedWrite(ctx, id, func(tx *acpnav.OwnedTx) error {
		// The Phase 2 recovery index expects a matched pair.
		if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: "test-turn"}); err != nil {
			return err
		}
		_, err := tx.Append("turnEnded", methods.ConversationTurnEnded{TurnID: "test-turn", Status: "completed"})
		return err
	}))
	release()
	assert.Greater(t, readRevision(), initial)
	snapshot, err := d.s.nav.OwnedOverview(ctx, nil, func(candidate, _ string) bool { return candidate == id })
	require.NoError(t, err)
	require.Len(t, snapshot.Summaries, 1)
	seq := snapshot.Summaries[0].UnreadThrough
	require.Positive(t, seq)
	p := methods.ConversationMarkRead{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, ThroughSeq: seq}
	rejection := errors.New("target out of scope")
	_, err = d.MarkRead(WithOwnedSourceCheck(ctx, func() error { return rejection }), &p)
	require.ErrorIs(t, err, rejection)
	ack, err := d.MarkRead(ctx, &p)
	require.NoError(t, err)
	again, err := d.MarkRead(ctx, &p)
	require.NoError(t, err)
	assert.Equal(t, ack, again)
	_, err = d.MarkRead(WithOwnedSourceCheck(ctx, func() error { return rejection }), &p)
	require.ErrorIs(t, err, rejection, "an existing receipt still needs authorization")
	assert.Greater(t, readRevision(), snapshot.Revision)
	final, err := d.s.nav.OwnedOverview(ctx, nil, func(candidate, _ string) bool { return candidate == id })
	require.NoError(t, err)
	assert.Zero(t, final.Summaries[0].UnreadThrough)
	cancel()
	<-listenerDone
}

func TestOwnedCompletionEligibility(t *testing.T) {
	d, _, _ := openFixture(t)
	ctx := t.Context()
	const id = "legacy-native"
	require.NoError(t, d.s.nav.EnableOwnedProjections(ctx))
	_, err := d.Open(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
	require.NoError(t, err)
	for _, tc := range []struct {
		status         string
		queued, notify bool
	}{{"completed", false, true}, {"completed", true, false}, {"cancelled", false, false}} {
		turn := uuid.NewString()
		require.NoError(t, d.s.nav.OwnedWrite(ctx, id, func(tx *acpnav.OwnedTx) error {
			if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: turn}); err != nil {
				return err
			}
			_, err := tx.Append("turnEnded", methods.ConversationTurnEndedV2{ConversationTurnEnded: methods.ConversationTurnEnded{TurnID: turn, Status: tc.status}, QueuePending: tc.queued})
			return err
		}))
		snapshot, err := d.s.nav.OwnedOverview(ctx, nil, func(candidate, _ string) bool { return candidate == id })
		require.NoError(t, err)
		require.Len(t, snapshot.Summaries, 1)
		actual := snapshot.Summaries[0].NotifyCompletion
		require.NotNil(t, actual)
		assert.Equal(t, tc.notify, *actual, "%s queued=%t", tc.status, tc.queued)
	}
}

func TestOwnedProjectionCLIRedaction(t *testing.T) {
	h := acpproxy.NewHandler(nil, nil, nil)
	h.EnableOwnedCallerTokens()
	token := h.CallerToken("owned")
	restart := acpproxy.NewHandler(nil, nil, nil)
	restart.EnableOwnedCallerTokens()
	d := &OwnedSessions{s: &Service{callers: restart}}
	data := json.RawMessage(`{"detail":"` + token + `","unrelated":"retained"}`)
	err := d.RedactOwnedCLIError(&jsonrpc2.WireError{Code: -32040, Message: "CLI error " + token, Data: &data})
	var wire *jsonrpc2.WireError
	require.ErrorAs(t, err, &wire)
	assert.EqualValues(t, -32040, wire.Code)
	assert.Equal(t, "CLI error [redacted]", wire.Message)
	require.NotNil(t, wire.Data)
	assert.JSONEq(t, `{"detail":"[redacted]","unrelated":"retained"}`, string(*wire.Data))

	err = d.RedactOwnedCLIError(&methods.JSONRPCError{
		Code: methods.CamberErrorCodeEntityInvalid, Message: "bad " + token,
		Data: &methods.JSONRPCErrorData{UserConfig: &methods.UserConfigData{FilePath: "/tmp/" + token}},
	})
	var rpc *methods.JSONRPCError
	require.ErrorAs(t, err, &rpc)
	assert.Equal(t, methods.CamberErrorCodeEntityInvalid, rpc.Code)
	assert.Equal(t, "bad [redacted]", rpc.Message)
	require.NotNil(t, rpc.Data)
	require.NotNil(t, rpc.Data.UserConfig)
	assert.Equal(t, "/tmp/[redacted]", rpc.Data.UserConfig.FilePath)
}
