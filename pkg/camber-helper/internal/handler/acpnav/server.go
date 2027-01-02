package acpnav

import (
	"context"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	pkgerrors "github.com/pkg/errors"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/appleton/camber/pkg/common/userconfig"
)

type Server struct {
	projectionHooks       atomic.Pointer[OwnedProjectionHooks]
	ownedProjections      atomic.Bool
	ownedUploadCipher     cipher.AEAD
	ownedWakeMu           sync.Mutex
	ownedWake             chan struct{}
	ownedWatchers         map[string]map[chan struct{}]struct{}
	store                 *Store
	agentServerStore      AgentServerStore
	mu                    sync.Mutex
	liveStatuses          map[string]methods.ACPNavConversationLiveStatus
	archivedSessionCloser ArchivedSessionCloser
	projectsChanged       func()
}

type InstalledRegistryAgentServerStore interface {
	RecordInstalledRegistryAgentServer(ctx context.Context, name string, cfg methods.ACPAgentServerConfig) error
}

func NewServer() *Server {
	return &Server{
		liveStatuses: map[string]methods.ACPNavConversationLiveStatus{},
	}
}

func (s *Server) SetStore(store *Store) {
	if s.store != nil {
		_ = s.store.Close()
	}
	s.store = store
	s.ownedProjections.Store(false)
	s.projectionHooks.Store(nil)
	s.ownedUploadCipher = nil
	s.applyArchivedSessionCloser()
	if s.agentServerStore == nil {
		s.agentServerStore = store
	}
}

// SetArchivedSessionCloser installs the hook that cancels and closes the
// sessions of sub-agent conversations archived by an ancestor's archive. It
// runs best-effort in the background and never for the directly archived
// conversation, whose close remains the client's responsibility.
func (s *Server) SetArchivedSessionCloser(closer ArchivedSessionCloser) {
	s.archivedSessionCloser = closer
	s.applyArchivedSessionCloser()
}

// SetProjectsChangedHook installs a callback run after every change to the
// registered projects and worktrees (add, remove, create, remove worktree), so
// caches keyed on the project set (file search) refresh whichever surface or
// control action made the change.
func (s *Server) SetProjectsChangedHook(hook func()) {
	s.projectsChanged = hook
}

func (s *Server) notifyProjectsChanged() {
	if s.projectsChanged != nil {
		s.projectsChanged()
	}
}

func (s *Server) applyArchivedSessionCloser() {
	if s.store == nil {
		return
	}
	if s.archivedSessionCloser == nil {
		s.store.archivedSessionCloser.Store(nil)
		return
	}
	closer := s.archivedSessionCloser
	s.store.archivedSessionCloser.Store(&closer)
}

func (s *Server) CreateChat(_ context.Context, req *methods.ACPNavCreateChatParams, _ *glsp.Context) (methods.ACPNavCreateChatOutput, error) {
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		return methods.ACPNavCreateChatOutput{}, fmt.Errorf("sessionId is required")
	}

	path := chatStoragePath(sessionID)
	if err := os.MkdirAll(path, 0o700); err != nil {
		return methods.ACPNavCreateChatOutput{}, fmt.Errorf("creating chat working directory: %w", err)
	}
	return methods.ACPNavCreateChatOutput{Path: path}, nil
}

const chatStorageDirectoryName = "chats"

func chatStoragePath(sessionID string) string {
	return filepath.Join(userconfig.StateDirectory(), chatStorageDirectoryName, chatStorageName(sessionID))
}

func chatStorageName(sessionID string) string {
	sum := sha256.Sum256([]byte(sessionID))
	return hex.EncodeToString(sum[:])
}

func (s *Server) SetAgentServerStore(store AgentServerStore) {
	s.agentServerStore = store
}

func (s *Server) HasStore() bool {
	return s.store != nil
}

func (s *Server) Close() error {
	if s.store == nil {
		return nil
	}
	return s.store.Close()
}

func (s *Server) List(ctx context.Context, _ *methods.ACPNavListParams, _ *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	return s.listWithLiveStatus(ctx)
}

func (s *Server) AgentServers(ctx context.Context) (methods.ACPAgentServers, error) {
	if s.agentServerStore == nil {
		return nil, sql.ErrConnDone
	}
	return s.agentServerStore.ListAgentServers(ctx)
}

