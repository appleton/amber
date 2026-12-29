package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/hashicorp/golang-lru/v2/expirable"
	pkgerrors "github.com/pkg/errors"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	protocol3 "github.com/appleton/amber/pkg/amber-helper/gopls/pkg/protocol"

	"github.com/appleton/amber/pkg/amber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	cache2 "github.com/appleton/amber/pkg/amber-helper/internal/gopls/pkg/cache"
	file2 "github.com/appleton/amber/pkg/amber-helper/internal/gopls/pkg/file"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpnav"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpproxy"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/appcontrol"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/approvals"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/control"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/filesearch"
	"github.com/appleton/amber/pkg/common/identity"
	acpsdk "github.com/coder/acp-go-sdk"

	githandler "github.com/appleton/amber/pkg/amber-helper/internal/handler/git"
	githubhandler "github.com/appleton/amber/pkg/amber-helper/internal/handler/github"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/mcpservers"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/remoteaccess"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/remoteterminal"
	secretshandler "github.com/appleton/amber/pkg/amber-helper/internal/handler/secrets"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/voiceinput"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/workspacefiles"
	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/workspace/ignore"
)

// AmberHandler embeds the regular protocol.Handler but overrides the Handle method to allow us
// to pass our own custom messages
//
// N.B. please put new sets of handlers in their own packages, e.g. a new handler/$foo package (see git and acpnav for implementation).
// Via embedding you can avoid needing to write wrapper methods.
type AmberHandler struct {
	protocol.Handler

	// protects mutable fields below.
	mx sync.Mutex

	// in-flight requests, or pending requests, mapped by JSONRPC requestID (nothing to do with amber request IDs)
	requestCancelByID map[string]cancelState

	// handlers for JSONRPC extension methods, by method name
	extensionHandlers map[string]MethodHandler

	// methods that are safe to run concurrently
	concurrentMethods map[string]struct{}
	// methods that should not inherit the default request deadline
	noDeadlineMethods map[string]struct{}

	// huma - used for validation and doc generation only. Request handling goes via the LSP/JSONRPC server.
	huma                huma.API
	schemaMu            sync.Mutex
	schemaRegistrations []func(huma.API)
	cachedFS            overlayFs

	docLocks map[string]*sync.Mutex

	// set after init
	config           *Config
	workspaceFolders []protocol.WorkspaceFolder

	pprofStarted sync.Once

	// A cache based on workspace directory paths to cache the checkers for paths
	// in the same directories. Entries expire after 15 mins to keep ingore config
	// up-to-date.
	ignoredCheckerCache *expirable.LRU[string, ignore.CheckIgnoredFunc]

	// fan-out of helper->client traffic to remote access clients
	remoteHub            *remoteaccess.Hub
	remoteAccess         *remoteaccess.Server
	remoteAccessDataHome string
	serveOptions         *ServeOptions
	daemonKeychainHint   string
	daemon               bool
	tcpTransport         bool

	desktopOwned atomic.Pointer[desktopConversations]
	// helper-side PTYs for remote (mobile) clients
	remoteTerminals *remoteterminal.Manager

	// endpoints
	controlHandler             *control.Service
	appControlHandler          *appcontrol.Service
	appAgentServers            *appcontrol.AgentServers
	acpProxyHandler            *acpproxy.Handler
	acpNavHandler              *acpnav.Server
	fileSearchHandler          *filesearch.Server
	voiceInputHandler          *voiceinput.Server
	secretsHandler             *secretshandler.Server
	githubHandler              *githubhandler.Server
	gitHandler                 *githandler.Server
	mcpServersHandler          *mcpservers.Server
	clientSupportsWatchedFiles bool

	legacyPrimary    atomic.Bool
	receivedShutdown atomic.Bool
	// cleanupFns only for things that wouldn't be safely cleaned up
	// by normal process exit (os will already free memory, close open file
	// handles etc).
	cleanupFns []func() error
}

type MethodHandler func(ctx context.Context, lspReq *glsp.Context) (any, error)

type overlayFs interface {
	StatFile(ctx context.Context, uri protocol3.DocumentURI) (os.FileInfo, error)
	ReadFile(ctx context.Context, uri protocol3.DocumentURI) (file2.Handle, error)
	ApplyModifications(ctx context.Context, changes []file2.Modification) error
}

// SetTCPTransport is called before listening. The private native window
// bridge is available only on the desktop's framed stdio connection.
func (h *AmberHandler) SetTCPTransport() { h.tcpTransport = true }

func New() *AmberHandler {
	return NewWithOptions(nil)
}

