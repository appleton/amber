// Package workspacefiles implements the workspace RPCs for one authenticated
// paired socket. A paired device has the privileges of the daemon's OS user.
package workspacefiles

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/git"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"

	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	m "github.com/appleton/camber/pkg/camber-helper/methods"
)

const MaxFileBytes = 20 << 20
const maxEntries = 100000

type sessionContextKey struct{}

func (s *Session) WithContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, sessionContextKey{}, s)
}
func FromContext(ctx context.Context) *Session {
	if ctx == nil {
		return nil
	}
	s, _ := ctx.Value(sessionContextKey{}).(*Session)
	return s
}

var ErrUnknownMethod = errors.New("unknown workspace files method")
var ErrInvalidParams = errors.New("invalid workspace file parameters")

func (s *Session) Call(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if s.ctx.Err() != nil || m.ClientOriginFromContext(ctx) != s.origin {
		return nil, errors.New("paired socket required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch method {
	case (m.WorkspaceListParams{}).MethodName():
		return decode(raw, func(p m.WorkspaceListParams) (any, error) {
			out, err := list(ctx, p)
			if err == nil {
				out.WatchPartial = s.listed(p.Root, filepath.Clean(p.Path))
			}
			return out, err
		})
	case (m.WorkspaceReadParams{}).MethodName():
		return decode(raw, read)
	case (m.WorkspaceExistsParams{}).MethodName():
		return decode(raw, func(p m.WorkspaceExistsParams) (any, error) {
			r, err := openRoot(p.Root)
			if err != nil {
				return nil, err
			}
			defer r.Close()
			if err := validPath(p.Path); err != nil {
				return nil, err
			}
			path, err := resolve(r, p.Path)
			if err == nil {
				_, err = r.Stat(path)
			}
			if errors.Is(err, fs.ErrNotExist) {
				return m.WorkspaceExistsOutput{}, nil
			}
			return m.WorkspaceExistsOutput{Exists: err == nil}, err
		})
	case (m.WorkspaceCreateParams{}).MethodName():
		return decode(raw, func(p m.WorkspaceCreateParams) (any, error) {
			if !p.Directory {
				return upload(m.WorkspaceUploadParams{WorkspaceFilePath: p.WorkspaceFilePath})
			}
			r, err := fileRoot(p.WorkspaceFilePath)
			if err != nil {
				return nil, err
			}
			defer r.Close()
			path, err := resolvedParent(r, p.Path)
			if err != nil {
				return nil, err
			}
			return m.WorkspaceMutationOutput{}, r.Mkdir(path, 0700)
		})
	case (m.WorkspaceWriteParams{}).MethodName():
		return decode(raw, s.writeText)
	case (m.WorkspaceUploadParams{}).MethodName():
		if len(raw) > base64.StdEncoding.EncodedLen(MaxFileBytes)+65536 {
			return nil, errors.New("upload too large")
		}
		return decode(raw, upload)
	case (m.WorkspaceMoveParams{}).MethodName():
		return decode(raw, func(p m.WorkspaceMoveParams) (any, error) {
			r, err := fileRoot(p.WorkspaceFilePath)
			if err != nil {
				return nil, err
			}
			defer r.Close()
			if err := validPath(p.Destination); err != nil {
				return nil, err
			}
			return m.WorkspaceMutationOutput{}, move(r, p.Path, p.Destination)
		})
	case (m.WorkspaceTrashParams{}).MethodName():
		return decode(raw, s.trash)
	case (m.WorkspaceWatchParams{}).MethodName():
		return decode(raw, func(p m.WorkspaceWatchParams) (any, error) { return s.watch(ctx, p.Root) })
	case (m.WorkspaceUnwatchParams{}).MethodName():
		return decode(raw, func(p m.WorkspaceUnwatchParams) (any, error) {
			s.unwatch(p.Root)
			return m.WorkspaceMutationOutput{}, nil
		})
	default:
		return nil, ErrUnknownMethod
	}
}

func decode[T any](raw json.RawMessage, fn func(T) (any, error)) (any, error) {
	var p T
	if !json.Valid(raw) || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, ErrInvalidParams
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return nil, ErrInvalidParams
	}
	return fn(p)
}