func (s *Server) SeedAgentServersIfNeeded(ctx context.Context, agentServers methods.ACPAgentServers) error {
	if s.agentServerStore == nil {
		return sql.ErrConnDone
	}
	return s.agentServerStore.SeedAgentServersIfNeeded(ctx, agentServers)
}

func (s *Server) ListAgentServers(ctx context.Context, _ *methods.ACPNavListAgentServersParams, _ *glsp.Context) (methods.ACPNavAgentServersState, error) {
	if s.agentServerStore == nil {
		return methods.ACPNavAgentServersState{}, sql.ErrConnDone
	}
	agentServers, err := s.agentServerStore.ListAgentServers(ctx)
	if err != nil {
		return methods.ACPNavAgentServersState{}, err
	}
	defaultAgentServer, err := s.agentServerStore.GetDefaultAgentServer(ctx)
	if err != nil {
		return methods.ACPNavAgentServersState{}, err
	}
	defaultAgentServerPinned, err := s.agentServerStore.GetDefaultAgentServerPinned(ctx)
	if err != nil {
		return methods.ACPNavAgentServersState{}, err
	}
	if _, configured := agentServers[defaultAgentServer]; !configured {
		defaultAgentServer = ""
		defaultAgentServerPinned = false
		for _, name := range slices.Sorted(maps.Keys(agentServers)) {
			defaultAgentServer = name
			break
		}
	}
	return methods.ACPNavAgentServersState{
		AgentServers:             agentServers,
		DefaultAgentServer:       defaultAgentServer,
		DefaultAgentServerPinned: defaultAgentServerPinned,
	}, nil
}

func (s *Server) SetAgentServers(ctx context.Context, req *methods.ACPNavSetAgentServersParams, _ *glsp.Context) (methods.ACPNavAgentServersState, error) {
	if s.agentServerStore == nil {
		return methods.ACPNavAgentServersState{}, sql.ErrConnDone
	}
	if err := s.agentServerStore.SetAgentServers(ctx, req.AgentServers, req.DefaultAgentServer, req.DefaultAgentServerPinned); err != nil {
		return methods.ACPNavAgentServersState{}, err
	}
	return s.ListAgentServers(ctx, nil, nil)
}

func (s *Server) RecordInstalledRegistryAgentServer(ctx context.Context, name string, cfg methods.ACPAgentServerConfig) error {
	recorder, ok := s.agentServerStore.(InstalledRegistryAgentServerStore)
	if !ok {
		return fmt.Errorf("ACP agent server store does not support registry install state")
	}
	return recorder.RecordInstalledRegistryAgentServer(ctx, name, cfg)
}

// Never present cached ACP models or permission modes as native choices,
// or overwrite those defaults for a downgraded desktop.
func (s *Server) configCacheKey(ctx context.Context, name string) string {
	if name == "claude-acp" || name == "codex-acp" {
		if agents, err := s.AgentServers(ctx); err == nil && agents[name].Type == assistantConfigAgentServerTypeNative {
			return "native:" + name
		}
	}
	return name
}

func (s *Server) GetConfigCache(ctx context.Context, req *methods.ACPNavGetConfigCacheParams, _ *glsp.Context) (methods.ACPNavConfigCacheState, error) {
	if s.store == nil {
		return methods.ACPNavConfigCacheState{}, sql.ErrConnDone
	}
	entry, err := s.store.GetConfigCache(ctx, s.configCacheKey(ctx, req.AgentServer))
	if entry != nil {
		entry.AgentServer = normalizeAgentServerName(req.AgentServer)
	}
	if err != nil {
		return methods.ACPNavConfigCacheState{}, err
	}
	return methods.ACPNavConfigCacheState{Entry: entry}, nil
}

func (s *Server) UpsertConfigCache(ctx context.Context, req *methods.ACPNavUpsertConfigCacheParams, _ *glsp.Context) (methods.ACPNavConfigCacheState, error) {
	if s.store == nil {
		return methods.ACPNavConfigCacheState{}, sql.ErrConnDone
	}
	params := *req
	params.AgentServer = s.configCacheKey(ctx, req.AgentServer)
	entry, err := s.store.UpsertConfigCache(ctx, params)
	if entry != nil {
		entry.AgentServer = normalizeAgentServerName(req.AgentServer)
	}
	if err != nil {
		return methods.ACPNavConfigCacheState{}, err
	}
	return methods.ACPNavConfigCacheState{Entry: entry}, nil
}