// NewWithOptions constructs the handler without starting a standalone listener.
// Passing nil selects ordinary desktop remote-access setup.
func NewWithOptions(options *ServeOptions) *AmberHandler {
	handler := newHandlerBaseState()
	if options != nil && options.Daemon {
		handler.daemon = true
		handler.remoteTerminals.ConfigureDaemon(options.TerminalXDG, options.TerminalShell)
	} else {
		handler.serveOptions = options
	}

	// Note: potentially we could switch over to golsp's LSP handler, and drop glsp. glsp was
	// used before we vendored the golsp code
	handler.Handler = protocol.Handler{
		Initialize:    handler.initialize,
		Initialized:   handler.initialized,
		Shutdown:      handler.shutdown,
		Exit:          handler.exit,
		SetTrace:      setTrace,
		LogTrace:      logTrace,
		CancelRequest: handler.cancelRequest,

		// n.b., generally we use registerLSPMethod
		// as generally it's better to use gopls's protocol types (they
		// handle VSCode's weird encoding. glsp's protocol package doesn't)
	}

	// these are standard methods, but the gopls types handle VSCode's unusual
	// escaping of DocumentURIs, so it makes sense to register them here.
	registerLSPMethod(handler, JSONRPCOperation{
		Method: "textDocument/didOpen",
	}, handler.TextDocumentDidOpen)

	registerLSPMethod(handler, JSONRPCOperation{
		Method: "textDocument/didChange",
	}, handler.TextDocumentDidChange)

	registerLSPMethod(handler, JSONRPCOperation{
		Method: "textDocument/didClose",
	}, handler.TextDocumentDidClose)

	registerLSPMethod(handler, JSONRPCOperation{
		Method: "workspace/didChangeWorkspaceFolders",
	}, handler.WorkspaceDidChangeWorkspaceFolders)

	registerLSPMethod(handler, JSONRPCOperation{
		Method: "workspace/didChangeWatchedFiles",
	}, handler.WorkspaceDidChangeWatchedFiles)

	registerLSPMethod(handler, JSONRPCOperation{
		Method: "workspace/willDeleteFiles",
	}, handler.WorkspaceWillDeleteFiles)

	registerLSPMethod(handler, JSONRPCOperation{
		Method: "workspace/didDeleteFiles",
	}, handler.WorkspaceDidDeleteFiles)

	registerLSPMethod(handler, JSONRPCOperation{
		Method: "workspace/didCreateFiles",
	}, handler.WorkspaceDidCreateFiles)

	registerLSPMethod(handler, JSONRPCOperation{
		Method: "workspace/didRenameFiles",
	}, handler.WorkspaceDidRenameFiles)

	// amber methods
	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.RuntimeFilesParams{}.MethodName(),
		Description: methods.RuntimeFilesParams{}.Description(),
	}, handler.runtimeFiles)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.SearchFilesParams{}.MethodName(),
		Description: methods.SearchFilesParams{}.Description(),
	}, handler.fileSearchHandler.Search)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      "amber/hello",
		Description: "simple ping/pong endpoint for verification",
	}, handler.helloHandler)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      "amber/listSkills",
		Description: "list all installed skills from workspace and user directories",
	}, handler.listSkillsHandler)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.InitiateMCPOAuthParams{}.MethodName(),
		Description: "Initiate OAuth flow for MCP server authentication",
	}, handler.InitiateMCPOAuth)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPOAuthCallbackParams{}.MethodName(),
		Description: "Complete a pending MCP OAuth flow with a deep-link redirect callback URL",
	}, handler.MCPOAuthCallback)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.DeleteMCPSecretsParams{}.MethodName(),
		Description: "Delete secrets for an MCP server",
	}, handler.DeleteMCPSecrets)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.AbortParams{}.MethodName(),
		Description: "aborts a long-running operation",
	}, handler.Abort)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GetUserConfigParams{}.MethodName(),
		Description: methods.GetUserConfigParams{}.Description(),
	}, handler.GetUserConfig)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.UpsertSecretParams{}.MethodName(),
		Description: methods.UpsertSecretParams{}.Description(),
	}, handler.secretsHandler.UpsertSecret)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.DeleteSecretParams{}.MethodName(),
		Description: methods.DeleteSecretParams{}.Description(),
	}, handler.secretsHandler.DeleteSecret)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ListSecretsParams{}.MethodName(),
		Description: methods.ListSecretsParams{}.Description(),
	}, handler.secretsHandler.ListSecrets)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GetSecretParams{}.MethodName(),
		Description: methods.GetSecretParams{}.Description(),
	}, handler.secretsHandler.GetSecret)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitHubWorktreeStatusesParams{}.MethodName(),
		Description: methods.GitHubWorktreeStatusesParams{}.Description(),
	}, handler.githubHandler.WorktreeStatuses)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitHubPRDetailParams{}.MethodName(),
		Description: methods.GitHubPRDetailParams{}.Description(),
	}, handler.githubHandler.PRDetail)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitHubAuthStatusParams{}.MethodName(),
		Description: methods.GitHubAuthStatusParams{}.Description(),
	}, handler.githubHandler.AuthStatus)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitHubSetTokenParams{}.MethodName(),
		Description: methods.GitHubSetTokenParams{}.Description(),
	}, handler.githubHandler.SetToken)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitHubPRURLParams{}.MethodName(),
		Description: methods.GitHubPRURLParams{}.Description(),
	}, handler.githubHandler.PRUrl)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitHubLinksParams{}.MethodName(),
		Description: methods.GitHubLinksParams{}.Description(),
	}, handler.githubHandler.Links)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitHubFetchImageParams{}.MethodName(),
		Description: methods.GitHubFetchImageParams{}.Description(),
	}, handler.githubHandler.FetchImage)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitStatusParams{}.MethodName(),
		Description: methods.GitStatusParams{}.Description(),
	}, handler.gitHandler.Status)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitDiffFileParams{}.MethodName(),
		Description: methods.GitDiffFileParams{}.Description(),
	}, handler.gitHandler.DiffFile)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitDiffOpenParams{}.MethodName(),
		Description: methods.GitDiffOpenParams{}.Description(),
	}, handler.gitHandler.DiffOpen)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitDiffListParams{}.MethodName(),
		Description: methods.GitDiffListParams{}.Description(),
	}, handler.gitHandler.DiffList)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitDiffReadParams{}.MethodName(),
		Description: methods.GitDiffReadParams{}.Description(),
	}, handler.gitHandler.DiffRead)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitDiffContentsParams{}.MethodName(),
		Description: methods.GitDiffContentsParams{}.Description(),
	}, handler.gitHandler.DiffContents)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitDiffStatsParams{}.MethodName(),
		Description: methods.GitDiffStatsParams{}.Description(),
	}, handler.gitHandler.DiffStats)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitDiffCloseParams{}.MethodName(),
		Description: methods.GitDiffCloseParams{}.Description(),
	}, handler.gitHandler.DiffClose)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitStageParams{}.MethodName(),
		Description: methods.GitStageParams{}.Description(),
	}, handler.gitHandler.Stage)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitUnstageParams{}.MethodName(),
		Description: methods.GitUnstageParams{}.Description(),
	}, handler.gitHandler.Unstage)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitDiscardParams{}.MethodName(),
		Description: methods.GitDiscardParams{}.Description(),
	}, handler.gitHandler.Discard)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitCommitParams{}.MethodName(),
		Description: methods.GitCommitParams{}.Description(),
	}, handler.gitHandler.Commit)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitRenameBranchParams{}.MethodName(),
		Description: methods.GitRenameBranchParams{}.Description(),
	}, handler.gitHandler.RenameBranch)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitBranchesParams{}.MethodName(),
		Description: methods.GitBranchesParams{}.Description(),
	}, handler.gitHandler.Branches)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.GitSwitchBranchParams{}.MethodName(),
		Description: methods.GitSwitchBranchParams{}.Description(),
	}, handler.gitHandler.SwitchBranch)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersListParams{}.MethodName(),
		Description: "list user MCP servers",
	}, handler.mcpServersHandler.List)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersUpsertParams{}.MethodName(),
		Description: "add or replace a user MCP server",
	}, handler.mcpServersHandler.Upsert)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersDeleteParams{}.MethodName(),
		Description: "delete a user MCP server",
	}, handler.mcpServersHandler.Delete)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersSetEnabledParams{}.MethodName(),
		Description: "enable or disable a user MCP server",
	}, handler.mcpServersHandler.SetEnabled)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersAuthenticateParams{}.MethodName(),
		Description: "initiate OAuth flow for a user MCP server",
	}, handler.mcpServersHandler.Authenticate)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersSignOutParams{}.MethodName(),
		Description: "sign out (clear OAuth tokens) for a user MCP server",
	}, handler.mcpServersHandler.SignOut)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersTestConnectionParams{}.MethodName(),
		Description: "run a transient probe against a user MCP server",
	}, handler.mcpServersHandler.TestConnection)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersTestConfigParams{}.MethodName(),
		Description: "run a transient probe against an inline (unsaved) MCP server config",
	}, handler.mcpServersHandler.TestConfig)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.MCPServersSetPoolServerDisabledParams{}.MethodName(),
		Description: "enable/disable a pool MCP server globally via user settings",
	}, handler.mcpServersHandler.SetPoolServerDisabled)

	registerExtensionMethodNoDeadline(handler, JSONRPCOperation{Method: methods.ControlDispatchMethod, Description: "dispatches discoverable local desktop orchestration actions"}, func(context.Context, *methods.ControlDispatchParams, *glsp.Context) (json.RawMessage, error) {
		// The desktop dispatcher forwards control to the elected writer before generic RPC dispatch.
		return nil, conversationError(methods.ConversationReasonForbidden)
	})

	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavCreateChatMethod, Description: "creates the XDG state working directory for a chat session"}, handler.acpNavHandler.CreateChat)
	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavRemoveWorktreeMethod, Description: "removes a git worktree from disk and from local ACP navigation state"}, handler.ACPNavRemoveWorktree)
	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavListMethod,
		Description: "lists locally pinned ACP projects, worktrees, and active conversations",
	}, handler.acpNavHandler.List)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavUpsertProjectMethod,
		Description: "adds or updates a locally known ACP project or worktree",
	}, handler.acpNavHandler.UpsertProject)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavRenameProjectMethod,
		Description: "renames a locally known ACP project or worktree",
	}, handler.acpNavHandler.RenameProject)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavSetProjectCollapsedMethod,
		Description: "updates the locally persisted collapsed state for an ACP project",
	}, handler.acpNavHandler.SetProjectCollapsed)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavReorderProjectsMethod,
		Description: "updates the locally persisted order for root ACP projects",
	}, handler.acpNavHandler.ReorderProjects)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavReorderWorktreesMethod,
		Description: "updates the locally persisted order for a project's worktrees",
	}, handler.acpNavHandler.ReorderWorktrees)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavGetProjectSettingsMethod,
		Description: "gets setup and teardown scripts for an ACP project",
	}, handler.acpNavHandler.GetProjectSettings)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavSetProjectSettingsMethod,
		Description: "updates setup and teardown scripts for an ACP project",
	}, handler.acpNavHandler.SetProjectSettings)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavListProjectIconsMethod,
		Description: "discovers suggested icons in a project directory",
	}, handler.acpNavHandler.ListProjectIcons)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavSetProjectIconMethod,
		Description: "updates the locally persisted icon for a project",
	}, handler.acpNavHandler.SetProjectIcon)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavPrepareWorktreeMethod,
		Description: "reserves a name for the next ACP worktree without touching the filesystem or database",
	}, handler.acpNavHandler.PrepareWorktree)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavReleasePreparedWorktreeMethod,
		Description: "releases a name previously reserved by prepareWorktree",
	}, handler.acpNavHandler.ReleasePreparedWorktree)

	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavVerifyWorkspaceImportMethod, Description: "checks that an imported checkout still belongs to the original transfer"}, handler.acpNavHandler.VerifyWorkspaceImport)
	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavWorkspaceRevisionMethod, Description: "reads the branch and committed HEAD of a registered checkout"}, handler.acpNavHandler.WorkspaceRevision)
	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavPrepareGitSourceMethod, Description: "prepares a main checkout to serve a pinned Git revision"}, handler.acpNavHandler.PrepareGitSource)
	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavPrepareGitDestinationMethod, Description: "prepares a project to fetch a Git revision and create a worktree"}, handler.acpNavHandler.PrepareGitDestination)
	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavWorkspaceBundleBaseMethod, Description: "finds an available transfer base commit"}, handler.acpNavHandler.WorkspaceBundleBase)

	registerExtensionMethodNoDeadline(handler, JSONRPCOperation{Method: methods.ACPNavExportWorkspaceMethod, Description: "exports the committed HEAD of a registered checkout"}, handler.acpNavHandler.ExportWorkspace)

	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavReadWorkspaceBundleMethod, Description: "reads a chunk from a workspace bundle"}, handler.acpNavHandler.ReadWorkspaceBundle)

	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavWriteWorkspaceBundleMethod, Description: "stores a chunk of an incoming workspace bundle"}, handler.acpNavHandler.WriteWorkspaceBundle)

	registerExtensionMethodNoDeadline(handler, JSONRPCOperation{Method: methods.ACPNavImportWorkspaceMethod, Description: "creates a worktree from the transferred commit"}, handler.acpNavHandler.ImportWorkspace)

	registerExtensionMethod(handler, JSONRPCOperation{Method: methods.ACPNavReleaseWorkspaceBundleMethod, Description: "releases temporary transfer data"}, handler.acpNavHandler.ReleaseWorkspaceBundle)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavCreateWorktreeMethod,
		Description: "creates a git worktree for an ACP project and stores it locally",
	}, handler.acpNavHandler.CreateWorktree)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavRemoveProjectMethod,
		Description: "removes an ACP project and its worktrees/conversations from local navigation state",
	}, handler.acpNavHandler.RemoveProject)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavGetConversationHistoryMethod,
		Description: "loads completed ACP agent legs for a conversation",
	}, handler.acpNavHandler.GetConversationHistory)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.AppSetDefaultAgentServerMethod,
		Description: "pins, unpins or follows the default agent as the desktop does, in one atomic agent server store write",
	}, handler.appAgentServers.SetDefaultAgentServer)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.AppSetAgentDefaultConfigOptionMethod,
		Description: "pins, unpins or follows an agent's default value for a configuration option, in one atomic agent server store write",
	}, handler.appAgentServers.SetAgentDefaultConfigOption)

	registerExtensionMethodNoDeadline(handler, JSONRPCOperation{
		Method:      methods.AppInstallAgentServerMethod,
		Description: "installs a registry agent as Settings > Agents does: downloads it, then adds it to the agent servers",
	}, handler.appAgentServers.InstallAgentServer)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.AppRemoveAgentServerMethod,
		Description: "removes an agent as Settings > Agents does: drops it from the agent servers, then archives its conversations",
	}, handler.appAgentServers.RemoveAgentServer)

	registerUnserializedExtensionMethodUntypedNoDeadline(handler, JSONRPCOperation{
		Method: methods.AppUpdateAgentServerMethod,
	}, handler.updateAppAgentServer)

	registerUnserializedExtensionMethodUntyped(handler, JSONRPCOperation{
		Method: methods.AppSaveCustomAgentServerMethod,
	}, handler.appAgentServers.SaveCustomAgentServer)

	publishClientSideTypes(handler, methods.DesktopAppOpenConversationMethod, methods.DesktopAppOpenConversationParams{},
		"asks the desktop window to focus and select a conversation")
	publishClientSideTypes(handler, methods.DesktopAppRemoveProjectMethod, methods.DesktopAppRemoveProjectParams{},
		"asks the desktop window to remove a project as its sidebar does")

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavListAgentServersMethod,
		Description: "lists locally enabled ACP agent servers",
	}, handler.ACPNavListAgentServers)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavCheckAgentRuntimesMethod,
		Description: "reports whether the runtimes registry ACP agent distributions launch through are available",
	}, handler.CheckACPNavAgentRuntimes)

	registerExtensionMethodNoDeadline(handler, JSONRPCOperation{
		Method:      methods.ACPNavCheckNativeProvidersMethod,
		Description: "checks for local Claude Code and Codex releases",
	}, handler.checkNativeProviders)
	registerExtensionMethodNoDeadline(handler, JSONRPCOperation{
		Method:      methods.ACPNavInstallNativeProviderMethod,
		Description: "installs a verified local CLI release requested by the desktop",
	}, handler.installNativeProvider)

	registerExtensionMethodNoDeadline(handler, JSONRPCOperation{
		Method:      methods.ACPNavInstallAgentServerMethod,
		Description: "downloads and unpacks registry ACP agent server assets before enabling the server",
	}, handler.InstallACPNavAgentServer)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavSetAgentServersMethod,
		Description: "replaces the locally enabled ACP agent servers",
	}, handler.SetACPNavAgentServers)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavGetConfigCacheMethod,
		Description: "gets cached ACP session configuration options for an agent server",
	}, handler.acpNavHandler.GetConfigCache)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavGetFileOpenerMethod,
		Description: "gets the user's preferred desktop file opener",
	}, handler.acpNavHandler.GetFileOpener)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavSetFileOpenerMethod,
		Description: "updates the user's preferred desktop file opener",
	}, handler.acpNavHandler.SetFileOpener)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavGetKeybindingsMethod,
		Description: "gets the user's desktop keyboard-shortcut overrides",
	}, handler.acpNavHandler.GetKeybindings)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavSetKeybindingsMethod,
		Description: "updates the user's desktop keyboard-shortcut overrides",
	}, handler.acpNavHandler.SetKeybindings)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavGetGithubColorModeMethod,
		Description: "gets the user's worktree status color mode",
	}, handler.acpNavHandler.GetGithubColorMode)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavSetGithubColorModeMethod,
		Description: "updates the user's worktree status color mode",
	}, handler.acpNavHandler.SetGithubColorMode)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavGetWorktreeBranchPrefixMethod,
		Description: "gets the prefix for branches created for new worktrees",
	}, handler.acpNavHandler.GetWorktreeBranchPrefix)

	registerExtensionMethod(handler, JSONRPCOperation{
		Method:      methods.ACPNavSetWorktreeBranchPrefixMethod,
		Description: "updates the prefix for branches created for new worktrees",
	}, handler.acpNavHandler.SetWorktreeBranchPrefix)

	publishClientSideTypes(handler, methods.ACPNavDidChangeMethod, methods.ACPNavDidChangeParams{},
		"notifies the client when ACP navigation state changes")

	publishClientSideTypes(handler, methods.SearchSymbolDefinitionsParams{}.MethodName(), methods.SearchSymbolDefinitionsParams{},
		"allows the helper to lookup project symbols using the editor")

	publishClientSideTypes(handler, methods.SearchSymbolDefinitionsParams{}.MethodName()+"resp", methods.SearchSymbolDefinitionsOutput{},
		"allows the helper to lookup project symbols using the editor")

	publishClientSideTypes(handler, methods.GetDiagnosticsParams{}.MethodName(), methods.GetDiagnosticsParams{},
		"allows the helper to retrieve diagnostic information for a given file path")
	publishClientSideTypes(handler, methods.GetDiagnosticsParams{}.MethodName()+"resp", methods.GetDiagnosticsOutput{},
		"allows the helper to retrieve diagnostic information for a given file path")

	publishClientSideTypes(handler, methods.MCPOAuthURLParams{}.MethodName(), methods.MCPOAuthURLParams{},
		"notifies the client to open an OAuth URL in the browser for MCP server authentication")

	registerExtensionMethodNoDeadline(handler, JSONRPCOperation{
		Method:      methods.ACPReadQuotaMethod,
		Description: "reads the active agent account's usage quota windows",
	}, handler.acpProxyHandler.ReadQuota)

	publishClientSideTypes(handler, methods.MCPServersDidChangeParams{}.MethodName(), methods.MCPServersDidChangeParams{},
		"notifies every surface that the user's MCP connector set changed")
	publishClientSideTypes(handler, methods.ACPNavAgentServersDidChangeMethod, methods.ACPNavAgentServersDidChangeParams{},
		"notifies every surface that the agent server store changed")

	setupConversation(handler)
	if handler.serveOptions == nil {
		dataHome := identity.Getenv("XDG_DATA_HOME")
		if handler.daemon {
			dataHome = options.TerminalXDG["XDG_DATA_HOME"]
		}
		setupRemoteAccess(handler, dataHome)
	}
	setupRemoteTerminal(handler)
	setupEditor(handler)
	setupVoiceInput(handler)

	return handler
}

