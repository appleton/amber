package control

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"time"

	pkgerrors "github.com/pkg/errors"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteterminal"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func (s *Service) createWorktree(ctx context.Context, a Args, caller string, g *glsp.Context) (methods.ACPNavProject, error) {
	root, err := s.registeredRootProject(ctx, a.ProjectPath, g)
	if err != nil {
		return methods.ACPNavProject{}, err
	}
	setup, err := s.cliWorktreeSetup(ctx, root, caller, g)
	if err != nil {
		return methods.ACPNavProject{}, err
	}
	a.ProjectPath = root
	p, err := s.nav.CreateWorktreeIsolated(ctx, &methods.ACPNavCreateWorktreeParams{ProjectPath: a.ProjectPath, WorktreeName: a.WorktreeName}, g)
	if err != nil {
		return p, err
	}
	release, err := s.admitWorkspaceBinding(p.Path)
	if err != nil {
		return p, err
	}
	defer release()
	if err = s.checkCreatedWorktree(ctx, p.Path, g); err != nil {
		return p, err
	}
	if err = s.runCLIWorktreeScript(ctx, p.Path, setup, caller); err != nil {
		return p, err
	}
	return p, nil
}

func (s *Service) checkCreatedWorktree(ctx context.Context, path string, g *glsp.Context) error {
	state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, g)
	if err != nil {
		return err
	}
	for _, p := range state.Projects {
		if p.IsWorktree && p.Path == path {
			return nil
		}
	}
	return ownedError("BUSY", "Worktree was removed before setup")
}

func (s *Service) cliWorktreeSetup(ctx context.Context, path, caller string, g *glsp.Context) (string, error) {
	settings, err := s.nav.GetProjectSettings(ctx, &methods.ACPNavGetProjectSettingsParams{Path: path}, g)
	if err != nil {
		return "", err
	}
	script := settings.Settings.SetupScript
	if strings.TrimSpace(script) != "" {
		err = s.requireBypassCaller(ctx, caller, "running the project setup script")
	}
	return script, err
}