func (s *Server) GetFileOpener(ctx context.Context, _ *methods.ACPNavGetFileOpenerParams, _ *glsp.Context) (methods.ACPNavFileOpenerState, error) {
	if s.store == nil {
		return methods.ACPNavFileOpenerState{}, sql.ErrConnDone
	}
	fileOpener, err := s.store.GetFileOpener(ctx)
	if err != nil {
		return methods.ACPNavFileOpenerState{}, err
	}
	return methods.ACPNavFileOpenerState{FileOpener: fileOpener}, nil
}

func (s *Server) SetFileOpener(ctx context.Context, req *methods.ACPNavSetFileOpenerParams, _ *glsp.Context) (methods.ACPNavFileOpenerState, error) {
	if s.store == nil {
		return methods.ACPNavFileOpenerState{}, sql.ErrConnDone
	}
	if err := s.store.SetFileOpener(ctx, req.FileOpener); err != nil {
		return methods.ACPNavFileOpenerState{}, err
	}
	return s.GetFileOpener(ctx, nil, nil)
}

func (s *Server) GetGithubColorMode(ctx context.Context, _ *methods.ACPNavGetGithubColorModeParams, _ *glsp.Context) (methods.ACPNavGithubColorModeState, error) {
	if s.store == nil {
		return methods.ACPNavGithubColorModeState{}, sql.ErrConnDone
	}
	mode, err := s.store.GetGithubColorMode(ctx)
	if err != nil {
		return methods.ACPNavGithubColorModeState{}, err
	}
	return methods.ACPNavGithubColorModeState{ColorMode: mode}, nil
}

func (s *Server) SetGithubColorMode(ctx context.Context, req *methods.ACPNavSetGithubColorModeParams, _ *glsp.Context) (methods.ACPNavGithubColorModeState, error) {
	if s.store == nil {
		return methods.ACPNavGithubColorModeState{}, sql.ErrConnDone
	}
	if err := s.store.SetGithubColorMode(ctx, req.ColorMode); err != nil {
		return methods.ACPNavGithubColorModeState{}, err
	}
	return s.GetGithubColorMode(ctx, nil, nil)
}

func (s *Server) GetWorktreeBranchPrefix(ctx context.Context, _ *methods.ACPNavGetWorktreeBranchPrefixParams, _ *glsp.Context) (methods.ACPNavWorktreeBranchPrefixState, error) {
	if s.store == nil {
		return methods.ACPNavWorktreeBranchPrefixState{}, sql.ErrConnDone
	}
	prefix, err := s.store.GetWorktreeBranchPrefix(ctx)
	if err != nil {
		return methods.ACPNavWorktreeBranchPrefixState{}, err
	}
	return methods.ACPNavWorktreeBranchPrefixState{Prefix: prefix}, nil
}

func (s *Server) SetWorktreeBranchPrefix(ctx context.Context, req *methods.ACPNavSetWorktreeBranchPrefixParams, _ *glsp.Context) (methods.ACPNavWorktreeBranchPrefixState, error) {
	if s.store == nil {
		return methods.ACPNavWorktreeBranchPrefixState{}, sql.ErrConnDone
	}
	if err := s.store.SetWorktreeBranchPrefix(ctx, req.Prefix); err != nil {
		return methods.ACPNavWorktreeBranchPrefixState{}, err
	}
	return s.GetWorktreeBranchPrefix(ctx, nil, nil)
}

func (s *Server) GetKeybindings(ctx context.Context, _ *methods.ACPNavGetKeybindingsParams, _ *glsp.Context) (methods.ACPNavKeybindingsState, error) {
	if s.store == nil {
		return methods.ACPNavKeybindingsState{}, sql.ErrConnDone
	}
	keybindings, err := s.store.GetKeybindings(ctx)
	if err != nil {
		return methods.ACPNavKeybindingsState{}, err
	}
	return methods.ACPNavKeybindingsState{Keybindings: keybindings}, nil
}

func (s *Server) SetKeybindings(ctx context.Context, req *methods.ACPNavSetKeybindingsParams, _ *glsp.Context) (methods.ACPNavKeybindingsState, error) {
	if s.store == nil {
		return methods.ACPNavKeybindingsState{}, sql.ErrConnDone
	}
	if err := s.store.SetKeybindings(ctx, req.Keybindings); err != nil {
		return methods.ACPNavKeybindingsState{}, err
	}
	return s.GetKeybindings(ctx, nil, nil)
}

