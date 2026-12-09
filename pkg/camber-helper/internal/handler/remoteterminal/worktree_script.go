package remoteterminal

import (
	"context"
	"strings"
	"time"

	pkgerrors "github.com/pkg/errors"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// RunWorktreeScript uses the same login shell, environment, PTY, bounded
// output and process cleanup as the helper's existing worktree terminal path.
func RunWorktreeScript(ctx context.Context, path, script string) error {
	if strings.TrimSpace(script) == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return pkgerrors.WithStack(err)
	}
	manager := NewManager(func(string, string, any) {})
	defer manager.Close()
	tab, err := manager.Create("control", methods.RemoteTerminalCreateParams{Cwd: path, Command: script})
	if err != nil {
		return err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		result := manager.Attach("control", []methods.RemoteTerminalAttachSession{{TerminalID: tab.ID}})
		if len(result) > 0 && result[0].ExitCode != nil {
			if *result[0].ExitCode != 0 {
				return pkgerrors.Errorf("worktree script failed in %s (exit %d): %s", path, *result[0].ExitCode, strings.TrimSpace(result[0].Data))
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return pkgerrors.WithStack(ctx.Err())
		case <-ticker.C:
		}
	}
}
