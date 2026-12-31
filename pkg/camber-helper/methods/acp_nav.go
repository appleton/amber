package methods

import (
	"encoding/json"
	"strings"
)

const acpNavMethodPrefix = "camber/acpNav/"

const (
	ACPNavListMethod                    = acpNavMethodPrefix + "list"
	ACPNavCreateChatMethod              = acpNavMethodPrefix + "createChat"
	ACPNavUpsertProjectMethod           = acpNavMethodPrefix + "upsertProject"
	ACPNavRenameProjectMethod           = acpNavMethodPrefix + "renameProject"
	ACPNavSetProjectCollapsedMethod     = acpNavMethodPrefix + "setProjectCollapsed"
	ACPNavReorderProjectsMethod         = acpNavMethodPrefix + "reorderProjects"
	ACPNavReorderWorktreesMethod        = acpNavMethodPrefix + "reorderWorktrees"
	ACPNavGetProjectSettingsMethod      = acpNavMethodPrefix + "getProjectSettings"
	ACPNavSetProjectSettingsMethod      = acpNavMethodPrefix + "setProjectSettings"
	ACPNavListProjectIconsMethod        = acpNavMethodPrefix + "listProjectIcons"
	ACPNavSetProjectIconMethod          = acpNavMethodPrefix + "setProjectIcon"
	ACPNavPrepareWorktreeMethod         = acpNavMethodPrefix + "prepareWorktree"
	ACPNavReleasePreparedWorktreeMethod = acpNavMethodPrefix + "releasePreparedWorktree"
	ACPNavCreateWorktreeMethod          = acpNavMethodPrefix + "createWorktree"
	ACPNavRemoveProjectMethod           = acpNavMethodPrefix + "removeProject"
	ACPNavRemoveWorktreeMethod          = acpNavMethodPrefix + "removeWorktree"
	ACPNavUpsertConversationMethod      = acpNavMethodPrefix + "upsertConversation"
	ACPNavGetConversationHistoryMethod  = acpNavMethodPrefix + "getConversationHistory"
	ACPNavListAgentServersMethod        = acpNavMethodPrefix + "listAgentServers"
	ACPNavCheckAgentRuntimesMethod      = acpNavMethodPrefix + "checkAgentRuntimes"
	ACPNavCheckNativeProvidersMethod    = acpNavMethodPrefix + "checkNativeProviders"
	ACPNavInstallNativeProviderMethod   = acpNavMethodPrefix + "installNativeProvider"
	ACPNavInstallAgentServerMethod      = acpNavMethodPrefix + "installAgentServer"
	ACPNavSetAgentServersMethod         = acpNavMethodPrefix + "setAgentServers"
	ACPNavGetConfigCacheMethod          = acpNavMethodPrefix + "getConfigCache"
	ACPNavGetFileOpenerMethod           = acpNavMethodPrefix + "getFileOpener"
	ACPNavSetFileOpenerMethod           = acpNavMethodPrefix + "setFileOpener"
	ACPNavGetKeybindingsMethod          = acpNavMethodPrefix + "getKeybindings"
	ACPNavSetKeybindingsMethod          = acpNavMethodPrefix + "setKeybindings"
	ACPNavGetGithubColorModeMethod      = acpNavMethodPrefix + "getGithubColorMode"
	ACPNavSetGithubColorModeMethod      = acpNavMethodPrefix + "setGithubColorMode"
	ACPNavGetWorktreeBranchPrefixMethod = acpNavMethodPrefix + "getWorktreeBranchPrefix"
	ACPNavSetWorktreeBranchPrefixMethod = acpNavMethodPrefix + "setWorktreeBranchPrefix"
	ACPNavDidChangeMethod               = acpNavMethodPrefix + "didChange"
)