func (s *Server) UpsertProject(ctx context.Context, req *methods.ACPNavUpsertProjectParams, gCtx *glsp.Context) (methods.ACPNavProject, error) {
	if s.store == nil {
		return methods.ACPNavProject{}, sql.ErrConnDone
	}
	project, err := s.store.UpsertProject(ctx, *req)
	if err != nil {
		return methods.ACPNavProject{}, err
	}
	s.notifyProjectsChanged()
	s.NotifyDidChange(ctx, gCtx)
	return project, nil
}

func (s *Server) SetProjectCollapsed(ctx context.Context, req *methods.ACPNavSetProjectCollapsedParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.SetProjectCollapsed(ctx, req.Path, req.Collapsed); err != nil {
		return methods.ACPNavState{}, err
	}
	return s.notifyCurrentState(ctx, gCtx)
}

func (s *Server) RenameProject(ctx context.Context, req *methods.ACPNavRenameProjectParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.renameProject(ctx, req.Path, req.Name, req.BranchPrefix); err != nil {
		return methods.ACPNavState{}, err
	}
	return s.notifyCurrentState(ctx, gCtx)
}

func (s *Server) ReorderProjects(ctx context.Context, req *methods.ACPNavReorderProjectsParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.ReorderProjects(ctx, req.Paths); err != nil {
		return methods.ACPNavState{}, err
	}
	return s.notifyCurrentState(ctx, gCtx)
}

func (s *Server) ReorderWorktrees(ctx context.Context, req *methods.ACPNavReorderWorktreesParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.ReorderWorktrees(ctx, req.ParentPath, req.Paths); err != nil {
		return methods.ACPNavState{}, err
	}
	return s.notifyCurrentState(ctx, gCtx)
}

func (s *Server) GetProjectSettings(ctx context.Context, req *methods.ACPNavGetProjectSettingsParams, _ *glsp.Context) (methods.ACPNavProjectSettingsState, error) {
	if s.store == nil {
		return methods.ACPNavProjectSettingsState{}, sql.ErrConnDone
	}
	settings, err := s.store.GetProjectSettings(ctx, req.Path)
	if err != nil {
		return methods.ACPNavProjectSettingsState{}, err
	}
	return methods.ACPNavProjectSettingsState{Settings: settings}, nil
}

func (s *Server) SetProjectSettings(ctx context.Context, req *methods.ACPNavSetProjectSettingsParams, gCtx *glsp.Context) (methods.ACPNavProjectSettingsState, error) {
	if s.store == nil {
		return methods.ACPNavProjectSettingsState{}, sql.ErrConnDone
	}
	settings, err := s.store.SetProjectSettings(ctx, *req)
	if err != nil {
		return methods.ACPNavProjectSettingsState{}, err
	}
	s.NotifyDidChange(ctx, gCtx)
	return methods.ACPNavProjectSettingsState{Settings: settings}, nil
}

func (s *Server) PrepareWorktree(ctx context.Context, req *methods.ACPNavPrepareWorktreeParams, _ *glsp.Context) (methods.ACPNavProject, error) {
	if s.store == nil {
		return methods.ACPNavProject{}, sql.ErrConnDone
	}
	return s.store.prepareWorktree(ctx, req.ProjectPath, req.BranchPrefix)
}

func (s *Server) ReleasePreparedWorktree(_ context.Context, req *methods.ACPNavReleasePreparedWorktreeParams, _ *glsp.Context) (methods.ACPNavReleasePreparedWorktreeOutput, error) {
	if s.store == nil {
		return methods.ACPNavReleasePreparedWorktreeOutput{}, sql.ErrConnDone
	}
	s.store.ReleasePreparedWorktree(req.Path)
	return methods.ACPNavReleasePreparedWorktreeOutput{}, nil
}

func (s *Server) CreateWorktree(ctx context.Context, req *methods.ACPNavCreateWorktreeParams, gCtx *glsp.Context) (methods.ACPNavProject, error) {
	return s.createWorktree(ctx, req, gCtx, false)
}

// CreateWorktreeIsolated is CreateWorktree for control automation: git runs
// without repo hooks or fsmonitor. The desktop UI keeps CreateWorktree.
func (s *Server) CreateWorktreeIsolated(ctx context.Context, req *methods.ACPNavCreateWorktreeParams, gCtx *glsp.Context) (methods.ACPNavProject, error) {
	return s.createWorktree(ctx, req, gCtx, true)
}