// returns a handler with only base state safely initialized, ready for
// method initialization, e.g. sub-handlers and all maps.
func newHandlerBaseState() *AmberHandler {
	cachedFS := cache2.NewOverlayFS(cache2.New(nil))

	h := &AmberHandler{
		requestCancelByID: make(map[string]cancelState),
		extensionHandlers: make(map[string]MethodHandler),
		concurrentMethods: make(map[string]struct{}),
		noDeadlineMethods: make(map[string]struct{}),
		config:            &Config{},

		cachedFS: cachedFS,

		docLocks: map[string]*sync.Mutex{},

		ignoredCheckerCache: expirable.NewLRU[string, ignore.CheckIgnoredFunc](64, nil, time.Minute*15),
		cleanupFns:          []func() error{},

		remoteHub: remoteaccess.NewHub(),

		/*         Sub-handlers           */
		// for allocate handlers to allow for registration, and we'll
		// assign sub-handler values into these addresses on initialize
		acpNavHandler:     acpnav.NewServer(),
		voiceInputHandler: voiceinput.NewServer(),
		secretsHandler:    secretshandler.NewServer(),
		githubHandler:     githubhandler.NewServer(http.DefaultClient),
		gitHandler:        githandler.NewServer(),
		mcpServersHandler: mcpservers.NewServer(),
	}
	h.fileSearchHandler = filesearch.NewServer(h.searchFileWorkspaceFolders)
	h.mcpServersHandler.SetDeepLinkOAuthCapable(func() bool {
		h.mx.Lock()
		defer h.mx.Unlock()
		return h.config != nil && h.config.ClientCapabilities.MCPOAuthDeepLink
	})

	h.acpProxyHandler = acpproxy.NewHandler(
		func() acpproxy.HandlerConfig {
			cfg := acpproxy.HandlerConfig{
				AgentServers: h.activeACPAgentServers(context.Background()),
			}
			if folders := h.GetWorkspaceFolders(); len(folders) > 0 {
				cfg.WorkingDir = uriToPath(string(folders[0].URI))
			}

			cfg.MCPServerInjector = func(ctx context.Context, agentServer string, caps acpsdk.McpCapabilities) ([]acpsdk.McpServer, []methods.MCPServerStatus) {
				isPool := acpproxy.NormalizeAgentServerName(agentServer) == acpproxy.DefaultAgentServerName
				result := h.mcpServersHandler.Resolve(ctx, mcpservers.ResolveParams{
					MCPCapabilities: caps,
					IsPoolAgent:     isPool,
				})
				return result.Servers, result.Unavailable
			}

			return cfg
		},
		h.ReadFile,
		h.acpNavHandler,
	)

	h.appControlHandler = appcontrol.New(h.acpNavHandler, h.acpProxyHandler)
	h.appAgentServers = appcontrol.NewAgentServers(appcontrol.AgentServerStore{
		List:            h.ACPNavListAgentServers,
		Set:             h.SetACPNavAgentServers,
		Install:         h.InstallACPNavAgentServer,
		ResolveRegistry: resolveACPRegistryAgentServerConfig,
	}, h.appControlHandler)
	h.controlHandler = control.New(h.acpNavHandler, h.acpProxyHandler, remoteaccess.NewSessionLog(), h.acpProxyHandler)
	h.controlHandler.SetTools(h.controlTools())
	h.acpNavHandler.SetProjectsChangedHook(h.invalidateFileSearchAfterACPNavChange)
	h.acpNavHandler.SetArchivedSessionCloser(func(ctx context.Context, agentServer, sessionID string) {
		_, err := h.acpProxyHandler.CloseSession(ctx, &methods.ACPCloseSessionParams{
			ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: agentServer},
			CloseSessionRequest:  acpsdk.CloseSessionRequest{SessionId: acpsdk.SessionId(sessionID)},
			CancelInFlight:       true,
		}, nil)
		if err != nil {
			slog.WarnContext(ctx, "closing archived sub-agent session failed", "agentServer", agentServer, "sessionId", sessionID, "error", err)
		}
	})

	h.acpProxyHandler.SetApprovals(approvals.NewStore())

	// The connector store is shared on disk across helper instances, but change
	// listeners are in-memory per client — broadcast every mutation, and watch
	// the store for other instances' writes, so every surface re-injects its
	// live agent sessions with the current connector set.
	h.mcpServersHandler.SetChangeNotifier(func() {
		if m := h.desktopOwned.Load(); m != nil {
			if changed := m.connectorChanges.Load(); changed != nil {
				select {
				case *changed <- struct{}{}:
				default:
				}
			}
		}
		h.remoteHub.NotifyAll(methods.MCPServersDidChangeParams{}.MethodName(), methods.MCPServersDidChangeParams{})
	})
	h.remoteTerminals = remoteterminal.NewManager(h.remoteHub.NotifyClient)
	h.cleanupFns = append(h.cleanupFns, h.remoteTerminals.Close)

	h.cleanupFns = append(h.cleanupFns, h.acpProxyHandler.Close)
	h.cleanupFns = append(h.cleanupFns, h.acpNavHandler.Close)
	h.cleanupFns = append(h.cleanupFns, h.voiceInputHandler.Close)

	return h
}

