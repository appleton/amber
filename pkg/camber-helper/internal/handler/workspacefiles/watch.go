package workspacefiles

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	m "github.com/appleton/camber/pkg/camber-helper/methods"
)

// Session belongs to the authenticated connection, including its watches.
// notify must deliver to that socket only and return when ctx is cancelled.
type Session struct {
	journal       editJournal
	trashDataHome string
	ctx           context.Context
	cancel        context.CancelFunc
	origin        string
	notify        func(context.Context, string, any)
	mu            sync.Mutex
	watches       map[string]*directoryWatch
	pending       map[string]*directoryWatch // subtrees listed before watch starts
	wg            sync.WaitGroup
	interval      time.Duration
}

func NewSession(socket context.Context, origin, dataHome, journalDir string, notify func(context.Context, string, any)) (*Session, error) {
	device, conn, ok := strings.Cut(strings.TrimPrefix(origin, "remote:"), "/")
	if !strings.HasPrefix(origin, "remote:") || device == "" || device == "standalone" || !ok || conn == "" || notify == nil {
		return nil, errors.New("authenticated device socket required")
	}
	ctx, cancel := context.WithCancel(socket)
	return &Session{journal: editJournal(journalDir), trashDataHome: dataHome, ctx: ctx, cancel: cancel, origin: origin, notify: notify, watches: map[string]*directoryWatch{}, pending: map[string]*directoryWatch{}, interval: time.Second}, nil
}
func (s *Session) Close() {
	s.cancel()
	s.mu.Lock()
	clear(s.watches)
	clear(s.pending)
	s.mu.Unlock()
	s.wg.Wait()
}

type stamp struct {
	mtime int64
	size  int64
	mode  fs.FileMode
}
type snapshot map[string]stamp

var errWatchLimit = errors.New("workspace watch entry limit exceeded")

const maxWatchDirs = 128
const maxWatchEntries = 8192

type directoryWatch struct {
	cancel  context.CancelFunc
	mu      sync.Mutex
	dirs    []string
	partial bool
	skipped sync.Once
}

func (s *Session) listed(root, dir string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w := s.watches[root]
	if w == nil {
		if dir == "." {
			return false
		}
		w = s.pending[root]
		if w == nil {
			if len(s.pending) >= 32 {
				return true
			}
			w = &directoryWatch{dirs: []string{"."}}
			s.pending[root] = w
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if slices.Contains(w.dirs, dir) {
		return w.partial
	}
	if len(w.dirs) >= maxWatchDirs {
		w.partial = true
		return true
	}
	w.dirs = append(w.dirs, dir)
	return w.partial
}

func (w *directoryWatch) status() m.WorkspaceWatchOutput {
	w.mu.Lock()
	defer w.mu.Unlock()
	return m.WorkspaceWatchOutput{Partial: w.partial}
}

func (w *directoryWatch) scan(ctx context.Context, r *os.Root, git gitMetadata) (snapshot, error) {
	w.mu.Lock()
	dirs := slices.Clone(w.dirs)
	w.mu.Unlock()
	result := snapshot{}
	for _, dir := range dirs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := scanDirectory(ctx, r, dir, result)
		if err == nil {
			continue
		}
		if errors.Is(err, errWatchLimit) {
			w.mu.Lock()
			w.partial = true
			w.mu.Unlock()
			break
		}
		w.skipped.Do(func() { slog.Debug("workspace watch skipped inaccessible entries", "directory", dir, "error", err) })
	}
	if err := git.add(ctx, result); err != nil && !errors.Is(err, errWatchLimit) {
		return nil, err
	} else if err != nil {
		w.mu.Lock()
		w.partial = true
		w.mu.Unlock()
	}
	return result, ctx.Err()
}

func scanDirectory(ctx context.Context, r *os.Root, dir string, result snapshot) error {
	name, err := resolve(r, dir)
	if err != nil {
		return err
	}
	f, err := r.OpenFile(name, os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	remaining := maxWatchEntries - len(result)
	entries, err := f.ReadDir(remaining + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	var skipped error
	if len(entries) > remaining {
		entries = entries[:remaining]
		skipped = errWatchLimit
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Name() == ".git" {
			continue
		}
		path := filepath.Join(name, entry.Name())
		if entry.Type()&fs.ModeSymlink != 0 {
			path, err = resolve(r, path)
			if err != nil {
				if skipped == nil {
					skipped = err
				}
				continue
			}
		}
		info, err := r.Lstat(path)
		if err != nil {
			if skipped == nil {
				skipped = err
			}
			continue
		}
		v := stamp{mode: info.Mode()}
		if !info.IsDir() {
			v.size = info.Size()
			v.mtime = info.ModTime().UnixNano()
		}
		result[filepath.Join(dir, entry.Name())] = v
	}
	return skipped
}

func (s *Session) watch(req context.Context, path string) (m.WorkspaceWatchOutput, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return m.WorkspaceWatchOutput{}, err
	}
	if w := s.watches[path]; w != nil {
		return w.status(), nil
	}
	if len(s.watches) >= 32 {
		return m.WorkspaceWatchOutput{Partial: true}, nil
	}
	r, err := openRoot(path)
	if err != nil {
		return m.WorkspaceWatchOutput{}, err
	}
	scanCtx, stopScan := context.WithCancel(req)
	defer stopScan()
	stop := context.AfterFunc(s.ctx, stopScan)
	defer stop()
	git := gitMetadataFor(scanCtx, path)
	w := s.pending[path]
	if w == nil {
		w = &directoryWatch{dirs: []string{"."}}
	}
	initial, err := w.scan(scanCtx, r, git)
	if err != nil {
		r.Close()
		return m.WorkspaceWatchOutput{}, err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	w.cancel = cancel
	s.watches[path] = w
	delete(s.pending, path)
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer r.Close()
		timer := time.NewTicker(s.interval)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			current, err := w.scan(ctx, r, git)
			if err != nil {
				continue
			}
			var changes []m.WorkspaceChange
			for name, now := range current {
				prev, ok := initial[name]
				kind := 2
				if ok && prev.mode.IsDir() != now.mode.IsDir() {
					changes = append(changes, m.WorkspaceChange{Path: filepath.Join(path, name), Type: 3})
					kind = 1
				} else if !ok {
					kind = 1
				} else if now == prev {
					continue
				}
				changes = append(changes, m.WorkspaceChange{Path: filepath.Join(path, name), Type: kind, Kind: entryKind(now.mode)})
			}
			for name := range initial {
				if _, ok := current[name]; !ok {
					changes = append(changes, m.WorkspaceChange{Path: filepath.Join(path, name), Type: 3})
				}
			}
			initial = current
			if len(changes) > 0 && ctx.Err() == nil {
				s.notify(ctx, m.WorkspaceFilesDidChangeMethod, m.WorkspaceChangedParams{Changes: changes})
			}
		}
	}()
	return w.status(), nil
}
func entryKind(mode fs.FileMode) string {
	if mode.IsDir() {
		return "directory"
	}
	return "file"
}
func (s *Session) unwatch(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pending, path)
	if w := s.watches[path]; w != nil {
		w.cancel()
		delete(s.watches, path)
	}
}