func (s *Server) createWorktree(ctx context.Context, req *methods.ACPNavCreateWorktreeParams, gCtx *glsp.Context, isolated bool) (methods.ACPNavProject, error) {
	if s.store == nil {
		return methods.ACPNavProject{}, sql.ErrConnDone
	}
	project, err := s.store.createWorktree(ctx, req.ProjectPath, req.WorktreeName, isolated, req.BranchPrefix)
	if err != nil {
		return methods.ACPNavProject{}, err
	}
	s.notifyProjectsChanged()
	if !pathExists(project.Path) {
		return methods.ACPNavProject{}, fmt.Errorf("created workspace path does not exist: %s", project.Path)
	}
	s.NotifyDidChange(ctx, gCtx)
	return project, nil
}

// SetConversationIdleCheck installs the current owner's guard on this store.
// It runs under the write lock and must not re-enter the store.
func (s *Server) SetConversationIdleCheck(check func(id string) error) {
	if s.store == nil {
		return
	}
	if check == nil {
		s.store.conversationIdleCheck.Store(nil)
		return
	}
	s.store.conversationIdleCheck.Store(&check)
}

func (s *Server) RemoveProject(ctx context.Context, req *methods.ACPNavRemoveProjectParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.RemoveProject(ctx, req.Path); err != nil {
		return methods.ACPNavState{}, err
	}
	s.notifyProjectsChanged()
	return s.notifyCurrentState(ctx, gCtx)
}

func (s *Server) RemoveWorktree(ctx context.Context, req *methods.ACPNavRemoveWorktreeParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.RemoveWorktree(ctx, req.Path); err != nil {
		return methods.ACPNavState{}, err
	}
	s.notifyProjectsChanged()
	return s.notifyCurrentState(ctx, gCtx)
}

func (s *Server) UpsertConversation(ctx context.Context, req *methods.ACPNavUpsertConversationParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.UpsertConversation(ctx, req.Conversation); err != nil {
		return methods.ACPNavState{}, err
	}
	return s.notifyCurrentState(ctx, gCtx)
}

func (s *Server) PrepareConversationHandoff(ctx context.Context, req *methods.ACPNavPrepareConversationHandoffParams, _ *glsp.Context) (methods.ACPNavConversationHandoffOutput, error) {
	if s.store == nil {
		return methods.ACPNavConversationHandoffOutput{}, sql.ErrConnDone
	}
	if err := s.store.PrepareConversationHandoff(ctx, *req); err != nil {
		return methods.ACPNavConversationHandoffOutput{}, err
	}
	return methods.ACPNavConversationHandoffOutput{}, nil
}

func (s *Server) GetConversationHistory(ctx context.Context, req *methods.ACPNavGetConversationHistoryParams, _ *glsp.Context) (methods.ACPNavConversationHistory, error) {
	if s.store == nil {
		return methods.ACPNavConversationHistory{}, sql.ErrConnDone
	}
	return s.store.ConversationHistory(ctx, req.ConversationID)
}

// BindConversationSession writes the session id created for a conversation
// and pushes the refreshed nav state to every surface. Invoked helper-side at
// session/new time so conversation live status (keyed by session id) is
// attachable before any turn can start.
func (s *Server) BindConversationSession(ctx context.Context, gCtx *glsp.Context, conversationID, agentServer, sessionID, cwd string) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	if err := s.store.BindConversationSession(ctx, conversationID, agentServer, sessionID, cwd); err != nil {
		return err
	}
	_, err := s.notifyCurrentState(ctx, gCtx)
	return err
}

// UpdateConversationTitle persists an agent-generated title without changing
// the conversation's active/archive state or its user-authored nickname.
func (s *Server) UpdateConversationTitle(ctx context.Context, gCtx *glsp.Context, agentServer, sessionID, title string) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	if s.ownedProjections.Load() {
		// Agent title changes now commit with the original v2 frame.
		return nil
	}
	changed, err := s.store.UpdateConversationTitle(ctx, agentServer, sessionID, title)
	if err != nil || !changed {
		return err
	}
	_, err = s.notifyCurrentState(ctx, gCtx)
	return err
}