type ACPNavProject struct {
	ProjectID      string             `json:"projectId,omitempty"`
	WorkspaceID    string             `json:"workspaceId,omitempty"`
	Path           string             `json:"path"`
	Name           string             `json:"name"`
	Branch         string             `json:"branch,omitempty"`
	Nickname       string             `json:"nickname,omitempty"`
	IsWorktree     bool               `json:"isWorktree"`
	ParentPath     *string            `json:"parentPath,omitempty"`
	Collapsed      bool               `json:"collapsed"`
	DisplayOrder   int                `json:"displayOrder"`
	CreatedAt      string             `json:"createdAt"`
	UpdatedAt      string             `json:"updatedAt"`
	SetupScript    string             `json:"setupScript,omitempty"`
	TeardownScript string             `json:"teardownScript,omitempty"`
	UserPrompt     string             `json:"userPrompt,omitempty"`
	Icon           *ACPNavProjectIcon `json:"icon,omitempty"`
	IconRevision   int64              `json:"iconRevision,omitempty"`
}

type ACPNavProjectIcon struct {
	Path    string `json:"path"`
	DataURL string `json:"dataUrl"`
}

type ACPNavListProjectIconsParams struct {
	Path string `json:"path"`
}

type ACPNavProjectIconsState struct {
	Icons []ACPNavProjectIcon `json:"icons,omitempty"`
}

type ACPNavSetProjectIconParams struct {
	Path     string  `json:"path"`
	IconPath string  `json:"iconPath"`           // Project-relative path or uploaded filename. Empty restores the folder icon.
	IconData *string `json:"iconData,omitempty"` // Base64 data when importing from the desktop picker.
}

type ACPNavProjectIconState struct {
	Icon         *ACPNavProjectIcon `json:"icon,omitempty"`
	IconRevision int64              `json:"iconRevision"`
}

type ACPNavConversation struct {
	ID                 string                        `json:"id"`
	WorkspacePath      string                        `json:"workspacePath"`
	AgentServer        string                        `json:"agentServer"`
	SessionID          string                        `json:"sessionId,omitempty"`
	Cwd                string                        `json:"cwd"`
	Title              string                        `json:"title,omitempty"`
	Nickname           string                        `json:"nickname,omitempty"`
	UpdatedAt          string                        `json:"updatedAt,omitempty"`
	LastTurnEndedAt    string                        `json:"lastTurnEndedAt,omitempty"`
	Active             bool                          `json:"active"`
	Archived           bool                          `json:"archived"`
	WorkingDirectories []string                      `json:"workingDirectories"`
	Metadata           json.RawMessage               `json:"metadata,omitempty"`
	LiveStatus         *ACPNavConversationLiveStatus `json:"liveStatus,omitempty"`
	// ParentID and RootID are set for conversations spawned as children through
	// the control CLI. They are read from control state, not stored by clients.
	ParentID string `json:"parentId,omitempty"`
	RootID   string `json:"rootId,omitempty"`
}

type ACPNavState struct {
	Projects      []ACPNavProject      `json:"projects"`
	Conversations []ACPNavConversation `json:"conversations"`
}

type ACPNavConversationLiveStatus struct {
	Working        bool `json:"working"`
	WaitingForUser bool `json:"waitingForUser"`
	Unread         bool `json:"unread"`
}

type ACPAgentServerConfig struct {
	// Set by migration only when both provider entries used the same profile.
	NativePreviewAlias   bool                                        `json:"native_preview_alias,omitempty"`
	Type                 string                                      `json:"type,omitempty"`
	Command              string                                      `json:"command,omitempty"`
	Args                 []string                                    `json:"args,omitempty"`
	Env                  map[string]string                           `json:"env,omitempty"`
	Binary               map[string]ACPAgentServerBinaryDistribution `json:"binary,omitempty"`
	DefaultConfigOptions map[string]string                           `json:"default_config_options,omitempty"`
	// PinnedConfigOptions lists config option ids whose default value in
	// DefaultConfigOptions was explicitly pinned by the user. Clients skip
	// automatic default updates (such as last-used tracking) for pinned ids.
	PinnedConfigOptions []string `json:"pinned_config_options,omitempty"`
}

