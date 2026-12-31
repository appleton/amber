package acpnav

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/internal/workspacegit"
	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/tliron/glsp"
)

func (s *Server) PrepareGitSource(ctx context.Context, req *methods.ACPNavPrepareGitSourceParams, _ *glsp.Context) (methods.ACPNavPrepareGitSourceOutput, error) {
	var out methods.ACPNavPrepareGitSourceOutput
	if s.store == nil {
		return out, sql.ErrConnDone
	}
	source, err := s.store.gitSource(ctx, *req)
	if err != nil {
		return out, err
	}
	out = source.metadata
	out.StreamToken, out.LocalPort, err = workspacegit.Prepare(source.serve)
	return out, err
}

func (s *Server) PrepareGitDestination(_ context.Context, req *methods.ACPNavPrepareGitDestinationParams, gCtx *glsp.Context) (methods.ACPNavPrepareGitDestinationOutput, error) {
	var out methods.ACPNavPrepareGitDestinationOutput
	if s.store == nil {
		return out, sql.ErrConnDone
	}
	p := *req
	out.SupportsCheckoutPath = true
	out.SupportsRequireExisting = true
	if !canonicalUUID(p.RequestID) || !canonicalUUID(p.ProjectID) || !commitID.MatchString(p.Commit) || len(p.ProjectName) > 1024 {
		return out, errors.New("invalid destination metadata")
	}
	var err error
	out.StreamToken, out.LocalPort, err = workspacegit.Prepare(func(ctx context.Context, stream io.ReadWriter) (any, error) {
		project, err := s.store.importGit(ctx, p, stream)
		if project.Path != "" {
			s.notifyProjectsChanged()
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			s.NotifyDidChange(ctx, gCtx)
		}
		return project, err
	})
	return out, err
}

type gitSource struct {
	repo     string
	metadata methods.ACPNavPrepareGitSourceOutput
}

func (s *Store) gitSource(ctx context.Context, p methods.ACPNavPrepareGitSourceParams) (gitSource, error) {
	var src gitSource
	if !canonicalUUID(p.RequestID) || !canonicalUUID(p.WorkspaceID) || (p.ExpectedCommit != "" && !commitID.MatchString(p.ExpectedCommit)) {
		return src, errors.New("invalid source metadata")
	}
	err := s.db.QueryRowContext(ctx, `SELECT p.path, p.project_id, COALESCE(NULLIF(p.nickname,''),p.name)
		FROM projects p WHERE p.workspace_id=? AND p.is_worktree=0 AND p.parent_path IS NULL`, p.WorkspaceID).Scan(&src.repo, &src.metadata.ProjectID, &src.metadata.ProjectName)
	if errors.Is(err, sql.ErrNoRows) {
		return src, errors.New("source must be a registered main checkout")
	}
	if err != nil {
		return src, err
	}
	if !filepath.IsAbs(src.repo) {
		return src, errors.New("source checkout path must be absolute")
	}
	// Busy and deletion overlays belong to transient desktop worktrees. Also
	// check Git itself, since a linked checkout may have been registered as
	// an ordinary project and a missing path may discover an enclosing repo.
	dirs, err := nativeGitOutput(ctx, src.repo, "rev-parse", "--is-inside-work-tree", "--show-prefix", "--path-format=absolute", "--git-dir", "--git-common-dir")
	if err != nil {
		return src, err
	}
	paths, ok := strings.CutPrefix(string(dirs), "true\n\n")
	admin, common, split := strings.Cut(strings.TrimSuffix(paths, "\n"), "\n")
	if !ok || !split || admin != common {
		return src, errors.New("source must be the main checkout")
	}
	if err := requireFullGitHistory(ctx, src.repo, "source"); err != nil {
		return src, err
	}
	var workspace string
	err = s.db.QueryRowContext(ctx, "SELECT workspace_id,commit_id FROM workspace_git_sources WHERE request_id=?", p.RequestID).Scan(&workspace, &src.metadata.Commit)
	if err == nil {
		if workspace != p.WorkspaceID || (p.ExpectedCommit != "" && src.metadata.Commit != p.ExpectedCommit) {
			return src, errors.New("requestId already pinned to another source revision")
		}
		return src, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return src, err
	}
	head, err := nativeGitOutput(ctx, src.repo, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return src, err
	}
	src.metadata.Commit = strings.TrimSpace(string(head))
	if !commitID.MatchString(src.metadata.Commit) || (p.ExpectedCommit != "" && p.ExpectedCommit != src.metadata.Commit) {
		return src, errors.New("workspace HEAD changed; refresh the source revision before transferring")
	}
	res, err := s.db.ExecContext(ctx, "INSERT INTO workspace_git_sources(request_id,workspace_id,commit_id) VALUES(?,?,?) ON CONFLICT(request_id) DO NOTHING", p.RequestID, p.WorkspaceID, src.metadata.Commit)
	if err != nil {
		return src, err
	}
	rows, err := res.RowsAffected()
	if err == nil && rows == 0 {
		return s.gitSource(ctx, p)
	}
	return src, err
}