// BindConversationSessionHandoff atomically commits the frozen source leg and
// points the stable conversation id at the target agent session. A handoff is
// never visible durably in only one of those two states.
func (s *Server) BindConversationSessionHandoff(ctx context.Context, gCtx *glsp.Context, conversationID, agentServer, sessionID, cwd, handoffID string) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	if err := s.store.BindConversationSessionHandoff(ctx, conversationID, agentServer, sessionID, cwd, handoffID); err != nil {
		return err
	}
	state, err := s.listWithLiveStatus(ctx)
	if err != nil {
		// The leg and target binding are already committed atomically. Treat a
		// refresh failure as best-effort so session/new can still return the
		// target session id and the client does not incorrectly restore source.
		slog.Warn("acpnav: handoff committed but nav refresh failed", "conversation", conversationID, "error", err)
		return nil
	}
	s.notifyState(ctx, gCtx, state)
	return nil
}

func (s *Server) RestoreConversation(ctx context.Context, req *methods.ACPNavRestoreConversationParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.RestoreConversation(ctx, req.Conversation); err != nil {
		return methods.ACPNavState{}, err
	}
	return s.notifyCurrentState(ctx, gCtx)
}

func (s *Server) ArchiveConversation(ctx context.Context, req *methods.ACPNavArchiveConversationParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	state, _, err := s.ArchiveConversationWithDescendants(ctx, req, gCtx)
	return state, err
}

// ArchiveConversationWithDescendants is ArchiveConversation that also reports
// what it archived: the matching conversations, and the sub-agents rendered
// under them that the cascade archived (and whose sessions it closes in the
// background).
func (s *Server) ArchiveConversationWithDescendants(ctx context.Context, req *methods.ACPNavArchiveConversationParams, gCtx *glsp.Context) (methods.ACPNavState, ArchivedConversations, error) {
	if s.store == nil {
		return methods.ACPNavState{}, ArchivedConversations{}, sql.ErrConnDone
	}
	roots, cascaded, err := s.store.archiveConversation(ctx, req.WorkspacePath, req.ConversationID, req.AgentServer, req.SessionID)
	if err != nil {
		return methods.ACPNavState{}, ArchivedConversations{}, err
	}
	archived := ArchivedConversations{Archived: roots, Descendants: cascaded}
	state, err := s.listWithLiveStatus(ctx)
	if err != nil {
		return methods.ACPNavState{}, archived, err
	}
	s.notifyState(ctx, gCtx, state)
	return state, archived, nil
}

// ArchivedConversations lists the conversation ids an archive changed.
type ArchivedConversations struct {
	// Archived are the conversations the request named.
	Archived []string
	// Descendants are the sub-agents the cascade archived with them.
	Descendants []string
}

func (s *Server) RenameConversation(ctx context.Context, req *methods.ACPNavRenameConversationParams, gCtx *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	if err := s.store.RenameConversation(ctx, req.ConversationID, req.Nickname, req.Title); err != nil {
		return methods.ACPNavState{}, err
	}
	return s.notifyCurrentState(ctx, gCtx)
}

type ConversationLiveStatusPatch struct {
	Working        *bool
	WaitingForUser *bool
	Unread         *bool
}

func Bool(value bool) *bool {
	return &value
}

func (s *Server) SetConversationLiveStatus(
	ctx context.Context,
	gCtx *glsp.Context,
	agentServer string,
	sessionID string,
	patch ConversationLiveStatusPatch,
) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	changed := s.applyConversationLiveStatus(agentServer, sessionID, patch)
	if changed {
		s.NotifyDidChange(ctx, gCtx)
	}
	return nil
}

func (s *Server) CompletePrompt(ctx context.Context, gCtx *glsp.Context, agentServer string, sessionID string) error {
	if strings.TrimSpace(sessionID) == "" {
		return nil
	}
	return s.SetConversationLiveStatus(ctx, gCtx, agentServer, sessionID, ConversationLiveStatusPatch{
		Working: Bool(false),
		Unread:  Bool(true),
	})
}

func (s *Server) ClearAgentServerInFlightStatus(ctx context.Context, gCtx *glsp.Context, agentServer string) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	agentServer = normalizeAgentServerName(agentServer)
	prefix := agentServer + "\x00"
	changed := false

	s.mu.Lock()
	for key, status := range s.liveStatuses {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		if status.Working || status.WaitingForUser {
			status.Working = false
			status.WaitingForUser = false
			s.setLiveStatusLocked(key, status)
			changed = true
		}
	}
	s.mu.Unlock()

	if changed {
		s.NotifyDidChange(ctx, gCtx)
	}
	return nil
}

