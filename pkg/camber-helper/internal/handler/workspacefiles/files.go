// Package workspacefiles implements the workspace RPCs for one authenticated
// paired socket. A paired device has the privileges of the daemon's OS user.
package workspacefiles

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"os/exec"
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
		return decode(raw, func(p m.WorkspaceListParams) (any, error) { return list(ctx, p) })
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
			_, err = r.Stat(p.Path)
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
			return m.WorkspaceMutationOutput{}, r.Mkdir(p.Path, 0700)
		})
	case (m.WorkspaceWriteParams{}).MethodName():
		return decode(raw, writeText)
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
		return decode(raw, trash)
	case (m.WorkspaceWatchParams{}).MethodName():
		return decode(raw, func(p m.WorkspaceWatchParams) (any, error) { return m.WorkspaceMutationOutput{}, s.watch(ctx, p.Root) })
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
	f, err := r.OpenFile(p.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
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
func writeText(p m.WorkspaceWriteParams) (any, error) {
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
	st, err := r.Lstat(p.Path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("write requires an existing regular file")
	}
	f, err := r.OpenFile(p.Path, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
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
	replace := func(data []byte) error {
		if _, err := f.WriteAt(data, 0); err != nil {
			return err
		}
		if err := f.Truncate(int64(len(data))); err != nil {
			return err
		}
		return f.Sync()
	}
	if err := replace([]byte(*p.Content)); err != nil {
		return nil, errors.Join(err, replace(original))
	}
	return m.WorkspaceMutationOutput{}, nil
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
	parent, err := r.OpenRoot(filepath.Dir(p.Path))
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

func list(ctx context.Context, p m.WorkspaceListParams) (any, error) {
	r, err := openRoot(p.Root)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	dir := strings.TrimSuffix(p.Path, "/")
	if p.Path == "/" {
		return nil, errors.New("expected relative directory")
	}
	if dir == "" {
		dir = "."
	} else if dir != "." {
		if err := validPath(dir); err != nil {
			return nil, err
		}
	}
	f, err := r.OpenFile(dir, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(maxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(entries) > maxEntries {
		return nil, fmt.Errorf("directory exceeds %d entries", maxEntries)
	}
	out := m.WorkspaceListOutput{RootPath: p.Root, Entries: []m.WorkspaceEntry{}, DeferredDirectories: []string{}, GitStatus: treeStatus(ctx, p.Root, dir)}
	var names bytes.Buffer
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if e.Name() == ".git" {
			continue
		}
		rel := filepath.Join(dir, e.Name())
		entry := m.WorkspaceEntry{Path: filepath.Join(p.Root, rel), RelativePath: rel, Kind: "file"}
		if directoryEntry(r, rel, e) {
			entry.RelativePath += "/"
			entry.Kind = "directory"
		}
		names.WriteString(entry.RelativePath)
		names.WriteByte(0)
		out.Entries = append(out.Entries, entry)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", p.Root, "check-ignore", "--stdin", "-z")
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
		if e.Kind == "directory" {
			out.DeferredDirectories = append(out.DeferredDirectories, e.RelativePath)
		}
	}
	return out, ctx.Err()
}

// Use the same confined directory classification in snapshots and watcher updates.
func directoryEntry(root *os.Root, path string, entry fs.DirEntry) bool {
	if entry.Type()&os.ModeSymlink == 0 {
		return entry.IsDir()
	}
	target, err := root.Stat(path)
	return err == nil && target.IsDir()
}

// Git's -z porcelain format always uses repository-relative paths, including
// when the selected tree is a subdirectory of a worktree.
func treeStatus(ctx context.Context, root, subtree string) []m.WorkspaceGitStatus {
	result := []m.WorkspaceGitStatus{}
	prefix, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--show-prefix").Output()
	if err != nil {
		return result
	}
	out, err := exec.CommandContext(ctx, "git", "--no-optional-locks", "--literal-pathspecs", "-C", root, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--", subtree).Output()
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
