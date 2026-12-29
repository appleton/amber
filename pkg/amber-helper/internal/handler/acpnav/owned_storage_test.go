package acpnav

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"

	"github.com/google/uuid"
	"github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The immutable, unversioned DDL from the standalone spike.
//
//go:embed conversation_stream.sql
var spikeDDL string

func TestOwnedStoragePath(t *testing.T) {
	for _, name := range []string{"literal space.db", "literal?mode=ro.db", "literal#fragment.db", "literal%3F.db", "会話.db"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "state")
			path := filepath.Join(dir, name)
			var original os.FileInfo
			for range 2 {
				s, err := OpenOwned(t.Context(), path)
				require.NoError(t, err)
				for _, file := range []string{path, path + "-wal", path + "-shm"} {
					info, err := os.Stat(file)
					require.NoError(t, err)
					assert.EqualValues(t, 0600, info.Mode().Perm())
				}
				info, err := os.Stat(dir)
				require.NoError(t, err)
				assert.EqualValues(t, 0700, info.Mode().Perm())
				info, err = os.Stat(path)
				require.NoError(t, err)
				if original != nil {
					assert.True(t, os.SameFile(original, info))
				}
				original = info
				var mode string
				var fk int
				require.NoError(t, s.db.QueryRow("PRAGMA journal_mode").Scan(&mode))
				require.NoError(t, s.db.QueryRow("PRAGMA foreign_keys").Scan(&fk))
				assert.Equal(t, "wal", mode)
				assert.Equal(t, 1, fk)
				require.NoError(t, s.Close())
				entries, err := os.ReadDir(dir)
				require.NoError(t, err)
				require.Len(t, entries, 1)
				assert.Equal(t, name, entries[0].Name())
			}
		})
	}
}

func TestOwnedUpgrade(t *testing.T) {
	ctx := t.Context()
	const at = "2020-01-01T00:00:00.123456789Z"
	frame := []byte("{ \"foo\":  9007199254740992 }\n")
	ack := []byte("{ \"seq\": 1 }")
	for _, profile := range []string{"legacy", "spike"} {
		t.Run(profile, func(t *testing.T) {
			dir := t.TempDir()
			require.NoError(t, os.Chmod(dir, 0700))
			path := filepath.Join(dir, "nav.db")
			legacy, err := Open(ctx, path)
			require.NoError(t, err)
			srv := NewServer()
			srv.SetStore(legacy)
			seedOwnedRow(t, srv, "old")
			assert.Equal(t, 0, storageCount(t, legacy, "SELECT count(*) FROM sqlite_schema WHERE name LIKE 'owned_%'"))
			if profile == "spike" {
				_, err = legacy.db.Exec(spikeDDL)
				require.NoError(t, err)
				_, err = legacy.db.Exec("INSERT INTO owned_conversations VALUES ('old')")
				require.NoError(t, err)
				_, err = legacy.db.Exec("INSERT INTO conversation_events VALUES ('old',1,?,'acp',?)", at, frame)
				require.NoError(t, err)
				_, err = legacy.db.Exec("INSERT INTO conversation_receipts VALUES ('old','c','sha','ok',?),('old','p','sha2','pending',NULL)", ack)
				require.NoError(t, err)
			}
			require.NoError(t, legacy.Close())
			var id string
			for range 2 {
				store, err := OpenOwned(ctx, path)
				require.NoError(t, err)
				storeID, err := store.OwnedStoreID(ctx)
				require.NoError(t, err)
				_, err = uuid.Parse(storeID)
				require.NoError(t, err)
				if id != "" {
					assert.Equal(t, id, storeID)
				}
				id = storeID
				assert.Equal(t, 1, storageCount(t, store, "SELECT count(*) FROM conversations WHERE id='old' AND title='old' AND workspace_path='/repo' AND agent_server='fixture'"))
				assert.Equal(t, latestOwnedVersion, storageCount(t, store, "SELECT version FROM owned_schema"))
				if profile == "spike" {
					srv.SetStore(store)
					head, page, err := srv.OwnedHeadPage(ctx, "old", 0, 128)
					require.NoError(t, err)
					require.Len(t, page, 1)
					assert.EqualValues(t, 1, head)
					assert.EqualValues(t, 1, page[0].Seq)
					assert.Equal(t, at, page[0].At)
					assert.Equal(t, "acp", page[0].Kind)
					assert.Equal(t, json.RawMessage(frame), page[0].Data)
					assert.Equal(t, 1, storageCount(t, store, "SELECT count(*) FROM conversation_receipts WHERE conversation_id='old' AND command_id='c' AND digest='sha' AND state='ok' AND result_json=?", ack))
					assert.Equal(t, 1, storageCount(t, store, "SELECT count(*) FROM conversation_receipts WHERE conversation_id='old' AND command_id='p' AND digest='sha2' AND state='pending' AND result_json IS NULL"))
				} else {
					assert.Zero(t, storageCount(t, store, "SELECT count(*) FROM owned_conversations"))
				}
				assert.Zero(t, storageCount(t, store, "SELECT count(*) FROM pragma_foreign_key_check"))
				var integrity string
				require.NoError(t, store.db.QueryRow("PRAGMA integrity_check").Scan(&integrity))
				assert.Equal(t, "ok", integrity)
				require.NoError(t, store.Close())
			}
			off, err := Open(ctx, path)
			require.NoError(t, err)
			assert.Equal(t, 20261209000200, storageCount(t, off, "SELECT version FROM acp_nav_migrations"))
			reopenedID, err := off.OwnedStoreID(ctx)
			require.NoError(t, err)
			assert.Equal(t, id, reopenedID)
			require.NoError(t, off.Close())
		})
	}
}