func (h *AmberHandler) OpenAPI() huma.API {
	h.schemaMu.Lock()
	defer h.schemaMu.Unlock()
	if h.huma == nil {
		h.huma = humachi.New(chi.NewMux(), huma.DefaultConfig("amber helper", "0.1.0"))
		for _, register := range h.schemaRegistrations {
			register(h.huma)
		}
		h.schemaRegistrations = nil
	}
	return h.huma
}

// Runtime dispatch needs only typed handlers. Build documentation schemas on
// first OpenAPI access (including development validation), not every launch.
func (h *AmberHandler) registerSchema(register func(huma.API)) {
	h.schemaMu.Lock()
	defer h.schemaMu.Unlock()
	if h.huma == nil {
		h.schemaRegistrations = append(h.schemaRegistrations, register)
	} else {
		register(h.huma)
	}
}

// all method calls go via Handle (primary stdio/TCP client) or HandleRemote
// (authenticated remote access clients).
func (h *AmberHandler) Handle(req *glsp.Context) (r any, validMethod bool, validParams bool, err error) {
	if strings.HasPrefix(req.Method, "camber/") {
		h.legacyPrimary.Store(true)
	}
	if req.Method == "initialize" {
		var client struct{ ClientInfo struct{ Name string } }
		if json.Unmarshal(req.Params, &client) == nil && strings.HasPrefix(client.ClientInfo.Name, "camber") {
			h.legacyPrimary.Store(true)
		}
	}
	req = h.compatContext(req)
	defer func() { r = identity.ForPeer(r, h.legacyPrimary.Load()) }()

	if mode := h.desktopOwned.Load(); mode != nil && !h.receivedShutdown.Load() && strings.HasPrefix(req.Method, primaryPrefix) {
		return mode.primary.Handle(req, h.handleCore)
	}
	if h.remoteHub != nil {
		// Record the primary connection's raw notify, then wrap the request's
		// Notify so helper->client notifications (including closures captured
		// by acpproxy/acpnav) fan out to remote clients too. Calls stay on the
		// originating connection: the former broadcast-call race for approvals
		// is replaced by the helper-owned approval store.
		h.remoteHub.SetPrimary(req.Notify)
		req.Notify = h.remoteHub.WrapNotify(remoteaccess.PrimaryOrigin, req.Notify)
	}
	return h.handleCore(req, remoteaccess.PrimaryOrigin)
}

