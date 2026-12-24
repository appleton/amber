package acpnav

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/gitenv"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteterminal"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/google/uuid"
	pkgerrors "github.com/pkg/errors"
)

const bundleChunk = 192 << 10 // Default for helpers that do not negotiate a chunk size.
const maxBundleChunk = 3 << 20

// Share the staging budget across all incoming and outgoing bundles in this store.
const maxBundle int64 = 2 << 30
const transferDiskReserve = 64 << 20
const maxPendingBundles = 8
const transferTimeout = 3 * time.Minute

var commitID = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)

func canonicalUUID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

// A store can be opened by multiple desktop helpers. One advisory lock bounds
// concurrent pack/checkout work and serializes quota checks, chunk writes and
// crash recovery without holding a navigation database write transaction.
func transferCall[T any](ctx context.Context, s *Store, f func(context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()
	return withTransferLock(ctx, s, f)
}

func withTransferLock[T any](ctx context.Context, s *Store, f func(context.Context) (T, error)) (T, error) {
	var zero T
	if err := os.MkdirAll(s.transferRoot, 0700); err != nil {
		return zero, err
	}
	lock, err := os.OpenFile(filepath.Join(s.transferRoot, "lock"), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return zero, err
	}
	defer lock.Close()
	if err = lockFileContext(ctx, lock); err != nil {
		return zero, err
	}
	return f(ctx)
}

func lockFileContext(ctx context.Context, lock *os.File) error {
	for {
		err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	return nil
}

func (s *Store) WorkspaceRevision(ctx context.Context, p methods.ACPNavWorkspaceRevisionParams) (methods.ACPNavWorkspaceRevisionOutput, error) {
	var out methods.ACPNavWorkspaceRevisionOutput
	if !canonicalUUID(p.WorkspaceID) {
		return out, errors.New("invalid workspaceId")
	}
	var path string
	err := s.db.QueryRowContext(ctx, "SELECT p.path FROM projects p JOIN nav_workspace_ids ids USING(path) WHERE ids.workspace_id=?", p.WorkspaceID).Scan(&path)
	if err != nil {
		return out, err
	}
	if err = s.requireCheckoutRoot(ctx, path); err != nil {
		return out, err
	}
	env := transferGitEnv()
	ref, err := s.runGit(ctx, env, "-C", path, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return out, err
	}
	name := strings.TrimSpace(string(ref))
	// Resolve the sampled ref so a concurrent checkout cannot pair a branch
	// with the commit from an unrelated branch.
	head, err := s.runGit(ctx, env, "-C", path, "rev-parse", "--verify", "--end-of-options", name+"^{commit}")
	if err != nil {
		return out, err
	}
	current, err := s.runGit(ctx, env, "-C", path, "rev-parse", "--symbolic-full-name", "HEAD")
	if err != nil {
		return out, err
	}
	if !bytes.Equal(ref, current) {
		return out, errors.New("workspace HEAD changed while reading its revision")
	}
	out.Commit = strings.TrimSpace(string(head))
	if name != "HEAD" {
		out.Branch = strings.TrimPrefix(name, "refs/heads/")
	}
	return out, nil
}

func (s *Store) WorkspaceBundleBase(ctx context.Context, p methods.ACPNavWorkspaceBundleBaseParams) (methods.ACPNavWorkspaceBundleBaseOutput, error) {
	out := methods.ACPNavWorkspaceBundleBaseOutput{MaxChunkBytes: maxBundleChunk}
	if !canonicalUUID(p.ProjectID) {
		return out, errors.New("invalid projectId")
	}
	var path string
	err := s.db.QueryRowContext(ctx, "SELECT path FROM projects WHERE project_id=? AND is_worktree=0", p.ProjectID).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	data, err := s.runGit(ctx, transferGitEnv(), "-C", path, "rev-parse", "--verify", "HEAD^{commit}")
	if err == nil {
		out.Commit = strings.TrimSpace(string(data))
	}
	return out, ctx.Err()
}

type workspaceExport struct {
	Params methods.ACPNavExportWorkspaceParams
	Output methods.ACPNavExportWorkspaceOutput
}

func (s *Store) ExportWorkspace(ctx context.Context, p methods.ACPNavExportWorkspaceParams) (methods.ACPNavExportWorkspaceOutput, error) {
	return transferCall(ctx, s, func(ctx context.Context) (methods.ACPNavExportWorkspaceOutput, error) {
		out := methods.ACPNavExportWorkspaceOutput{MaxChunkBytes: maxBundleChunk}
		if !canonicalUUID(p.WorkspaceID) || (p.BaseCommit != "" && !commitID.MatchString(p.BaseCommit)) {
			return out, errors.New("invalid workspace or base commit")
		}
		if !canonicalUUID(p.RequestID) {
			return out, errors.New("invalid requestId")
		}
		dir := filepath.Join(s.transferRoot, "pending", p.RequestID)
		manifest := filepath.Join(dir, "export.json")
		if raw, err := os.ReadFile(manifest); err == nil {
			var prior workspaceExport
			if err = json.Unmarshal(raw, &prior); err != nil {
				return out, err
			}
			if prior.Params.WorkspaceID != p.WorkspaceID {
				return out, errors.New("requestId already used for another export")
			}
			now := time.Now()
			prior.Output.MaxChunkBytes = maxBundleChunk
			return prior.Output, os.Chtimes(dir, now, now)
		} else if !errors.Is(err, os.ErrNotExist) {
			return out, err
		}
		if p.ExpectedCommit != "" && !commitID.MatchString(p.ExpectedCommit) {
			return out, errors.New("invalid expectedCommit")
		}
		var path string
		err := s.db.QueryRowContext(ctx, `SELECT ids.project_id,p.path,COALESCE(NULLIF(parent.nickname,''),parent.name,NULLIF(p.nickname,''),p.name)
 FROM projects p JOIN nav_workspace_ids ids USING(path) LEFT JOIN projects parent ON parent.path=p.parent_path WHERE ids.workspace_id=?`, p.WorkspaceID).Scan(&out.ProjectID, &path, &out.ProjectName)
		if err != nil {
			return out, err
		}
		if err = s.requireCheckoutRoot(ctx, path); err != nil {
			return out, err
		}
		gitEnv := transferGitEnv()
		head, err := s.runGit(ctx, gitEnv, "-C", path, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return out, err
		}
		out.Commit = strings.TrimSpace(string(head))
		if p.ExpectedCommit != "" && out.Commit != p.ExpectedCommit {
			return out, errors.New("workspace HEAD changed; refresh the source revision before transferring")
		}
		if _, err = s.stage(p.RequestID); err != nil {
			return out, err
		}
		if out.Commit != p.BaseCommit {
			args := []string{"-C", path, "bundle", "create", "-", "HEAD"}
			if p.BaseCommit != "" {
				if _, err = s.runGit(ctx, gitEnv, "-C", path, "merge-base", "--is-ancestor", p.BaseCommit, out.Commit); err == nil {
					args = append(args, "^"+p.BaseCommit)
				}
			}
			file := filepath.Join(dir, "out.bundle")
			out.Size, err = s.writeGitBundle(ctx, file, gitEnv, args)
			if err != nil {
				return out, err
			}
			if err = checkBundleHead(file, out.Commit); err != nil {
				return out, err
			}
		}
		raw, err := json.Marshal(workspaceExport{p, out})
		if err != nil {
			return out, err
		}
		tmp := manifest + ".tmp"
		if err = os.WriteFile(tmp, raw, 0600); err != nil {
			return out, err
		}
		return out, os.Rename(tmp, manifest)
	})
}

// Stream stdout so pack generation stops at the disk limit even when the
// object database compresses poorly. No bundle is loaded into helper memory.
func (s *Store) writeGitBundle(ctx context.Context, path string, env, args []string) (size int64, err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return 0, err
	}
	defer func() {
		f.Close()
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	space, err := s.bundleSpace()
	if err != nil {
		return 0, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = append(gitenv.WithoutOverrides(os.Environ()), env...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	if err = cmd.Start(); err != nil {
		return 0, err
	}
	n, err := io.Copy(f, io.LimitReader(pipe, space+1))
	if err != nil || n > space {
		cancel()
		pipe.Close()
		_ = cmd.Wait()
		if err != nil {
			return 0, err
		}
		return 0, bundleSpaceError(space)
	}
	if err = cmd.Wait(); err != nil {
		return 0, fmt.Errorf("creating workspace bundle: %w", err)
	}
	return n, f.Sync()
}

// Called under the transfer lock. Count logical file lengths so sparse files
// and interrupted uploads consume the same quota as completed bundles.
func (s *Store) bundleSpace() (int64, error) {
	parent := filepath.Join(s.transferRoot, "pending")
	entries, err := os.ReadDir(parent)
	if err != nil {
		return 0, err
	}
	remaining := maxBundle
	for _, entry := range entries {
		for _, name := range []string{"in.bundle", "out.bundle"} {
			info, err := os.Stat(filepath.Join(parent, entry.Name(), name))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return 0, err
			}
			remaining -= info.Size()
			if remaining <= 0 {
				return 0, nil
			}
		}
	}
	free, err := ownedAvailableBytes(parent)
	if err != nil || free <= transferDiskReserve {
		return 0, err
	}
	return int64(min(uint64(remaining), free-transferDiskReserve)), nil
}

func bundleSpaceError(available int64) error {
	return fmt.Errorf("insufficient workspace transfer space (%d MiB available). Pending bundles share 2 GiB and require 64 MiB of free disk space", available>>20)
}

func checkBundleHead(file, commit string) error {
	fileHandle, err := os.Open(file)
	if err != nil {
		return err
	}
	defer fileHandle.Close()
	// Inspect the bounded bundle header before passing it to Git. Transfers
	// advertise one HEAD, with optional prerequisites and v3 capabilities.
	prefix, err := io.ReadAll(io.LimitReader(fileHandle, 64<<10))
	if err != nil {
		return err
	}
	header, pack, ok := bytes.Cut(prefix, []byte("\n\n"))
	if !ok || !bytes.HasSuffix(header, []byte("\n"+commit+" HEAD")) || len(pack) < 12 || string(pack[:4]) != "PACK" {
		return errors.New("invalid bundle header or unexpected HEAD")
	}
	if binary.BigEndian.Uint32(pack[8:12]) > 2_000_000 {
		return errors.New("bundle exceeds Git object count limit")
	}
	return nil
}

// Called with the transfer lock held. Only validated UUIDs become path components.
func (s *Store) stage(id string) (string, error) {
	if !canonicalUUID(id) {
		return "", errors.New("invalid requestId")
	}
	parent := filepath.Join(s.transferRoot, "pending")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return "", err
	}
	count := 0
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return "", err
		}
		if time.Since(info.ModTime()) > 24*time.Hour {
			if err = os.RemoveAll(filepath.Join(parent, entry.Name())); err != nil {
				return "", err
			}
			continue
		}
		count++
	}
	dir := filepath.Join(parent, id)
	now := time.Now()
	err = os.Chtimes(dir, now, now)
	if err == nil {
		return dir, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if count >= maxPendingBundles {
		return "", errors.New("too many pending transfers")
	}
	return dir, os.Mkdir(dir, 0700)
}

func (s *Store) ReadWorkspaceBundle(ctx context.Context, p methods.ACPNavReadWorkspaceBundleParams) (methods.ACPNavReadWorkspaceBundleOutput, error) {
	return transferCall(ctx, s, func(ctx context.Context) (methods.ACPNavReadWorkspaceBundleOutput, error) {
		var out methods.ACPNavReadWorkspaceBundleOutput
		if !canonicalUUID(p.RequestID) || p.Offset < 0 || p.Offset >= maxBundle {
			return out, errors.New("invalid bundle read")
		}
		dir := filepath.Join(s.transferRoot, "pending", p.RequestID)
		f, err := os.Open(filepath.Join(dir, "out.bundle"))
		if err != nil {
			return out, err
		}
		defer f.Close()
		chunkSize := p.MaxBytes
		if chunkSize < 0 || chunkSize > maxBundleChunk {
			return out, errors.New("invalid bundle read size")
		}
		if chunkSize == 0 {
			chunkSize = bundleChunk
		}
		buf := make([]byte, chunkSize)
		n, err := f.ReadAt(buf, p.Offset)
		if err != nil && (n == 0 || !errors.Is(err, io.EOF)) {
			return out, err
		}
		out.Data = base64.StdEncoding.EncodeToString(buf[:n])
		now := time.Now()
		return out, os.Chtimes(dir, now, now)
	})
}
func (s *Store) WriteWorkspaceBundle(ctx context.Context, p methods.ACPNavWriteWorkspaceBundleParams) (methods.ACPNavWriteWorkspaceBundleOutput, error) {
	return transferCall(ctx, s, func(ctx context.Context) (methods.ACPNavWriteWorkspaceBundleOutput, error) {
		var out methods.ACPNavWriteWorkspaceBundleOutput
		if len(p.Data) == 0 || len(p.Data) > base64.StdEncoding.EncodedLen(maxBundleChunk) || p.Offset < 0 || p.Offset >= maxBundle {
			return out, errors.New("invalid bundle chunk")
		}
		chunk, err := base64.StdEncoding.DecodeString(p.Data)
		if err != nil {
			return out, err
		}
		end := p.Offset + int64(len(chunk))
		if len(chunk) == 0 || end > maxBundle {
			return out, errors.New("invalid bundle size")
		}
		dir, err := s.stage(p.RequestID)
		if err != nil {
			return out, err
		}
		f, err := os.OpenFile(filepath.Join(dir, "in.bundle"), os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			return out, err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return out, err
		}
		if p.Offset > info.Size() {
			return out, errors.New("bundle chunk leaves a gap")
		}
		overlap := min(info.Size()-p.Offset, int64(len(chunk)))
		if overlap > 0 {
			prior := make([]byte, overlap)
			if _, err = f.ReadAt(prior, p.Offset); err != nil {
				return out, err
			}
			if !bytes.Equal(prior, chunk[:overlap]) {
				return out, errors.New("retried chunk differs")
			}
		}
		if end > info.Size() {
			space, err := s.bundleSpace()
			if err != nil {
				return out, err
			}
			if end-info.Size() > space {
				return out, bundleSpaceError(space)
			}
			if _, err = f.WriteAt(chunk[overlap:], p.Offset+overlap); err != nil {
				return out, err
			}
		}
		out.NextOffset = end
		return out, nil
	})
}
func (s *Store) ReleaseWorkspaceBundle(ctx context.Context, p methods.ACPNavReleaseWorkspaceBundleParams) (methods.ACPNavReleaseWorkspaceBundleOutput, error) {
	return transferCall(ctx, s, func(ctx context.Context) (methods.ACPNavReleaseWorkspaceBundleOutput, error) {
		var out methods.ACPNavReleaseWorkspaceBundleOutput
		if !canonicalUUID(p.RequestID) {
			return out, errors.New("invalid requestId")
		}
		return out, os.RemoveAll(filepath.Join(s.transferRoot, "pending", p.RequestID))
	})
}

func (s *Store) ImportWorkspace(ctx context.Context, p methods.ACPNavImportWorkspaceParams) (methods.ACPNavProject, error) {
	ctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()
	file := filepath.Join(s.transferRoot, "pending", p.RequestID, "in.bundle")
	return s.importWorkspace(ctx, p, uint64(maxBundle), false, func(ctx context.Context, repo string) error {
		return s.receiveCommit(ctx, repo, file, p.Commit, p.Size > 0)
	})
}

type receiveWorkspaceCommit func(context.Context, string) error

// Keep the resolved checkout and generated worktree name stable across retries.
type importPlan struct {
	methods.ACPNavImportWorkspaceParams
	Root   string `json:"root,omitempty"`
	Name   string `json:"worktreeName,omitempty"`
	Branch string `json:"branch,omitempty"`
	Marked bool   `json:"marked,omitempty"`
}

func checkoutDestination(p methods.ACPNavImportWorkspaceParams) (string, error) {
	path := strings.TrimSpace(p.CheckoutPath)
	if path == "" {
		// Older senders only provide a display name. Never interpret it as a path.
		name := strings.TrimSpace(p.ProjectName)
		if !validCheckoutName(name) {
			name = "project-" + p.ProjectID[:8]
		}
		path = "~/projects/" + name
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = home + path[1:]
	}
	if strings.ContainsAny(path, "\x00\r\n") || !filepath.IsAbs(path) || filepath.Clean(path) != path || !validCheckoutName(filepath.Base(path)) {
		return "", errors.New("choose a new project folder using an absolute path or ~/")
	}
	for _, part := range strings.Split(path, "/") {
		if strings.EqualFold(part, ".git") {
			return "", errors.New("cannot create a project inside .git")
		}
	}
	return path, nil
}

func validCheckoutName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.EqualFold(name, ".git") &&
		!strings.ContainsAny(name, "/\\\x00\r\n") && len(name) <= 255
}

