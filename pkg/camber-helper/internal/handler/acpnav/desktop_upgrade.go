package acpnav

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// DesktopStorePath is separate even when two builds inherit the same explicit
// CAMBER_ACP_NAV_DB_PATH. The setting continues to identify the main profile.
func DesktopStorePath(legacy string) string {
	return filepath.Join(legacy+".owned-v2", "nav.db")
}

// PrepareDesktopStore publishes the snapshot before writer election (which
// keys its IPC socket by database inode). The directory lock serializes first
// start, including a retry after a killed process. Subsequent opens only use dest.
func PrepareDesktopStore(ctx context.Context, legacy string) (string, error) {
	legacy, err := filepath.Abs(legacy)
	if err != nil {
		return "", err
	}
	dest := DesktopStorePath(legacy)
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	lock, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil {
		return "", err
	}
	if info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", fmt.Errorf("expected private owned store directory: %s", dir)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return "", err
	}
	stage := filepath.Join(dir, ".copy-in-progress")
	if err := os.RemoveAll(stage); err != nil {
		return "", err
	}
	if info, err := os.Lstat(dest); err == nil {
		if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return "", fmt.Errorf("invalid owned database: %s", dest)
		}
		return dest, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	next := filepath.Join(stage, "nav.db")
	if _, err := os.Stat(legacy); errors.Is(err, os.ErrNotExist) {
		if err := os.WriteFile(next, nil, 0600); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	} else if err := copyDesktopSnapshot(ctx, legacy, stage, next); err != nil {
		return "", fmt.Errorf("copy legacy navigation database %s: %w", legacy, err)
	}
	// Pre-release helpers could already have created an immutable receipt key
	// alongside the old file. Publish it ahead of the DB that references it.
	const keySuffix = ".owned-answer-key"
	if info, err := os.Lstat(legacy + keySuffix); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != 32 {
			return "", errors.New("invalid source interaction key")
		}
		key := filepath.Join(stage, "answer-key")
		if err := copyPrefix(legacy+keySuffix, key, info.Size()); err != nil {
			return "", err
		}
		if err := os.Rename(key, dest+keySuffix); err != nil {
			return "", err
		}
		if err := lock.Sync(); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.Rename(next, dest); err != nil {
		return "", err
	}
	return dest, lock.Sync()
}

// A live WAL database supports SQLite's online read transaction. Keep a
// shared database lock until VACUUM has opened the WAL: the last legacy
// connection needs an exclusive lock before unlinking its WAL and SHM. This
// avoids SQLite creating a missing WAL in the legacy directory on a close
// race. readonly_shm prevents the reader from writing the legacy WAL index.
func copyDesktopSnapshot(ctx context.Context, legacy, stage, next string) error {
	ok, liveErr := vacuumLiveWAL(ctx, legacy, next)
	if !ok {
		// A crashed legacy process can leave a WAL index that SQLite cannot
		// initialize read-only. Recover the snapshot privately in that case.
		if liveErr != nil {
			if err := os.Remove(next); err != nil && !errors.Is(err, os.ErrNotExist) {
				return errors.Join(liveErr, err)
			}
		}
		if err := vacuumPrivateImage(ctx, legacy, stage, next); err != nil {
			return errors.Join(liveErr, err)
		}
	}
	return recordUpgrade(ctx, legacy, next)
}

func vacuumLiveWAL(ctx context.Context, legacy, next string) (bool, error) {
	if info, err := sourceStat(legacy + "-wal"); err != nil || info == nil {
		return false, err
	}
	src, err := os.Open(legacy)
	if err != nil {
		return false, err
	}
	defer src.Close()
	// SHARED_FIRST in SQLite's Unix VFS. A shared byte in this range is
	// compatible with WAL writers, checkpoints and other readers.
	lock := syscall.Flock_t{Type: syscall.F_RDLCK, Whence: io.SeekStart, Start: 0x40000002, Len: 1}
	if err := syscall.FcntlFlock(src.Fd(), syscall.F_SETLK, &lock); err != nil {
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EACCES) {
			return false, nil
		}
		return false, err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if info, err := sourceStat(legacy + suffix); err != nil || info == nil {
			return false, err
		}
	}
	db, err := sql.Open("sqlite3", (&url.URL{Scheme: "file", Path: legacy, RawQuery: "mode=ro&readonly_shm=1&_busy_timeout=5000"}).String())
	if err != nil {
		return false, err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", next)
	return err == nil, err
}