// HandleRemote dispatches a request from an authenticated remote client. The
// remoteaccess server enforces its method allowlist before calling this;
// originID keeps fan-out from echoing traffic back to the originator.
func (h *AmberHandler) HandleRemote(originID string, req *glsp.Context) (any, bool, bool, error) {
	if err := authorizeRemoteAgentSettings(req.Method, req.Params); err != nil {
		return nil, true, !isInvalidParams(err), err
	}
	if h.daemon {
		req.Call = daemonHostCall
		switch req.Method {
		case methods.ConversationAgentAuthenticateMethod:
			e := &jsonrpc2.WireError{Code: methods.ConversationErrorCode, Message: "This sign-in method can open a browser on the server. Use the server login terminal. For Codex, choose device code."}
			e.SetError(methods.ConversationErrorData{Reason: methods.ConversationReasonUnsupported})
			return nil, true, true, e
		case "amber/mcpOAuthInitiate", "amber/mcpServers/authenticate":
			return nil, true, true, conversationError(methods.ConversationReasonUnsupported)
		}
	}
	if h.remoteHub != nil {
		req.Notify = h.remoteHub.WrapNotify(originID, req.Notify)
	}
	result, validMethod, validParams, err := h.handleCore(req, originID)
	if err == nil && validMethod && validParams {
		result, err = projectRemoteAgentSettings(req.Method, result)
	}
	return result, validMethod, validParams, err
}

