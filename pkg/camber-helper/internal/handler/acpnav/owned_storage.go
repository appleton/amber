package acpnav

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"

	"github.com/google/uuid"
)

//go:embed migrations_owned/*.sql
var ownedMigrations embed.FS

const latestOwnedVersion = 3

// OpenOwned opens a private database by literal filesystem path and installs
// the owned schema after the normal navigation migrations.
func OpenOwned(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("empty owned database path")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("owned database needs a private directory: %s", dir)
	}
	// SQLite derives new sidecar modes from the DB. Protect files left
	// by an earlier opener before SQLite opens any of them.
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		name := path + suffix
		info, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			if suffix != "" {
				continue
			}
			var f *os.File
			f, err = os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
			if err == nil {
				if err := f.Close(); err != nil {
					return nil, err
				}
				continue
			}
			if !errors.Is(err, os.ErrExist) {
				return nil, err
			}
			info, err = os.Lstat(name)
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("expected regular file: %s", name)
		}
		if info.Mode().Perm() != 0600 {
			if err := os.Chmod(name, 0600); err != nil {
				return nil, err
			}
		}
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: navOpenParams().Encode()}
	s, err := openNavDB(ctx, uri.String())
	if err != nil {
		return nil, err
	}
	if err := s.migrateOwned(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

// OpenOwnedPeer opens the canonical DB after the elected writer has migrated it.
func OpenOwnedPeer(ctx context.Context, path string) (*Store, error) {
	params := navOpenParams()
	params.Set("mode", "rw")
	u := url.URL{Scheme: "file", Path: path, RawQuery: params.Encode()}
	s, err := openNavStore(u.String())
	if err != nil {
		return nil, err
	}
	if err := checkOwnedVersion(ctx, s.db); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	// The elected writer may still be an older binary. Install additive
	// navigation migrations before this peer serves the new project queries.
	if err := s.migrateNavigation(ctx); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func checkOwnedVersion(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) error {
	var version int
	if err := db.QueryRowContext(ctx, "SELECT version FROM owned_schema WHERE singleton=1").Scan(&version); err != nil {
		return err
	}
	if version != latestOwnedVersion {
		return fmt.Errorf("unsupported owned schema version %d", version)
	}
	return nil
}

// OwnedStoreID identifies the history behind a subscription cursor across restarts.
func (s *Store) OwnedStoreID(ctx context.Context) (string, error) {
	var id string
	err := s.db.QueryRowContext(ctx, "SELECT store_id FROM owned_schema WHERE singleton=1").Scan(&id)
	return id, err
}

func (s *Store) migrateOwned(ctx context.Context) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Reserve the writer before inspecting or adopting an unversioned DB.
	_, err = tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS owned_schema (
		singleton INTEGER PRIMARY KEY CHECK(singleton=1),
		version INTEGER NOT NULL, store_id TEXT NOT NULL)`)
	if err != nil {
		return err
	}
	var version int
	err = tx.QueryRowContext(ctx, "SELECT version FROM owned_schema WHERE singleton=1").Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		id, err := uuid.NewRandom()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO owned_schema VALUES(1,0,?)", id.String()); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if version < 0 || version > latestOwnedVersion {
		return fmt.Errorf("unsupported owned schema version %d", version)
	}
	for n := version + 1; n <= latestOwnedVersion; n++ {
		script, err := ownedMigrations.ReadFile(fmt.Sprintf("migrations_owned/%03d.up.sql", n))
		if err != nil {
			return err
		}
		if n == 1 {
			if err := validateSpikeSchema(ctx, tx, string(script)); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, string(script)); err != nil {
			return fmt.Errorf("owned migration %d: %w", n, err)
		}
		if n == 3 {
			if err := indexLegacyToolItems(ctx, tx); err != nil {
				return err
			}
			if err := indexLegacyPayloads(ctx, tx, ""); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE owned_schema SET version=? WHERE singleton=1", n); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Standalone ledgers may never have installed the desktop projection.
func indexLegacyToolItems(ctx context.Context, tx *sql.Tx) error {
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='owned_summary_tools')").Scan(&exists); err != nil || !exists {
		return err
	}
	rows, err := tx.QueryContext(ctx, "SELECT conversation_id,leg_id,tool_id,first_seq,detail FROM owned_summary_tools")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		t := OwnedTx{ctx: ctx, tx: tx}
		var leg, id string
		var seq int64
		var raw []byte
		if err := rows.Scan(&t.id, &leg, &id, &seq, &raw); err != nil {
			return err
		}
		var tool ownedToolSummary
		if err := json.Unmarshal(raw, &tool); err != nil {
			return err
		}
		if err := t.replaceToolItems(leg, id, seq, tool); err != nil {
			return err
		}
	}
	return rows.Err()
}

// Compare SQLite's own catalog for the frozen spike DDL, including key order,
// constraints, indexes and triggers. No user data leaves the database.
func validateSpikeSchema(ctx context.Context, tx *sql.Tx, ddl string) error {
	actual, err := spikeCatalog(ctx, tx)
	if err != nil || len(actual) == 0 {
		return err
	}
	reference, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return err
	}
	defer reference.Close()
	if _, err := reference.ExecContext(ctx, ddl); err != nil {
		return err
	}
	expected, err := spikeCatalog(ctx, reference)
	if err != nil {
		return err
	}
	if !slices.Equal(actual, expected) {
		return errors.New("incompatible unversioned owned conversation schema")
	}
	return nil
}

func spikeCatalog(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT name || ':' || coalesce(sql,'') FROM sqlite_schema
		WHERE tbl_name IN ('owned_conversations','conversation_events','conversation_receipts')
		ORDER BY type,name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var definition string
		if err := rows.Scan(&definition); err != nil {
			return nil, err
		}
		result = append(result, definition)
	}
	return result, rows.Err()
}
