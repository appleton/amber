package acpnav

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/trace"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/dbmigrate"
	"github.com/appleton/camber/pkg/camber-helper/internal/gitenv"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/appleton/camber/pkg/common/userconfig"
	_ "github.com/mattn/go-sqlite3"
	"github.com/pkg/errors"
)

const migrationsTable = "acp_nav_migrations"
const DBName = "acp-nav-v1"
const agentServersSeededKey = "agent_servers_seeded"
const defaultAgentServerKey = "default_agent_server"
const fileOpenerKey = "file_opener"
const keybindingsKey = "keybindings"
const githubColorModeKey = "github_color_mode"
const worktreeBranchPrefixKey = "worktree_branch_prefix"
const defaultAgentServerName = "poolside"
const chatWorkspacePath = "CHAT"
const ideWorkspacePath = "IDE"

//go:embed migrations/*.sql
var migrationsFS embed.FS

type Store struct {
	transferRoot string
	db           *sql.DB
	snapshots    *sql.DB
	worktreeMu   sync.Mutex
	repoLocks    sync.Map
	// runGit runs git with args. A non-nil env replaces any git config
	// overrides inherited from the helper's environment and is appended to
	// it (see runGitCommand).
	runGit func(ctx context.Context, env []string, args ...string) ([]byte, error)
	// preparedWorktrees holds worktree paths reserved by PrepareWorktree but
	// not yet realized by CreateWorktree. Reservations are in-memory only so
	// that a crash between prepare and create cannot orphan DB rows; the
	// trade-off is that pending reservations are lost on process restart,
	// which is fine because the on-disk worktree does not exist yet either.
	preparedWorktrees map[string]struct{}
	// archivedSessionCloser closes sessions of descendants archived by the
	// cascade; see Server.SetArchivedSessionCloser.
	archivedSessionCloser atomic.Pointer[ArchivedSessionCloser]
	conversationIdleCheck atomic.Pointer[func(id string) error]
}

type controlLink struct {
	ParentID string `json:"parentId"`
	RootID   string `json:"rootId"`
}

func Open(ctx context.Context, dbPath string) (*Store, error) {
	region := trace.StartRegion(ctx, "acpnav.open")
	defer region.End()
	path, err := filepath.Abs(dbPath)
	if err != nil {
		return nil, err
	}
	// SQLite inherits the database mode when creating WAL and journal files.
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: navOpenParams().Encode()}
	return openNavDB(ctx, uri.String())
}

func navOpenParams() url.Values {
	return url.Values{
		"mode":           {"rwc"},
		"_busy_timeout":  {"5000"},
		"_foreign_keys":  {"true"},
		"_secure_delete": {"on"},
	}
}

func openNavDB(ctx context.Context, uri string) (*Store, error) {
	store, err := openNavStore(uri)
	if err != nil {
		return nil, errors.WithStack(err)
	}

	db := store.db
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("enabling acp nav wal mode: %w", err)
	}

	migrationRegion := trace.StartRegion(ctx, "acpnav.migrations")
	migrationErr := store.migrateNavigation(ctx)
	migrationRegion.End()
	if migrationErr != nil {
		_ = store.Close()
		return nil, fmt.Errorf("migrating acp nav db: %w", migrationErr)
	}

	if err := store.migrateStoragePaths(ctx); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("migrating storage paths: %w", err)
	}
	if _, err := store.reconcileArchivedOrphans(ctx); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("reconciling archived sub-agents: %w", err)
	}
	return store, nil
}

// Serialize schema checks across desktop helpers, including peers of a writer
// from an older release. SQLite locks individual migration statements, while
// the migration runner also needs its version check and application serialized.
func (s *Store) migrateNavigation(ctx context.Context) error {
	dir, err := os.Open(filepath.Dir(s.transferRoot))
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = lockFileContext(ctx, dir); err != nil {
		return err
	}
	_, err = dbmigrate.Migrate(dbmigrate.Config{DB: s.db, MigrationsFS: migrationsFS, MigrationsDir: "migrations", MigrationsTable: migrationsTable})
	return err
}

// go-sqlite3 configures BEGIN per connection and ignores TxOptions.ReadOnly.
func openNavStore(uri string) (*Store, error) {
	db, err := sql.Open("sqlite3", uri+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	snapshots, err := sql.Open("sqlite3", uri+"&_query_only=true")
	if err != nil {
		return nil, stderrors.Join(err, db.Close())
	}
	u, err := url.Parse(uri)
	if err != nil {
		return nil, err
	}
	return &Store{transferRoot: u.Path + ".federation", db: db, snapshots: snapshots, preparedWorktrees: map[string]struct{}{}, runGit: runGitCommand}, nil
}

// runGitCommand runs git. With a nil env git inherits the helper's
// environment unchanged. Otherwise env is appended to the helper's
// environment minus inherited repository selectors and command-line config.
func runGitCommand(ctx context.Context, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	if env != nil {
		cmd.Env = append(gitenv.WithoutOverrides(os.Environ()), env...)
	}
	return cmd.CombinedOutput()
}

func (s *Store) repoLock(parentPath string) *sync.Mutex {
	v, _ := s.repoLocks.LoadOrStore(cleanPath(parentPath), &sync.Mutex{})
	return v.(*sync.Mutex)
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return stderrors.Join(s.snapshots.Close(), s.db.Close())
}

func (s *Store) List(ctx context.Context) (methods.ACPNavState, error) {
	projects, err := s.listProjects(ctx)
	if err != nil {
		return methods.ACPNavState{}, err
	}
	conversations, err := s.listConversations(ctx)
	if err != nil {
		return methods.ACPNavState{}, err
	}
	return methods.ACPNavState{Projects: projects, Conversations: conversations}, nil
}

func (s *Store) ListAgentServers(ctx context.Context) (methods.ACPAgentServers, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT name, command, args_json, env_json, binary_json, default_config_options_json
FROM agent_servers
ORDER BY name COLLATE NOCASE ASC
`)
	if err != nil {
		return nil, fmt.Errorf("listing agent servers: %w", err)
	}
	defer rows.Close()

	agentServers := methods.ACPAgentServers{}
	for rows.Next() {
		var name, argsJSON, envJSON, binaryJSON, defaultConfigOptionsJSON string
		var cfg methods.ACPAgentServerConfig
		if err := rows.Scan(&name, &cfg.Command, &argsJSON, &envJSON, &binaryJSON, &defaultConfigOptionsJSON); err != nil {
			return nil, fmt.Errorf("scanning agent server: %w", err)
		}
		if err := decodeJSONField(argsJSON, &cfg.Args); err != nil {
			return nil, fmt.Errorf("decoding args for agent server %q: %w", name, err)
		}
		if err := decodeJSONField(envJSON, &cfg.Env); err != nil {
			return nil, fmt.Errorf("decoding env for agent server %q: %w", name, err)
		}
		if err := decodeJSONField(binaryJSON, &cfg.Binary); err != nil {
			return nil, fmt.Errorf("decoding binary config for agent server %q: %w", name, err)
		}
		if err := decodeJSONField(defaultConfigOptionsJSON, &cfg.DefaultConfigOptions); err != nil {
			return nil, fmt.Errorf("decoding default config options for agent server %q: %w", name, err)
		}
		if len(cfg.Args) == 0 {
			cfg.Args = nil
		}
		if len(cfg.Env) == 0 {
			cfg.Env = nil
		}
		if len(cfg.Binary) == 0 {
			cfg.Binary = nil
		}
		if len(cfg.DefaultConfigOptions) == 0 {
			cfg.DefaultConfigOptions = nil
		}
		agentServers[name] = cfg
	}
	return agentServers, rows.Err()
}

func (s *Store) GetDefaultAgentServer(ctx context.Context) (string, error) {
	var agentServer string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM metadata WHERE key = ?`, defaultAgentServerKey).Scan(&agentServer)
	if stderrors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("getting default agent server: %w", err)
	}
	return normalizeAgentServerName(agentServer), nil
}

// GetDefaultAgentServerPinned reports whether the default agent server choice
// was explicitly pinned. The legacy SQLite store predates pinned defaults and
// never persists the flag, so migrated configurations start unpinned.
func (s *Store) GetDefaultAgentServerPinned(ctx context.Context) (bool, error) {
	_ = ctx
	return false, nil
}

func (s *Store) GetFileOpener(ctx context.Context) (string, error) {
	var fileOpener string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM metadata WHERE key = ?`, fileOpenerKey).Scan(&fileOpener)
	if stderrors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("getting file opener: %w", err)
	}
	return strings.TrimSpace(fileOpener), nil
}

// SetFileOpener persists the user's preferred desktop file opener id. An empty
// id clears the preference so the client falls back to its platform default.
func (s *Store) SetFileOpener(ctx context.Context, fileOpener string) error {
	fileOpener = strings.TrimSpace(fileOpener)
	if fileOpener == "" {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM metadata WHERE key = ?`, fileOpenerKey); err != nil {
			return fmt.Errorf("clearing file opener: %w", err)
		}
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO metadata(key, value)
VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value
`, fileOpenerKey, fileOpener)
	if err != nil {
		return fmt.Errorf("setting file opener: %w", err)
	}
	return nil
}

// GetGithubColorMode returns the user's worktree status color mode, or an empty
// string when no explicit choice has been persisted (the client defaults it).
func (s *Store) GetGithubColorMode(ctx context.Context) (string, error) {
	var mode string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM metadata WHERE key = ?`, githubColorModeKey).Scan(&mode)
	if stderrors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("getting github color mode: %w", err)
	}
	return strings.TrimSpace(mode), nil
}

// SetGithubColorMode persists the user's worktree status color mode. An empty
// value clears the preference.
func (s *Store) SetGithubColorMode(ctx context.Context, mode string) error {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM metadata WHERE key = ?`, githubColorModeKey); err != nil {
			return fmt.Errorf("clearing github color mode: %w", err)
		}
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO metadata(key, value)
VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value
`, githubColorModeKey, mode)
	if err != nil {
		return fmt.Errorf("setting github color mode: %w", err)
	}
	return nil
}

// GetWorktreeBranchPrefix returns the prefix for branches created for new
// worktrees. It is defaultWorktreeBranchPrefix until the user sets one; an
// explicitly empty prefix is kept as "".
func (s *Store) GetWorktreeBranchPrefix(ctx context.Context) (string, error) {
	var prefix string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM metadata WHERE key = ?`, worktreeBranchPrefixKey).Scan(&prefix)
	if stderrors.Is(err, sql.ErrNoRows) {
		return defaultWorktreeBranchPrefix, nil
	}
	if err != nil {
		return "", fmt.Errorf("getting workspace branch prefix: %w", err)
	}
	return prefix, nil
}

// SetWorktreeBranchPrefix persists the worktree branch prefix. The prefix is
// trimmed and may be empty, but it must form a valid branch name when followed
// by a worktree name.
func (s *Store) SetWorktreeBranchPrefix(ctx context.Context, prefix string) error {
	prefix, err := s.workspaceBranchPrefix(ctx, &prefix)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO metadata(key, value)
VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value
`, worktreeBranchPrefixKey, prefix)
	if err != nil {
		return fmt.Errorf("setting workspace branch prefix: %w", err)
	}
	return nil
}