func (h *AmberHandler) handleCore(req *glsp.Context, originID string) (r any, validMethod bool, validParams bool, err error) {
	if !h.IsInitialized() && req.Method != "initialize" && req.Method != "shutdown" && req.Method != "exit" {
		return nil, true, true, jsonrpc2.NewError(-32002, "helper not initialized")
	}
	if h.receivedShutdown.Load() && req.Method != "exit" {
		return r, true, true,
			jsonrpc2.NewError(-32602, "shutdown has been received, no message but exit should be sent")
	}

	ctx, cancel := h.newRequestContext(req.Method)
	defer cancel()
	// Conversation subscriptions and commands use the authenticated transport origin.
	ctx = methods.WithClientOrigin(ctx, originID)

	workspace := workspacefiles.FromContext(req.Context)
	req.Context = ctx
	start := time.Now()

	wasCancelled := false

	defer func() {
		duration := time.Since(start)
		if rv := recover(); rv != nil {
			err = errFromPanicValue(rv)
		}

		errString := "<nil>"
		level := slog.LevelInfo
		if err != nil {
			errString = fmt.Sprintf("%+v", err)
			level = slog.LevelError
		}

		attrs := []any{
			slog.String("method", req.Method), slog.String("error", errString),
			slog.Bool("method_valid", validMethod), slog.Bool("params_valid", validParams),
			slog.Int64("duration_ms", duration.Milliseconds()),
			slog.String("jsonrpc_request_id", req.RequestID.String()),
		}
		if data, ok := jsonrpcErrorData(err); ok {
			attrs = append(attrs, slog.String("error_data", data))
		}
		if wasCancelled {
			attrs = append(attrs, slog.Bool("canceled_by_client", true))
		}
		if err != nil || req.Method != methods.ACPNavListMethod {
			slog.Log(req.Context, level, "jsonrpc handled", attrs...)
		}
	}()

	if req.Method != protocol.MethodCancelRequest {
		done, wc := h.addInFlightRequest(req.RequestID, cancel)
		defer done()

		wasCancelled = wc
		if wasCancelled {
			// TODO return jsonrpc cancellation error
			return nil, true, true, nil
		}
	}

	if workspace != nil && strings.HasPrefix(req.Method, methods.WorkspaceFilesPrefix) {
		result, err := workspace.Call(ctx, req.Method, req.Params)
		if err == nil {
			switch strings.TrimPrefix(req.Method, methods.WorkspaceFilesPrefix) {
			case "create", "move", "trash", "upload", "watch", "write":
				h.fileSearchHandler.Invalidate()
			}
		}
		return result, !errors.Is(err, workspacefiles.ErrUnknownMethod), !errors.Is(err, workspacefiles.ErrInvalidParams), err
	}
	if mode := h.desktopOwned.Load(); mode != nil {
		if handled, result, err := h.handleDesktopConversation(ctx, mode, req, originID); handled {
			return result, true, !isInvalidParams(err), err
		}
	}
	if handler, ok := h.extensionHandlers[req.Method]; ok {
		validMethod = true
		res, err := handler(ctx, req)
		return res, validMethod, !isInvalidParams(err), err
	}

	// fall back to LSP spec method handlers
	return h.Handler.Handle(req)
}