type workspaceProgress interface {
	WriteProgress(stage, output string)
}

type progressKey struct{}

func reportWorkspaceProgress(ctx context.Context, stage, output string) {
	if progress, ok := ctx.Value(progressKey{}).(workspaceProgress); ok {
		progress.WriteProgress(stage, output)
	}
}

type gitProgressWriter struct{ workspaceProgress }

func (w gitProgressWriter) Write(data []byte) (int, error) {
	w.WriteProgress("transfer", string(data))
	return len(data), nil
}

func (s *Store) importGit(ctx context.Context, p methods.ACPNavPrepareGitDestinationParams, stream io.ReadWriter) (methods.ACPNavProject, error) {
	if progress, ok := stream.(workspaceProgress); ok && p.ReportProgress {
		ctx = context.WithValue(ctx, progressKey{}, progress)
	}
	params := methods.ACPNavImportWorkspaceParams{BranchPrefix: p.BranchPrefix, CheckoutPath: p.CheckoutPath, RequestID: p.RequestID, ProjectID: p.ProjectID, ProjectName: p.ProjectName, Commit: p.Commit}
	return s.importWorkspace(ctx, params, 0, p.RequireExisting, func(ctx context.Context, repo string) error {
		if !s.hasTransferCommit(ctx, repo, p.Commit) {
			return fetchGit(ctx, repo, p.Commit, stream)
		}
		// Release the source before checkout and setup. Otherwise it waits for
		// the fetch request and its idle timeout can interrupt a healthy setup.
		if closer, ok := stream.(interface{ CloseWrite() error }); ok {
			return closer.CloseWrite()
		}
		return nil
	})
}

// Run transport plumbing with a clean environment. Only the temporary bare
// repository supplies Git configuration to fetch and upload-pack.
func nativeGit(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(transferGitEnv(), "PATH="+identity.Getenv("PATH"), "LC_ALL=C", "GIT_ATTR_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=fd")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

func nativeGitOutput(ctx context.Context, dir string, args ...string) ([]byte, error) {
	data, err := nativeGit(ctx, dir, args...).Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", args[0], err)
	}
	return data, nil
}

// Give the network-facing Git process its own config, HEAD and ref namespace.
// Share just the object directory so an incremental fetch can use local haves
// and writes verified objects directly into the destination repository.
func gitView(ctx context.Context, repo, commit string, run func(string, string) error) error {
	objects, err := nativeGitOutput(ctx, repo, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return err
	}
	objectDir := strings.TrimSuffix(string(objects), "\n")
	if !filepath.IsAbs(objectDir) {
		return errors.New("expected absolute Git object directory")
	}
	view, err := os.MkdirTemp("", "amber-git-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(view)
	format := "sha1"
	if len(commit) == 64 {
		format = "sha256"
	}
	repoFormat, err := nativeGitOutput(ctx, repo, "rev-parse", "--show-object-format")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(repoFormat)) != format {
		return errors.New("source and destination Git object formats differ")
	}
	if _, err = nativeGitOutput(ctx, view, "init", "--bare", "--initial-branch=transfer", "--template=", "--object-format="+format, "."); err != nil {
		return err
	}
	return run(view, objectDir)
}

func viewCommand(ctx context.Context, view, objects string, args ...string) *exec.Cmd {
	cmd := nativeGit(ctx, view, args...)
	cmd.Env = append(cmd.Env, "GIT_OBJECT_DIRECTORY="+objects)
	return cmd
}

func (src gitSource) serve(ctx context.Context, stream io.ReadWriter) (any, error) {
	// An import receipt or an already-present object needs no negotiation.
	// The destination starts an actual fetch with one byte; EOF means replay.
	var start [1]byte
	_, err := io.ReadFull(stream, start[:])
	if errors.Is(err, io.EOF) {
		return struct{}{}, nil
	}
	if err != nil {
		return nil, err
	}
	if start[0] != 'F' {
		return nil, errors.New("invalid workspace fetch request")
	}
	err = gitView(ctx, src.repo, src.metadata.Commit, func(view, objects string) error {
		if err := viewCommand(ctx, view, objects, "update-ref", "refs/heads/transfer", src.metadata.Commit).Run(); err != nil {
			return err
		}
		cmd := viewCommand(ctx, view, objects, "upload-pack", "--strict", ".")
		in, err := cmd.StdinPipe()
		if err != nil {
			return err
		}
		defer in.Close()
		cmd.Stdout = stream
		if err = cmd.Start(); err != nil {
			return err
		}
		// upload-pack exits after writing its pack, before the peer closes
		// its write half. Wait independently of that final read.
		go func() { _, _ = io.Copy(in, stream); _ = in.Close() }()
		return cmd.Wait()
	})
	return struct{}{}, err
}