type ACPAgentServerBinaryDistribution struct {
	Archive string            `json:"archive"`
	SHA256  string            `json:"sha256,omitempty"`
	Cmd     string            `json:"cmd"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

type ACPAgentServers map[string]ACPAgentServerConfig

// ConfigKey resolves only an explicitly merged preview profile. Keep the
// conversation's original key for process, session and transcript identity.
func (servers ACPAgentServers) ConfigKey(name string) string {
	if _, exists := servers[name]; !exists && (name == "claude-native" || name == "codex-native") {
		provider := strings.TrimSuffix(name, "-native")
		key := provider + "-acp"
		if cfg := servers[key]; cfg.Type == "native" && cfg.Command == provider && cfg.NativePreviewAlias {
			return key
		}
	}
	return name
}

type ACPNavAgentServersState struct {
	AgentServers       ACPAgentServers `json:"agentServers"`
	DefaultAgentServer string          `json:"defaultAgentServer,omitempty"`
	// DefaultAgentServerPinned reports whether the default agent server choice
	// itself was explicitly pinned by the user, so clients skip automatic
	// default updates (such as last-used tracking) for the choice.
	DefaultAgentServerPinned bool `json:"default_agent_server_pinned,omitempty"`
}

type ACPNavConfigCacheEntry struct {
	AgentServer       string          `json:"agentServer"`
	ConfigOptions     json.RawMessage `json:"configOptions"`
	Modes             json.RawMessage `json:"modes"`
	AvailableCommands json.RawMessage `json:"availableCommands"`
	// PromptCapabilities is the agent's initialize-time promptCapabilities
	// (image / embeddedContext / audio). Cached so the client knows what kinds
	// of content a prompt may carry without re-connecting to the agent.
	PromptCapabilities json.RawMessage `json:"promptCapabilities,omitempty"`
	// AgentInfo is the agent's initialize-time implementation info. Cached so
	// the client can show the installed agent version without re-connecting.
	AgentInfo json.RawMessage `json:"agentInfo,omitempty"`
	CachedAt  string          `json:"cachedAt"`
}

type ACPNavConfigCacheState struct {
	Entry *ACPNavConfigCacheEntry `json:"entry,omitempty"`
}

type ACPNavListParams struct{}

type ACPNavCreateChatParams struct {
	SessionID string `json:"sessionId"`
}

type ACPNavCreateChatOutput struct {
	Path string `json:"path"`
}

type ACPNavUpsertProjectParams struct {
	Path       string  `json:"path"`
	Name       string  `json:"name"`
	IsWorktree bool    `json:"isWorktree"`
	ParentPath *string `json:"parentPath,omitempty"`
}

type ACPNavSetProjectCollapsedParams struct {
	Path      string `json:"path"`
	Collapsed bool   `json:"collapsed"`
}

type ACPNavRenameProjectParams struct {
	BranchPrefix *string `json:"branchPrefix,omitempty"`
	Path         string  `json:"path"`
	Name         string  `json:"name"`
}

type ACPNavReorderProjectsParams struct {
	Paths []string `json:"paths"`
}

type ACPNavReorderWorktreesParams struct {
	ParentPath string   `json:"parentPath"`
	Paths      []string `json:"paths"`
}

type ACPNavProjectSettings struct {
	Path           string `json:"path"`
	SetupScript    string `json:"setupScript"`
	TeardownScript string `json:"teardownScript"`
	UserPrompt     string `json:"userPrompt"`
}

type ACPNavGetProjectSettingsParams struct {
	Path string `json:"path"`
}

type ACPNavProjectSettingsState struct {
	Settings ACPNavProjectSettings `json:"settings"`
}

type ACPNavSetProjectSettingsParams struct {
	Path           string `json:"path"`
	SetupScript    string `json:"setupScript"`
	TeardownScript string `json:"teardownScript"`
	UserPrompt     string `json:"userPrompt"`
}

type ACPNavCreateWorktreeParams struct {
	BranchPrefix *string `json:"branchPrefix,omitempty"`
	ProjectPath  string  `json:"projectPath"`
	WorktreeName string  `json:"worktreeName"`
}

type ACPNavPrepareWorktreeParams struct {
	BranchPrefix *string `json:"branchPrefix,omitempty"`
	ProjectPath  string  `json:"projectPath"`
}

type ACPNavReleasePreparedWorktreeParams struct {
	Path string `json:"path"`
}

type ACPNavReleasePreparedWorktreeOutput struct{}

type ACPNavRemoveProjectParams struct {
	Path string `json:"path"`
}

type ACPNavRemoveWorktreeParams struct {
	Path string `json:"path"`
}

type ACPNavRenameConversationParams struct {
	ConversationID string `json:"conversationId"`
	Nickname       string `json:"nickname"`
	Title          string `json:"title,omitempty"`
}

type ACPNavUpsertConversationParams struct {
	Conversation ACPNavConversation `json:"conversation"`
}

type ACPNavConversationLeg struct {
	HandoffID         string          `json:"handoffId"`
	Ordinal           int             `json:"ordinal"`
	AgentServer       string          `json:"agentServer"`
	SessionID         string          `json:"sessionId"`
	TargetAgentServer string          `json:"targetAgentServer"`
	TargetSessionID   string          `json:"targetSessionId"`
	SchemaVersion     int             `json:"schemaVersion"`
	Events            json.RawMessage `json:"events"`
	Turns             json.RawMessage `json:"turns"`
	Plan              json.RawMessage `json:"plan"`
	CreatedAt         string          `json:"createdAt"`
}

type ACPNavPrepareConversationHandoffParams struct {
	HandoffID         string          `json:"handoffId"`
	ConversationID    string          `json:"conversationId"`
	SourceAgentServer string          `json:"sourceAgentServer"`
	SourceSessionID   string          `json:"sourceSessionId"`
	TargetAgentServer string          `json:"targetAgentServer"`
	Events            json.RawMessage `json:"events"`
	Turns             json.RawMessage `json:"turns"`
	Plan              json.RawMessage `json:"plan"`
	CreatedAt         string          `json:"createdAt"`
}

type ACPNavGetConversationHistoryParams struct {
	ConversationID string `json:"conversationId"`
}

type ACPNavConversationHistory struct {
	Legs []ACPNavConversationLeg `json:"legs"`
}

type ACPNavConversationHandoffOutput struct{}

type ACPNavRestoreConversationParams struct {
	Conversation ACPNavConversation `json:"conversation"`
}

type ACPNavArchiveConversationParams struct {
	WorkspacePath  string `json:"workspacePath"`
	ConversationID string `json:"conversationId,omitempty"`
	AgentServer    string `json:"agentServer"`
	SessionID      string `json:"sessionId,omitempty"`
}

type ACPNavDeleteConversationParams struct {
	ConversationID string `json:"conversationId,omitempty"`
	AgentServer    string `json:"agentServer,omitempty"`
	SessionID      string `json:"sessionId,omitempty"`
}

type ACPNavListAgentServersParams struct{}

type ACPNavCheckAgentRuntimesParams struct{}

// ACPNavAgentRuntimesState reports whether the runtimes registry agent
// distributions launch through are available on this machine, so the
// marketplace can warn before an install instead of failing on first launch.
type ACPNavAgentRuntimesState struct {
	NPX ACPNavAgentRuntimeStatus `json:"npx"`
}

type ACPNavAgentRuntimeStatus struct {
	Available bool `json:"available"`
	// Path is the resolved executable path when available.
	Path string `json:"path,omitempty"`
}

type ACPNavCheckNativeProvidersParams struct{}

type NativeProviderOffer struct {
	Provider       string `json:"provider"`
	AgentServer    string `json:"agentServer"`
	Action         string `json:"action"`
	CurrentVersion string `json:"currentVersion"`
	Version        string `json:"version"`
}

type ACPNavNativeProvidersState struct {
	Offers []NativeProviderOffer `json:"offers"`
}

type ACPNavInstallAgentServerParams struct {
	AgentServer string               `json:"agentServer"`
	Config      ACPAgentServerConfig `json:"config"`
}

type ACPNavInstallAgentServerOutput struct {
	Installed bool `json:"installed"`
}

type ACPNavSetAgentServersParams struct {
	AgentServers       ACPAgentServers `json:"agentServers"`
	DefaultAgentServer *string         `json:"defaultAgentServer,omitempty"`
	// DefaultAgentServerPinned pins or unpins the default agent server choice.
	// Like DefaultAgentServer, it is only written when present: a set that
	// omits it preserves the stored pinned flag.
	DefaultAgentServerPinned *bool `json:"default_agent_server_pinned,omitempty"`
}

type ACPNavGetConfigCacheParams struct {
	AgentServer string `json:"agentServer"`
}

type ACPNavUpsertConfigCacheParams struct {
	AgentServer        string          `json:"agentServer"`
	ConfigOptions      json.RawMessage `json:"configOptions"`
	Modes              json.RawMessage `json:"modes"`
	AvailableCommands  json.RawMessage `json:"availableCommands"`
	PromptCapabilities json.RawMessage `json:"promptCapabilities,omitempty"`
	AgentInfo          json.RawMessage `json:"agentInfo,omitempty"`
}

type ACPNavGetFileOpenerParams struct{}

type ACPNavSetFileOpenerParams struct {
	FileOpener string `json:"fileOpener"`
}

// ACPNavFileOpenerState carries the user's preferred desktop file opener (the
// app used to open files and projects). An empty FileOpener means no explicit
// choice has been made and the client should fall back to its platform default.
type ACPNavFileOpenerState struct {
	FileOpener string `json:"fileOpener"`
}

type ACPNavGetGithubColorModeParams struct{}

type ACPNavSetGithubColorModeParams struct {
	ColorMode string `json:"colorMode"`
}

// ACPNavGithubColorModeState carries the user's worktree status color mode
// ("checks" or "review"). An empty ColorMode means no explicit choice has been
// made and the client should fall back to its default.
type ACPNavGithubColorModeState struct {
	ColorMode string `json:"colorMode"`
}

type ACPNavGetWorktreeBranchPrefixParams struct{}

type ACPNavSetWorktreeBranchPrefixParams struct {
	Prefix string `json:"prefix"`
}

// ACPNavWorktreeBranchPrefixState carries the prefix for branches created for
// new worktrees (and followed when a worktree is renamed). It defaults to
// "amber/"; an empty Prefix means the user chose no prefix.
type ACPNavWorktreeBranchPrefixState struct {
	Prefix string `json:"prefix"`
}

type ACPNavGetKeybindingsParams struct{}

type ACPNavSetKeybindingsParams struct {
	Keybindings ACPNavKeybindings `json:"keybindings"`
}

// ACPNavKeybindings maps a command id to the user's chord override. A nil value
// (JSON null) means the command is explicitly unbound; an absent key means no
// override (the client falls back to its registry default).
type ACPNavKeybindings map[string]*string

// ACPNavKeybindingsState carries the user's desktop keyboard-shortcut overrides.
// An empty map means no overrides have been persisted.
type ACPNavKeybindingsState struct {
	Keybindings ACPNavKeybindings `json:"keybindings"`
}

type ACPNavDidChangeParams struct {
	State ACPNavState `json:"state"`
}

func (p ACPNavDidChangeParams) MethodName() string {
	return ACPNavDidChangeMethod
}

const ACPNavVerifyWorkspaceImportMethod = acpNavMethodPrefix + "verifyWorkspaceImport"

type ACPNavVerifyWorkspaceImportParams struct {
	RequestID     string `json:"requestId"`
	WorkspaceID   string `json:"workspaceId"`
	WorkspacePath string `json:"workspacePath"`
}

type ACPNavVerifyWorkspaceImportOutput struct {
	Valid bool `json:"valid"`
}

const ACPNavWorkspaceRevisionMethod = acpNavMethodPrefix + "workspaceRevision"

type ACPNavWorkspaceRevisionParams struct {
	WorkspaceID string `json:"workspaceId"`
}
type ACPNavWorkspaceRevisionOutput struct {
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit"`
}

