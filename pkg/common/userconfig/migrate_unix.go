//go:build darwin || linux

package userconfig

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func lockConfigHome(home string) (func(), error) {
	f, err := os.Open(home)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			_ = f.Close()
			return nil, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Existing writers do not take the new parent-directory migration lock. Hold
// their election leases through the exchange, or leave the old tree intact.
// Restrict discovery to Amber's database layouts, avoiding large npm trees.
func lockStorageLeases(legacy string) (func(), error) {
	var locks []*os.File
	release := func() {
		for _, file := range locks {
			_ = file.Close()
		}
	}
	entries, err := os.ReadDir(legacy)
	if errors.Is(err, os.ErrNotExist) {
		return release, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		path := filepath.Join(legacy, entry.Name())
		if strings.HasSuffix(entry.Name(), ".owned.lock") {
			paths = append(paths, path)
		}
		if strings.HasSuffix(entry.Name(), ".db.owned-v2") {
			info, err := os.Stat(path)
			if err != nil {
				return nil, err
			}
			if !info.IsDir() {
				continue
			}
			children, err := os.ReadDir(path)
			if err != nil {
				return nil, err
			}
			for _, child := range children {
				if strings.HasSuffix(child.Name(), ".owned.lock") {
					paths = append(paths, filepath.Join(path, child.Name()))
				}
			}
		}
	}
	for _, path := range paths {
		file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			release()
			return nil, err
		}
		locks = append(locks, file)
		if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			release()
			return nil, fmt.Errorf("close other Amber instances before migrating storage: %w", err)
		}
	}
	return release, nil
}