// The isolated Git view shares objects but not the checkout's shallow boundary.
// Without it, walking the transfer or negotiation refs can fail mid-pack.
func requireFullGitHistory(ctx context.Context, repo, side string) error {
	shallow, err := nativeGitOutput(ctx, repo, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(shallow)) == "true" {
		return fmt.Errorf("the %s checkout is a shallow clone. Run git fetch --unshallow in %s before retrying", side, repo)
	}
	return nil
}

func fetchGit(ctx context.Context, repo, commit string, stream io.ReadWriter) error {
	if err := requireFullGitHistory(ctx, repo, "destination"); err != nil {
		return err
	}
	return gitView(ctx, repo, commit, func(view, objects string) error {
		free, err := ownedAvailableBytes(objects)
		if err != nil {
			return err
		}
		if free <= transferDiskReserve {
			return errors.New("insufficient free disk space for Git fetch")
		}
		if err := seedNegotiationRefs(ctx, repo, view, objects); err != nil {
			return err
		}
		return runGitFetch(ctx, view, objects, commit, stream, int64(min(free-transferDiskReserve, uint64(math.MaxInt64))))
	})
}

func seedNegotiationRefs(ctx context.Context, repo, view, objects string) error {
	refs, err := nativeGitOutput(ctx, repo, "for-each-ref", "--format=%(objecttype) %(objectname) %(*objecttype) %(*objectname)")
	if err != nil {
		return err
	}
	var seeds strings.Builder
	seen := map[string]bool{}
	for line := range strings.Lines(string(refs)) {
		fields := strings.Fields(line)
		// Peel annotated tags, and skip refs to blobs and trees.
		if len(fields) == 4 {
			fields = fields[2:]
		}
		if len(fields) != 2 || fields[0] != "commit" {
			continue
		}
		oid := fields[1]
		if !commitID.MatchString(oid) {
			return errors.New("invalid destination ref")
		}
		if !seen[oid] {
			fmt.Fprintf(&seeds, "update refs/haves/%s %s\n", oid, oid)
			seen[oid] = true
		}
	}
	if seeds.Len() > 0 {
		seed := viewCommand(ctx, view, objects, "update-ref", "--stdin")
		seed.Stdin = strings.NewReader(seeds.String())
		if err = seed.Run(); err != nil {
			return err
		}
	}
	return nil
}

func runGitFetch(ctx context.Context, view, objects, commit string, stream io.ReadWriter, budget int64) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	fromPeer, toGit, err := os.Pipe()
	if err != nil {
		return err
	}
	defer fromPeer.Close()
	defer toGit.Close()
	fromGit, toPeer, err := os.Pipe()
	if err != nil {
		return err
	}
	defer fromGit.Close()
	defer toPeer.Close()
	// Git's built-in remote-fd connects only the two inherited pipe ends.
	cmd := viewCommand(ctx, view, objects,
		"-c", "protocol.version=0", "-c", "fetch.fsckObjects=true", "-c", "fetch.unpackLimit=1",
		"fetch", "--progress", "--no-auto-maintenance", "--no-tags", "--no-recurse-submodules",
		"fd::3,4", commit+":refs/heads/received")
	if progress, ok := ctx.Value(progressKey{}).(workspaceProgress); ok {
		cmd.Stderr = gitProgressWriter{progress}
	}
	cmd.ExtraFiles = []*os.File{fromPeer, toPeer}
	if err = cmd.Start(); err != nil {
		return err
	}
	fromPeer.Close()
	toPeer.Close()
	if _, err = stream.Write([]byte{'F'}); err != nil {
		cancel(err)
		_ = cmd.Wait()
		return err
	}
	go func() {
		n, err := io.Copy(toGit, io.LimitReader(stream, budget))
		if n == budget {
			cancel(errors.New("insufficient free disk space for incoming Git pack"))
		}
		if err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, syscall.EPIPE) {
			cancel(err)
		}
		_ = toGit.Close()
	}()
	// The pack can expand during indexing. Check the actual filesystem
	// throughout negotiation and indexing, including after network EOF.
	go func() {
		tick := time.NewTicker(250 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				available, err := ownedAvailableBytes(objects)
				if err != nil {
					cancel(err)
					return
				}
				if available <= transferDiskReserve {
					cancel(errors.New("insufficient free disk space for Git fetch"))
					return
				}
			}
		}
	}()
	_, writeErr := io.Copy(stream, fromGit)
	if writeErr != nil {
		cancel(writeErr)
	}
	if closer, ok := stream.(interface{ CloseWrite() error }); ok && writeErr == nil {
		if err := closer.CloseWrite(); err != nil {
			cancel(err)
		}
	}
	err = cmd.Wait()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		return fmt.Errorf("fetching workspace commit: %w", err)
	}
	head, err := viewCommand(ctx, view, objects, "rev-parse", "--verify", "refs/heads/received^{commit}").Output()
	if err != nil {
		return err
	}
	if string(bytes.TrimSpace(head)) != commit {
		return errors.New("source returned a different commit")
	}
	return nil
}