const ACPNavWorkspaceBundleBaseMethod = acpNavMethodPrefix + "workspaceBundleBase"

type ACPNavWorkspaceBundleBaseParams struct {
	ProjectID string `json:"projectId"`
}
type ACPNavWorkspaceBundleBaseOutput struct {
	MaxChunkBytes int    `json:"maxChunkBytes,omitempty"`
	Commit        string `json:"commit,omitempty"`
}

const ACPNavExportWorkspaceMethod = acpNavMethodPrefix + "exportWorkspace"

type ACPNavExportWorkspaceParams struct {
	RequestID      string `json:"requestId"`
	WorkspaceID    string `json:"workspaceId"`
	BaseCommit     string `json:"baseCommit,omitempty"`
	ExpectedCommit string `json:"expectedCommit,omitempty"`
}
type ACPNavExportWorkspaceOutput struct {
	MaxChunkBytes int    `json:"maxChunkBytes,omitempty"`
	ProjectID     string `json:"projectId"`
	Commit        string `json:"commit"`
	ProjectName   string `json:"projectName"`
	Size          int64  `json:"size"`
}

const ACPNavReadWorkspaceBundleMethod = acpNavMethodPrefix + "readWorkspaceBundle"

type ACPNavReadWorkspaceBundleParams struct {
	MaxBytes  int    `json:"maxBytes,omitempty"`
	RequestID string `json:"requestId"`
	Offset    int64  `json:"offset"`
}
type ACPNavReadWorkspaceBundleOutput struct {
	Data string `json:"data"`
}

