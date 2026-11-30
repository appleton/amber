package acpnav

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A helper that cannot interpret a newer writer's ledger must refuse it
// without consuming its reserved sequence space. The legacy reader can
// still open the same database and read both frozen legs.
func TestOwnedUpgradeFutureLedger(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state", "nav.db")
	store, err := OpenOwned(ctx, path)
	require.NoError(t, err)
	seed, err := os.ReadFile("../../../../camber-cli/testdata/legacy-nav/seed.sql")
	require.NoError(t, err)
	_, err = store.db.Exec(string(seed))
	require.NoError(t, err)
	history, err := store.ConversationHistory(ctx, "legacy-multileg")
	require.NoError(t, err)
	require.Len(t, history.Legs, 2)
	_, err = store.db.Exec(`INSERT INTO owned_conversations VALUES('legacy-multileg');
	INSERT INTO conversation_events VALUES('legacy-multileg',1,'2026-01-01','futureExtension','{"future":true}');
	UPDATE owned_schema SET version=9001`)
	require.NoError(t, err)
	require.NoError(t, store.Close())
	_, err = OpenOwned(ctx, path)
	require.ErrorContains(t, err, "unsupported owned schema version")
	legacy, err := Open(ctx, path)
	require.NoError(t, err)
	defer legacy.Close()
	actual, err := legacy.ConversationHistory(ctx, "legacy-multileg")
	require.NoError(t, err)
	require.Equal(t, history, actual)
	require.Equal(t, 9001, storageCount(t, legacy, "SELECT version FROM owned_schema"))
	require.Equal(t, 1, storageCount(t, legacy, `SELECT count(*) FROM conversation_events WHERE conversation_id='legacy-multileg' AND seq=1 AND data_json='{"future":true}'`))
	require.Zero(t, storageCount(t, legacy, "SELECT count(*) FROM pragma_foreign_key_check"))
	var integrity string
	require.NoError(t, legacy.db.QueryRow("PRAGMA integrity_check").Scan(&integrity))
	require.Equal(t, "ok", integrity)
}
