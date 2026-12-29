package acpnav

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/amber/pkg/common/identity"
)

// A helper that cannot interpret a newer writer's ledger must refuse it
// without consuming its reserved sequence space. The legacy reader can
// still open the same database and read both frozen legs.
func TestOwnedUpgradeFutureLedger(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "state", "nav.db")
	store, err := OpenOwned(ctx, path)
	require.NoError(t, err)
	seed, err := os.ReadFile("../../../../amber-cli/testdata/legacy-nav/seed.sql")
	require.NoError(t, err)
	_, err = store.db.Exec(string(seed))
	require.NoError(t, err)
	history, err := store.ConversationHistory(ctx, "legacy-multileg")
	require.NoError(t, err)
	require.Len(t, history.Legs, 2)
	peer, err := OpenOwnedPeer(ctx, path)
	require.NoError(t, err)
	defer peer.Close()
	_, err = store.db.Exec(`INSERT INTO owned_conversations VALUES('legacy-multileg');
	INSERT INTO conversation_events VALUES('legacy-multileg',1,'2026-01-01','futureExtension','{"future":true}');
	UPDATE owned_schema SET version=9001`)
	require.NoError(t, err)
	require.NoError(t, store.Close())
	server := NewServer()
	server.SetStore(peer)
	require.ErrorContains(t, server.EnableOwnedProjections(ctx), "unsupported owned schema version")
	_, err = OpenOwnedPeer(ctx, path)
	require.ErrorContains(t, err, "unsupported owned schema version")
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

func TestDesktopUpgradeCopiesCommittedWALAndLeavesSourceUntouched(t *testing.T) {
	ctx := t.Context()
	if path := identity.Getenv("AMBER_TEST_LIVE_WAL_SNAPSHOT"); path != "" {
		live, err := vacuumLiveWAL(ctx, path, filepath.Join(t.TempDir(), "live-snapshot.db"))
		require.NoError(t, err)
		require.True(t, live)
		_, err = PrepareDesktopStore(ctx, path)
		require.NoError(t, err)
		return
	}
	path := filepath.Join(t.TempDir(), "legacy ?#.db")
	store, err := Open(ctx, filepath.Join(filepath.Dir(path), "seed.db"))
	require.NoError(t, err)
	require.NoError(t, store.Close())
	require.NoError(t, os.Rename(filepath.Join(filepath.Dir(path), "seed.db"), path))
	source, err := sql.Open("sqlite3", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw"}).String())
	require.NoError(t, err)
	defer source.Close()
	_, err = source.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE witness(n INTEGER); INSERT INTO witness VALUES(1)")
	require.NoError(t, err)
	writer, err := source.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = writer.Exec("INSERT INTO witness VALUES(2)")
	require.NoError(t, err)
	before := map[string][32]byte{}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(path + suffix)
		require.NoError(t, err)
		before[suffix] = sha256.Sum256(b)
	}
	// POSIX database locks belong to a process. Put the copier in a separate
	// process, as when the owner launches the new app alongside main.
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDesktopUpgradeCopiesCommittedWALAndLeavesSourceUntouched$")
	child.Env = append(os.Environ(), "AMBER_TEST_LIVE_WAL_SNAPSHOT="+path)
	out, err := child.CombinedOutput()
	require.NoError(t, err, "%s", out)
	for suffix, digest := range before {
		b, err := os.ReadFile(path + suffix)
		require.NoError(t, err)
		assert.Equal(t, digest, sha256.Sum256(b), suffix)
	}
	require.NoError(t, writer.Commit())
	copy, err := OpenOwned(ctx, DesktopStorePath(path))
	require.NoError(t, err)
	defer copy.Close()
	assert.Equal(t, 1, storageCount(t, copy, "SELECT sum(n) FROM witness"))
	var origin, when string
	var version int64
	require.NoError(t, copy.db.QueryRow("SELECT source_path,copied_at,legacy_schema_version FROM owned_upgrade_source").Scan(&origin, &when, &version))
	assert.Equal(t, path, origin)
	_, err = time.Parse(time.RFC3339Nano, when)
	require.NoError(t, err)
	var expectedVersion int64
	require.NoError(t, source.QueryRow("SELECT version FROM "+migrationsTable).Scan(&expectedVersion))
	assert.Equal(t, expectedVersion, version)
}

func TestDesktopUpgradeRetriesInterruptedCopyAndDoesNotRecopy(t *testing.T) {
	ctx := t.Context()
	if path := identity.Getenv("AMBER_TEST_INTERRUPTED_SNAPSHOT"); path != "" {
		_, err := PrepareDesktopStore(ctx, path)
		require.NoError(t, err)
		return
	}
	path := filepath.Join(t.TempDir(), "profile.db")
	store, err := Open(ctx, path)
	require.NoError(t, err)
	_, err = store.db.Exec("CREATE TABLE witness(n); INSERT INTO witness VALUES(17)")
	require.NoError(t, err)
	require.NoError(t, store.Close())
	key := bytes.Repeat([]byte{19}, 32)
	require.NoError(t, os.WriteFile(path+".owned-answer-key", key, 0600))
	dest := DesktopStorePath(path)
	stage := filepath.Join(filepath.Dir(dest), ".copy-in-progress")
	// A writer in another process owns the rollback journal. Stop a real
	// first launch during staging and retry after that writer commits.
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Exec("PRAGMA journal_mode=DELETE")
	require.NoError(t, err)
	tx, err := db.Begin()
	require.NoError(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("UPDATE witness SET n=18")
	require.NoError(t, err)
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDesktopUpgradeRetriesInterruptedCopyAndDoesNotRecopy$")
	child.Env = append(os.Environ(), "AMBER_TEST_INTERRUPTED_SNAPSHOT="+path)
	require.NoError(t, child.Start())
	defer child.Process.Kill()
	require.Eventually(t, func() bool {
		_, err := os.Stat(stage)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, child.Process.Kill())
	require.Error(t, child.Wait())
	require.NoFileExists(t, dest)
	require.NoError(t, tx.Commit())
	require.NoError(t, os.WriteFile(filepath.Join(stage, "nav.db"), []byte("partial database"), 0600))
	actual, err := PrepareDesktopStore(ctx, path)
	require.NoError(t, err)
	require.Equal(t, dest, actual)
	require.NoDirExists(t, stage)
	for _, p := range []string{path, dest} {
		kept, err := os.ReadFile(p + ".owned-answer-key")
		require.NoError(t, err)
		require.Equal(t, key, kept)
	}
	original, err := os.Stat(dest)
	require.NoError(t, err)
	store, err = Open(ctx, path)
	require.NoError(t, err)
	_, err = store.db.Exec("UPDATE witness SET n=999")
	require.NoError(t, err)
	require.NoError(t, store.Close())
	actual, err = PrepareDesktopStore(ctx, path)
	require.NoError(t, err)
	require.Equal(t, dest, actual)
	after, err := os.Stat(dest)
	require.NoError(t, err)
	assert.True(t, os.SameFile(original, after))
	owned, err := OpenOwned(ctx, dest)
	require.NoError(t, err)
	defer owned.Close()
	assert.Equal(t, 18, storageCount(t, owned, "SELECT n FROM witness"))
}