func TestOwnedStorageRejectsIncompatibleSpike(t *testing.T) {
	for _, stmt := range []string{"DROP TABLE conversation_receipts", "CREATE UNIQUE INDEX altered ON conversation_events(seq)", "ALTER TABLE conversation_receipts RENAME COLUMN digest TO other"} {
		t.Run(stmt, func(t *testing.T) {
			srv := newTestServer(t, t.Context())
			_, err := srv.store.db.Exec(spikeDDL)
			require.NoError(t, err)
			_, err = srv.store.db.Exec(stmt)
			require.NoError(t, err)
			require.ErrorContains(t, srv.EnableOwnedSchema(t.Context()), "incompatible")
			assert.Zero(t, storageCount(t, srv.store, "SELECT count(*) FROM sqlite_schema WHERE name='owned_schema'"))
		})
	}
}

func TestOwnedStorageDiskFull(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	path := filepath.Join(dir, "nav.db")
	s, err := OpenOwned(ctx, path)
	require.NoError(t, err)
	s.db.SetMaxOpenConns(1)
	srv := NewServer()
	srv.SetStore(s)
	seedOwnedRow(t, srv, "old")
	require.NoError(t, srv.EnrollOwned(ctx, "old", func(tx *OwnedTx) error { _, err := tx.Append("acp", "committed"); return err }))
	var cap int
	require.NoError(t, s.db.QueryRow("PRAGMA max_page_count="+fmt.Sprint(storageCount(t, s, "PRAGMA page_count"))).Scan(&cap))
	err = srv.OwnedWrite(ctx, "old", func(tx *OwnedTx) error {
		if err := tx.PutReceipt("lost", "digest", "pending", nil); err != nil {
			return err
		}
		_, err := tx.Append("acp", bytes.Repeat([]byte("a"), 2<<20))
		return err
	})
	var sqliteErr sqlite3.Error
	require.ErrorAs(t, err, &sqliteErr)
	assert.Equal(t, sqlite3.ErrFull, sqliteErr.Code)
	require.NoError(t, s.Close())
	s, err = OpenOwned(ctx, path)
	require.NoError(t, err)
	defer s.Close()
	assert.Equal(t, 1, storageCount(t, s, "SELECT count(*) FROM conversation_events WHERE seq=1 AND data_json=?", []byte(`"committed"`)))
	assert.Equal(t, 1, storageCount(t, s, "SELECT count(*) FROM conversation_events"))
	assert.Zero(t, storageCount(t, s, "SELECT count(*) FROM conversation_receipts"))
}