const ACPNavWriteWorkspaceBundleMethod = acpNavMethodPrefix + "writeWorkspaceBundle"

type ACPNavWriteWorkspaceBundleParams struct {
	RequestID string `json:"requestId"`
	Offset    int64  `json:"offset"`
	Data      string `json:"data"`
}
type ACPNavWriteWorkspaceBundleOutput struct {
	NextOffset int64 `json:"nextOffset"`
}

const ACPNavImportWorkspaceMethod = acpNavMethodPrefix + "importWorkspace"

type ACPNavImportWorkspaceParams struct {
	BranchPrefix *string `json:"branchPrefix,omitempty"`
	CheckoutPath string  `json:"checkoutPath,omitempty"`
	RequestID    string  `json:"requestId"`
	ProjectID    string  `json:"projectId"`
	Commit       string  `json:"commit"`
	ProjectName  string  `json:"projectName"`
	Size         int64   `json:"size"`
}

const ACPNavReleaseWorkspaceBundleMethod = acpNavMethodPrefix + "releaseWorkspaceBundle"

type ACPNavReleaseWorkspaceBundleParams struct {
	RequestID string `json:"requestId"`
}
type ACPNavReleaseWorkspaceBundleOutput struct {
}

const ACPNavPrepareGitSourceMethod = acpNavMethodPrefix + "prepareGitSource"
const ACPNavPrepareGitDestinationMethod = acpNavMethodPrefix + "prepareGitDestination"