func (s *Server) applyConversationLiveStatus(agentServer, sessionID string, patch ConversationLiveStatusPatch) bool {
	key, ok := liveStatusKey(agentServer, sessionID)
	if !ok {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	previous := s.liveStatuses[key]
	next := previous
	if patch.Working != nil {
		next.Working = *patch.Working
	}
	if patch.WaitingForUser != nil {
		next.WaitingForUser = *patch.WaitingForUser
	}
	if patch.Unread != nil {
		next.Unread = *patch.Unread
	}
	if next == previous {
		return false
	}
	s.setLiveStatusLocked(key, next)
	return true
}

func (s *Server) setLiveStatusLocked(key string, status methods.ACPNavConversationLiveStatus) {
	if liveStatusIsEmpty(status) {
		delete(s.liveStatuses, key)
		return
	}
	s.liveStatuses[key] = status
}

func (s *Server) listWithLiveStatus(ctx context.Context) (methods.ACPNavState, error) {
	state, err := s.store.List(ctx)
	if err != nil {
		return methods.ACPNavState{}, err
	}
	// Include branch labels in the first snapshot, before GitHub polling starts.
	// Keep this outside the DB query and the live status lock.
	for i := range state.Projects {
		state.Projects[i].Branch = checkoutBranch(state.Projects[i].Path)
	}
	state = s.overlayLiveStatus(state)
	if s.ownedProjections.Load() {
		if err := s.ownedNavStatuses(ctx, state); err != nil {
			return methods.ACPNavState{}, err
		}
	}
	return state, nil
}

func (s *Server) overlayLiveStatus(state methods.ACPNavState) methods.ACPNavState {
	s.mu.Lock()
	defer s.mu.Unlock()

	for i := range state.Conversations {
		key, ok := liveStatusKey(state.Conversations[i].AgentServer, state.Conversations[i].SessionID)
		if !ok {
			continue
		}
		status, ok := s.liveStatuses[key]
		if !ok || liveStatusIsEmpty(status) {
			state.Conversations[i].LiveStatus = nil
			continue
		}
		statusCopy := status
		state.Conversations[i].LiveStatus = &statusCopy
	}
	return state
}

func (s *Server) notifyCurrentState(ctx context.Context, gCtx *glsp.Context) (methods.ACPNavState, error) {
	state, err := s.listWithLiveStatus(ctx)
	if err != nil {
		return methods.ACPNavState{}, err
	}
	s.notifyState(ctx, gCtx, state)
	return state, nil
}

// NotifyDidChange pushes the current navigation state to connected clients.
func (s *Server) NotifyDidChange(ctx context.Context, gCtx *glsp.Context) {
	if gCtx == nil {
		return
	}
	_, err := s.notifyCurrentState(ctx, gCtx)
	if err != nil {
		slog.Debug("acpnav: failed to list state for didChange notification", "error", err)
	}
}

func (s *Server) notifyState(ctx context.Context, gCtx *glsp.Context, state methods.ACPNavState) {
	if gCtx == nil {
		return
	}
	params := methods.ACPNavDidChangeParams{State: state}
	if err := gCtx.Notify(ctx, params.MethodName(), &params); err != nil {
		slog.Debug("acpnav: failed to notify state change", "error", err)
	}
}

func liveStatusKey(agentServer, sessionID string) (string, bool) {
	agentServer = normalizeAgentServerName(agentServer)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return "", false
	}
	return agentServer + "\x00" + sessionID, true
}

func liveStatusIsEmpty(status methods.ACPNavConversationLiveStatus) bool {
	return !status.Working && !status.WaitingForUser && !status.Unread
}

func (s *Server) DeleteConversation(ctx context.Context, req *methods.ACPNavDeleteConversationParams, _ *glsp.Context) (methods.ACPNavState, error) {
	if s.store == nil {
		return methods.ACPNavState{}, sql.ErrConnDone
	}
	var err error
	if req.ConversationID != "" {
		err = s.store.DeleteConversationByID(ctx, req.ConversationID)
	} else {
		err = s.store.DeleteConversationBySession(ctx, req.AgentServer, req.SessionID)
	}
	if err != nil {
		return methods.ACPNavState{}, err
	}
	return s.store.List(ctx)
}

func (s *Server) VerifyWorkspaceImport(ctx context.Context, req *methods.ACPNavVerifyWorkspaceImportParams, _ *glsp.Context) (methods.ACPNavVerifyWorkspaceImportOutput, error) {
	if s.store == nil {
		return methods.ACPNavVerifyWorkspaceImportOutput{}, sql.ErrConnDone
	}
	valid, err := s.store.verifyWorkspaceImport(ctx, *req)
	return methods.ACPNavVerifyWorkspaceImportOutput{Valid: valid}, err
}