const (
	serializedRequestTimeout = 5 * time.Second
	concurrentRequestTimeout = 30 * time.Second
)

func (h *AmberHandler) newRequestContext(method string) (context.Context, context.CancelFunc) {
	if method == methods.ConversationAgentRefreshConfigMethod {
		// The owned probe bounds initialization and verification and returns agent diagnostics.
		return context.WithCancel(context.Background())
	}
	if h.desktopOwned.Load() != nil && (method == methods.ConversationOpenMethod || method == methods.ConversationStageHandoffMethod || method == methods.ConversationSendBlocksMethod || method == methods.ConversationRespondMethod || method == methods.ConversationCancelTurnMethod) {
		return context.WithCancel(context.Background())
	}
	if _, ok := h.noDeadlineMethods[method]; ok {
		return context.WithCancel(context.Background())
	}
	if _, ok := h.concurrentMethods[method]; ok {
		return context.WithTimeout(context.Background(), concurrentRequestTimeout)
	}
	return context.WithTimeout(context.Background(), serializedRequestTimeout)
}

func errFromPanicValue(rv any) error {
	err, ok := rv.(error)
	if !ok {
		return pkgerrors.Errorf("panic with value: %v", rv)
	}
	return ensureStacktrace(err)
}

func ensureStacktrace(err error) error {
	// don't generate a new stack if we have one
	if _, ok := err.(interface {
		StackTrace() pkgerrors.StackTrace
	}); ok {
		return err
	}
	return pkgerrors.WithStack(err)
}