// runCLIWorktreeScript uses the same login shell, environment, PTY, bounded
// output and process cleanup as the helper's existing worktree terminal path.
func (s *Service) runCLIWorktreeScript(ctx context.Context, path, script, caller string) error {
	if strings.TrimSpace(script) == "" {
		return nil
	}
	if err := s.requireBypassCaller(ctx, caller, "running a configured worktree script"); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	manager := remoteterminal.NewManager(func(string, string, any) {})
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

func (d *OwnedSessions) removeWorktree(ctx context.Context, a Args, caller string, g *glsp.Context) (any, error) {
	path := a.WorkspacePath
	if path == "" {
		path = a.ProjectPath
	}
	s := d.s
	return d.withIdleWorktree(ctx, path, g, func(path string, project *methods.ACPNavProject) (methods.ACPNavState, error) {
		// Reject dirty/untracked work before the teardown script runs. The check
		// is isolated git (no hooks, fsmonitor or repo filter drivers), as is the
		// non-force removal below.
		if err := s.nav.CheckWorktreeClean(ctx, path); err != nil {
			return methods.ACPNavState{}, err
		}
		settingsPath := path
		if project.ParentPath != nil {
			settingsPath = *project.ParentPath
		}
		settings, err := s.nav.GetProjectSettings(ctx, &methods.ACPNavGetProjectSettingsParams{Path: settingsPath}, g)
		if err != nil {
			return methods.ACPNavState{}, err
		}
		if err = s.runCLIWorktreeScript(ctx, path, settings.Settings.TeardownScript, caller); err != nil {
			return methods.ACPNavState{}, err
		}
		return s.nav.RemoveWorktreeSafely(ctx, path, g)
	})
}

// RemoveNavWorktree completes the interactive teardown after the client ran its script.
func (d *OwnedSessions) RemoveNavWorktree(ctx context.Context, path string, g *glsp.Context) (methods.ACPNavState, error) {
	return d.withIdleWorktree(ctx, path, g, func(path string, _ *methods.ACPNavProject) (methods.ACPNavState, error) {
		return d.s.nav.RemoveWorktree(ctx, &methods.ACPNavRemoveWorktreeParams{Path: path}, g)
	})
}

func (s *Service) admitWorkspaceBinding(paths ...string) (func(), error) {
	if source, ok := s.agent.(interface {
		AdmitWorkspaceBinding(...string) (func(), error)
	}); ok {
		release, err := source.AdmitWorkspaceBinding(paths...)
		if err != nil {
			return nil, ownedError("BUSY", err.Error())
		}
		return release, nil
	}
	return func() {}, nil
}

func (d *OwnedSessions) withIdleWorktree(ctx context.Context, path string, g *glsp.Context, remove func(string, *methods.ACPNavProject) (methods.ACPNavState, error)) (methods.ACPNavState, error) {
	s := d.s
	if path == "" {
		return methods.ACPNavState{}, pkgerrors.Errorf("workspacePath is required")
	}
	if source, ok := s.agent.(interface {
		ReserveWorkspace(context.Context, string) (func(), error)
	}); ok {
		release, reserveErr := source.ReserveWorkspace(ctx, path)
		if reserveErr != nil {
			return methods.ACPNavState{}, reserveErr
		}
		defer release()
	}
	state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, g)
	if err != nil {
		return methods.ACPNavState{}, err
	}
	var project *methods.ACPNavProject
	for i := range state.Projects {
		if canonicalControlPath(state.Projects[i].Path) == canonicalControlPath(path) && state.Projects[i].IsWorktree {
			project = &state.Projects[i]
			path = project.Path
			break
		}
	}
	if project == nil {
		return methods.ACPNavState{}, pkgerrors.Errorf("worktree %s does not exist", path)
	}
	var ids []string
	for _, c := range state.Conversations {
		if conversationUsesWorktree(c, path) {
			ids = append(ids, c.ID)
		}
	}
	sort.Strings(ids)
	unlock, err := s.reserveWorktreeConversations(ctx, ids)
	if err != nil {
		return methods.ACPNavState{}, err
	}
	defer unlock()

	var busy []string
	reservations := make(map[sessionKey]func())
	releaseSessions := func() {
		for key, release := range reservations {
			release()
			delete(reservations, key)
		}
	}
	defer releaseSessions()
	for _, id := range ids {
		v, err := s.view(ctx, id)
		if err != nil {
			return methods.ACPNavState{}, err
		}
		_, running := s.owned.live.Load(id)
		if running || s.log.Cursor(v.AgentServer, v.SessionID).TurnActive || (v.LiveStatus != nil && v.LiveStatus.Working) {
			busy = append(busy, id+" has a running turn")
			continue
		}
		if v.Status == "preparing" || v.Status == "running" {
			busy = append(busy, id+" has a preparing or running turn")
			continue
		}
		key := sessionKey{acpproxy.NormalizeAgentServerName(v.AgentServer), v.SessionID}
		if v.SessionID != "" && reservations[key] == nil {
			release, err := s.reserveIdle(ctx, key.agent, key.session)
			if err != nil {
				if ctx.Err() != nil {
					return methods.ACPNavState{}, ctx.Err()
				}
				busy = append(busy, fmt.Sprintf("%s: %v", id, err))
				continue
			}
			reservations[key] = release
		}
	}
	if len(busy) != 0 {
		return methods.ACPNavState{}, ownedError("BUSY", "Cannot remove worktree: "+strings.Join(busy, "; "))
	}
	state, err = remove(path, project)
	if err != nil {
		return state, err
	}
	// CloseSession acquires its own idle reservation. Workspace and conversation
	// locks still exclude new bindings and prompts during cleanup.
	releaseSessions()
	for _, id := range ids {
		d.releaseWorktreeSession(ctx, id)
	}
	return state, nil
}

