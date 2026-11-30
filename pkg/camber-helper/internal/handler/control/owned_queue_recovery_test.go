package control

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestOwnedTurnQueueRecovery(t *testing.T) {
	ctx := context.Background()
	d, _, db := openFixture(t)
	_, err := d.Open(ctx, methods.ConversationOpen{ConversationID: actionID, Intent: "view"}, "")
	require.NoError(t, err)
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	require.NoError(t, installRecoveryIndex(ctx, tx))
	_, err = turnRecoveryProjections(ctx, tx, true)
	require.NoError(t, err)
	_, err = turnRecoveryProjections(ctx, tx, true)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	items := []ownedPrompt{}
	for _, label := range []string{"a", "b", "c"} {
		p := actionSend("queue", label)
		id := uuid.NewString()
		p.ItemID = &id
		items = append(items, ownedPrompt{ConversationSend: methods.ConversationSend{ConversationCommand: p.ConversationCommand, Text: label}, rich: p})
	}
	require.NoError(t, d.s.nav.OwnedWrite(ctx, actionID, func(tx *acpnav.OwnedTx) error {
		for _, q := range items {
			if _, err := q.appendQueue(tx, "added", nil); err != nil {
				return err
			}
		}
		if _, err := items[2].appendQueue(tx, "moved", items[0].rich.ItemID); err != nil {
			return err
		}
		items[0].Text = "edited"
		_, err := items[0].appendQueue(tx, "edited", nil)
		return err
	}))
	tx, err = db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	for _, i := range []int{2, 0, 1} {
		var data []byte
		var id string
		require.NoError(t, tx.QueryRowContext(ctx, "SELECT item_id,data_json FROM owned_queue ORDER BY position LIMIT 1").Scan(&id, &data))
		require.Equal(t, items[i].CommandID, id)
		require.NoError(t, recoverTurnQueueItem(ctx, tx, actionID, data))
	}
	require.NoError(t, tx.Commit())
	rows := actionEvents(t, d, 0)
	require.GreaterOrEqual(t, len(rows), 3)
	for _, row := range rows[len(rows)-3:] {
		require.Contains(t, string(row.Data), `"action":"dropped"`)
		require.Contains(t, string(row.Data), `"content":`)
	}
	var revision int64
	require.NoError(t, d.s.nav.ReadControlState(ctx, "ownedQueueRevision/"+actionID, &revision))
	require.Equal(t, rows[len(rows)-1].Seq, revision)
}

func TestOwnedTurnRecoverStagedFrame(t *testing.T) {
	ctx := t.Context()
	d, _, db := openFixture(t)
	_, err := d.Open(ctx, methods.ConversationOpen{ConversationID: actionID, Intent: "view"}, "")
	require.NoError(t, err)
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer tx.Rollback()
	require.NoError(t, installRecoveryIndex(ctx, tx))
	_, err = tx.ExecContext(ctx, steerFrameSchema)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	require.NoError(t, d.s.nav.OwnedWrite(ctx, actionID, func(tx *acpnav.OwnedTx) error {
		if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: "active"}); err != nil {
			return err
		}
		return tx.PutReceipt("steer", "digest", "pending", nil)
	}))
	st := &ownedSteerStage{id: actionID}
	d.s.owned.steerStages.Store(sessionKey{"test", "session"}, st)
	require.NoError(t, d.s.captureOwnedTurnFrame("test", "session", []byte(finalFrame)))
	require.Len(t, actionEvents(t, d, 0), 1)
	for range 2 {
		tx, err := db.BeginTx(ctx, nil)
		require.NoError(t, err)
		require.NoError(t, RecoverOwnedSteerFrames(ctx, tx))
		require.NoError(t, recoverTurns(ctx, tx))
		require.NoError(t, tx.Commit())
	}
	rows := actionEvents(t, d, 0)
	require.Equal(t, []string{"turnStarted", "acp", "turnEnded"}, kinds(rows))
	require.JSONEq(t, finalFrame, string(rows[1].Data))
	require.Contains(t, string(rows[2].Data), "interrupted")
}