func jsonrpcErrorData(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var wireErr *jsonrpc2.WireError
	if !errors.As(err, &wireErr) || wireErr.Data == nil {
		return "", false
	}
	return string(*wireErr.Data), true
}

func isInvalidParams(err error) bool {
	return errors.Is(err, ErrInvalidParams)
}

var ErrInvalidParams = errors.New("invalid request params")

func setTrace(context *glsp.Context, params *protocol.SetTraceParams) error {
	protocol.SetTraceValue(params.Value)
	return nil
}

func logTrace(ctx *glsp.Context, params *protocol.LogTraceParams) error {
	slog.Debug(ctx.Method, slog.Any("params", params))
	return nil
}

func (h *AmberHandler) GetWorkspaceFolders() []protocol.WorkspaceFolder {
	h.mx.Lock()
	defer h.mx.Unlock()
	return h.workspaceFolders
}

// Checks if the method should be run concurrently
func (h *AmberHandler) IsConcurrentMethod(method string) bool {
	method = identity.Method(method)
	if strings.HasPrefix(method, "amber/conversation/") || strings.HasPrefix(method, "amber/primary/") {
		return true
	}
	h.mx.Lock()
	defer h.mx.Unlock()
	_, ok := h.concurrentMethods[method]
	return ok
}

func (h *AmberHandler) shouldValidate() bool {
	if h.config == nil {
		return false
	}
	// We only want to validate during testing and development. Production
	// deployments of assistants cannot be guaranteed to be backwards/forwards compatible with
	// deployed backend API versions, and many backend types are included in request/response types within our methods package (e.g. AgentConfig)
	// If we controlled all the types deeply referred to in methods/ it could be safe, but this would involve a lot of duplication.
	switch methods.AssistantEnvironment(h.config.AssistantEnvironment) {
	case methods.DevelopmentEnv, methods.TestingEnv:
		return true
	default:
		return false
	}
}

/**
 * N.B. please do not put new application handlers here. If they're
 * new sub-systems, create a new handler/$foo package (like tasks or agent).
 * Otherwise put them in a specific file named for their method.
 * Agents should read the AGENTS.md file in this directory.
 */