type ACPNavPrepareGitSourceParams struct {
	RequestID      string `json:"requestId"`
	WorkspaceID    string `json:"workspaceId"`
	ExpectedCommit string `json:"expectedCommit,omitempty"`
}

type ACPNavPrepareGitSourceOutput struct {
	StreamToken string `json:"streamToken"`
	LocalPort   int    `json:"localPort"`
	ProjectID   string `json:"projectId"`
	ProjectName string `json:"projectName"`
	Commit      string `json:"commit"`
}

type ACPNavPrepareGitDestinationParams struct {
	RequireExisting bool    `json:"requireExisting,omitempty"`
	BranchPrefix    *string `json:"branchPrefix,omitempty"`
	ReportProgress  bool    `json:"reportProgress,omitempty"`
	CheckoutPath    string  `json:"checkoutPath,omitempty"`
	RequestID       string  `json:"requestId"`
	ProjectID       string  `json:"projectId"`
	ProjectName     string  `json:"projectName"`
	Commit          string  `json:"commit"`
}

type ACPNavPrepareGitDestinationOutput struct {
	SupportsRequireExisting bool   `json:"supportsRequireExisting"`
	SupportsCheckoutPath    bool   `json:"supportsCheckoutPath"`
	StreamToken             string `json:"streamToken"`
	LocalPort               int    `json:"localPort"`
}