// A closed WAL database may have no index. Giving SQLite a private recovery
// image also handles a hot rollback journal without touching the legacy files.
// Retry if a checkpoint, commit or replacement overlaps the file copies.
func vacuumPrivateImage(ctx context.Context, legacy, stage, next string) error {
	input := filepath.Join(stage, "source.db")
	for {
		err := captureRecoveryImage(legacy, input)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EAGAIN) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
	db, err := sql.Open("sqlite3", (&url.URL{Scheme: "file", Path: input, RawQuery: "mode=rw&_busy_timeout=5000"}).String())
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", next); err != nil {
		return err
	}
	return nil
}

// Freeze the files needed for private SQLite recovery. SQLite's Unix VFS
// needs RESERVED or EXCLUSIVE to change a rollback database. In WAL mode
// writers, checkpoints and recovery also need exclusive wal-index locks.
// A newly opened WAL index can race a missing -shm; the shared database
// lock prevents its last-close unlink, so detect its arrival and retry.
func captureRecoveryImage(legacy, input string) error {
	source, err := os.Open(legacy)
	if err != nil {
		return err
	}
	defer source.Close()
	readLock := func(f *os.File, offset, length int64) error {
		lock := syscall.Flock_t{Type: syscall.F_RDLCK, Whence: io.SeekStart, Start: offset, Len: length}
		err := syscall.FcntlFlock(f.Fd(), syscall.F_SETLK, &lock)
		if errors.Is(err, syscall.EACCES) {
			return syscall.EAGAIN
		}
		return err
	}
	// PENDING_BYTE, RESERVED_BYTE and one byte of the shared range.
	if err := readLock(source, 0x40000000, 3); err != nil {
		return err
	}
	shm, err := os.Open(legacy + "-shm")
	if err == nil {
		defer shm.Close()
		// UNIX_SHM_BASE + WAL_WRITE_LOCK through WAL_RECOVER_LOCK.
		if err := readLock(shm, 120, 3); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, suffix := range []string{"-journal", "-wal"} {
		info, err := sourceStat(legacy + suffix)
		if err != nil {
			return err
		}
		if info != nil {
			if err := copyPrefix(legacy+suffix, input+suffix, info.Size()); err != nil {
				return err
			}
		} else if err := os.Remove(input + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// Closing a second fd for the same database would release our process's
	// POSIX locks. Read the database from the original locked descriptor.
	info, err := source.Stat()
	if err != nil {
		return err
	}
	if err := copyReader(source, input, info.Size()); err != nil {
		return err
	}
	if shm == nil {
		if info, err := sourceStat(legacy + "-shm"); err != nil {
			return err
		} else if info != nil {
			return syscall.EAGAIN
		}
	}
	return nil
}

func recordUpgrade(ctx context.Context, legacy, next string) error {
	if err := os.Chmod(next, 0600); err != nil {
		return err
	}
	snapshot, err := sql.Open("sqlite3", (&url.URL{Scheme: "file", Path: next, RawQuery: "mode=rw&_busy_timeout=5000&_txlock=immediate&_journal_mode=DELETE&_synchronous=FULL"}).String())
	if err != nil {
		return err
	}
	defer snapshot.Close()
	tx, err := snapshot.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Read the application migration version from the published snapshot, even
	// if it was committed only in the source WAL.
	var hasMigrations bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name=?)", migrationsTable).Scan(&hasMigrations); err != nil {
		return err
	}
	var version int64
	if hasMigrations {
		if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(version),0) FROM "+migrationsTable).Scan(&version); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `CREATE TABLE owned_upgrade_source(source_path TEXT NOT NULL,copied_at TEXT NOT NULL,legacy_schema_version INTEGER NOT NULL);
INSERT INTO owned_upgrade_source VALUES(?,?,?)`, legacy, time.Now().UTC().Format(time.RFC3339Nano), version)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func sourceStat(path string) (os.FileInfo, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected regular source file: %s", path)
	}
	return info, err
}

func copyPrefix(source, dest string, size int64) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	return copyReader(in, dest, size)
}

func copyReader(in io.Reader, dest string, size int64) error {
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, in, size)
	if err == nil {
		err = out.Sync()
	}
	return errors.Join(err, out.Close())
}
