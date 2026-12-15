package userconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/adrg/xdg"
)

// Migrate prepares the default config directory before any reader or writer uses
// it. Explicit file overrides remain the responsibility of their callers.
// Desktop's native config opener implements the same protocol in config_directory.rs.
func Migrate() error {
	home := Directory()
	if home == "" {
		return errors.New("unable to resolve config directory")
	}
	return migrateDirectory(home)
}

// PrepareStorage migrates the config and state roots before helper
// initialization. Explicit file/model/cache overrides are never rewritten.
func PrepareStorage(leaseRoots ...string) error {
	if err := Migrate(); err != nil {
		return err
	}
	if cache, err := os.UserCacheDir(); err == nil {
		leaseRoots = append(leaseRoots, filepath.Join(cache, "poolside"))
	}
	return migrateDirectory(xdg.StateHome, leaseRoots...)
}

// PrepareCache migrates the platform cache only when a default cache consumer
// needs it. Consumers with explicit overrides must bypass this function.
func PrepareCache() error {
	home, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	return migrateDirectory(home)
}

func migrateDirectory(home string, extraLeaseRoots ...string) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	// Lock the parent, whose inode survives the move. Do not unlink a lock file:
	// Go helpers and the Rust desktop must always lock the same inode.
	unlock, err := lockConfigHome(home)
	if err != nil {
		return fmt.Errorf("lock config directory: %w", err)
	}
	defer unlock()

	legacy := filepath.Join(home, "poolside")
	current := filepath.Join(home, "amber")
	target, _ := os.Readlink(current)
	_, statErr := os.Lstat(current)
	_, sourceErr := os.Lstat(legacy)
	if sourceErr == nil && (errors.Is(statErr, os.ErrNotExist) || target == "amber") {
		roots := append([]string{legacy}, extraLeaseRoots...)
		seen := map[string]bool{}
		for _, root := range roots {
			identity, err := filepath.Abs(root)
			if err != nil {
				return err
			}
			if resolved, err := filepath.EvalSymlinks(identity); err == nil {
				identity = resolved
			}
			if seen[identity] {
				continue
			}
			seen[identity] = true
			release, err := lockStorageLeases(root)
			if err != nil {
				return err
			}
			defer release()
		}
	}
	return migrateEntryLocked(home, "poolside", "amber", true)
}

// MigrateFile gives Amber-owned metadata its new filename while preserving a
// legacy alias. The directory must exist. Neither an existing destination nor
// an independent legacy file is overwritten. Missing files stay missing.
func MigrateFile(home, legacyName, currentName string) error {
	for _, name := range []string{legacyName, currentName} {
		if name == "" || name == "." || filepath.Base(name) != name {
			return errors.New("migration requires filenames")
		}
	}
	if legacyName == currentName {
		return errors.New("migration requires distinct filenames")
	}
	unlock, err := lockConfigHome(home)
	if err != nil {
		return err
	}
	defer unlock()
	return migrateEntryLocked(home, legacyName, currentName, false)
}

func migrateEntryLocked(home, legacyName, currentName string, directory bool) error {
	legacy := filepath.Join(home, legacyName)
	current := filepath.Join(home, currentName)
	allowMissingFile := false
	if _, err := os.Lstat(current); errors.Is(err, os.ErrNotExist) {
		_, legacyErr := os.Lstat(legacy)
		target, _ := os.Readlink(legacy)
		if legacyErr == nil && (!directory && target == currentName) {
			// Our compatibility link can dangle after a marker is removed.
			legacyErr = os.ErrNotExist
		}
		if err := legacyErr; err == nil {
			// Validate symlink targets as well, without rewriting or following
			// them during the move. Both names have the same parent.
			if err := requireEntry(legacy, directory); err != nil {
				return err
			}
			// Reserve the absent destination without replacing anything. This
			// self-link is also a recoverable marker if the process exits.
			if err := os.Symlink(currentName, current); err != nil {
				return err
			}
		} else if errors.Is(err, os.ErrNotExist) {
			allowMissingFile = !directory
			if directory {
				if err := os.Mkdir(current, 0o700); err != nil {
					return err
				}
			}
		} else {
			return err
		}
	} else if err != nil {
		return err
	}
	if target, err := os.Readlink(current); err == nil && target == currentName {
		if err := requireEntry(legacy, directory); err != nil {
			return err
		}
		// Exchange the entry and our reserved link atomically. Legacy
		// readers/writers always see either the directory or a working alias;
		// they never see an absent path that MkdirAll could recreate.
		if err := swapConfigDirectory(legacy, current); err != nil {
			return fmt.Errorf("migrate storage entry: %w", err)
		}
	}
	if err := requireEntry(current, directory); err != nil && (!allowMissingFile || !errors.Is(err, os.ErrNotExist)) {
		return err
	}
	// An existing Amber directory is authoritative; never merge or overwrite
	// either tree. Fresh installs also get the compatibility link.
	if err := os.Symlink(currentName, legacy); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create legacy config link: %w", err)
	}
	return nil
}

func requireEntry(path string, directory bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if directory && !info.IsDir() {
		return fmt.Errorf("storage path is not a directory: %s", path)
	}
	if !directory && !info.Mode().IsRegular() {
		return fmt.Errorf("metadata path is not a regular file: %s", path)
	}
	return nil
}