// A desktop can supply its own prefix without changing the preferences of
// other clients using this helper. An explicit empty prefix means no prefix.
func (s *Store) workspaceBranchPrefix(ctx context.Context, override *string) (string, error) {
	if override == nil {
		return s.GetWorktreeBranchPrefix(ctx)
	}
	prefix := strings.TrimSpace(*override)
	if err := s.validateBranchName(ctx, worktreeBranch(prefix, "worktree")); err != nil {
		return "", fmt.Errorf("invalid workspace branch prefix %q: %w", prefix, err)
	}
	return prefix, nil
}

// validateBranchName reports whether git accepts branch as a branch name.
func (s *Store) validateBranchName(ctx context.Context, branch string) error {
	if out, err := s.runGit(ctx, nil, "check-ref-format", "--branch", branch); err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%q is not a valid branch name: %s", branch, msg)
		}
		return fmt.Errorf("%q is not a valid branch name", branch)
	}
	return nil
}

// GetKeybindings returns the user's desktop keyboard-shortcut overrides, or an
// empty map when none have been persisted.
func (s *Store) GetKeybindings(ctx context.Context) (methods.ACPNavKeybindings, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM metadata WHERE key = ?`, keybindingsKey).Scan(&raw)
	if stderrors.Is(err, sql.ErrNoRows) {
		return methods.ACPNavKeybindings{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("getting keybindings: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return methods.ACPNavKeybindings{}, nil
	}
	var keybindings methods.ACPNavKeybindings
	if err := json.Unmarshal([]byte(raw), &keybindings); err != nil {
		return nil, fmt.Errorf("decoding keybindings: %w", err)
	}
	if keybindings == nil {
		keybindings = methods.ACPNavKeybindings{}
	}
	return keybindings, nil
}

// SetKeybindings replaces the persisted desktop keyboard-shortcut overrides. An
// empty map clears the preference so every command falls back to its default.
func (s *Store) SetKeybindings(ctx context.Context, keybindings methods.ACPNavKeybindings) error {
	if len(keybindings) == 0 {
		if _, err := s.db.ExecContext(ctx, `DELETE FROM metadata WHERE key = ?`, keybindingsKey); err != nil {
			return fmt.Errorf("clearing keybindings: %w", err)
		}
		return nil
	}
	blob, err := json.Marshal(keybindings)
	if err != nil {
		return fmt.Errorf("encoding keybindings: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO metadata(key, value)
VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value
`, keybindingsKey, string(blob))
	if err != nil {
		return fmt.Errorf("setting keybindings: %w", err)
	}
	return nil
}

func (s *Store) SetAgentServers(ctx context.Context, agentServers methods.ACPAgentServers, defaultAgentServer *string, defaultAgentServerPinned *bool) error {
	// The legacy SQLite store predates pinned defaults and never persists them;
	// the assistant config store owns the pinned flag.
	_ = defaultAgentServerPinned
	normalized, err := normalizeAgentServers(agentServers)
	if err != nil {
		return err
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting tx: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM agent_servers`); err != nil {
		return fmt.Errorf("clearing agent servers: %w", err)
	}
	if err := insertAgentServers(ctx, tx, normalized); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO metadata(key, value)
VALUES (?, 'true')
ON CONFLICT(key) DO UPDATE SET value = excluded.value
`, agentServersSeededKey); err != nil {
		return fmt.Errorf("recording agent server seed marker: %w", err)
	}
	if defaultAgentServer != nil {
		agentServer := normalizeAgentServerName(*defaultAgentServer)
		if _, err := tx.ExecContext(ctx, `
INSERT INTO metadata(key, value)
VALUES (?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value
`, defaultAgentServerKey, agentServer); err != nil {
			return fmt.Errorf("recording default agent server: %w", err)
		}
	}
	return tx.Commit()
}

func (s *Store) GetConfigCache(ctx context.Context, agentServer string) (*methods.ACPNavConfigCacheEntry, error) {
	agentServer = normalizeAgentServerName(agentServer)

	var entry methods.ACPNavConfigCacheEntry
	var configOptionsJSON, modesJSON, availableCommandsJSON, promptCapabilitiesJSON, agentInfoJSON string
	err := s.db.QueryRowContext(ctx, `
SELECT agent_server, config_options_json, modes_json, available_commands_json, prompt_capabilities_json, agent_info_json, cached_at
FROM acp_config_cache
WHERE agent_server = ?
`, agentServer).Scan(
		&entry.AgentServer,
		&configOptionsJSON,
		&modesJSON,
		&availableCommandsJSON,
		&promptCapabilitiesJSON,
		&agentInfoJSON,
		&entry.CachedAt,
	)
	if stderrors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("getting ACP config cache for %q: %w", agentServer, err)
	}
	entry.ConfigOptions = json.RawMessage(configOptionsJSON)
	entry.Modes = json.RawMessage(modesJSON)
	entry.AvailableCommands = json.RawMessage(availableCommandsJSON)
	entry.PromptCapabilities = json.RawMessage(promptCapabilitiesJSON)
	entry.AgentInfo = json.RawMessage(agentInfoJSON)
	return &entry, nil
}

func (s *Store) UpsertConfigCache(ctx context.Context, entry methods.ACPNavUpsertConfigCacheParams) (*methods.ACPNavConfigCacheEntry, error) {
	agentServer := normalizeAgentServerName(entry.AgentServer)
	configOptionsJSON := rawJSONOrDefault(entry.ConfigOptions, "[]")
	modesJSON := rawJSONOrDefault(entry.Modes, "null")
	availableCommandsJSON := rawJSONOrDefault(entry.AvailableCommands, "[]")
	promptCapabilitiesJSON := rawJSONOrDefault(entry.PromptCapabilities, "null")
	agentInfoJSON := rawJSONOrDefault(entry.AgentInfo, "null")
	cachedAt := nowString()

	_, err := s.db.ExecContext(ctx, `
INSERT INTO acp_config_cache(agent_server, config_options_json, modes_json, available_commands_json, prompt_capabilities_json, agent_info_json, cached_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(agent_server) DO UPDATE SET
  config_options_json = excluded.config_options_json,
  modes_json = excluded.modes_json,
  available_commands_json = excluded.available_commands_json,
  prompt_capabilities_json = excluded.prompt_capabilities_json,
  agent_info_json = excluded.agent_info_json,
  cached_at = excluded.cached_at
`, agentServer, configOptionsJSON, modesJSON, availableCommandsJSON, promptCapabilitiesJSON, agentInfoJSON, cachedAt)
	if err != nil {
		return nil, fmt.Errorf("upserting ACP config cache for %q: %w", agentServer, err)
	}

	return &methods.ACPNavConfigCacheEntry{
		AgentServer:        agentServer,
		ConfigOptions:      json.RawMessage(configOptionsJSON),
		Modes:              json.RawMessage(modesJSON),
		AvailableCommands:  json.RawMessage(availableCommandsJSON),
		PromptCapabilities: json.RawMessage(promptCapabilitiesJSON),
		AgentInfo:          json.RawMessage(agentInfoJSON),
		CachedAt:           cachedAt,
	}, nil
}

func (s *Store) SeedAgentServersIfNeeded(ctx context.Context, agentServers methods.ACPAgentServers) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting tx: %w", err)
	}
	defer tx.Rollback()

	var seeded string
	err = tx.QueryRowContext(ctx, `SELECT value FROM metadata WHERE key = ?`, agentServersSeededKey).Scan(&seeded)
	if err == nil {
		return nil
	}
	if !stderrors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("checking agent server seed marker: %w", err)
	}

	normalized, err := normalizeAgentServers(agentServers)
	if err != nil {
		return err
	}

	if err := insertAgentServers(ctx, tx, normalized); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO metadata(key, value) VALUES (?, 'true')`, agentServersSeededKey); err != nil {
		return fmt.Errorf("recording agent server seed marker: %w", err)
	}
	return tx.Commit()
}

func (s *Store) UpsertProject(ctx context.Context, p methods.ACPNavUpsertProjectParams) (methods.ACPNavProject, error) {
	p, parent := normalizeProjectForNav(p)
	if p.Path == "" {
		return methods.ACPNavProject{}, fmt.Errorf("project path is required")
	}
	now := nowString()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return methods.ACPNavProject{}, fmt.Errorf("starting tx: %w", err)
	}
	defer tx.Rollback()
	if parent != nil {
		if err := s.upsertProjectTx(ctx, tx, *parent, now); err != nil {
			return methods.ACPNavProject{}, err
		}
	}
	if err := s.upsertProjectTx(ctx, tx, p, now); err != nil {
		return methods.ACPNavProject{}, err
	}
	var projectID, workspaceID string
	if err := tx.QueryRowContext(ctx, "SELECT project_id, workspace_id FROM nav_workspace_ids WHERE path=?", p.Path).Scan(&projectID, &workspaceID); err != nil {
		return methods.ACPNavProject{}, err
	}
	if err := tx.Commit(); err != nil {
		return methods.ACPNavProject{}, fmt.Errorf("committing project upsert: %w", err)
	}
	return methods.ACPNavProject{
		ProjectID: projectID, WorkspaceID: workspaceID,
		Path:         p.Path,
		Name:         p.Name,
		IsWorktree:   p.IsWorktree,
		ParentPath:   p.ParentPath,
		Collapsed:    false,
		DisplayOrder: 0,
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}

type dbExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) upsertProjectTx(ctx context.Context, db dbExecutor, p methods.ACPNavUpsertProjectParams, now string) error {
	// New root projects land last (MAX+1); new worktrees land first (MIN-1)
	// within their parent. display_order is preserved on conflict so existing
	// rows keep their persisted order.
	_, err := db.ExecContext(ctx, `
INSERT INTO projects(path, name, is_worktree, parent_path, collapsed, display_order, created_at, updated_at, icon_revision)
VALUES (?, ?, ?, ?, 0, CASE
  WHEN ? = 0 THEN (SELECT COALESCE(MAX(display_order), -1) + 1 FROM projects WHERE is_worktree = 0)
  ELSE (SELECT COALESCE(MIN(display_order), 0) - 1 FROM projects WHERE is_worktree = 1 AND parent_path = ?)
END, ?, ?, ?)
ON CONFLICT(path) DO UPDATE SET
  name = excluded.name,
  is_worktree = excluded.is_worktree,
  parent_path = excluded.parent_path,
  updated_at = excluded.updated_at
`, p.Path, p.Name, boolInt(p.IsWorktree), p.ParentPath, boolInt(p.IsWorktree), p.ParentPath, now, now, time.Now().UnixMicro())
	if err != nil {
		return fmt.Errorf("upserting project: %w", err)
	}
	return nil
}

func (s *Store) SetProjectCollapsed(ctx context.Context, path string, collapsed bool) error {
	path = cleanPath(path)
	if path == "" {
		return fmt.Errorf("project path is required")
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE projects
SET collapsed = ?, updated_at = ?
WHERE path = ?
`, boolInt(collapsed), nowString(), path)
	if err != nil {
		return fmt.Errorf("setting project collapsed: %w", err)
	}
	return nil
}