func openRoot(path string) (*os.Root, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("expected a clean absolute server directory")
	}
	return os.OpenRoot(path)
}

// resolve follows link components using the pinned root. The returned name is
// always opened through that same os.Root, so a concurrent rename cannot
// redirect the final lookup outside it. Process ".." after expanding links.
func resolve(root *os.Root, path string) (string, error) {
	dir := "."
	for _, part := range strings.Split(path, "/") {
		if part == "." {
			continue
		}
		name := filepath.Join(dir, part)
		info, err := root.Lstat(name)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			dir = name
			continue
		}

		// Canonicalize names only. Every operation on the target still uses
		// the pinned root, even if the link or an ancestor is replaced.
		base, err := filepath.EvalSymlinks(root.Name())
		if err != nil {
			return "", err
		}
		target, err := filepath.EvalSymlinks(filepath.Join(base, name))
		if err != nil {
			return "", fmt.Errorf("resolve symlink %q: %w", name, err)
		}
		dir, err = filepath.Rel(base, target)
		if err != nil || !filepath.IsLocal(dir) {
			return "", fmt.Errorf("symlink %q points outside the workspace root", name)
		}
	}
	return dir, nil
}

func resolvedParent(root *os.Root, path string) (string, error) {
	dir, err := resolve(root, filepath.Dir(path))
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(path)), nil
}

func validPath(path string) error {
	if !fs.ValidPath(path) || path == "." {
		return errors.New("invalid relative workspace path")
	}
	return nil
}
func fileRoot(p m.WorkspaceFilePath) (*os.Root, error) {
	if err := validPath(p.Path); err != nil {
		return nil, err
	}
	return openRoot(p.Root)
}

func read(p m.WorkspaceReadParams) (any, error) {
	r, err := fileRoot(p.WorkspaceFilePath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	path, err := resolve(r, p.Path)
	if err != nil {
		return nil, err
	}
	f, err := r.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > MaxFileBytes {
		return nil, errors.New("preview requires a regular file at most 20 MiB")
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > MaxFileBytes {
		return nil, errors.New("preview too large")
	}
	out := m.WorkspaceReadOutput{Path: filepath.Join(p.Root, p.Path)}
	if p.Image {
		out.MimeType = http.DetectContentType(b)
		if !strings.HasPrefix(out.MimeType, "image/") {
			typ, _, _ := mime.ParseMediaType(mime.TypeByExtension(filepath.Ext(p.Path)))
			if strings.HasPrefix(typ, "image/") {
				out.MimeType = typ
			}
		}
		if !strings.HasPrefix(out.MimeType, "image/") {
			return nil, errors.New("unsupported image format")
		}
		out.Data = base64.StdEncoding.EncodeToString(b)
	} else {
		if !utf8.Valid(b) {
			return nil, errors.New("file is not UTF-8 text")
		}
		out.Content = string(b)
	}
	return out, nil
}

// Keep the inode for edits so a replacement cannot change ownership, inherited
// ACLs or extended access controls. Reject hard-linked files because another
// name for the inode may be outside the selected root.
func (s *Session) writeText(p m.WorkspaceWriteParams) (any, error) {
	if p.Content == nil {
		return nil, ErrInvalidParams
	}
	if len(*p.Content) > MaxFileBytes {
		return nil, errors.New("text exceeds 20 MiB")
	}
	r, err := fileRoot(p.WorkspaceFilePath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	journalDir, err := s.journal.lock(true)
	if err != nil {
		return nil, err
	}
	defer journalDir.Close()
	if err = s.journal.recover(journalDir); err != nil {
		return nil, err
	}
	dir, err := resolve(r, filepath.Dir(p.Path))
	if err != nil {
		return nil, err
	}
	parent, err := r.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	path := filepath.Base(p.Path)
	st, err := parent.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("write requires an existing regular file")
	}
	f, err := parent.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	current, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(current, st) || current.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errors.New("write requires an unchanged, singly linked file")
	}
	original, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(original) > MaxFileBytes {
		return nil, errors.New("existing file exceeds 20 MiB")
	}
	if !utf8.Valid(original) {
		return nil, errors.New("file is not UTF-8 text")
	}
	if p.ExpectedSHA256 != "" && p.ExpectedSHA256 != fmt.Sprintf("%x", sha256.Sum256(original)) {
		return nil, errors.New("the file has changed on disk since it was opened")
	}
	stat := current.Sys().(*syscall.Stat_t)
	sec, ns := birthTime(f, stat)
	e := pendingEdit{Root: p.Root, Path: filepath.Join(dir, path), Device: uint64(stat.Dev), Inode: stat.Ino, BirthSec: sec, BirthNsec: ns, Original: original, Updated: []byte(*p.Content)}
	if err := s.journal.stage(journalDir, e); err != nil {
		return nil, err
	}
	if err := replaceText(f, e.Updated); err != nil {
		if rollback := replaceText(f, original); rollback != nil {
			return nil, errors.Join(err, rollback)
		}
		return nil, errors.Join(err, s.journal.retire(journalDir))
	}
	return m.WorkspaceMutationOutput{}, s.journal.retire(journalDir)
}

func upload(p m.WorkspaceUploadParams) (any, error) {
	if len(p.Data) > MaxFileBytes {
		return nil, errors.New("upload exceeds 20 MiB")
	}
	r, err := fileRoot(p.WorkspaceFilePath)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	// Pin the containing directory during publication and cleanup.
	dir, err := resolve(r, filepath.Dir(p.Path))
	if err != nil {
		return nil, err
	}
	parent, err := r.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	tmp := ".camber-upload-" + rand.Text()
	f, err := parent.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	defer parent.Remove(tmp)
	_, err = f.Write(p.Data)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return nil, errors.Join(err, closeErr)
	}
	return m.WorkspaceMutationOutput{}, parent.Link(tmp, filepath.Base(p.Path))
}

