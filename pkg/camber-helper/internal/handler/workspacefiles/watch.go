package workspacefiles

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	m "github.com/appleton/camber/pkg/camber-helper/methods"
)

// Session belongs to the authenticated connection, including its watches.
// notify must deliver to that socket only and return when ctx is cancelled.
type Session struct {
	ctx      context.Context
	cancel   context.CancelFunc
	origin   string
	notify   func(context.Context, string, any)
	mu       sync.Mutex
	watches  map[string]context.CancelFunc
	wg       sync.WaitGroup
	interval time.Duration
}

func NewSession(socket context.Context, origin string, notify func(context.Context, string, any)) (*Session, error) {
	device, conn, ok := strings.Cut(strings.TrimPrefix(origin, "remote:"), "/")
	if !strings.HasPrefix(origin, "remote:") || device == "" || device == "standalone" || !ok || conn == "" || notify == nil {
		return nil, errors.New("authenticated device socket required")
	}
	ctx, cancel := context.WithCancel(socket)
	return &Session{ctx: ctx, cancel: cancel, origin: origin, notify: notify, watches: map[string]context.CancelFunc{}, interval: time.Second}, nil
}
func (s *Session) Close() {
	s.cancel()
	s.mu.Lock()
	clear(s.watches)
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

func scan(ctx context.Context, r *os.Root, git gitMetadata) (snapshot, error) {
	result := snapshot{}
	err := fs.WalkDir(r.FS(), ".", func(path string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return err
		}
		if e.IsDir() && (e.Name() == ".git" || e.Name() == "node_modules") {
			return fs.SkipDir
		}
		if len(result) >= maxEntries {
			return errWatchLimit
		}
		if path == "." {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		v := stamp{mode: info.Mode()}
		if directoryEntry(r, path, e) {
			v.mode |= fs.ModeDir
		}
		if !e.IsDir() {
			v.size = info.Size()
			v.mtime = info.ModTime().UnixNano()
		}
		result[path] = v
		return nil
	})
	if err == nil {
		err = git.add(ctx, result)
	}
	return result, err
}
func (s *Session) watch(req context.Context, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if _, ok := s.watches[path]; ok {
		return nil
	}
	if len(s.watches) >= 32 {
		return errors.New("too many workspace watches")
	}
	r, err := openRoot(path)
	if err != nil {
		return err
	}
	scanCtx, stopScan := context.WithCancel(req)
	defer stopScan()
	stop := context.AfterFunc(s.ctx, stopScan)
	defer stop()
	git := gitMetadataFor(scanCtx, path)
	initial, err := scan(scanCtx, r, git)
	if err != nil {
		r.Close()
		return err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.watches[path] = cancel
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
			current, err := scan(ctx, r, git)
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
	return nil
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
	if cancel := s.watches[path]; cancel != nil {
		cancel()
		delete(s.watches, path)
	}
}