func (s *Store) RenameProject(ctx context.Context, path, name string) error {
	return s.renameProject(ctx, path, name, nil)
}

func (s *Store) renameProject(ctx context.Context, path, name string, branchPrefix *string) error {
	path = cleanPath(path)
	name = strings.TrimSpace(name)
	if path == "" {
		return fmt.Errorf("project path is required")
	}
	if name == "" {
		return fmt.Errorf("project name is required")
	}

	var (
		isWorktree      bool
		parent          sql.NullString
		currentName     string
		currentNickname sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `SELECT is_worktree, parent_path, name, nickname FROM projects WHERE path = ?`, path).
		Scan(&isWorktree, &parent, &currentName, &currentNickname)
	if stderrors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("project not found: %s", path)
	}
	if err != nil {
		return fmt.Errorf("looking up project: %w", err)
	}

	// A worktree's branch follows its name. The branch is renamed first so a
	// git failure leaves the display name unchanged too.
	var (
		branchRename *worktreeBranchRename
		gitEnv       []string
	)
	if isWorktree && parent.Valid && parent.String != "" {
		rl := s.repoLock(parent.String)
		rl.Lock()
		defer rl.Unlock()
		// Another rename may have finished while this one waited for the
		// lock: re-read the name so the ownership check sees the current
		// branch's source name rather than a stale one.
		err = s.db.QueryRowContext(ctx, `SELECT name, nickname FROM projects WHERE path = ?`, path).
			Scan(&currentName, &currentNickname)
		if stderrors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("project not found: %s", path)
		}
		if err != nil {
			return fmt.Errorf("looking up project: %w", err)
		}
		displayName := currentName
		if currentNickname.Valid && strings.TrimSpace(currentNickname.String) != "" {
			displayName = currentNickname.String
		}
		branchRename, gitEnv, err = s.renameWorktreeBranch(ctx, path, displayName, name, branchPrefix)
		if err != nil {
			return err
		}
	}

	result, err := s.db.ExecContext(ctx, `
UPDATE projects
SET name = CASE WHEN is_worktree = 0 THEN ? ELSE name END,
    nickname = ?,
    updated_at = ?
WHERE path = ?
`, name, name, nowString(), path)
	if err != nil {
		branchRename.undo(ctx, s, gitEnv)
		return fmt.Errorf("renaming project: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking project rename: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("project not found: %s", path)
	}
	return nil
}