func move(r *os.Root, src, dst string) error {
	if _, err := resolve(r, src); err != nil {
		return err
	}
	src, err := resolvedParent(r, src)
	if err != nil {
		return err
	}
	dst, err = resolvedParent(r, dst)
	if err != nil {
		return err
	}
	a, err := r.OpenFile(filepath.Dir(src), os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer a.Close()
	b, err := r.OpenFile(filepath.Dir(dst), os.O_RDONLY|syscall.O_DIRECTORY, 0)
	if err != nil {
		return err
	}
	defer b.Close()
	return renameExclusive(a, filepath.Base(src), b, filepath.Base(dst))
}

func list(ctx context.Context, p m.WorkspaceListParams) (m.WorkspaceListOutput, error) {
	r, err := openRoot(p.Root)
	if err != nil {
		return m.WorkspaceListOutput{}, err
	}
	defer r.Close()
	dir := strings.TrimSuffix(p.Path, "/")
	if p.Path == "/" {
		return m.WorkspaceListOutput{}, errors.New("expected relative directory")
	}
	if dir == "" {
		dir = "."
	} else if dir != "." {
		if err := validPath(dir); err != nil {
			return m.WorkspaceListOutput{}, err
		}
	}
	resolved, err := resolve(r, dir)
	if err != nil {
		return m.WorkspaceListOutput{}, err
	}
	f, err := r.OpenFile(resolved, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_DIRECTORY, 0)
	if err != nil {
		return m.WorkspaceListOutput{}, err
	}
	defer f.Close()
	entries, err := f.ReadDir(maxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return m.WorkspaceListOutput{}, err
	}
	if len(entries) > maxEntries {
		return m.WorkspaceListOutput{}, fmt.Errorf("directory exceeds %d entries", maxEntries)
	}
	out := m.WorkspaceListOutput{RootPath: p.Root, Entries: []m.WorkspaceEntry{}, DeferredDirectories: []string{}, GitStatus: treeStatus(ctx, p.Root, dir)}
	var names bytes.Buffer
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return m.WorkspaceListOutput{}, err
		}
		if e.Name() == ".git" {
			continue
		}
		rel := filepath.Join(dir, e.Name())
		entry := m.WorkspaceEntry{Path: filepath.Join(p.Root, rel), RelativePath: rel, Kind: "file"}
		directory, err := inspectEntry(r, filepath.Join(resolved, e.Name()), e)
		entry.Inaccessible = err != nil
		if directory {
			entry.Kind = "directory"
			entry.RelativePath += "/"
		}
		names.WriteString(entry.RelativePath)
		names.WriteByte(0)
		out.Entries = append(out.Entries, entry)
	}
	cmd := workspaceGit(ctx, "-C", p.Root, "check-ignore", "--stdin", "-z")
	cmd.Stdin = &names
	ignoredBytes, _ := cmd.Output()
	ignored := map[string]bool{}
	for name := range strings.SplitSeq(string(ignoredBytes), "\x00") {
		ignored[name] = true
	}
	out.Entries = slices.DeleteFunc(out.Entries, func(e m.WorkspaceEntry) bool { return !p.IncludeGitIgnored && ignored[e.RelativePath] })
	slices.SortFunc(out.Entries, func(a, b m.WorkspaceEntry) int {
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return strings.Compare(a.RelativePath, b.RelativePath)
	})
	for i := range out.Entries {
		e := &out.Entries[i]
		e.GitIgnored = ignored[e.RelativePath]
		if e.GitIgnored {
			out.GitStatus = append(out.GitStatus, m.WorkspaceGitStatus{Path: e.RelativePath, Status: "ignored"})
		}
		if e.Kind == "directory" && !e.Inaccessible {
			out.DeferredDirectories = append(out.DeferredDirectories, e.RelativePath)
		}
	}
	return out, ctx.Err()
}

