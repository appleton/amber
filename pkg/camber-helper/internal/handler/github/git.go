package github

import (
	"context"
	"errors"
	"os/exec"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/internal/gitenv"
	pkgerrors "github.com/pkg/errors"
)

// gitOutput runs git in dir and returns trimmed stdout.
func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = gitenv.WithoutOverrides(cmd.Environ())
	out, err := cmd.Output()
	if err != nil {
		return "", pkgerrors.Wrapf(err, "git %s", strings.Join(args, " "))
	}
	return strings.TrimSpace(string(out)), nil
}

// currentBranch returns the checked-out branch for a worktree, or "" when
// detached.
func currentBranch(ctx context.Context, dir string) (string, error) {
	// Read the full ref so an unborn branch or a matching tag cannot change its name.
	ref, err := gitOutput(ctx, dir, "symbolic-ref", "--quiet", "HEAD")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil // detached HEAD
	}
	return strings.TrimPrefix(ref, "refs/heads/"), err
}

// isWorkTree reports whether dir is inside a git work tree. Unlike
// currentBranch it also works when HEAD cannot be resolved.
func isWorkTree(ctx context.Context, dir string) bool {
	out, err := gitOutput(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err == nil && out == "true"
}

// originRepo resolves the GitHub repository for a worktree from its origin
// remote. ok is false when there is no remote or it is not a parseable URL.
func originRepo(ctx context.Context, dir string) (repoRef, bool) {
	// We look up the origin remote, which covers the common worktree case.
	remote, err := gitOutput(ctx, dir, "remote", "get-url", "origin")
	if err != nil || remote == "" {
		return repoRef{}, false
	}
	return parseRemoteURL(remote)
}