func (s *Store) ReorderProjects(ctx context.Context, paths []string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting project reorder: %w", err)
	}
	defer tx.Rollback()

	now := nowString()
	for index, path := range paths {
		path = cleanPath(path)
		if path == "" {
			return fmt.Errorf("project path is required")
		}
		result, err := tx.ExecContext(ctx, `
UPDATE projects
SET display_order = ?, updated_at = ?
WHERE path = ? AND is_worktree = 0
`, index, now, path)
		if err != nil {
			return fmt.Errorf("reordering project: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("checking project reorder: %w", err)
		}
		if affected == 0 {
			return fmt.Errorf("root project not found: %s", path)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing project reorder: %w", err)
	}
	return nil
}

func (s *Store) ReorderWorktrees(ctx context.Context, parentPath string, paths []string) error {
	parentPath = cleanPath(parentPath)
	if parentPath == "" {
		return fmt.Errorf("parent path is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting workspace reorder: %w", err)
	}
	defer tx.Rollback()

	now := nowString()
	for index, path := range paths {
		path = cleanPath(path)
		if path == "" {
			return fmt.Errorf("workspace path is required")
		}
		result, err := tx.ExecContext(ctx, `
UPDATE projects
SET display_order = ?, updated_at = ?
WHERE path = ? AND is_worktree = 1 AND parent_path = ?
`, index, now, path, parentPath)
		if err != nil {
			return fmt.Errorf("reordering workspace: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("checking workspace reorder: %w", err)
		}
		if affected == 0 {
			return fmt.Errorf("workspace not found: %s", path)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing workspace reorder: %w", err)
	}
	return nil
}

func (s *Store) GetProjectSettings(ctx context.Context, path string) (methods.ACPNavProjectSettings, error) {
	path = cleanPath(path)
	if path == "" {
		return methods.ACPNavProjectSettings{}, fmt.Errorf("project path is required")
	}
	var settings methods.ACPNavProjectSettings
	err := s.db.QueryRowContext(ctx, `
SELECT path, setup_script, teardown_script, user_prompt
FROM projects
WHERE path = ?
`, path).Scan(&settings.Path, &settings.SetupScript, &settings.TeardownScript, &settings.UserPrompt)
	if stderrors.Is(err, sql.ErrNoRows) {
		return methods.ACPNavProjectSettings{}, fmt.Errorf("project not found: %s", path)
	}
	if err != nil {
		return methods.ACPNavProjectSettings{}, fmt.Errorf("getting project settings: %w", err)
	}
	return settings, nil
}

func (s *Store) SetProjectSettings(ctx context.Context, settings methods.ACPNavSetProjectSettingsParams) (methods.ACPNavProjectSettings, error) {
	path := cleanPath(settings.Path)
	if path == "" {
		return methods.ACPNavProjectSettings{}, fmt.Errorf("project path is required")
	}
	setupScript := strings.TrimSpace(settings.SetupScript)
	teardownScript := strings.TrimSpace(settings.TeardownScript)
	userPrompt := strings.TrimSpace(settings.UserPrompt)
	result, err := s.db.ExecContext(ctx, `
UPDATE projects
SET setup_script = ?, teardown_script = ?, user_prompt = ?, updated_at = ?
WHERE path = ?
`, setupScript, teardownScript, userPrompt, nowString(), path)
	if err != nil {
		return methods.ACPNavProjectSettings{}, fmt.Errorf("setting project settings: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return methods.ACPNavProjectSettings{}, fmt.Errorf("checking project settings update: %w", err)
	}
	if rows == 0 {
		return methods.ACPNavProjectSettings{}, fmt.Errorf("project not found: %s", path)
	}
	return methods.ACPNavProjectSettings{
		Path:           path,
		SetupScript:    setupScript,
		TeardownScript: teardownScript,
		UserPrompt:     userPrompt,
	}, nil
}

// PrepareWorktree reserves a worktree name for a project. The reservation
// is held in memory (see Store.preparedWorktrees) and freed by either
// CreateWorktree or ReleasePreparedWorktree. No DB row is written here, so a
// process crash before CreateWorktree cannot leave behind an orphan project.
func (s *Store) PrepareWorktree(ctx context.Context, projectPath string) (methods.ACPNavProject, error) {
	return s.prepareWorktree(ctx, projectPath, nil)
}

func (s *Store) prepareWorktree(ctx context.Context, projectPath string, branchPrefix *string) (methods.ACPNavProject, error) {
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()

	projectPath = cleanPath(projectPath)
	if projectPath == "" {
		return methods.ACPNavProject{}, fmt.Errorf("project path is required")
	}
	parent, err := worktreeStorageDir(projectPath)
	if err != nil {
		return methods.ACPNavProject{}, fmt.Errorf("creating workspace storage dir: %w", err)
	}
	prefix, err := s.workspaceBranchPrefix(ctx, branchPrefix)
	if err != nil {
		return methods.ACPNavProject{}, err
	}
	worktreeName, err := s.generateAvailableWorktreeName(ctx, projectPath, parent, prefix)
	if err != nil {
		return methods.ACPNavProject{}, fmt.Errorf("generating workspace name: %w", err)
	}
	worktreePath := filepath.Join(parent, worktreeName)
	s.preparedWorktrees[worktreePath] = struct{}{}

	parentPath := projectPath
	now := nowString()
	return methods.ACPNavProject{
		Path:       worktreePath,
		Name:       worktreeName,
		Branch:     worktreeBranch(prefix, worktreeName),
		IsWorktree: true,
		ParentPath: &parentPath,
		CreatedAt:  now,
		UpdatedAt:  now,
	}, nil
}

// ReleasePreparedWorktree frees a reservation created by PrepareWorktree.
// Idempotent: releasing an unknown path is not an error.
func (s *Store) ReleasePreparedWorktree(path string) {
	s.worktreeMu.Lock()
	defer s.worktreeMu.Unlock()
	delete(s.preparedWorktrees, cleanPath(path))
}

func (s *Store) CreateWorktree(ctx context.Context, projectPath, worktreeName string) (methods.ACPNavProject, error) {
	return s.createWorktree(ctx, projectPath, worktreeName, false, nil)
}

// CreateWorktreeIsolated is CreateWorktree for automation: git runs with repo
// hooks and fsmonitor disabled so repo-controlled code is not executed.
func (s *Store) CreateWorktreeIsolated(ctx context.Context, projectPath, worktreeName string) (methods.ACPNavProject, error) {
	return s.createWorktree(ctx, projectPath, worktreeName, true, nil)
}

func (s *Store) createWorktree(ctx context.Context, projectPath, worktreeName string, isolated bool, branchPrefix *string) (methods.ACPNavProject, error) {
	projectPath = cleanPath(projectPath)
	if projectPath == "" {
		return methods.ACPNavProject{}, fmt.Errorf("project path is required")
	}
	worktreeName = strings.TrimSpace(worktreeName)
	if worktreeName == "." || worktreeName == ".." {
		return methods.ACPNavProject{}, fmt.Errorf("invalid workspace name")
	}
	if worktreeName != "" && worktreeName != filepath.Base(worktreeName) {
		return methods.ACPNavProject{}, fmt.Errorf("workspace name must not contain path separators")
	}
	parent, err := worktreeStorageDir(projectPath)
	if err != nil {
		return methods.ACPNavProject{}, fmt.Errorf("creating workspace storage dir: %w", err)
	}
	prefix, err := s.workspaceBranchPrefix(ctx, branchPrefix)
	if err != nil {
		return methods.ACPNavProject{}, err
	}

	s.worktreeMu.Lock()
	if worktreeName == "" {
		worktreeName, err = s.generateAvailableWorktreeName(ctx, projectPath, parent, prefix)
		if err != nil {
			s.worktreeMu.Unlock()
			return methods.ACPNavProject{}, fmt.Errorf("generating workspace name: %w", err)
		}
		worktreePath := filepath.Join(parent, worktreeName)
		s.preparedWorktrees[worktreePath] = struct{}{}
	}
	worktreePath := filepath.Join(parent, worktreeName)
	_, owned := s.preparedWorktrees[worktreePath]
	s.worktreeMu.Unlock()

	branch := worktreeBranch(prefix, worktreeName)

	rl := s.repoLock(projectPath)
	rl.Lock()
	if isolated {
		err = s.addWorktreeIsolated(ctx, projectPath, branch, worktreePath)
	} else {
		var out []byte
		if out, err = s.runGit(ctx, nil, "-C", projectPath, "worktree", "add", "-b", branch, worktreePath); err != nil {
			err = fmt.Errorf("git worktree add failed: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	rl.Unlock()
	if err != nil {
		s.worktreeMu.Lock()
		delete(s.preparedWorktrees, worktreePath)
		s.worktreeMu.Unlock()
		if owned {
			_ = os.RemoveAll(worktreePath)
		}
		return methods.ACPNavProject{}, err
	}

	s.worktreeMu.Lock()
	delete(s.preparedWorktrees, worktreePath)
	s.worktreeMu.Unlock()

	parentPath := projectPath
	return s.UpsertProject(ctx, methods.ACPNavUpsertProjectParams{
		Path:       worktreePath,
		Name:       worktreeName,
		IsWorktree: true,
		ParentPath: &parentPath,
	})
}

// generateAvailableWorktreeName picks an unused alliterative name, rejecting
// any candidate that collides with an on-disk path, a local git branch, an
// existing project row, or an in-flight PrepareWorktree reservation.
//
// Must be called with worktreeMu held.
func (s *Store) generateAvailableWorktreeName(ctx context.Context, projectPath, parentPath, branchPrefix string) (string, error) {
	name, err := randomAlliterativeWorktreeName()
	if err != nil {
		return "", err
	}
	var collisionErr error
	chosen := uniqueWorktreeName(name, func(candidate string) bool {
		candidatePath := filepath.Join(parentPath, candidate)
		if _, reserved := s.preparedWorktrees[candidatePath]; reserved {
			return true
		}
		if pathExists(candidatePath) {
			return true
		}
		if localBranchExists(ctx, projectPath, worktreeBranch(branchPrefix, candidate)) {
			return true
		}
		exists, err := s.projectExists(ctx, candidatePath)
		if err != nil && collisionErr == nil {
			collisionErr = err
		}
		return exists
	})
	if collisionErr != nil {
		return "", collisionErr
	}
	return chosen, nil
}

// worktreeBranchRename records a branch rename so it can be undone.
type worktreeBranchRename struct {
	worktreePath string
	from, to     string
}

// undo best-effort renames the branch back, with hooks disabled like the
// rename itself. A nil rename is a no-op.
func (r *worktreeBranchRename) undo(ctx context.Context, s *Store, env []string) {
	if r == nil {
		return
	}
	// The request context is typically why the DB update failed, so run the
	// undo detached from its cancellation.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, _ = s.runGit(ctx, env, "-C", r.worktreePath, "branch", "-m", r.to, r.from)
}

// renameWorktreeBranch renames the branch checked out in the worktree at
// worktreePath to follow newName: the configured prefix plus branchSlug of
// newName, uniquified with a numeric suffix if another local branch has that
// name, any branch lives under it (git cannot hold both "a" and "a/b"), or a
// remote-tracking ref of that name exists (the PR lookup by branch name would
// otherwise adopt an unrelated old PR). If the availability check fails, the
// context ends or no free suffix is found, the rename fails with an error.
//
// The branch is left alone, with a nil result and no error, when it is not
// one the helper created (see ownedWorktreeBranch), when HEAD is detached,
// when the worktree directory is missing, when newName has no usable branch
// characters, or when the branch has been published: it has an upstream
// configured or a remote-tracking ref of the same name exists. Renaming a
// published branch breaks git push under push.default=simple and the PR
// lookup by local branch name. An upstream remote of "." (set by
// branch.autoSetupMerge=always) does not count as published. Only the local
// branch is ever renamed.
//
// Every git command runs isolated (see isolatedWorktreeEnv), so repository
// hooks and other repo-controlled commands never execute, whether the rename
// comes from the desktop app or the CLI. If the repository cannot be run
// isolated (for example it sets command-running config keys) the branch is
// left alone and no error is returned, so the display name still changes.
// The returned env is the isolated environment, for undoing the rename.
//
// Must be called with the parent repo's repoLock held.
func (s *Store) renameWorktreeBranch(ctx context.Context, worktreePath, currentName, newName string, branchPrefix *string) (*worktreeBranchRename, []string, error) {
	if !pathExists(worktreePath) {
		return nil, nil, nil
	}
	env, _, err := s.isolatedWorktreeEnv(ctx, worktreePath)
	if err != nil {
		// The branch rename is a convenience; refusing the repository must
		// not block renaming the worktree's display name.
		return nil, nil, nil
	}
	out, err := s.runGit(ctx, env, "-C", worktreePath, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		// Detached HEAD: there is no branch to rename.
		return nil, nil, nil
	}
	current := strings.TrimSpace(string(out))
	prefix, err := s.workspaceBranchPrefix(ctx, branchPrefix)
	if err != nil {
		return nil, nil, err
	}
	if !ownedWorktreeBranch(current, prefix, filepath.Base(worktreePath), currentName) {
		return nil, nil, nil
	}
	if s.branchPublished(ctx, env, worktreePath, current) {
		return nil, nil, nil
	}
	slug := branchSlug(newName)
	if slug == "" {
		return nil, nil, nil
	}
	branch, err := pickWorktreeBranchName(ctx, worktreeBranch(prefix, slug), current, func(candidate string) (bool, error) {
		return s.branchNameTaken(ctx, env, worktreePath, candidate)
	})
	if err != nil {
		return nil, nil, err
	}
	if branch == current {
		return nil, nil, nil
	}
	if err := s.validateBranchName(ctx, branch); err != nil {
		return nil, nil, fmt.Errorf("renaming workspace branch: %w", err)
	}
	if out, err := s.runGit(ctx, env, "-C", worktreePath, "branch", "-m", current, branch); err != nil {
		return nil, nil, fmt.Errorf("renaming workspace branch %s to %s: %w: %s", current, branch, err, strings.TrimSpace(string(out)))
	}
	return &worktreeBranchRename{worktreePath: worktreePath, from: current, to: branch}, env, nil
}

// maxWorktreeBranchSuffix bounds the numeric suffixes tried when uniquifying a
// renamed worktree branch.
const maxWorktreeBranchSuffix = 1000

// pickWorktreeBranchName returns base, or base-N for the first N >= 2, that is
// not taken. current is the branch being renamed and is never taken. It stops
// with an error if taken fails, ctx ends, or no name is free within
// maxWorktreeBranchSuffix suffixes.
func pickWorktreeBranchName(ctx context.Context, base, current string, taken func(string) (bool, error)) (string, error) {
	for suffix := 1; suffix <= maxWorktreeBranchSuffix; suffix++ {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("checking workspace branch name: %w", err)
		}
		candidate := base
		if suffix > 1 {
			candidate = fmt.Sprintf("%s-%d", base, suffix)
		}
		if candidate == current {
			return candidate, nil
		}
		isTaken, err := taken(candidate)
		if err != nil {
			return "", fmt.Errorf("checking workspace branch name: %w", err)
		}
		if !isTaken {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("checking workspace branch name: no free name for %s after %d attempts", base, maxWorktreeBranchSuffix)
}

// branchPublished reports whether branch has an upstream remote configured
// (other than "." for a local upstream) or a remote-tracking ref named after
// it. Failures to query count as published, so the branch is left alone.
func (s *Store) branchPublished(ctx context.Context, env []string, dir, branch string) bool {
	if out, err := s.runGit(ctx, env, "-C", dir, "config", "--get", "branch."+branch+".remote"); err == nil {
		if remote := strings.TrimSpace(string(out)); remote != "" && remote != "." {
			return true
		}
	}
	exists, err := s.remoteBranchExists(ctx, env, dir, branch)
	return err != nil || exists
}

// remoteBranchExists reports whether any remote-tracking ref refs/remotes/<remote>/<name>
// exists, ignoring refs/remotes/*/HEAD.
func (s *Store) remoteBranchExists(ctx context.Context, env []string, dir, name string) (bool, error) {
	out, err := s.runGit(ctx, env, "-C", dir, "for-each-ref", "--format=%(refname)", "refs/remotes/")
	if err != nil {
		return false, err
	}
	for _, ref := range strings.Split(string(out), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(ref), "refs/remotes/")
		if ok && !strings.HasSuffix(rest, "/HEAD") && strings.HasSuffix(rest, "/"+name) {
			return true, nil
		}
	}
	return false, nil
}

// branchNameTaken reports whether a local branch cannot be created or renamed
// to candidate: it exists, branches exist under candidate/, or a
// remote-tracking ref of that name exists.
func (s *Store) branchNameTaken(ctx context.Context, env []string, dir, candidate string) (bool, error) {
	if _, err := s.runGit(ctx, env, "-C", dir, "show-ref", "--verify", "--quiet", "refs/heads/"+candidate); err == nil {
		return true, nil
	} else if ctx.Err() != nil {
		return false, err
	} else if exitErr := (*exec.ExitError)(nil); !stderrors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
		return false, err
	}
	out, err := s.runGit(ctx, env, "-C", dir, "for-each-ref", "--count=1", "--format=%(refname)", "refs/heads/"+candidate+"/")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(string(out)) != "" {
		return true, nil
	}
	return s.remoteBranchExists(ctx, env, dir, candidate)
}

// ownedWorktreeBranch reports whether branch is one the helper created for a
// worktree, so renaming the worktree may rename it too. It must equal P+base
// or P+base+"-"+digits, where P is the configured prefix, a default prefix
// (worktrees created before the prefix changed) or, only when the configured
// prefix is empty, nothing; and base is the worktree's directory name or the
// slug of its current display name. A branch the user created or checked out
// elsewhere under the same prefix is therefore left alone.
func ownedWorktreeBranch(branch, prefix, dirName, displayName string) bool {
	prefixes := []string{prefix, defaultWorktreeBranchPrefix, "camber/"}
	for _, base := range []string{dirName, branchSlug(displayName)} {
		if base == "" {
			continue
		}
		for _, p := range prefixes {
			rest, ok := strings.CutPrefix(branch, p+base)
			if !ok {
				continue
			}
			if rest == "" {
				return true
			}
			if suffix, ok := strings.CutPrefix(rest, "-"); ok && suffix != "" && strings.Trim(suffix, "0123456789") == "" {
				return true
			}
		}
	}
	return false
}

func (s *Store) projectExists(ctx context.Context, path string) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM projects WHERE path = ?`, cleanPath(path)).Scan(&exists)
	if stderrors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("checking project path: %w", err)
	}
	return true, nil
}

// worktreeStorageDir allocates a readable directory on the host that owns
// the checkout. Existing worktrees are always opened by their stored path.
func worktreeStorageDir(projectPath string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("home directory must be absolute")
	}
	root := filepath.Join(home, ".amber", "worktrees")
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	root = cleanPath(root)
	base := projectBaseName(projectPath)
	// Separate clones with the same basename, even across different helper
	// databases. Never adopt an unmarked directory or follow a project symlink.
	for _, name := range []string{base, projectStorageName(projectPath)} {
		dir := filepath.Join(root, name)
		ok, err := claimWorktreeDir(dir, projectPath)
		if err != nil {
			return "", err
		}
		if ok {
			return dir, nil
		}
	}
	return "", fmt.Errorf("workspace directories for %s are already in use", projectPath)
}

func claimWorktreeDir(dir, projectPath string) (bool, error) {
	const owner = ".amber-project"
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		// Publish the directory and its owner together. Concurrent creators
		// that lose the rename read the winning checkout's marker below.
		var tmp string
		tmp, err = os.MkdirTemp(filepath.Dir(dir), ".project-*")
		if err != nil {
			return false, err
		}
		defer os.RemoveAll(tmp)
		if err := os.WriteFile(filepath.Join(tmp, owner), []byte(projectPath), 0o600); err != nil {
			return false, err
		}
		if err := userconfig.PublishDirectory(tmp, dir); err == nil {
			return true, nil
		} else if !os.IsExist(err) {
			return false, err
		}
		info, err = os.Lstat(dir)
	}
	if err != nil || !info.IsDir() {
		return false, err
	}
	marker := filepath.Join(dir, owner)
	info, err = os.Lstat(marker)
	if os.IsNotExist(err) || (err == nil && !info.Mode().IsRegular()) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	path, err := os.ReadFile(marker)
	return string(path) == projectPath, err
}

func projectBaseName(projectPath string) string {
	if base := filepath.Base(projectPath); filepath.IsLocal(base) && base != "." {
		return base
	}
	return "root"
}

func projectStorageName(projectPath string) string {
	sum := sha256.Sum256([]byte(projectPath))
	return fmt.Sprintf("%s-%s", projectBaseName(projectPath), hex.EncodeToString(sum[:])[:12])
}

func (s *Store) UpsertConversation(ctx context.Context, c methods.ACPNavConversation) error {
	c.ID = strings.TrimSpace(c.ID)
	c.WorkspacePath = cleanWorkspacePath(c.WorkspacePath)
	c.Cwd = cleanPath(c.Cwd)
	c.AgentServer = strings.TrimSpace(c.AgentServer)
	c.SessionID = strings.TrimSpace(c.SessionID)
	if c.WorkspacePath == "" || c.AgentServer == "" {
		return fmt.Errorf("workspacePath and agentServer are required")
	}
	if c.Cwd == "" {
		c.Cwd = c.WorkspacePath
	}
	c.WorkingDirectories = normalizeWorkingDirectories(c.WorkingDirectories, c.Cwd)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := resolveConversationID(ctx, tx, &c, c.ID == ""); err != nil {
		return err
	}
	insertedArchived, err := s.upsertConversationTx(ctx, tx, c, nowString())
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if insertedArchived && c.SessionID != "" {
		s.closeArchivedSessions(ctx, []archivedSession{{AgentServer: c.AgentServer, SessionID: c.SessionID}})
	}
	return nil
}

// UpdateConversationTitle updates every nav record bound to the agent session.
// It deliberately leaves nickname and archive state untouched: nicknames keep
// display precedence, while the latest agent title remains available beneath
// them and after an archive/restore cycle.
func (s *Store) UpdateConversationTitle(ctx context.Context, agentServer, sessionID, title string) (bool, error) {
	agentServer = strings.TrimSpace(agentServer)
	sessionID = strings.TrimSpace(sessionID)
	title = strings.TrimSpace(title)
	if agentServer == "" || sessionID == "" || title == "" {
		return false, nil
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE conversations
SET title = ?, touched_at = ?
WHERE agent_server = ? AND session_id = ? AND title != ?
`, title, nowString(), agentServer, sessionID, title)
	if err != nil {
		return false, fmt.Errorf("updating conversation title: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("checking updated conversation title count: %w", err)
	}
	return affected > 0, nil
}

// upsertConversationTx creates pending rows and enriches existing rows. Once a
// row has a session, only the helper's BindConversationSession methods may
// change its agent/session binding; client upserts can arrive late after a
// handoff and therefore cannot be authoritative for those two fields. An
// archived sub-agent stays archived: late saves from its still-finishing turn
// (control turn records, client metadata) must not revive it after the parent
// cascade archived it. RestoreConversation unarchives explicitly.
//
// A NEW row whose control parent link points at an archived conversation is
// inserted archived (the spawn can race the parent's archive cascade); the
// returned bool reports that so the caller can close its session.
func (s *Store) upsertConversationTx(ctx context.Context, db dbExecutor, c methods.ACPNavConversation, now string) (bool, error) {
	workingDirectoriesJSON, err := marshalJSONField(c.WorkingDirectories, []string{})
	if err != nil {
		return false, fmt.Errorf("encoding conversation working directories: %w", err)
	}
	metadataJSON := strings.TrimSpace(rawJSONOrDefault(c.Metadata, ""))
	var existing int
	existed := true
	if err := db.QueryRowContext(ctx, `SELECT 1 FROM conversations WHERE id = ?`, c.ID).Scan(&existing); err != nil {
		if !stderrors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("checking conversation: %w", err)
		}
		existed = false
	}
	_, err = db.ExecContext(ctx, `
INSERT INTO conversations(id, workspace_path, agent_server, session_id, cwd, title, nickname, updated_at, active, archived, working_directories_json, metadata_json, created_at, touched_at)
VALUES (?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, 1, `+parentArchivedSQL+`, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  workspace_path = excluded.workspace_path,
  agent_server = CASE
    WHEN conversations.session_id IS NOT NULL THEN conversations.agent_server
    ELSE excluded.agent_server
  END,
  session_id = COALESCE(conversations.session_id, excluded.session_id),
  cwd = excluded.cwd,
  working_directories_json = excluded.working_directories_json,
  metadata_json = CASE WHEN excluded.metadata_json != '' THEN excluded.metadata_json ELSE conversations.metadata_json END,
  title = CASE WHEN excluded.title != '' THEN excluded.title ELSE conversations.title END,
  nickname = CASE WHEN excluded.nickname != '' THEN excluded.nickname ELSE conversations.nickname END,
  updated_at = CASE WHEN excluded.updated_at != '' THEN excluded.updated_at ELSE conversations.updated_at END,
  active = 1,
  archived = CASE
    WHEN conversations.archived != 0 AND EXISTS (
      SELECT 1 FROM metadata
      WHERE metadata.key = 'control/conversation/' || conversations.id
        AND COALESCE(json_extract(metadata.value, '$.parentId'), '') != ''
    ) THEN 1
    ELSE 0
  END,
  touched_at = CASE
    WHEN excluded.session_id IS NULL AND excluded.updated_at = '' THEN conversations.touched_at
    ELSE excluded.touched_at
  END
`, c.ID, c.WorkspacePath, c.AgentServer, c.SessionID, c.Cwd, c.Title, c.Nickname, c.UpdatedAt, c.ID, c.WorkspacePath, c.WorkspacePath, c.Cwd, workingDirectoriesJSON, metadataJSON, now, now)
	if err != nil {
		return false, fmt.Errorf("upserting conversation: %w", err)
	}
	if existed {
		return false, nil
	}
	var archived int
	if err := db.QueryRowContext(ctx, `SELECT archived FROM conversations WHERE id = ?`, c.ID).Scan(&archived); err != nil {
		return false, fmt.Errorf("reading inserted conversation: %w", err)
	}
	return archived != 0, nil
}

// parentArchivedSQL evaluates to 1 when the (bound) conversation id's control
// state names a parent that is archived and in the same sidebar group as the
// new row (both chats, or the same working directory; see sidebarGroup), else
// 0. Binds: id, workspace path, workspace path, cwd.
const parentArchivedSQL = `CASE WHEN EXISTS (
  SELECT 1 FROM conversations parent
  WHERE parent.archived != 0
    AND parent.id = (SELECT COALESCE(json_extract(m.value, '$.parentId'), '') FROM metadata m WHERE m.key = 'control/conversation/' || ?)
    AND CASE
      WHEN parent.workspace_path = '` + chatWorkspacePath + `' OR ? = '` + chatWorkspacePath + `'
        THEN parent.workspace_path = ?
      ELSE parent.cwd = ?
    END
) THEN 1 ELSE 0 END`

// BindConversationSession records the session id the agent created for a
// conversation. Called by the helper itself at session/new time (it proxies
// the call), so the nav row carries a bindable session key before any live
// status for that session can exist — the client's later metadata upsert is
// enrichment, not the load-bearing binding. Touches nothing but the session
// id on an existing row; inserts a minimal active row if the conversation's
// pending upsert has not landed (e.g. lost on a flaky remote socket).
func (s *Store) BindConversationSession(ctx context.Context, conversationID, agentServer, sessionID, cwd string) error {
	return bindConversationSession(ctx, s.db, conversationID, agentServer, sessionID, cwd)
}

func bindConversationSession(ctx context.Context, db dbExecutor, conversationID, agentServer, sessionID, cwd string) error {
	conversationID = strings.TrimSpace(conversationID)
	agentServer = strings.TrimSpace(agentServer)
	sessionID = strings.TrimSpace(sessionID)
	cwd = cleanPath(cwd)
	if conversationID == "" || agentServer == "" || sessionID == "" {
		return fmt.Errorf("conversationID, agentServer and sessionID are required")
	}
	workspacePath := cleanWorkspacePath(cwd)
	if cwd == cleanPath(chatStoragePath(conversationID)) {
		workspacePath = chatWorkspacePath
	}
	if workspacePath == "" {
		workspacePath = "/"
	}
	workingDirectoriesJSON, err := marshalJSONField(normalizeWorkingDirectories(nil, cwd), []string{})
	if err != nil {
		return fmt.Errorf("encoding conversation working directories: %w", err)
	}
	now := nowString()
	_, err = db.ExecContext(ctx, `
INSERT INTO conversations(id, workspace_path, agent_server, session_id, cwd, title, nickname, updated_at, active, archived, working_directories_json, metadata_json, created_at, touched_at)
VALUES (?, ?, ?, ?, ?, '', '', '', 1, 0, ?, '', ?, ?)
ON CONFLICT(id) DO UPDATE SET
  session_id = excluded.session_id,
  agent_server = excluded.agent_server,
  touched_at = excluded.touched_at
`, conversationID, workspacePath, agentServer, sessionID, cwd, workingDirectoriesJSON, now, now)
	if err != nil {
		return fmt.Errorf("binding conversation session: %w", err)
	}
	return nil
}

func (s *Store) PrepareConversationHandoff(ctx context.Context, params methods.ACPNavPrepareConversationHandoffParams) error {
	params.HandoffID = strings.TrimSpace(params.HandoffID)
	params.ConversationID = strings.TrimSpace(params.ConversationID)
	params.SourceAgentServer = strings.TrimSpace(params.SourceAgentServer)
	params.SourceSessionID = strings.TrimSpace(params.SourceSessionID)
	params.TargetAgentServer = strings.TrimSpace(params.TargetAgentServer)
	params.CreatedAt = strings.TrimSpace(params.CreatedAt)
	if params.HandoffID == "" || params.ConversationID == "" || params.SourceAgentServer == "" || params.SourceSessionID == "" || params.TargetAgentServer == "" {
		return fmt.Errorf("handoffId, conversationId, source agent/session, and target agent are required")
	}
	if params.SourceAgentServer == params.TargetAgentServer {
		return fmt.Errorf("source and target agent servers must differ")
	}
	if len(params.Events) == 0 || !json.Valid(params.Events) {
		return fmt.Errorf("handoff events must be valid JSON")
	}
	if len(params.Turns) == 0 || !json.Valid(params.Turns) {
		return fmt.Errorf("handoff turns must be valid JSON")
	}
	if len(params.Plan) == 0 || !json.Valid(params.Plan) {
		return fmt.Errorf("handoff plan must be valid JSON")
	}
	if params.CreatedAt == "" {
		params.CreatedAt = nowString()
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting conversation handoff: %w", err)
	}
	defer tx.Rollback()

	var existingConversationID, existingSourceAgentServer, existingSourceSessionID, existingTargetAgentServer string
	var existingCommitted int
	err = tx.QueryRowContext(ctx, `
SELECT conversation_id, agent_server, session_id, target_agent_server, committed
FROM conversation_legs
WHERE handoff_id = ?
`, params.HandoffID).Scan(
		&existingConversationID,
		&existingSourceAgentServer,
		&existingSourceSessionID,
		&existingTargetAgentServer,
		&existingCommitted,
	)
	if err == nil {
		if existingConversationID != params.ConversationID ||
			existingSourceAgentServer != params.SourceAgentServer ||
			existingSourceSessionID != params.SourceSessionID ||
			existingTargetAgentServer != params.TargetAgentServer {
			return fmt.Errorf("handoffId is already used by a different conversation handoff")
		}
		// session/new commits the handoff before returning its response. If that
		// response is lost, the client retries prepare with the same id after the
		// conversation has already moved to the target. Treat that as success.
		if existingCommitted == 1 {
			return nil
		}
	} else if !stderrors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("loading existing conversation handoff: %w", err)
	}

	var active int
	err = tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM conversations
WHERE id = ? AND agent_server = ? AND session_id = ?
`, params.ConversationID, params.SourceAgentServer, params.SourceSessionID).Scan(&active)
	if err != nil {
		return fmt.Errorf("checking handoff source: %w", err)
	}
	if active != 1 {
		return fmt.Errorf("conversation is no longer bound to the handoff source session")
	}

	_, err = tx.ExecContext(ctx, `
INSERT INTO conversation_legs(
  handoff_id, conversation_id, ordinal, agent_server, session_id,
  target_agent_server, schema_version, events_json, turns_json, plan_json, created_at, committed
)
VALUES (
  ?, ?,
  (SELECT COALESCE(MAX(ordinal), -1) + 1 FROM conversation_legs WHERE conversation_id = ?),
  ?, ?, ?, 1, ?, ?, ?, ?, 0
)
ON CONFLICT(handoff_id) DO UPDATE SET
  events_json = excluded.events_json,
  turns_json = excluded.turns_json,
  plan_json = excluded.plan_json,
  created_at = excluded.created_at
WHERE conversation_legs.committed = 0
`, params.HandoffID, params.ConversationID, params.ConversationID, params.SourceAgentServer, params.SourceSessionID, params.TargetAgentServer, string(params.Events), string(params.Turns), string(params.Plan), params.CreatedAt)
	if err != nil {
		return fmt.Errorf("preparing conversation handoff: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing prepared conversation handoff: %w", err)
	}
	return nil
}

func (s *Store) BindConversationSessionHandoff(ctx context.Context, conversationID, agentServer, sessionID, cwd, handoffID string) error {
	conversationID = strings.TrimSpace(conversationID)
	agentServer = strings.TrimSpace(agentServer)
	sessionID = strings.TrimSpace(sessionID)
	handoffID = strings.TrimSpace(handoffID)
	if conversationID == "" || agentServer == "" || sessionID == "" || handoffID == "" {
		return fmt.Errorf("conversationID, agentServer, sessionID, and handoffID are required")
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting handoff binding: %w", err)
	}
	defer tx.Rollback()

	var sourceAgentServer, sourceSessionID, targetAgentServer, targetSessionID string
	var committed int
	err = tx.QueryRowContext(ctx, `
SELECT agent_server, session_id, target_agent_server, COALESCE(target_session_id, ''), committed
FROM conversation_legs
WHERE handoff_id = ? AND conversation_id = ?
`, handoffID, conversationID).Scan(
		&sourceAgentServer,
		&sourceSessionID,
		&targetAgentServer,
		&targetSessionID,
		&committed,
	)
	if stderrors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("prepared conversation handoff not found")
	}
	if err != nil {
		return fmt.Errorf("loading prepared conversation handoff: %w", err)
	}
	if targetAgentServer != agentServer {
		return fmt.Errorf("handoff target agent does not match the new session agent")
	}
	if committed == 1 {
		// A lost session/new response can cause the client to create a replacement
		// target session with the same handoff id. Adopt that session atomically so
		// the durable leg, navigation binding, and returned session id stay aligned.
		var activeTarget int
		err = tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM conversations
WHERE id = ? AND agent_server = ? AND session_id = ?
`, conversationID, targetAgentServer, targetSessionID).Scan(&activeTarget)
		if err != nil {
			return fmt.Errorf("checking committed handoff target: %w", err)
		}
		if activeTarget != 1 {
			return fmt.Errorf("conversation changed after the handoff was committed")
		}
		if targetSessionID != sessionID {
			if _, err := tx.ExecContext(ctx, `
UPDATE conversation_legs
SET target_session_id = ?
WHERE handoff_id = ? AND conversation_id = ? AND committed = 1
`, sessionID, handoffID, conversationID); err != nil {
				return fmt.Errorf("rebinding committed conversation handoff: %w", err)
			}
		}
		if err := bindConversationSession(ctx, tx, conversationID, agentServer, sessionID, cwd); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("committing retried handoff session binding: %w", err)
		}
		return nil
	}

	var active int
	err = tx.QueryRowContext(ctx, `
SELECT COUNT(*)
FROM conversations
WHERE id = ? AND agent_server = ? AND session_id = ?
`, conversationID, sourceAgentServer, sourceSessionID).Scan(&active)
	if err != nil {
		return fmt.Errorf("checking active handoff source: %w", err)
	}
	if active != 1 {
		return fmt.Errorf("conversation changed before the handoff could be committed")
	}

	result, err := tx.ExecContext(ctx, `
UPDATE conversation_legs
SET target_session_id = ?, committed = 1
WHERE handoff_id = ? AND conversation_id = ? AND committed = 0
`, sessionID, handoffID, conversationID)
	if err != nil {
		return fmt.Errorf("committing frozen conversation leg: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking committed conversation leg: %w", err)
	}
	if affected != 1 {
		return fmt.Errorf("prepared conversation handoff was already resolved")
	}
	if err := bindConversationSession(ctx, tx, conversationID, agentServer, sessionID, cwd); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("committing handoff session binding: %w", err)
	}
	return nil
}