// Recheck a receipt when the desktop retries a failed first prompt. Listing
// projects alone cannot detect a checkout replaced outside Amber.
func (s *Store) verifyWorkspaceImport(ctx context.Context, p methods.ACPNavVerifyWorkspaceImportParams) (bool, error) {
	if !canonicalUUID(p.RequestID) || !canonicalUUID(p.WorkspaceID) {
		return false, errors.New("invalid import identity")
	}
	var saved, result string
	err := s.db.QueryRowContext(ctx, "SELECT params, result FROM workspace_imports WHERE request_id=? AND result<>''", p.RequestID).Scan(&saved, &result)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var plan importPlan
	var project methods.ACPNavProject
	if err := json.Unmarshal([]byte(saved), &plan); err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(result), &project); err != nil {
		return false, err
	}
	if project.Path != p.WorkspacePath || project.WorkspaceID != p.WorkspaceID {
		return false, nil
	}
	return s.matchesWorkspaceImport(ctx, p.RequestID, plan, project)
}

func (s *Store) matchesWorkspaceImport(ctx context.Context, requestID string, plan importPlan, project methods.ACPNavProject) (bool, error) {
	root := plan.Root
	if root == "" {
		// Older receipts can refer to the main checkout itself.
		root = project.Path
		if project.ParentPath != nil {
			root = *project.ParentPath
		}
	}
	root = cleanPath(root)
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM projects w JOIN projects root ON root.path=COALESCE(w.parent_path,w.path)
		WHERE w.path=? AND w.workspace_id=?
		  AND root.path=? AND root.project_id=? AND root.is_worktree=0
	)`, project.Path, project.WorkspaceID, root, plan.ProjectID).Scan(&exists)
	if err != nil || !exists {
		return false, err
	}
	// Missing files are definitive. Do not discard a receipt on transient
	// filesystem errors, a failed Git command or a cancelled request.
	for _, path := range []string{root, project.Path} {
		info, err := os.Lstat(filepath.Join(path, ".git"))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if path != root && !info.Mode().IsRegular() {
			return false, nil
		}
	}
	err = s.verifyTransferRepository(ctx, root, project.Path)
	if errors.Is(err, errDifferentRepository) || errors.Is(err, errNotCheckoutRoot) {
		return false, nil
	}
	if err != nil || root == project.Path {
		return err == nil, err
	}
	if !plan.Marked {
		// Older helpers did not write a marker. Never turn an ambiguous
		// legacy receipt into a fresh import that could repeat setup.
		if err := s.verifyTransferWorktree(ctx, root, project.Path, plan.Branch, plan.Commit); err != nil {
			return false, fmt.Errorf("cannot verify earlier import at %s, inspect the existing workspace: %w", project.Path, err)
		}
		return true, nil
	}
	return s.checkImportMarker(ctx, project.Path, requestID)
}

// Git's common directory is shared by every worktree. A marker inside the
// private Git directory survives branch changes but not worktree replacement.
func (s *Store) importMarker(ctx context.Context, path, requestID string) (string, error) {
	dir, err := s.runGit(ctx, transferGitEnv(), "-C", path, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	return filepath.Join(strings.TrimSpace(string(dir)), "amber-import-"+requestID), nil
}

func (s *Store) checkImportMarker(ctx context.Context, path, requestID string) (bool, error) {
	marker, err := s.importMarker(ctx, path, requestID)
	if err != nil {
		return false, err
	}
	info, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil && info.Mode().IsRegular(), err
}

func (s *Store) importWorkspace(ctx context.Context, p methods.ACPNavImportWorkspaceParams, checkoutCap uint64, requireExisting bool, receive receiveWorkspaceCommit) (methods.ACPNavProject, error) {
	var setupScript string
	project, err := withTransferLock(ctx, s, func(ctx context.Context) (methods.ACPNavProject, error) {
		var out methods.ACPNavProject
		if !canonicalUUID(p.RequestID) || !canonicalUUID(p.ProjectID) || !commitID.MatchString(p.Commit) || len(p.ProjectName) > 1024 || p.Size < 0 || p.Size > maxBundle {
			return out, errors.New("invalid import metadata")
		}
		var plan importPlan
		var saved, result, setupState string
		err := s.db.QueryRowContext(ctx, `
