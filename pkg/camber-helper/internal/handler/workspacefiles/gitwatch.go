package workspacefiles

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// A linked worktree has a .git text file. Its HEAD and index and the
// repository's shared refs change outside the watched directory. Report
// these as logical .git paths so the desktop scopes its invalidation.
type gitMetadata struct{ dir, common string }

func workspaceGit(ctx context.Context, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}, args...)...)
}

func gitMetadataFor(ctx context.Context, root string) gitMetadata {
	out, err := workspaceGit(ctx, "-C", root, "rev-parse", "--path-format=absolute", "--git-dir", "--git-common-dir").Output()
	if err != nil {
		return gitMetadata{}
	}
	dir, common, ok := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\n")
	if !ok || !filepath.IsAbs(dir) || !filepath.IsAbs(common) {
		return gitMetadata{}
	}
	return gitMetadata{dir, common}
}
func (g gitMetadata) add(ctx context.Context, result snapshot) error {
	if g.dir == "" {
		return nil
	}
	if len(result)+4 > maxWatchEntries {
		return errWatchLimit
	}
	add := func(name, path string) {
		info, err := os.Stat(path)
		if err != nil {
			return
		}
		result[".git/"+name] = stamp{mtime: info.ModTime().UnixNano(), size: info.Size(), mode: info.Mode()}
	}
	add("index", filepath.Join(g.dir, "index"))
	add("HEAD", filepath.Join(g.dir, "HEAD"))
	add("packed-refs", filepath.Join(g.common, "packed-refs"))
	add("config", filepath.Join(g.common, "config"))
	refs := filepath.Join(g.common, "refs")
	return filepath.WalkDir(refs, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || d.IsDir() || !d.Type().IsRegular() || strings.HasSuffix(path, ".lock") {
			return nil
		}
		if len(result) >= maxWatchEntries {
			return errWatchLimit
		}
		rel, err := filepath.Rel(refs, path)
		if err != nil {
			return err
		}
		add(filepath.Join("refs", rel), path)
		return nil
	})
}