func (s *Store) ConversationHistory(ctx context.Context, conversationID string) (methods.ACPNavConversationHistory, error) {
	conversationID = strings.TrimSpace(conversationID)
	history := methods.ACPNavConversationHistory{Legs: []methods.ACPNavConversationLeg{}}
	if conversationID == "" {
		return history, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT handoff_id, ordinal, agent_server, session_id, target_agent_server,
       COALESCE(target_session_id, ''), schema_version, events_json, turns_json, plan_json, created_at
FROM conversation_legs
WHERE conversation_id = ? AND committed = 1
ORDER BY ordinal ASC
`, conversationID)
	if err != nil {
		return history, fmt.Errorf("listing conversation history: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var leg methods.ACPNavConversationLeg
		var eventsJSON, turnsJSON, planJSON string
		if err := rows.Scan(
			&leg.HandoffID,
			&leg.Ordinal,
			&leg.AgentServer,
			&leg.SessionID,
			&leg.TargetAgentServer,
			&leg.TargetSessionID,
			&leg.SchemaVersion,
			&eventsJSON,
			&turnsJSON,
			&planJSON,
			&leg.CreatedAt,
		); err != nil {
			return history, fmt.Errorf("scanning conversation history: %w", err)
		}
		leg.Events = json.RawMessage(eventsJSON)
		leg.Turns = json.RawMessage(turnsJSON)
		leg.Plan = json.RawMessage(planJSON)
		history.Legs = append(history.Legs, leg)
	}
	if err := rows.Err(); err != nil {
		return history, fmt.Errorf("listing conversation history: %w", err)
	}
	return history, nil
}

func (s *Store) RestoreConversation(ctx context.Context, c methods.ACPNavConversation) error {
	c.ID = strings.TrimSpace(c.ID)
	c.WorkspacePath = cleanWorkspacePath(c.WorkspacePath)
	c.Cwd = cleanPath(c.Cwd)
	c.AgentServer = strings.TrimSpace(c.AgentServer)
	c.SessionID = strings.TrimSpace(c.SessionID)
	if c.WorkspacePath == "" {
		c.WorkspacePath = c.Cwd
	}
	if c.Cwd == "" {
		c.Cwd = c.WorkspacePath
	}
	c.WorkingDirectories = normalizeWorkingDirectories(c.WorkingDirectories, c.Cwd)
	if c.WorkspacePath == "" || c.AgentServer == "" {
		return fmt.Errorf("workspacePath and agentServer are required")
	}
	pathToRestore := c.WorkspacePath
	if c.WorkspacePath == chatWorkspacePath {
		pathToRestore = c.Cwd
	}
	if pathToRestore != ideWorkspacePath && !pathExists(pathToRestore) {
		return fmt.Errorf("workspace path does not exist: %s", c.WorkspacePath)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting tx: %w", err)
	}
	defer tx.Rollback()

	if err := resolveConversationID(ctx, tx, &c, true); err != nil {
		return err
	}
	now := nowString()
	if c.WorkspacePath != ideWorkspacePath && c.WorkspacePath != chatWorkspacePath {
		originalWorkspacePath := c.WorkspacePath
		project, parent := normalizeProjectForNav(methods.ACPNavUpsertProjectParams{
			Path: c.WorkspacePath,
			Name: filepath.Base(c.WorkspacePath),
		})
		c.WorkspacePath = project.Path
		if c.Cwd == "" || c.Cwd == originalWorkspacePath {
			c.Cwd = c.WorkspacePath
		}
		if parent != nil {
			if err := s.upsertProjectTx(ctx, tx, *parent, now); err != nil {
				return err
			}
		}
		if err := s.upsertProjectTx(ctx, tx, project, now); err != nil {
			return err
		}
	}
	if _, err := s.upsertConversationTx(ctx, tx, c, now); err != nil {
		return err
	}
	// Upserts keep an archived sub-agent archived; restoring is explicit.
	if _, err := tx.ExecContext(ctx, `UPDATE conversations SET archived = 0 WHERE id = ?`, c.ID); err != nil {
		return fmt.Errorf("restoring conversation: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO metadata(key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, restoredKey(c.ID), "1"); err != nil {
		return fmt.Errorf("recording restore marker: %w", err)
	}
	return tx.Commit()
}

// Restore prefers the saved binding even when the caller also supplied an ID.
func resolveConversationID(ctx context.Context, tx *sql.Tx, c *methods.ACPNavConversation, lookupBinding bool) error {
	if lookupBinding && c.SessionID != "" {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT id FROM conversations WHERE workspace_path=? AND agent_server=? AND session_id=?`,
			c.WorkspacePath, c.AgentServer, c.SessionID).Scan(&id)
		if err == nil {
			c.ID = id
		} else if !stderrors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("looking up conversation for session: %w", err)
		}
	}
	if c.ID == "" {
		id, err := newConversationID()
		if err != nil {
			return err
		}
		c.ID = id
	}
	return nil
}