SELECT params, result, COALESCE(setup.state, 'complete')
FROM workspace_imports AS imports
LEFT JOIN workspace_import_setup AS setup USING (request_id)
WHERE imports.request_id = ?
`, p.RequestID).Scan(&saved, &result, &setupState)
		if err == nil {
			if err = json.Unmarshal([]byte(saved), &plan); err != nil {
				return out, err
			}
			if plan.ProjectID != p.ProjectID || plan.Commit != p.Commit || plan.CheckoutPath != p.CheckoutPath {
				return out, errors.New("requestId already used for another import")
			}
			if result != "" {
				if err := json.Unmarshal([]byte(result), &out); err != nil {
					return methods.ACPNavProject{}, err
				}
				// Setup failures and interruptions preserve the workspace too.
				// Check its identity before suggesting manual recovery.
				valid, err := s.matchesWorkspaceImport(ctx, p.RequestID, plan, out)
				if err != nil {
					return methods.ACPNavProject{}, err
				}
				if !valid {
					return methods.ACPNavProject{}, errStaleImport
				}
				switch setupState {
				case "complete":
					return out, nil
				case "failed":
					return out, pkgerrors.Errorf("destination setup failed. Inspect and finish setup manually in the preserved workspace at %s", out.Path)
				default:
					return out, pkgerrors.Errorf("destination setup at %s may still be running or may have been interrupted. Retry this same import to check for completion. If setup stopped, inspect the preserved workspace and finish setup manually", out.Path)
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return out, err
		} else {
			plan.ACPNavImportWorkspaceParams = p
		}
		// Pin the initiating desktop's prefix before publishing a checkout.
		prefix, err := s.workspaceBranchPrefix(ctx, plan.BranchPrefix)
		if err != nil {
			return out, err
		}
		file := filepath.Join(s.transferRoot, "pending", p.RequestID, "in.bundle")
		if p.Size > 0 {
			info, err := os.Stat(file)
			if err != nil {
				return out, err
			}
			if info.Size() != p.Size {
				return out, errors.New("incomplete bundle upload")
			}
		}
		var repo string
		err = s.db.QueryRowContext(ctx, "SELECT path FROM projects WHERE project_id=? AND is_worktree=0", p.ProjectID).Scan(&repo)
		newRoot := errors.Is(err, sql.ErrNoRows)
		if newRoot && requireExisting {
			return out, errors.New("the selected destination checkout is no longer registered")
		}
		if newRoot {
			repo = plan.Root
			if repo == "" {
				repo, err = checkoutDestination(plan.ACPNavImportWorkspaceParams)
				if err != nil {
					return out, err
				}
			}
		} else if err != nil {
			return out, err
		}
		// A concurrent push can register this project while the user is choosing
		// a destination. Never silently redirect an explicit checkout or run
		// setup from a different project directory. Linked clones omit the path.
		if !newRoot && p.CheckoutPath != "" {
			requested, err := checkoutDestination(p)
			if err != nil {
				return out, err
			}
			if cleanPath(requested) != cleanPath(repo) {
				return out, fmt.Errorf("project already registered at %s instead of %s. Refresh projects and choose the existing checkout", repo, requested)
			}
		}
		if plan.Root != "" && cleanPath(plan.Root) != cleanPath(repo) {
			return out, errors.New("destination project changed during transfer")
		}
		if saved == "" {
			plan.Root = repo
			params, err := json.Marshal(plan)
			if err != nil {
				return out, err
			}
			if _, err = s.db.ExecContext(ctx, "INSERT INTO workspace_imports(request_id,params,result) VALUES(?,?, '')", p.RequestID, string(params)); err != nil {
				return out, err
			}
		}
		// New roots have no existing checkout to disturb. Publish their populated
		// working directory by rename; a failed unpack never becomes navigable.
		received := false
		if newRoot {
			if exists, err := s.projectExists(ctx, cleanPath(repo)); err != nil {
				return out, err
			} else if exists {
				return out, fmt.Errorf("%s is already registered. Link the existing project or choose a different folder", repo)
			}
			info, statErr := os.Lstat(repo)
			switch {
			case errors.Is(statErr, os.ErrNotExist):
				if err = s.createTransferRoot(ctx, repo, p.Commit, p.RequestID, checkoutCap, receive); err != nil {
					return out, err
				}
				received = true
			case statErr != nil:
				return out, statErr
			default:
				// A new source revision has a different receipt. Reuse only
				// an unpublished registration owned by this same project.
				if !info.IsDir() || !s.canResumeTransferRoot(ctx, repo, p, saved != "") {
					return out, fmt.Errorf("%s already exists. Link the existing project or choose a different folder", repo)
				}
			}
		} else if !filepath.IsAbs(repo) {
			return out, errors.New("registered repository path must be absolute")
		}
		repo = cleanPath(repo)
		if err = s.requireCheckoutRoot(ctx, repo); err != nil {
			return out, err
		}
		// Existing and resumed checkouts may already have the commit. Let
		// the transport finish negotiation even when no objects are needed.
		if !received {
			if err = receive(ctx, repo); err != nil {
				return out, err
			}
		}

		reportWorkspaceProgress(ctx, "create", "Using checkout "+repo+"\n")
		// Keep path and branch components independent of remote display names.
		dir, err := worktreeStorageDir(repo)
		if err != nil {
			return out, err
		}
		if plan.Name == "" {
			s.worktreeMu.Lock()
			plan.Name, err = s.generateAvailableWorktreeName(ctx, repo, dir, prefix)
			s.worktreeMu.Unlock()
			if err != nil {
				return out, err
			}
			plan.Branch = worktreeBranch(prefix, plan.Name)
			plan.Marked = true
			params, err := json.Marshal(plan)
			if err != nil {
				return out, err
			}
			if _, err = s.db.ExecContext(ctx, "UPDATE workspace_imports SET params=? WHERE request_id=?", string(params), p.RequestID); err != nil {
				return out, err
			}
		}
		name := plan.Name
		path := filepath.Join(dir, name)
		reportWorkspaceProgress(ctx, "create", fmt.Sprintf("Creating branch %s at %.12s\nChecking out %s\n", plan.Branch, p.Commit, path))
		if err = s.transferWorktree(ctx, repo, path, plan, checkoutCap); err != nil {
			return out, err
		}

		conn, err := s.db.Conn(ctx)
		if err != nil {
			return out, pkgerrors.WithStack(err)
		}
		defer conn.Close()
		// Sync the receipt to disk before launching a script with external effects.
		if _, err := conn.ExecContext(ctx, "PRAGMA synchronous=FULL"); err != nil {
			return out, pkgerrors.WithStack(err)
		}
		defer conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA synchronous=NORMAL")
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return out, err
		}
		defer tx.Rollback()
		now := nowString()
		if newRoot {
			rootName := strings.TrimSpace(p.ProjectName)
			if rootName == "" {
				rootName = p.ProjectID
			}
			if err = s.upsertProjectTx(ctx, tx, methods.ACPNavUpsertProjectParams{Path: repo, Name: rootName}, now); err != nil {
				return out, err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE projects SET project_id=? WHERE path=?", p.ProjectID, repo); err != nil {
				return out, err
			}
		} else if err := tx.QueryRowContext(ctx, "SELECT setup_script FROM projects WHERE path=? AND project_id=? AND is_worktree=0", repo, p.ProjectID).Scan(&setupScript); err != nil {
			return out, pkgerrors.Wrap(err, "reading destination project setup")
		}
		if err = s.upsertProjectTx(ctx, tx, methods.ACPNavUpsertProjectParams{Path: path, Name: name, IsWorktree: true, ParentPath: &repo}, now); err != nil {
			return out, err
		}
		project := methods.ACPNavProject{Path: path, Name: name, ProjectID: p.ProjectID, ParentPath: &repo, IsWorktree: true, CreatedAt: now, UpdatedAt: now}
		if err = tx.QueryRowContext(ctx, "SELECT workspace_id,display_order FROM projects WHERE path=?", path).Scan(&project.WorkspaceID, &project.DisplayOrder); err != nil {
			return out, err
		}
		data, err := json.Marshal(project)
		if err != nil {
			return out, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE workspace_imports SET result=? WHERE request_id=?", string(data), p.RequestID); err != nil {
			return out, err
		}
		if strings.TrimSpace(setupScript) != "" {
			if _, err := tx.ExecContext(ctx, "INSERT INTO workspace_import_setup(request_id,state) VALUES(?, 'started')", p.RequestID); err != nil {
				return out, pkgerrors.WithStack(err)
			}
		}
		if err := tx.Commit(); err != nil {
			return out, pkgerrors.WithStack(err)
		}
		if newRoot {
			// The marker is only for recovery before registration, even
			// when a newer revision completed an older interrupted push.
			_ = os.Remove(filepath.Join(repo, ".git", "amber-import"))
		}
		return project, nil
	})
	if err != nil || strings.TrimSpace(setupScript) == "" {
		return project, err
	}

	// The receipt owns this attempt. Run outside the transfer lock so other
	// workspace operations can continue while setup runs.
	var output func(string)
	if progress, ok := ctx.Value(progressKey{}).(workspaceProgress); ok {
		progress.WriteProgress("setup", "Running setup in "+project.Path+"\n")
		output = func(data string) { progress.WriteProgress("setup", data) }
	}
	setupErr := remoteterminal.RunWorktreeScriptWithOutput(ctx, project.Path, setupScript, output)
	if errors.Is(setupErr, context.Canceled) || errors.Is(setupErr, context.DeadlineExceeded) {
		return project, pkgerrors.Wrapf(setupErr, "destination setup was interrupted. Inspect the preserved workspace and finish setup manually at %s", project.Path)
	}
	setupState := "complete"
	if setupErr != nil {
		setupState = "failed"
	}
	finishCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finish()
	if _, err := s.db.ExecContext(finishCtx, "UPDATE workspace_import_setup SET state=? WHERE request_id=?", setupState, p.RequestID); err != nil {
		return project, pkgerrors.Wrapf(errors.Join(setupErr, err), "could not record the destination setup outcome. Verify setup in the preserved workspace at %s", project.Path)
	}
	if setupErr != nil {
		return project, pkgerrors.Wrapf(setupErr, "destination setup failed. Inspect and finish setup manually in the preserved workspace at %s", project.Path)
	}
	return project, nil
}

// Refuse to discover an enclosing repository if a registered checkout has
// disappeared or been replaced by an ordinary folder.
var (
	errStaleImport         = errors.New("the imported workspace was removed or replaced. Refresh projects before retrying")
	errDifferentRepository = errors.New("transfer checkout belongs to another repository")
	errNotCheckoutRoot     = errors.New("registered path is not the root of a checkout")
)

func (s *Store) requireCheckoutRoot(ctx context.Context, path string) error {
	out, err := s.runGit(ctx, transferGitEnv(), "-C", path, "rev-parse", "--is-inside-work-tree", "--show-prefix")
	if err != nil {
		return err
	}
	if string(out) != "true\n\n" {
		return errNotCheckoutRoot
	}
	return nil
}

func (s *Store) canResumeTransferRoot(ctx context.Context, repo string, p methods.ACPNavImportWorkspaceParams, retry bool) bool {
	gitDir := filepath.Join(repo, ".git")
	info, err := os.Lstat(gitDir)
	if err != nil || !info.IsDir() {
		return false
	}
	marker := filepath.Join(gitDir, "amber-import")
	info, err = os.Lstat(marker)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(p.RequestID)) {
		return false
	}
	id, err := os.ReadFile(marker)
	if err != nil || !canonicalUUID(string(id)) {
		return false
	}
	if string(id) == p.RequestID {
		return retry
	}
	var params string
	if err := s.db.QueryRowContext(ctx, "SELECT params FROM workspace_imports WHERE request_id=? AND result=''", string(id)).Scan(&params); err != nil {
		return false
	}
	var previous importPlan
	if json.Unmarshal([]byte(params), &previous) != nil || previous.RequestID != string(id) ||
		previous.ProjectID != p.ProjectID || previous.Root != repo || previous.CheckoutPath != p.CheckoutPath || previous.Commit == p.Commit {
		return false
	}
	// Preserve the main checkout. Only the new linked workspace is
	// populated at the new commit, as for an already registered project.
	head, err := s.runGit(ctx, transferGitEnv(), "-C", repo, "rev-parse", "HEAD")
	return err == nil && strings.TrimSpace(string(head)) == previous.Commit
}

func (s *Store) createTransferRoot(ctx context.Context, repo, commit, requestID string, checkoutCap uint64, receive receiveWorkspaceCommit) error {
	parent := filepath.Dir(repo)
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".amber-import-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	format := "sha1"
	if len(commit) == 64 {
		format = "sha256"
	}
	env := transferGitEnv()
	if _, err := s.runGit(ctx, env, "init", "--quiet", "--initial-branch=main", "--object-format="+format, tmp); err != nil {
		return err
	}
	reportWorkspaceProgress(ctx, "transfer", fmt.Sprintf("Fetching %.12s into %s\n", commit, repo))
	if err := receive(ctx, tmp); err != nil {
		return err
	}
	if _, err := s.runGit(ctx, env, "-C", tmp, "update-ref", "HEAD", commit); err != nil {
		return err
	}
	reportWorkspaceProgress(ctx, "transfer", "\nChecking out "+repo+"\n")
	if err := s.populateTransferCheckout(ctx, tmp, checkoutCap); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmp, ".git", "amber-import"), []byte(requestID), 0600); err != nil {
		return err
	}
	return os.Rename(tmp, repo)
}

func (s *Store) hasTransferCommit(ctx context.Context, repo, commit string) bool {
	out, err := s.runGit(ctx, transferGitEnv(), "-C", repo, "rev-parse", "--verify", commit+"^{commit}")
	return err == nil && strings.TrimSpace(string(out)) == commit
}

func (s *Store) receiveCommit(ctx context.Context, repo, file, commit string, hasBundle bool) error {
	env := transferGitEnv()
	if s.hasTransferCommit(ctx, repo, commit) {
		return nil
	}
	if !hasBundle {
		return errors.New("destination does not contain requested commit")
	}
	if err := checkBundleHead(file, commit); err != nil {
		return err
	}
	// unbundle verifies prerequisites and imports objects without moving any
	// existing refs, including the destination's checked-out branch.
	if out, err := s.runGit(ctx, env, "-C", repo, "-c", "transfer.fsckObjects=true", "bundle", "unbundle", file, "HEAD"); err != nil {
		return fmt.Errorf("unpacking workspace bundle: %w: %.1024s", err, out)
	}
	if !s.hasTransferCommit(ctx, repo, commit) {
		return errors.New("bundle does not contain requested commit")
	}
	return nil
}

func (s *Store) transferWorktree(ctx context.Context, repo, path string, plan importPlan, checkoutCap uint64) error {
	branch, commit, requestID := plan.Branch, plan.Commit, plan.RequestID
	env := transferGitEnv()
	if _, err := os.Lstat(path); err == nil {
		// Recovery after publishing the checkout but before committing its receipt.
		if plan.Marked {
			valid, err := s.checkImportMarker(ctx, path, requestID)
			if err != nil {
				return err
			}
			if !valid {
				return errStaleImport
			}
		}
		return s.verifyTransferWorktree(ctx, repo, path, branch, commit)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Populate off the final path. Git refuses an existing branch without moving it.
	pendingDir := filepath.Join(filepath.Dir(path), ".transfer-staging")
	if err := os.MkdirAll(pendingDir, 0700); err != nil {
		return err
	}
	tmp := filepath.Join(pendingDir, filepath.Base(path))
	if _, err := os.Lstat(tmp); err == nil {
		// A previous interrupted import owns this unpublished staging checkout.
		if err := s.verifyTransferWorktree(ctx, repo, tmp, branch, commit); err != nil {
			return err
		}
		if err := s.removeStagedTransfer(ctx, repo, tmp, branch, commit); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if out, err := s.runGit(ctx, env, "-C", repo, "worktree", "add", "--no-checkout", "-b", branch, tmp, commit); err != nil {
		return fmt.Errorf("creating transfer workspace: %w: %.1024s", err, out)
	}
	published := false
	defer func() {
		if !published {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = s.removeStagedTransfer(cleanup, repo, tmp, branch, commit)
		}
	}()
	if err := s.populateTransferCheckout(ctx, tmp, checkoutCap); err != nil {
		return err
	}
	marker, err := s.importMarker(ctx, tmp, requestID)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if out, err := s.runGit(ctx, env, "-C", repo, "worktree", "move", tmp, path); err != nil {
		return fmt.Errorf("publishing transfer checkout: %w: %.1024s", err, out)
	}
	published = true
	return nil
}

func (s *Store) removeStagedTransfer(ctx context.Context, repo, path, branch, commit string) error {
	env := transferGitEnv()
	if _, err := s.runGit(ctx, env, "-C", repo, "worktree", "remove", "--force", path); err != nil {
		return err
	}
	_, err := s.runGit(ctx, env, "-C", repo, "update-ref", "-d", "refs/heads/"+branch, commit)
	return err
}

// Verify the staging checkout belongs to this repository and operation before
// recovering it or accepting a published checkout left by an earlier attempt.
func (s *Store) verifyTransferWorktree(ctx context.Context, repo, path, branch, commit string) error {
	if err := s.verifyTransferRepository(ctx, repo, path); err != nil {
		return err
	}
	env := transferGitEnv()
	head, err := s.runGit(ctx, env, "-C", path, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	ref, err := s.runGit(ctx, env, "-C", path, "symbolic-ref", "HEAD")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(head)) != commit || strings.TrimSpace(string(ref)) != "refs/heads/"+branch {
		return errors.New("transfer checkout already exists with different HEAD")
	}
	return nil
}

func (s *Store) verifyTransferRepository(ctx context.Context, repo, path string) error {
	env := transferGitEnv()
	var commonDir string
	for i, dir := range []string{repo, path} {
		actual, err := s.runGit(ctx, env, "-C", dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if err != nil {
			return err
		}
		if i == 0 {
			commonDir = cleanPath(string(actual))
		} else if cleanPath(string(actual)) != commonDir {
			return errDifferentRepository
		}
	}
	return s.requireCheckoutRoot(ctx, path)
}

// Transfers carry committed Git blobs. Suppress LFS downloads and checkout
// hooks; repository-defined content filters have the same checks as isolated
// worktree creation.
func (s *Store) populateTransferCheckout(ctx context.Context, path string, checkoutCap uint64) error {
	if err := checkTransferTree(ctx, path, checkoutCap); err != nil {
		return err
	}
	cfg, err := s.inspectRepoGitConfig(ctx, path)
	if err != nil {
		return err
	}
	if err = cfg.commandKeysError(); err != nil {
		return err
	}
	if len(cfg.contentDrivers) > 0 {
		return fmt.Errorf("transfer checkout requires repository filters: %v", cfg.contentDrivers)
	}
	env := append(transferGitEnv(cfg.overrides...), "GIT_LFS_SKIP_SMUDGE=1")
	if out, err := s.runGit(ctx, env, "-C", path, "reset", "--hard", "--quiet"); err != nil {
		return fmt.Errorf("materializing transfer checkout: %w: %.1024s", err, out)
	}
	return nil
}

// Bound the expanded tree before Git writes any working files. Counting tree
// entries also covers repositories dominated by small files or directories.
func checkTransferTree(ctx context.Context, path string, checkoutCap uint64) error {
	available, err := ownedAvailableBytes(path)
	if err != nil {
		return err
	}
	const reserve = 64 << 20
	if available < reserve {
		return errors.New("insufficient disk space for imported checkout")
	}
	limit := available - reserve
	// Bundle imports retain their historical checkout and entry limits.
	// Native transfers budget against the checkout filesystem.
	if checkoutCap != 0 {
		limit = min(limit, checkoutCap)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", path, "ls-tree", "-rt", "--format=%(objectsize)", "HEAD")
	cmd.Env = append(gitenv.WithoutOverrides(os.Environ()), transferGitEnv()...)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cancel()
		pipe.Close()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	}()
	scan := bufio.NewScanner(pipe)
	var used uint64
	for count := 0; scan.Scan(); count++ {
		if checkoutCap != 0 && count >= 200_000 {
			return errors.New("imported checkout exceeds entry limit")
		}
		if scan.Text() == "-" {
			continue
		}
		n, err := strconv.ParseUint(scan.Text(), 10, 64)
		if err != nil {
			return err
		}
		if n > limit-used {
			return errors.New("imported checkout exceeds available checkout space")
		}
		used += n
	}
	if err := scan.Err(); err != nil {
		return err
	}
	return cmd.Wait()
}

func transferGitEnv(overrides ...gitConfigEntry) []string {
	// The shared checkout path only materializes committed objects. Keep
	// user/system filters, init templates and remote transports out of it.
	return append(isolatedGitEnv(overrides...), "GIT_NO_REPLACE_OBJECTS=1",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TEMPLATE_DIR=", "GIT_ALLOW_PROTOCOL=")
}