func TestOwnedStorageCascade(t *testing.T) {
	srv := newTestServer(t, t.Context())
	s := srv.store
	require.NoError(t, srv.EnableOwnedSchema(t.Context()))
	data := []byte("one chunk shared by two conversations")
	digest := sha256.Sum256(data)
	_, err := s.db.Exec("INSERT INTO owned_blobs VALUES(?,?);", digest[:], len(data))
	require.NoError(t, err)
	_, err = s.db.Exec("INSERT INTO owned_blob_chunks VALUES(?,0,?)", digest[:], data)
	require.NoError(t, err)
	for _, id := range []string{"one", "two"} {
		seedOwnedRow(t, srv, id)
		require.NoError(t, srv.EnrollOwned(t.Context(), id, func(tx *OwnedTx) error {
			_, err := tx.Append("acp", "payload")
			return err
		}))
		for _, stmt := range []string{
			"INSERT INTO owned_event_blobs SELECT ?,1,digest FROM owned_blobs",
			"INSERT INTO owned_legs VALUES (?,'leg','agent',?1,1)",
			"INSERT INTO owned_imports VALUES (?1,?1,'leg',2)",
			"INSERT INTO owned_import_frames VALUES (?,0,X'01')",
			"INSERT INTO owned_turns VALUES (?,'turn',1)",
			"INSERT INTO owned_approvals VALUES (?,'key',1)",
			"INSERT INTO owned_queue VALUES (?,'item',0,X'01')",
			"INSERT INTO conversation_receipts VALUES (?,'command','digest','pending',NULL)",
			"UPDATE conversations SET archived=1 WHERE id=?",
		} {
			_, err := s.db.Exec(stmt, id)
			require.NoError(t, err, stmt)
		}
	}
	for i, id := range []string{"one", "two"} {
		_, err := s.db.Exec("DELETE FROM conversations WHERE id=?", id)
		require.NoError(t, err)
		for _, table := range []string{"owned_conversations", "conversation_events", "conversation_receipts", "owned_legs", "owned_imports", "owned_import_frames", "owned_turns", "owned_approvals", "owned_queue", "owned_event_blobs"} {
			assert.Equal(t, 1-i, storageCount(t, s, "SELECT count(*) FROM "+table), table)
		}
		assert.Equal(t, 1-i, storageCount(t, s, "SELECT count(*) FROM owned_blob_chunks"))
		assert.Equal(t, 1-i, storageCount(t, s, "SELECT count(*) FROM owned_blobs"))
		assert.Zero(t, storageCount(t, s, "SELECT count(*) FROM pragma_foreign_key_check"))
	}
}

func storageCount(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, s.db.QueryRow(query, args...).Scan(&n))
	return n
}

func TestOwnedStorageWALRestart(t *testing.T) {
	const childPath = "AMBER_TEST_1A_WAL_CHILD_PATH"
	if path := identity.Getenv(childPath); path != "" {
		s, err := OpenOwned(t.Context(), path)
		require.NoError(t, err)
		s.db.SetMaxOpenConns(1)
		_, err = s.db.Exec("PRAGMA wal_autocheckpoint=0; PRAGMA wal_checkpoint(TRUNCATE)")
		require.NoError(t, err)
		srv := NewServer()
		srv.SetStore(s)
		seedOwnedRow(t, srv, "wal")
		require.NoError(t, srv.EnrollOwned(t.Context(), "wal", func(tx *OwnedTx) error {
			if _, err := tx.Append("acp", "durable"); err != nil {
				return err
			}
			return tx.PutReceipt("cmd", "digest", "ok", json.RawMessage(`{"seq":1}`))
		}))
		// Exit without invoking sqlite3_close or any test cleanup.
		os.Exit(27)
	}
	path := filepath.Join(t.TempDir(), "private", "nav.db")
	child := exec.Command(os.Args[0], "-test.run=^TestOwnedStorageWALRestart$")
	child.Env = append(os.Environ(), childPath+"="+path)
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", out)
	require.Equal(t, 27, exit.ExitCode(), "%s", out)
	info, err := os.Stat(path + "-wal")
	require.NoError(t, err)
	require.Positive(t, info.Size())
	s, err := OpenOwned(t.Context(), path)
	require.NoError(t, err)
	defer s.Close()
	assert.Equal(t, 1, storageCount(t, s, "SELECT count(*) FROM conversation_events WHERE conversation_id='wal' AND seq=1 AND data_json=?", []byte(`"durable"`)))
	assert.Equal(t, 1, storageCount(t, s, "SELECT count(*) FROM conversation_receipts WHERE command_id='cmd' AND result_json=?", []byte(`{"seq":1}`)))
}