const projectConversationsWhere = `WHERE workspace_path = ?
   OR workspace_path IN (SELECT path FROM projects WHERE parent_path = ?)`

func (s *Store) RemoveProject(ctx context.Context, path string) error {
	path = cleanPath(path)
	if path == "" {
		return fmt.Errorf("project path is required")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting tx: %w", err)
	}
	defer tx.Rollback()

	// BEGIN IMMEDIATE keeps worktree registration from changing the set
	// of conversations between the live-turn check and the delete.
	if err := s.checkProjectConversations(ctx, tx, path); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM conversations `+projectConversationsWhere, path, path); err != nil {
		return fmt.Errorf("deleting conversations for project: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE parent_path = ?`, path); err != nil {
		return fmt.Errorf("deleting workspaces for project: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE path = ?`, path); err != nil {
		return fmt.Errorf("deleting project: %w", err)
	}

	return tx.Commit()
}

func (s *Store) checkProjectConversations(ctx context.Context, tx *sql.Tx, path string) error {
	check := s.conversationIdleCheck.Load()
	if check == nil {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM conversations `+projectConversationsWhere, path, path)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if err := (*check)(id); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Store) RemoveWorktree(ctx context.Context, path string) error {
	return s.removeWorktree(ctx, path, true)
}

// RemoveWorktreeSafely preserves Git failures and never forces removal.
// It is reached only from control automation, so git runs isolated: repo
// hooks and fsmonitor are disabled, the repo-configured filter drivers
// visible inside the worktree are neutralised, and repositories whose config
// sets command-running keys are refused (see isolatedWorktreeEnv).
func (s *Store) RemoveWorktreeSafely(ctx context.Context, path string) error {
	return s.removeWorktree(ctx, path, false)
}

func (s *Store) removeWorktree(ctx context.Context, path string, force bool) error {
	path = cleanPath(path)
	if path == "" {
		return fmt.Errorf("workspace path is required")
	}
	var parent sql.NullString
	if err := s.db.QueryRowContext(ctx, `SELECT parent_path FROM projects WHERE path = ? AND is_worktree = 1`, path).Scan(&parent); err != nil {
		if stderrors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("workspace not found: %s", path)
		}
		return fmt.Errorf("looking up workspace: %w", err)
	}

	if parent.Valid && parent.String != "" {
		parentPath := cleanPath(parent.String)
		var env []string
		if !force {
			var err error
			if env, _, err = s.isolatedWorktreeEnv(ctx, path); err != nil {
				return err
			}
		}
		rl := s.repoLock(parentPath)
		rl.Lock()
		args := []string{"-C", parentPath, "worktree", "remove"}
		if force {
			args = append(args, "--force")
		}
		args = append(args, path)
		output, removeErr := s.runGit(ctx, env, args...)
		rl.Unlock()
		if !force && removeErr != nil {
			return fmt.Errorf("removing workspace: %w: %s", removeErr, strings.TrimSpace(string(output)))
		}
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting tx: %w", err)
	}
	defer tx.Rollback()

	// Conversations with an agent-side session survive worktree removal:
	// archive them under the parent project so they stay reachable from the
	// archive pane after the worktree directory is gone. Session-less drafts
	// have nothing to reopen, so they are deleted with the worktree. Rows
	// whose session already exists under the parent would violate the
	// (workspace_path, agent_server, session_id) unique index, so they are
	// left behind for the DELETE below.
	var archivedRoots []string
	if parent.Valid && cleanPath(parent.String) != "" {
		archivedRoots, err = queryIDs(ctx, tx, `
SELECT id FROM conversations
WHERE workspace_path = ?1 AND session_id != ''
  AND NOT EXISTS (
    SELECT 1 FROM conversations other
    WHERE other.workspace_path = ?2
      AND other.agent_server = conversations.agent_server
      AND other.session_id = conversations.session_id
  )
`, path, cleanPath(parent.String))
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE conversations
SET workspace_path = ?1, active = 0, archived = 1, touched_at = ?2
WHERE workspace_path = ?3 AND session_id != ''
  AND NOT EXISTS (
    SELECT 1 FROM conversations other
    WHERE other.workspace_path = ?1
      AND other.agent_server = conversations.agent_server
      AND other.session_id = conversations.session_id
  )
`, cleanPath(parent.String), nowString(), path); err != nil {
			return fmt.Errorf("archiving workspace conversations: %w", err)
		}
	}
	for _, id := range archivedRoots {
		if err := clearRestoredTx(ctx, tx, id); err != nil {
			return err
		}
	}
	cascaded, _, err := archiveDescendantsTx(ctx, tx, archivedRoots, false)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM conversations WHERE workspace_path = ?`, path); err != nil {
		return fmt.Errorf("deleting workspace conversations: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM projects WHERE path = ?`, path); err != nil {
		return fmt.Errorf("deleting workspace: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.closeArchivedSessions(ctx, cascaded)
	return nil
}

// archiveConversation archives the matching conversations and cascades to
// the sub-agents rendered under them. It returns the ids it archived directly
// and the ids the cascade archived.
func (s *Store) archiveConversation(ctx context.Context, workspacePath, conversationID, agentServer, sessionID string) ([]string, []string, error) {
	workspacePath = cleanWorkspacePath(workspacePath)
	conversationID = strings.TrimSpace(conversationID)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("starting tx: %w", err)
	}
	defer tx.Rollback()

	// Archiving is idempotent: an already-archived conversation succeeds, so
	// racing archive callers (UI cascade vs. helper cascade) never error.
	var roots []string
	archive := func(where string, args ...any) error {
		ids, err := queryIDs(ctx, tx, `SELECT id FROM conversations WHERE `+where, args...)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE conversations SET active = 0, archived = 1, touched_at = ? WHERE `+where, append([]any{nowString()}, args...)...); err != nil {
			return fmt.Errorf("archiving conversation: %w", err)
		}
		for _, id := range ids {
			if err := clearRestoredTx(ctx, tx, id); err != nil {
				return err
			}
		}
		roots = append(roots, ids...)
		return nil
	}
	switch {
	case conversationID != "":
		err = archive(`id = ?`, conversationID)
	default:
		err = archive(`agent_server = ? AND session_id = ? AND (workspace_path = ? OR cwd = ?)`, agentServer, sessionID, workspacePath, workspacePath)
		if err == nil && len(roots) == 0 && sessionID != "" {
			err = archive(`agent_server = ? AND session_id = ?`, agentServer, sessionID)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	cascaded, cascadedIDs, err := archiveDescendantsTx(ctx, tx, roots, false)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	s.closeArchivedSessions(ctx, cascaded)
	return roots, cascadedIDs, nil
}

func (s *Store) RenameConversation(ctx context.Context, conversationID, nickname, title string) error {
	conversationID = strings.TrimSpace(conversationID)
	nickname = strings.TrimSpace(nickname)
	title = strings.TrimSpace(title)
	if conversationID == "" {
		return fmt.Errorf("conversation id is required")
	}
	if nickname == "" {
		return fmt.Errorf("conversation name is required")
	}

	result, err := s.db.ExecContext(ctx, `
UPDATE conversations
SET nickname = ?,
    title = CASE WHEN ? != '' THEN ? ELSE title END,
    touched_at = ?
WHERE id = ?
`, nickname, title, title, nowString(), conversationID)
	if err != nil {
		return fmt.Errorf("renaming conversation: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking conversation rename: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("conversation not found: %s", conversationID)
	}
	return nil
}

func (s *Store) DeleteConversationByID(ctx context.Context, conversationID string) error {
	conversationID = strings.TrimSpace(conversationID)
	if conversationID == "" {
		return nil
	}
	return s.deleteConversations(ctx, "id = ?", conversationID)
}

func (s *Store) DeleteConversationBySession(ctx context.Context, agentServer, sessionID string) error {
	agentServer = strings.TrimSpace(agentServer)
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	return s.deleteConversations(
		ctx,
		"agent_server = ? AND session_id = ?",
		agentServer,
		sessionID,
	)
}

func (s *Store) deleteConversations(ctx context.Context, where string, args ...any) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("starting conversation deletion: %w", err)
	}
	defer tx.Rollback()

	rows, err := tx.QueryContext(ctx, `
SELECT id, workspace_path, cwd
FROM conversations
WHERE `+where, args...)
	if err != nil {
		return fmt.Errorf("listing conversations to delete: %w", err)
	}
	var conversations []conversationToDelete
	for rows.Next() {
		var conversation conversationToDelete
		if err := rows.Scan(&conversation.id, &conversation.workspacePath, &conversation.cwd); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scanning conversation to delete: %w", err)
		}
		conversations = append(conversations, conversation)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("listing conversations to delete: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("closing conversations to delete: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
DELETE FROM conversations
	WHERE `+where, args...); err != nil {
		return fmt.Errorf("deleting conversations: %w", err)
	}

	for _, conversation := range conversations {
		if conversation.workspacePath != chatWorkspacePath {
			continue
		}
		expectedCwd := filepath.Join(cleanPath(userconfig.StateDirectory()), chatStorageDirectoryName, chatStorageName(conversation.id))
		if cleanPath(conversation.cwd) != expectedCwd {
			// Project-less chats may run in the server home or another user directory.
			continue
		}
		state, err := os.OpenRoot(userconfig.StateDirectory())
		if err != nil {
			return fmt.Errorf("opening chat storage: %w", err)
		}
		err = state.RemoveAll(filepath.Join(chatStorageDirectoryName, chatStorageName(conversation.id)))
		state.Close()
		if err != nil {
			return fmt.Errorf("deleting chat working directory %q: %w", expectedCwd, err)
		}
	}

	return tx.Commit()
}

