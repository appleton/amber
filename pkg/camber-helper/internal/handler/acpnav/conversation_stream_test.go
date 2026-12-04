package acpnav

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestStandaloneNavigationSchema(t *testing.T) {
	ctx := t.Context()
	for _, standalone := range []bool{false, true} {
		name := "desktop"
		wantTables := 0
		if standalone {
			name = "standalone"
			wantTables = 3
		}
		t.Run(name, func(t *testing.T) {
			s := newTestServer(t, ctx)
			if standalone {
				require.NoError(t, s.EnableOwnedSchema(ctx))
				require.NoError(t, s.EnableOwnedSchema(ctx))
			}
			var version int64
			require.NoError(t, s.store.db.QueryRowContext(ctx, "SELECT version FROM acp_nav_migrations").Scan(&version))
			assert.EqualValues(t, 20260716120000, version, "last shared navigation migration")
			var count int
			require.NoError(t, s.store.db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type='table'
				AND name IN ('owned_conversations','conversation_events','conversation_receipts')`).Scan(&count))
			assert.Equal(t, wantTables, count)
		})
	}
}

func TestOwnedConversationPage(t *testing.T) {
	ctx := t.Context()
	server := newTestServer(t, ctx)
	require.NoError(t, server.EnableOwnedSchema(ctx))
	const id = "demo"
	seedOwnedRow(t, server, id)
	seedOwnedRow(t, server, "legacy")

	raw := json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":{"futureField":1234567890123456789}}`)
	init := func(tx *OwnedTx) error {
		_, err := tx.Append(methods.ConversationKindACP, raw)
		return err
	}
	require.NoError(t, server.EnrollOwned(ctx, id, init))
	require.NoError(t, server.EnrollOwned(ctx, id, init))
	list, err := server.OwnedList(ctx)
	require.NoError(t, err)
	assert.Equal(t, []methods.ConversationSummary{{ConversationID: id, Title: id, AgentServer: "fixture"}}, list)
	_, _, err = server.OwnedHeadPage(ctx, "legacy", 0, 1)
	require.ErrorIs(t, err, ErrOwnedNotFound)

	require.NoError(t, server.OwnedWrite(ctx, id, func(tx *OwnedTx) error {
		for range methods.ConversationPageSize {
			if _, err := tx.Append(methods.ConversationKindACP, raw); err != nil {
				return err
			}
		}
		return nil
	}))
	head, page, err := server.OwnedHeadPage(ctx, id, 0, methods.ConversationPageSize)
	require.NoError(t, err)
	require.Len(t, page, methods.ConversationPageSize)
	assert.EqualValues(t, 129, head)
	for i, event := range page {
		assert.EqualValues(t, i+1, event.Seq)
		assert.Equal(t, id, event.ConversationID)
		assert.Equal(t, raw, event.Data)
	}
	head, page, err = server.OwnedHeadPage(ctx, id, 128, methods.ConversationPageSize)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, head, page[0].Seq)
	_, page, err = server.OwnedHeadPage(ctx, id, head, 1)
	require.NoError(t, err)
	assert.Equal(t, []methods.ConversationEvent{}, page)
	_, _, err = server.OwnedHeadPage(ctx, id, head+1, 1)
	require.ErrorIs(t, err, ErrOwnedCursorAhead)
}

func TestOwnedConcurrentAppends(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "nav.db")
	// Separate handles exercise SQLite's writer reservation in addition to
	// the per-store parent-links lock.
	var servers []*Server
	for range 2 {
		store, err := Open(ctx, dbPath)
		require.NoError(t, err)
		s := NewServer()
		s.SetStore(store)
		require.NoError(t, s.EnableOwnedSchema(ctx))
		t.Cleanup(func() { require.NoError(t, s.Close()) })
		servers = append(servers, s)
	}
	seedOwnedRow(t, servers[0], "demo")
	require.NoError(t, servers[0].EnrollOwned(ctx, "demo", nil))
	const writers = 16
	start := make(chan struct{})
	results := make(chan error, writers)
	for i := range writers {
		server := servers[i%2]
		go func() {
			<-start
			results <- server.OwnedWrite(ctx, "demo", func(tx *OwnedTx) error {
				_, err := tx.Append(methods.ConversationKindTurnStarted, methods.ConversationTurnStarted{TurnID: "turn"})
				return err
			})
		}()
	}
	close(start)
	for range writers {
		assert.NoError(t, <-results)
	}
	head, events, err := servers[0].OwnedHeadPage(ctx, "demo", 0, writers)
	require.NoError(t, err)
	assert.EqualValues(t, writers, head)
	require.Len(t, events, writers)
	for i, event := range events {
		assert.EqualValues(t, i+1, event.Seq)
	}
}

func TestOwnedReceiptRollbackAndRecovery(t *testing.T) {
	ctx := t.Context()
	server := newTestServer(t, ctx)
	require.NoError(t, server.EnableOwnedSchema(ctx))
	seedOwnedRow(t, server, "demo")
	require.NoError(t, server.EnrollOwned(ctx, "demo", nil))
	aborted := errors.New("abort")
	err := server.OwnedWrite(ctx, "demo", func(tx *OwnedTx) error {
		if err := tx.PutReceipt("cmd", "digest", "pending", nil); err != nil {
			return err
		}
		if _, err := tx.Append(methods.ConversationKindTurnStarted, methods.ConversationTurnStarted{TurnID: "turn"}); err != nil {
			return err
		}
		return aborted
	})
	require.ErrorIs(t, err, aborted)
	require.NoError(t, server.OwnedWrite(ctx, "demo", func(tx *OwnedTx) error {
		_, state, _, err := tx.Receipt("cmd")
		require.NoError(t, err)
		assert.Empty(t, state)
		seq, err := tx.Append(methods.ConversationKindTurnStarted, methods.ConversationTurnStarted{TurnID: "turn"})
		require.NoError(t, err)
		assert.EqualValues(t, 1, seq)
		return tx.PutReceipt("cmd", "digest", "pending", nil)
	}))
	_, err = server.store.db.ExecContext(ctx, "UPDATE conversations SET archived=1 WHERE id='demo'")
	require.NoError(t, err)
	_, _, err = server.OwnedHeadPage(ctx, "demo", 0, 1)
	require.ErrorIs(t, err, ErrOwnedNotFound)
	require.NoError(t, server.WalkOwnedForRecovery(ctx, func(id string, tx *OwnedTx) error {
		assert.Equal(t, "demo", id)
		if err := tx.FailPending(); err != nil {
			return err
		}
		digest, state, out, err := tx.Receipt("cmd")
		require.NoError(t, err)
		assert.Equal(t, "digest", digest)
		assert.Equal(t, "error", state)
		assert.Contains(t, string(out), "DELIVERY_UNKNOWN")
		assert.ErrorIs(t, tx.PutReceipt("cmd", "digest", "ok", json.RawMessage(`{}`)), ErrOwnedReceiptConflict)
		return tx.SetControlRecord("conversation/"+id, map[string]string{"status": "interrupted"})
	}))
	var record map[string]string
	require.NoError(t, server.ReadControlState(ctx, "conversation/demo", &record))
	assert.Equal(t, "interrupted", record["status"])
}

func seedOwnedRow(t *testing.T, server *Server, id string) {
	t.Helper()
	require.NoError(t, server.store.UpsertConversation(context.Background(), methods.ACPNavConversation{
		ID: id, AgentServer: "fixture", Title: id, WorkspacePath: "/repo",
	}))
}