// macOS can permit stat of a directory but deny reading its entries.
func inspectEntry(r *os.Root, name string, entry fs.DirEntry) (bool, error) {
	directory := entry.IsDir()
	if entry.Type()&fs.ModeSymlink != 0 {
		target, err := resolve(r, name)
		if err != nil {
			return false, err
		}
		info, err := r.Lstat(target)
		if err != nil {
			return false, err
		}
		name = target
		directory = info.IsDir()
		if !directory && !info.Mode().IsRegular() {
			return false, nil
		}
	} else if !directory && !entry.Type().IsRegular() {
		return false, nil
	}
	flags := os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW
	if directory {
		flags |= syscall.O_DIRECTORY
	}
	f, err := r.OpenFile(name, flags, 0)
	if err != nil {
		return directory, err
	}
	defer f.Close()
	if directory {
		if _, err := f.ReadDir(1); !errors.Is(err, io.EOF) {
			return true, err
		}
	}
	return directory, nil
}

// Git's -z porcelain format always uses repository-relative paths, including
// when the selected tree is a subdirectory of a worktree.
func treeStatus(ctx context.Context, root, subtree string) []m.WorkspaceGitStatus {
	result := []m.WorkspaceGitStatus{}
	prefix, err := workspaceGit(ctx, "-C", root, "rev-parse", "--show-prefix").Output()
	if err != nil {
		return result
	}
	out, err := git.ReadCommand(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--", ":(literal)"+subtree).Output()
	if err != nil {
		return result
	}
	records := bytes.Split(out, []byte{0})
	for i := 0; i < len(records); i++ {
		record := records[i]
		if len(record) < 4 {
			continue
		}
		xy := string(record[:2])
		status := "modified"
		switch {
		case xy == "??":
			status = "untracked"
		case strings.ContainsAny(xy, "RC"):
			status = "renamed"
			i++
		case strings.Contains(xy, "D"):
			status = "deleted"
		case strings.Contains(xy, "A"):
			status = "added"
		}
		path, ok := strings.CutPrefix(string(record[3:]), strings.TrimSuffix(string(prefix), "\n"))
		if ok {
			result = append(result, m.WorkspaceGitStatus{Path: path, Status: status})
		}
	}
	return result
}