// Take all target IDs together. Waiting for one while holding another can
// prevent a response needed by the command that owns the remaining ID.
func (s *Service) reserveWorktreeConversations(ctx context.Context, ids []string) (func(), error) {
	deadline := time.NewTimer(250 * time.Millisecond)
	defer deadline.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		var pending chan struct{}
		var busy string
		for _, id := range ids {
			if pending = s.operations[id]; pending != nil {
				busy = id
				break
			}
		}
		if pending == nil {
			break
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-deadline.C:
			return nil, ownedError("BUSY", "Cannot remove worktree: "+busy+" has an operation in progress")
		case <-pending:
		}
	}
	defer s.mu.Unlock()
	var releases []func()
	for _, id := range ids {
		releases = append(releases, s.reserveConversationLocked(id))
	}
	return func() {
		for _, release := range releases {
			release()
		}
	}, nil
}

func (d *OwnedSessions) releaseWorktreeSession(ctx context.Context, id string) {
	d.mu.Lock()
	w, warm := d.warm[id]
	delete(d.warm, id)
	delete(d.visible, id)
	d.mu.Unlock()
	if !warm {
		return
	}
	b := w.binding
	driver := &d.s.owned
	driver.captureMu.Lock()
	key := sessionKey{b.AgentServer, b.SessionID}
	if driver.routes[key] == id {
		delete(driver.routes, key)
	}
	driver.captureMu.Unlock()
	if src := d.sessionCloseSource(id, b); src != nil {
		if err := d.closeHandoffSource(ctx, *src); err != nil {
			slog.Warn("worktree removed; session close scheduled for retry", "conversation", id, "error", err)
		}
	}
}

func conversationUsesWorktree(c methods.ACPNavConversation, root string) bool {
	root = canonicalControlPath(root)
	for _, candidate := range append([]string{c.WorkspacePath, c.Cwd}, c.WorkingDirectories...) {
		if candidate != "" && acpproxy.WithinWorkspace(root, canonicalControlPath(candidate)) {
			return true
		}
	}
	return false
}

// cleanControlPath validates a caller-supplied path on its raw form, before
// any lexical cleaning, and returns the cleaned path to use from then on. A
// ".." segment is rejected because cleaning would drop it lexically while the
// kernel resolves it through a symlink, so "/proj/link/.." could pass the
// registration check yet name a directory outside the project.
func cleanControlPath(field, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if !filepath.IsAbs(path) {
		return "", pkgerrors.Errorf("%s must be an absolute path: %s", field, path)
	}
	for _, segment := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == filepath.Separator }) {
		if segment == ".." {
			return "", pkgerrors.Errorf("%s must not contain \"..\" segments: %s", field, path)
		}
	}
	return filepath.Clean(path), nil
}

func canonicalControlPath(path string) string {
	return acpproxy.CanonicalWorkspace(path)
}

// checkRegisteredWorkspace requires a caller-supplied path to be, or lie
// inside, a registered project or worktree (symlinks resolved).
func (s *Service) checkRegisteredWorkspace(ctx context.Context, path string, g *glsp.Context) error {
	if path == "" {
		return nil
	}
	state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, g)
	if err != nil {
		return err
	}
	target := canonicalControlPath(path)
	for _, p := range state.Projects {
		root := canonicalControlPath(p.Path)
		if acpproxy.WithinWorkspace(root, target) {
			return nil
		}
	}
	return pkgerrors.Errorf("workspace %s is not a registered project or worktree (or a subdirectory of one)", path)
}

// registeredRootProject requires a path that creates worktrees to be a
// registered root project itself, not a subdirectory and not a worktree
// (symlinks resolved), and returns the registered path.
func (s *Service) registeredRootProject(ctx context.Context, path string, g *glsp.Context) (string, error) {
	if path == "" {
		return "", pkgerrors.Errorf("projectPath is required")
	}
	state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, g)
	if err != nil {
		return "", err
	}
	target := canonicalControlPath(path)
	for _, p := range state.Projects {
		if !p.IsWorktree && canonicalControlPath(p.Path) == target {
			return p.Path, nil
		}
	}
	return "", pkgerrors.Errorf("project %s is not a registered root project; worktrees can only be created from a registered project root (see projects list)", path)
}