func TestOwnedStorageBindingClaim(t *testing.T) {
	ctx := t.Context()
	srv := newTestServer(t, ctx)
	require.NoError(t, srv.EnableOwnedSchema(ctx))
	makeSeed := func(id, session string) methods.ACPNavConversation {
		return methods.ACPNavConversation{ID: id, AgentServer: "fixture", SessionID: session, WorkspacePath: "/repo", Cwd: "/repo", Title: id}
	}
	require.NoError(t, srv.CreateOwnedSeed(ctx, makeSeed("incumbent", "session-1"), "first", nil))
	_, err := srv.store.db.Exec("UPDATE conversations SET archived=1 WHERE id='incumbent'")
	require.NoError(t, err)
	candidate := makeSeed("candidate", "session-1")
	require.ErrorIs(t, srv.CreateOwnedSeed(ctx, candidate, "first", nil), ErrOwnedBindingConflict)
	candidate.SessionID = "session-2"
	abort := errors.New("abort after append")
	err = srv.CreateOwnedSeed(ctx, candidate, "first", func(tx *OwnedTx) error {
		_, err := tx.Append("acp", "discarded")
		require.NoError(t, err)
		return abort
	})
	require.ErrorIs(t, err, abort)
	assert.Zero(t, storageCount(t, srv.store, "SELECT count(*) FROM conversations WHERE id='candidate'"))
	assert.Zero(t, storageCount(t, srv.store, "SELECT count(*) FROM conversation_events"))
	require.NoError(t, srv.CreateOwnedSeed(ctx, candidate, "first", nil))
}

func TestOwnedStorageDownEmpty(t *testing.T) {
	store, err := OpenOwned(t.Context(), filepath.Join(t.TempDir(), "private", "nav.db"))
	require.NoError(t, err)
	defer store.Close()
	for _, name := range []string{"003.down.sql", "002.down.sql", "001.down.sql"} {
		script, err := ownedMigrations.ReadFile("migrations_owned/" + name)
		require.NoError(t, err)
		_, err = store.db.Exec(string(script))
		require.NoError(t, err)
	}
	assert.Zero(t, storageCount(t, store, "SELECT count(*) FROM sqlite_schema WHERE name LIKE 'owned_%' OR name IN ('conversation_events','conversation_receipts')"))
	require.NoError(t, store.migrateOwned(t.Context()))
}

func TestOwnedStoragePrivateFiles(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0755))
	path := filepath.Join(dir, "nav.db")
	_, err := OpenOwned(t.Context(), path)
	require.ErrorContains(t, err, "private directory")
	require.NoFileExists(t, path)
	require.NoError(t, os.Chmod(dir, 0700))
	require.NoError(t, os.WriteFile(path, nil, 0600))
	require.NoError(t, os.Chmod(path, 0644))
	target := filepath.Join(dir, "other")
	require.NoError(t, os.WriteFile(target, nil, 0600))
	require.NoError(t, os.Symlink(target, path+"-wal"))
	_, err = OpenOwned(t.Context(), path)
	require.ErrorContains(t, err, "regular file")
	require.NoError(t, os.Remove(path+"-wal"))
	store, err := OpenOwned(t.Context(), path)
	require.NoError(t, err)
	defer store.Close()
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.EqualValues(t, 0600, info.Mode().Perm())
}

func TestSecureDeleteOnWriterConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "nav.db")
	store, err := OpenOwned(t.Context(), path)
	require.NoError(t, err)
	defer store.Close()
	marker := bytes.Repeat([]byte("deleted transcript marker"), 400)
	_, err = store.db.Exec("CREATE TABLE residue(data BLOB)")
	require.NoError(t, err)
	_, err = store.db.Exec("INSERT INTO residue VALUES(?)", marker)
	require.NoError(t, err)
	_, err = store.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	require.NoError(t, err)
	_, err = store.db.Exec("DELETE FROM residue")
	require.NoError(t, err)
	_, err = store.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.False(t, bytes.Contains(raw, marker[:24]))

}

func TestNavigationStoreLiteralPath(t *testing.T) {
	path := filepath.Join(t.TempDir(), "literal?mode=ro#test.db")
	store, err := Open(t.Context(), path)
	require.NoError(t, err)
	require.NoError(t, store.Close())
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
}