func (s *Server) WorkspaceRevision(ctx context.Context, req *methods.ACPNavWorkspaceRevisionParams, gCtx *glsp.Context) (methods.ACPNavWorkspaceRevisionOutput, error) {
	if s.store == nil {
		return methods.ACPNavWorkspaceRevisionOutput{}, sql.ErrConnDone
	}
	return s.store.WorkspaceRevision(ctx, *req)
}

func (s *Server) WorkspaceBundleBase(ctx context.Context, req *methods.ACPNavWorkspaceBundleBaseParams, gCtx *glsp.Context) (methods.ACPNavWorkspaceBundleBaseOutput, error) {
	if s.store == nil {
		return methods.ACPNavWorkspaceBundleBaseOutput{}, sql.ErrConnDone
	}
	return s.store.WorkspaceBundleBase(ctx, *req)
}

func (s *Server) ExportWorkspace(ctx context.Context, req *methods.ACPNavExportWorkspaceParams, gCtx *glsp.Context) (methods.ACPNavExportWorkspaceOutput, error) {
	if s.store == nil {
		return methods.ACPNavExportWorkspaceOutput{}, sql.ErrConnDone
	}
	return s.store.ExportWorkspace(ctx, *req)
}

func (s *Server) ReadWorkspaceBundle(ctx context.Context, req *methods.ACPNavReadWorkspaceBundleParams, gCtx *glsp.Context) (methods.ACPNavReadWorkspaceBundleOutput, error) {
	if s.store == nil {
		return methods.ACPNavReadWorkspaceBundleOutput{}, sql.ErrConnDone
	}
	return s.store.ReadWorkspaceBundle(ctx, *req)
}

func (s *Server) WriteWorkspaceBundle(ctx context.Context, req *methods.ACPNavWriteWorkspaceBundleParams, gCtx *glsp.Context) (methods.ACPNavWriteWorkspaceBundleOutput, error) {
	if s.store == nil {
		return methods.ACPNavWriteWorkspaceBundleOutput{}, sql.ErrConnDone
	}
	return s.store.WriteWorkspaceBundle(ctx, *req)
}

func (s *Server) ImportWorkspace(ctx context.Context, req *methods.ACPNavImportWorkspaceParams, gCtx *glsp.Context) (methods.ACPNavProject, error) {
	if s.store == nil {
		return methods.ACPNavProject{}, sql.ErrConnDone
	}
	project, err := s.store.ImportWorkspace(ctx, *req)
	if project.Path != "" {
		s.notifyProjectsChanged()
		notifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		s.NotifyDidChange(notifyCtx, gCtx)
	}
	return project, err
}

func (s *Server) ReleaseWorkspaceBundle(ctx context.Context, req *methods.ACPNavReleaseWorkspaceBundleParams, gCtx *glsp.Context) (methods.ACPNavReleaseWorkspaceBundleOutput, error) {
	if s.store == nil {
		return methods.ACPNavReleaseWorkspaceBundleOutput{}, sql.ErrConnDone
	}
	return s.store.ReleaseWorkspaceBundle(ctx, *req)
}

// CheckAgentRemoval rejects live conversations whose process or archive state
// removal affects. The caller must hold exclusive admission through removal.
func (s *Server) CheckAgentRemoval(ctx context.Context, name string) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	check := s.store.conversationIdleCheck.Load()
	if check == nil {
		return nil
	}
	tx, err := s.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ids, err := queryIDs(ctx, tx, `SELECT id FROM conversations WHERE agent_server = ?`, name)
	if err != nil {
		return err
	}
	roots, err := queryIDs(ctx, tx, `SELECT id FROM conversations WHERE agent_server = ? AND archived = 0`, name)
	if err != nil {
		return err
	}
	_, descendants, err := walkArchiveDescendantsTx(ctx, tx, roots, false, false)
	if err != nil {
		return err
	}
	for _, id := range append(ids, descendants...) {
		if err := (*check)(id); err != nil {
			message := fmt.Sprintf("Cannot disable agent while conversation %s has an active turn. Stop it or wait for it to finish, then retry.", id)
			// The writer serializes the wire error itself, discarding wrapper text.
			var wire *jsonrpc2.WireError
			if errors.As(err, &wire) {
				reply := *wire
				reply.Message = message
				return &reply
			}
			return pkgerrors.Wrap(err, message)
		}
	}
	return nil
}