type conversationToDelete struct {
	id            string
	workspacePath string
	cwd           string
}

func (s *Store) listProjects(ctx context.Context) ([]methods.ACPNavProject, error) {
	// Root projects and each parent's worktrees use their persisted
	// display_order (ascending). created_at DESC is a stable tiebreak so freshly
	// inserted rows that briefly share an order still render newest-first.
	rows, err := s.db.QueryContext(ctx, `
SELECT ids.project_id, ids.workspace_id, path, name, nickname, is_worktree, parent_path, collapsed, display_order, created_at, updated_at, setup_script, teardown_script, user_prompt, icon_path, icon_data_url, icon_revision
FROM projects JOIN nav_workspace_ids ids USING(path)
ORDER BY
  is_worktree ASC,
  display_order ASC,
  created_at DESC,
  name COLLATE NOCASE ASC,
  path ASC
`)
	if err != nil {
		return nil, fmt.Errorf("listing projects: %w", err)
	}
	defer rows.Close()

	var projects []methods.ACPNavProject
	for rows.Next() {
		var p methods.ACPNavProject
		var icon methods.ACPNavProjectIcon
		var isWorktree, collapsed int
		var parent sql.NullString
		if err := rows.Scan(
			&p.ProjectID, &p.WorkspaceID,
			&p.Path,
			&p.Name,
			&p.Nickname,
			&isWorktree,
			&parent,
			&collapsed,
			&p.DisplayOrder,
			&p.CreatedAt,
			&p.UpdatedAt,
			&p.SetupScript,
			&p.TeardownScript,
			&p.UserPrompt,
			&icon.Path,
			&icon.DataURL,
			&p.IconRevision,
		); err != nil {
			return nil, fmt.Errorf("scanning project: %w", err)
		}
		p.IsWorktree = isWorktree != 0
		p.Collapsed = collapsed != 0
		if icon.DataURL != "" {
			p.Icon = &icon
		}
		if parent.Valid {
			p.ParentPath = &parent.String
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

func (s *Store) listConversations(ctx context.Context) ([]methods.ACPNavConversation, error) {
	return s.queryConversations(ctx, "")
}

func (s *Store) queryConversations(ctx context.Context, id string) ([]methods.ACPNavConversation, error) {
	query := `
SELECT id, workspace_path, agent_server, COALESCE(session_id, ''), cwd, title, nickname, updated_at, active, archived, working_directories_json, metadata_json, coalesce(m.value,'')
FROM conversations LEFT JOIN metadata m ON m.key='control/conversation/' || conversations.id
`
	var args []any
	if id != "" {
		query += "WHERE id = ?\n"
		args = append(args, id)
	}
	query += `ORDER BY
  CASE WHEN updated_at = '' THEN touched_at ELSE updated_at END DESC,
  touched_at DESC
`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("listing conversations: %w", err)
	}
	defer rows.Close()

	var conversations []methods.ACPNavConversation
	for rows.Next() {
		var c methods.ACPNavConversation
		var active, archived int
		var workingDirectoriesJSON string
		var metadataJSON, controlJSON string
		if err := rows.Scan(
			&c.ID,
			&c.WorkspacePath,
			&c.AgentServer,
			&c.SessionID,
			&c.Cwd,
			&c.Title,
			&c.Nickname,
			&c.UpdatedAt,
			&active,
			&archived,
			&workingDirectoriesJSON,
			&metadataJSON, &controlJSON,
		); err != nil {
			return nil, fmt.Errorf("scanning conversation: %w", err)
		}
		if err := decodeJSONField(workingDirectoriesJSON, &c.WorkingDirectories); err != nil {
			return nil, fmt.Errorf("decoding conversation working directories: %w", err)
		}
		if strings.TrimSpace(metadataJSON) != "" {
			c.Metadata = json.RawMessage(metadataJSON)
		}
		c.WorkingDirectories = normalizeWorkingDirectories(c.WorkingDirectories, c.Cwd)
		var link controlLink
		if controlJSON != "" && json.Unmarshal([]byte(controlJSON), &link) == nil {
			c.ParentID, c.RootID = link.ParentID, link.RootID
		}
		c.Active = active != 0
		c.Archived = archived != 0
		conversations = append(conversations, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return conversations, nil
}

func (s *Store) writeControlState(ctx context.Context, id, raw string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO metadata(key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, "control/"+id, raw)
	return err
}

func (s *Store) deleteControlState(ctx context.Context, id string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM metadata WHERE key=?`, "control/"+id)
	return err
}

func normalizeAgentServers(agentServers methods.ACPAgentServers) (methods.ACPAgentServers, error) {
	normalized := methods.ACPAgentServers{}
	for name, cfg := range agentServers {
		name = normalizeAgentServerName(name)
		cfg.Command = strings.TrimSpace(cfg.Command)
		// Older databases stored Poolside settings without a runtime command.
		if cfg.Command == "" && len(cfg.Binary) == 0 && name != defaultAgentServerName {
			return nil, fmt.Errorf("agent server %q command is required", name)
		}
		normalized[name] = cfg
	}
	return normalized, nil
}

func insertAgentServers(ctx context.Context, tx *sql.Tx, agentServers methods.ACPAgentServers) error {
	now := nowString()
	for name, cfg := range agentServers {
		argsJSON, err := marshalJSONField(cfg.Args, []string{})
		if err != nil {
			return fmt.Errorf("encoding args for agent server %q: %w", name, err)
		}
		envJSON, err := marshalJSONField(cfg.Env, map[string]string{})
		if err != nil {
			return fmt.Errorf("encoding env for agent server %q: %w", name, err)
		}
		binaryJSON, err := marshalJSONField(cfg.Binary, map[string]methods.ACPAgentServerBinaryDistribution{})
		if err != nil {
			return fmt.Errorf("encoding binary config for agent server %q: %w", name, err)
		}
		defaultConfigOptionsJSON, err := marshalJSONField(cfg.DefaultConfigOptions, map[string]string{})
		if err != nil {
			return fmt.Errorf("encoding default config options for agent server %q: %w", name, err)
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO agent_servers(name, command, args_json, env_json, binary_json, default_config_options_json, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`, name, cfg.Command, argsJSON, envJSON, binaryJSON, defaultConfigOptionsJSON, now, now); err != nil {
			return fmt.Errorf("inserting agent server %q: %w", name, err)
		}
	}
	return nil
}

func marshalJSONField[T any](value T, fallback T) (string, error) {
	out, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	if string(out) == "null" {
		out, err = json.Marshal(fallback)
		if err != nil {
			return "", err
		}
	}
	return string(out), nil
}

func decodeJSONField[T any](value string, target *T) error {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return json.Unmarshal([]byte(value), target)
}

func rawJSONOrDefault(value json.RawMessage, fallback string) string {
	if len(value) == 0 || strings.TrimSpace(string(value)) == "" {
		return fallback
	}
	return string(value)
}

func normalizeWorkingDirectories(paths []string, fallback string) []string {
	out := make([]string, 0, len(paths))
	seen := map[string]struct{}{}
	for _, path := range paths {
		path = cleanPath(path)
		if path == "" {
			continue
		}
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		out = append(out, path)
	}
	if len(out) == 0 && fallback != "" {
		out = append(out, fallback)
	}
	return out
}

func normalizeProjectForNav(p methods.ACPNavUpsertProjectParams) (methods.ACPNavUpsertProjectParams, *methods.ACPNavUpsertProjectParams) {
	p.Path = cleanPath(p.Path)
	p.Name = strings.TrimSpace(p.Name)
	if p.Path == "" {
		return p, nil
	}

	if !p.IsWorktree {
		if info, ok := detectLinkedGitWorktreeFromMetadata(p.Path); ok {
			parentPath := info.parentPath
			p.Path = info.worktreePath
			p.Name = filepath.Base(info.worktreePath)
			p.IsWorktree = true
			p.ParentPath = &parentPath
			parent := methods.ACPNavUpsertProjectParams{
				Path: info.parentPath,
				Name: filepath.Base(info.parentPath),
			}
			return p, &parent
		}
	}

	if p.Name == "" {
		p.Name = filepath.Base(p.Path)
	}
	return p, nil
}

type linkedGitWorktreeInfo struct {
	worktreePath string
	parentPath   string
}

func detectLinkedGitWorktreeFromMetadata(path string) (linkedGitWorktreeInfo, bool) {
	current := cleanPath(path)
	for current != "" {
		dotGit := filepath.Join(current, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			if info.IsDir() {
				return linkedGitWorktreeInfo{}, false
			}
			return parseLinkedGitWorktreeFile(current, dotGit)
		}
		if !os.IsNotExist(err) {
			return linkedGitWorktreeInfo{}, false
		}
		parent := filepath.Dir(current)
		if parent == current {
			return linkedGitWorktreeInfo{}, false
		}
		current = parent
	}
	return linkedGitWorktreeInfo{}, false
}

// checkoutBranch reads just the symbolic HEAD for sidebar display. Git status
// remains authoritative for detached HEADs and non-standard repository layouts.
// Never spawn one Git process per project on the navigation path.
func checkoutBranch(path string) string {
	dir := filepath.Join(path, ".git")
	info, err := os.Lstat(dir)
	if err != nil {
		return ""
	}
	if !info.IsDir() {
		dir = linkedGitDir(path, dir)
		if dir == "" {
			return ""
		}
	}
	head := readGitMetadataLine(filepath.Join(dir, "HEAD"))
	branch, ok := strings.CutPrefix(head, "ref: refs/heads/")
	if !ok {
		return ""
	}
	return branch
}

// Only read small, regular files on the navigation path. Both gitfiles
// and symbolic HEADs are single-line records.
func readGitMetadataLine(path string) string {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return strings.TrimSpace(line)
}

func linkedGitDir(worktreePath, dotGitPath string) string {
	dir, ok := strings.CutPrefix(readGitMetadataLine(dotGitPath), "gitdir: ")
	dir = strings.TrimSpace(dir)
	if !ok || dir == "" {
		return ""
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(worktreePath, dir)
	}
	return cleanPath(dir)
}

func parseLinkedGitWorktreeFile(worktreePath, dotGitPath string) (linkedGitWorktreeInfo, bool) {
	gitDir := linkedGitDir(worktreePath, dotGitPath)
	if filepath.Base(filepath.Dir(gitDir)) != "worktrees" {
		return linkedGitWorktreeInfo{}, false
	}
	fallbackParentPath := parentPathFromWorktreeGitDir(gitDir)

	commonDirContent, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		if fallbackParentPath == "" {
			return linkedGitWorktreeInfo{}, false
		}
		worktreePath = cleanPath(worktreePath)
		if worktreePath == "" || fallbackParentPath == worktreePath {
			return linkedGitWorktreeInfo{}, false
		}
		return linkedGitWorktreeInfo{worktreePath: worktreePath, parentPath: fallbackParentPath}, true
	}
	commonDir := strings.TrimSpace(string(commonDirContent))
	if commonDir == "" {
		return linkedGitWorktreeInfo{}, false
	}
	if !filepath.IsAbs(commonDir) {
		commonDir = filepath.Join(gitDir, commonDir)
	}
	commonDir = cleanPath(commonDir)
	if filepath.Base(commonDir) != ".git" {
		return linkedGitWorktreeInfo{}, false
	}

	parentPath := cleanPath(filepath.Dir(commonDir))
	worktreePath = cleanPath(worktreePath)
	if parentPath == "" || worktreePath == "" || parentPath == worktreePath {
		return linkedGitWorktreeInfo{}, false
	}
	return linkedGitWorktreeInfo{worktreePath: worktreePath, parentPath: parentPath}, true
}

func parentPathFromWorktreeGitDir(gitDir string) string {
	commonGitDir := cleanPath(filepath.Dir(filepath.Dir(gitDir)))
	if filepath.Base(commonGitDir) != ".git" {
		return ""
	}
	return cleanPath(filepath.Dir(commonGitDir))
}

func normalizeAgentServerName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "default" {
		return defaultAgentServerName
	}
	return name
}

func cleanPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if evaluated, err := filepath.EvalSymlinks(path); err == nil {
		path = evaluated
	}
	return filepath.Clean(path)
}

func cleanWorkspacePath(path string) string {
	path = strings.TrimSpace(path)
	if path == ideWorkspacePath || path == chatWorkspacePath {
		return path
	}
	return cleanPath(path)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func nowString() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func newConversationID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generating conversation id: %w", err)
	}
	return "conv_" + hex.EncodeToString(b[:]), nil
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
