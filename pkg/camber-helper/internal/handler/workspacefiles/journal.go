package workspacefiles

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Only the profile's private directory holds recovery bytes. The directory
// lock serializes publication, recovery and retirement across helper processes.
type editJournal string

type pendingEdit struct {
	Root, Path          string
	Device, Inode       uint64
	BirthSec, BirthNsec int64
	Original, Updated   []byte
}

func (j editJournal) lock(create bool) (*os.File, error) {
	path := string(j)
	if create {
		if err := os.MkdirAll(path, 0700); err != nil {
			return nil, err
		}
	}
	d, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	st, err := d.Stat()
	if err == nil && (st.Mode().Perm()&0077 != 0 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid()) {
		err = errors.New("edit journal requires a private profile directory")
	}
	if err == nil {
		err = syscall.Flock(int(d.Fd()), syscall.LOCK_EX)
	}
	if err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (j editJournal) stage(d *os.File, e pendingEdit) error {
	tmp := filepath.Join(string(j), "staging")
	// A crash before publication can only leave staging bytes, never an edit.
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(e)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Rename(tmp, filepath.Join(string(j), "pending")); err != nil {
		return err
	}
	if err = d.Sync(); err != nil {
		return err
	}
	parent, err := os.Open(filepath.Dir(string(j)))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func (j editJournal) retire(d *os.File) error {
	if err := os.Remove(filepath.Join(string(j), "pending")); err != nil {
		return err
	}
	return d.Sync()
}

// RecoverEdits completes interrupted edits before this profile serves file RPCs.
func RecoverEdits(path string) error {
	j := editJournal(path)
	d, err := j.lock(false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	cutoff := time.Now().Add(-30 * 24 * time.Hour)
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "unresolved-") || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.ModTime().Before(cutoff) {
			if err = os.Remove(filepath.Join(path, entry.Name())); err != nil {
				return err
			}
		}
	}
	return j.recover(d)
}
func (j editJournal) recover(d *os.File) error {
	path := filepath.Join(string(j), "pending")
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		err = os.Remove(filepath.Join(string(j), "staging"))
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if err != nil {
		return err
	}
	defer f.Close()
	var e pendingEdit
	if err = json.NewDecoder(io.LimitReader(f, 3*MaxFileBytes+65536)).Decode(&e); err != nil {
		return err
	}
	if len(e.Original) > MaxFileBytes || len(e.Updated) > MaxFileBytes {
		return errors.New("invalid workspace edit journal")
	}
	restored, err := e.recover()
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if restored {
		return j.retire(d)
	}
	// The original name was removed, replaced, or independently modified.
	// Keep the private copy available for manual recovery.
	backup := filepath.Join(string(j), "unresolved-"+rand.Text())
	now := time.Now()
	if err = os.Chtimes(path, now, now); err != nil {
		return err
	}
	if err = os.Rename(path, backup); err != nil {
		return err
	}
	slog.Warn("workspace edit target changed; preserved recovery copy", "journal", backup)
	return d.Sync()
}

func (e *pendingEdit) recover() (bool, error) {
	root, err := openRoot(e.Root)
	if err != nil {
		return false, err
	}
	defer root.Close()
	if err = validPath(e.Path); err != nil {
		return false, err
	}
	before, err := root.Lstat(e.Path)
	if err != nil {
		return false, err
	}
	if !before.Mode().IsRegular() {
		return false, nil
	}
	prior := before.Sys().(*syscall.Stat_t)
	if uint64(prior.Dev) != e.Device || prior.Ino != e.Inode {
		return false, nil
	}
	f, err := root.OpenFile(e.Path, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EISDIR) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return false, err
	}
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	stat := info.Sys().(*syscall.Stat_t)
	sec, ns := birthTime(f, stat)
	if !info.Mode().IsRegular() || stat.Nlink != 1 || uint64(stat.Dev) != e.Device || stat.Ino != e.Inode || sec == 0 || sec != e.BirthSec || ns != e.BirthNsec {
		return false, nil
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return false, err
	}
	if bytes.Equal(data, e.Original) || bytes.Equal(data, e.Updated) {
		return true, f.Sync()
	}
	// WriteAt may have written any prefix before the process died.
	n := 0
	for n < len(e.Updated) && n < len(data) && e.Updated[n] == data[n] {
		n++
	}
	if len(data) != max(n, len(e.Original)) || !bytes.Equal(data[n:], e.Original[min(n, len(e.Original)):]) {
		return false, nil
	}
	return true, replaceText(f, e.Updated)
}

func replaceText(f *os.File, data []byte) error {
	if _, err := f.WriteAt(data, 0); err != nil {
		return err
	}
	if err := f.Truncate(int64(len(data))); err != nil {
		return err
	}
	return f.Sync()
}
