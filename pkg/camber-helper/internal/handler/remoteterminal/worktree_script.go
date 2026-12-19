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
	return RunWorktreeScriptWithOutput(ctx, path, script, nil)
}

func RunWorktreeScriptWithOutput(ctx context.Context, path, script string, output func(string)) error {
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
	var seq int64
	for {
		result := manager.Attach("control", []methods.RemoteTerminalAttachSession{{TerminalID: tab.ID, SinceSeq: seq}})
		if output != nil && len(result) > 0 && result[0].Data != "" {
			output(result[0].Data)
			seq = result[0].Seq
		}
		if len(result) > 0 && result[0].ExitCode != nil {
			if *result[0].ExitCode != 0 {
				if output != nil {
					return pkgerrors.Errorf("workspace script failed in %s (exit %d)", path, *result[0].ExitCode)
				}
				return pkgerrors.Errorf("workspace script failed in %s (exit %d): %s", path, *result[0].ExitCode, strings.TrimSpace(result[0].Data))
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
