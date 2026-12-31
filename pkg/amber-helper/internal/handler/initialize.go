package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	protocol2 "github.com/appleton/amber/pkg/amber-helper/gopls/pkg/protocol"
	"github.com/appleton/amber/pkg/amber-helper/internal/filesystem"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpnav"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpproxy"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/control"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/ownedwriter"
	"github.com/appleton/amber/pkg/amber-helper/internal/handler/remoteaccess"
	"github.com/appleton/amber/pkg/amber-helper/logging"
	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/goroutine"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/appleton/amber/pkg/common/userconfig"
	"github.com/appleton/amber/pkg/common/version"
)

// initialize is the first method received by the LSP server from client. Until a response has been received no
// other methods should be called. If this fails no methods will be called, and it's likely the client will either
// try a restart or give up, so the helper will not be usable.
func (h *AmberHandler) initialize(gCtx *glsp.Context, params *protocol.InitializeParams) (any, error) {
	if h.IsInitialized() {
		return nil, errors.New("server cannot be re-initialized")
	}

	err := h.criticalPathDependencies(gCtx, params)
	if err != nil {
		// hard fail - helper out of action
		return nil, err
	}

	// Start config readers only after directory migration, agent import and
	// seeding have finished. Construction must not observe an unmigrated tree.
	h.cleanupFns = append(h.cleanupFns, h.mcpServersHandler.WatchStoreForExternalChanges())

	// Serve passes its process-lifetime context here, before recovery, seeding or listen.
	if h.serveOptions != nil {
		h.controlHandler.SetupOwned(gCtx.Context)
	}

	defer slog.Info("initialized", "workspace_folders", params.WorkspaceFolders)

	/**
	 * Soft, non-blocking dependencies. Place any slow initialization processes here, as work in initialize delays the helper
	 * being responsive for API requests etc.
	 */
	if gCtx.Context != nil {
		goroutine.WithRecover(func() {
			h.startPprofNonBlocking()
		})
	}
	if h.serveOptions == nil && !h.daemon {
		goroutine.WithRecover(removeLegacyEngagementState)
	}

	ret := protocol2.InitializeResult{
		// this informs the clients which methods we support, opting in to things like text doc synchronisation
		Capabilities: protocol2.ServerCapabilities{
			TextDocumentSync: protocol2.TextDocumentSyncOptions{
				OpenClose: true,
				Change:    protocol2.Incremental,
			},
			Workspace: &protocol2.WorkspaceOptions{
				WorkspaceFolders: &protocol2.WorkspaceFolders5Gn{
					Supported:           true,
					ChangeNotifications: "workspaceFolders/changeNotifications",
				},
				// TODO: maybe the following filters could be more strict
				FileOperations: &protocol2.FileOperationOptions{
					DidRename: &protocol2.FileOperationRegistrationOptions{
						Filters: []protocol2.FileOperationFilter{
							{
								Scheme: "file",
								Pattern: protocol2.FileOperationPattern{
									Glob: "**",
									Options: &protocol2.FileOperationPatternOptions{
										IgnoreCase: true,
									},
								},
							},
						},
					},
					DidDelete: &protocol2.FileOperationRegistrationOptions{
						Filters: []protocol2.FileOperationFilter{
							{
								Scheme: "file",
								Pattern: protocol2.FileOperationPattern{
									Glob: "**",
									Options: &protocol2.FileOperationPatternOptions{
										IgnoreCase: true,
									},
								},
							},
						},
					},
					DidCreate: &protocol2.FileOperationRegistrationOptions{
						Filters: []protocol2.FileOperationFilter{
							{
								Scheme: "file",
								Pattern: protocol2.FileOperationPattern{
									Glob: "**",
									Options: &protocol2.FileOperationPatternOptions{
										IgnoreCase: true,
									},
								},
							},
						},
					},
					WillDelete: &protocol2.FileOperationRegistrationOptions{
						Filters: []protocol2.FileOperationFilter{
							{
								Scheme: "file",
								Pattern: protocol2.FileOperationPattern{
									Glob: "**",
									Options: &protocol2.FileOperationPatternOptions{
										IgnoreCase: true,
									},
								},
							},
						},
					},
				},
			},
		},
		ServerInfo: &protocol2.ServerInfo{
			Name: "amber Helper",
			// TODO pass in the cmd version for consistency
			Version: version.Human(),
		},
	}

	if owned := h.desktopOwned.Load(); owned != nil {
		ret.Capabilities.Experimental = map[string]any{"conversation": owned.capability, "rpcNamespace": "amber"}
	}
	h.SetInitialized(true)
	if h.remoteAccess != nil && !h.daemon {
		autoStartRemoteAccess(h.remoteAccess)
	}

	// N.B. think carefully about adding places that initialize can fail - see docs at top of method
	return ret, nil
}

// criticalPathDependencies are all the initialization steps which must occur for the helper to be useable.
// Think carefully about what's necessary here, especially any work involving state not under our control, or slow processes (disk, config files etc).
// Ideally make this work fail-safe, so it gracefully handles error conditions rather than returning an error which
// blocks startup
func (h *AmberHandler) criticalPathDependencies(gCtx *glsp.Context, params *protocol.InitializeParams) error {
	if err := initializePhase(gCtx.Context, "storage_directory_migration", func() error {
		if path := identity.Getenv(navPathOverride); path != "" {
			return userconfig.PrepareStorage(filepath.Dir(path))
		}
		return userconfig.PrepareStorage()
	}); err != nil {
		return err
	}
	if h.serveOptions == nil && h.remoteAccess == nil {
		if err := h.initializeRemoteAccess(); err != nil {
			return err
		}
	}
	err := initializePhase(gCtx.Context, "configuration", func() error { return h.initializeConfiguration(gCtx, params) })
	if err != nil {
		return err
	}

	if h.serveOptions == nil {
		if h.tcpTransport {
			return conversationError(methods.ConversationReasonUnsupportedVersion)
		}
		var version string
		if params.ClientInfo != nil && params.ClientInfo.Version != nil {
			version = *params.ClientInfo.Version
		}
		return h.initializeDesktopConversations(gCtx, version)
	}
	return h.ensureNavStore(gCtx.Context, filepath.Join(h.serveOptions.StateDir, "owned-nav.db"), acpnav.OpenOwned)
}

func clientSupportsWatchedFiles(params *protocol.InitializeParams) bool {
	if params == nil || params.Capabilities.Workspace == nil || params.Capabilities.Workspace.DidChangeWatchedFiles == nil {
		return false
	}
	dynamicRegistration := params.Capabilities.Workspace.DidChangeWatchedFiles.DynamicRegistration
	return dynamicRegistration != nil && *dynamicRegistration
}

func (h *AmberHandler) initializeConfiguration(_ *glsp.Context, params *protocol.InitializeParams) error {
	h.mx.Lock()
	defer h.mx.Unlock()

	conf, err := fromInitializationOptions(params.InitializationOptions)
	if err != nil {
		return err
	}
	h.config = conf
	h.workspaceFolders = params.WorkspaceFolders
	h.clientSupportsWatchedFiles = clientSupportsWatchedFiles(params)

	// change default level for stdout (Debug for development, Info for production)
	logging.UpdateLevelForEnvironment(methods.AssistantEnvironment(conf.AssistantEnvironment))

	return nil
}

func (h *AmberHandler) initialized(gLsp *glsp.Context, params *protocol.InitializedParams) error {
	if gLsp == nil {
		return nil
	}
	if h.clientSupportsWatchedFiles {
		gLsp.Call(context.Background(), "client/registerCapability", &protocol.RegistrationParams{
			Registrations: []protocol.Registration{
				{
					ID:     "workspace/didChangeWatchedFiles",
					Method: "workspace/didChangeWatchedFiles",
					RegisterOptions: &protocol.DidChangeWatchedFilesRegistrationOptions{
						Watchers: []protocol.FileSystemWatcher{
							{
								GlobPattern: "**",
							},
						},
					},
				},
			},
		}, nil)
	}

	return nil
}

const navPathOverride = "AMBER_ACP_NAV_DB_PATH"

func acpNavDB() (string, error) {
	if dbPath := identity.Getenv(navPathOverride); dbPath != "" {
		return dbPath, nil
	}

	amberCache, err := filesystem.AmberCacheDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(amberCache, fmt.Sprintf("%s.db", acpnav.DBName)), nil
}

func (h *AmberHandler) ensureNavStore(ctx context.Context, path string, open func(context.Context, string) (*acpnav.Store, error)) error {
	if h.serveOptions != nil {
		if !h.acpNavHandler.HasStore() {
			if h.serveOptions.StateDir == "" {
				return errors.New("standalone helper requires a state directory")
			}
			store, err := open(ctx, path)
			if err != nil {
				return err
			}
			h.acpNavHandler.SetStore(store)
		}
		h.acpNavHandler.SetAgentServerStore(readOnlyAgentConfig{
			acpnav.SharedConfigStore(),
		})
		return nil
	}

	var assistantConfigStore *acpnav.AssistantConfigAgentServerStore
	assistantConfigUsable := true
	if !h.acpNavHandler.HasStore() {
		var acpNavStore *acpnav.Store
		err := initializePhase(ctx, "navigation_database", func() error {
			var openErr error
			acpNavStore, openErr = open(ctx, path)
			return openErr
		})
		if err != nil {
			return err
		}
		h.acpNavHandler.SetStore(acpNavStore)
		if h.daemon || identity.Getenv("AMBER_NATIVE_PROVIDERS") == "0" {
			assistantConfigStore = acpnav.NewAssistantConfigAgentServerStore(acpnav.AssistantConfigPath())
		} else {
			assistantConfigStore = acpnav.DesktopConfigStore()
		}
		h.acpNavHandler.SetAgentServerStore(assistantConfigStore)
		if err := initializePhase(ctx, "agent_config_migration", func() error { return assistantConfigStore.MigrateFromDB(ctx, acpNavStore) }); err != nil {
			if !acpnav.IsAssistantConfigParseError(err) {
				return err
			}
			assistantConfigUsable = false
			slog.Warn("assistant config is malformed; continuing with fallback agent configuration", "err", err)
		}
	}
	if assistantConfigUsable {
		if err := initializePhase(ctx, "agent_config_seed", func() error {
			return h.acpNavHandler.SeedAgentServersIfNeeded(ctx, toMethodsAgentServers(h.config.ACPAgentServers))
		}); err != nil {
			if !acpnav.IsAssistantConfigParseError(err) {
				return err
			}
			assistantConfigUsable = false
			slog.Warn("assistant config is malformed; continuing with fallback agent configuration", "err", err)
		}
	}
	if !h.daemon && assistantConfigUsable && assistantConfigStore != nil {
		if identity.Getenv("AMBER_NATIVE_PROVIDERS") != "0" {
			assistantConfigStore.SetNativeDiscovery(acpproxy.NativeAvailable)
			if _, err := assistantConfigStore.ListAgentServers(ctx); err != nil {
				slog.Warn("native provider discovery skipped", "err", err)
			}
		}
		repairACPRegistryAgentServerInstalls(ctx, assistantConfigStore)
	}
	return nil
}

// Standalone resolves the desktop's configured agents and installed registry
// entries on read. Only the desktop owns config migration, seeding and repair.
type readOnlyAgentConfig struct{ acpnav.AgentServerStore }

func (readOnlyAgentConfig) SetAgentServers(context.Context, methods.ACPAgentServers, *string, *bool) error {
	return errors.New("standalone helper cannot change shared agent configuration")
}

func (readOnlyAgentConfig) SeedAgentServersIfNeeded(context.Context, methods.ACPAgentServers) error {
	return errors.New("standalone helper cannot seed shared agent configuration")
}

// initializePhase makes the readiness boundary observable without changing its
// ordering. Schema/config migration and seeding are required; install repair is
// already asynchronous and must not be mistaken for blocking initialization.
func initializePhase(ctx context.Context, name string, work func() error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if !trace.IsEnabled() && !slog.Default().Enabled(ctx, slog.LevelDebug) {
		return work()
	}
	region := trace.StartRegion(ctx, "helper.initialize."+name)
	defer region.End()
	started := time.Now()
	err := work()
	slog.DebugContext(ctx, "helper startup phase", "phase", name, "duration", time.Since(started), "success", err == nil)
	return err
}

func repairACPRegistryAgentServerInstalls(ctx context.Context, store *acpnav.AssistantConfigAgentServerStore) {
	if ctx == nil {
		ctx = context.Background()
	} else {
		ctx = context.WithoutCancel(ctx)
	}
	goroutine.WithRecover(func() {
		repairCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := store.RepairInstalledRegistryAgentServers(repairCtx, resolveACPRegistryAgentServerConfig); err != nil {
			slog.Warn("failed to repair installed ACP registry agent server state", "err", err)
		}
	})
}

func (h *AmberHandler) SetACPNavAgentServers(ctx context.Context, req *methods.ACPNavSetAgentServersParams, gCtx *glsp.Context) (methods.ACPNavAgentServersState, error) {
	before := h.activeACPAgentServers(ctx)
	state, err := h.acpNavHandler.SetAgentServers(ctx, req, gCtx)
	if err != nil {
		return methods.ACPNavAgentServersState{}, err
	}
	after := toProxyAgentServers(state.AgentServers)

	if err := h.acpProxyHandler.StopChangedAgentServers(before, after); err != nil {
		slog.Warn("failed to stop changed ACP agent subprocesses after agent server update", "err", err)
	}
	if mode := h.desktopOwned.Load(); mode != nil {
		if settings := mode.settings.Load(); settings != nil {
			for name, old := range before {
				if updated, ok := after[name]; !ok || !acpproxy.SameAgentServerRuntimeConfig(old, updated) {
					settings.AgentInvalidated(ctx, name)
				}
			}
			for name := range after {
				if _, ok := before[name]; !ok {
					settings.AgentInvalidated(ctx, name)
				}
			}
		}
	}
	h.notifyAgentServersChanged()
	return state, nil
}

// CheckACPNavAgentRuntimes reports whether the runtimes registry agent
// distributions launch through resolve on the environment agent subprocesses
// spawn with, so the marketplace can warn about a missing runtime before an
// install instead of failing on first launch.
func (h *AmberHandler) CheckACPNavAgentRuntimes(_ context.Context, _ *methods.ACPNavCheckAgentRuntimesParams, _ *glsp.Context) (methods.ACPNavAgentRuntimesState, error) {
	path, available := acpproxy.LookupExecutable("npx")
	return methods.ACPNavAgentRuntimesState{
		NPX: methods.ACPNavAgentRuntimeStatus{Available: available, Path: path},
	}, nil
}

func (h *AmberHandler) InstallACPNavAgentServer(ctx context.Context, req *methods.ACPNavInstallAgentServerParams, _ *glsp.Context) (methods.ACPNavInstallAgentServerOutput, error) {
	if req.Config.Type == "native" {
		return methods.ACPNavInstallAgentServerOutput{}, errors.New("local providers are detected automatically after CLI installation")
	}
	if len(req.Config.Binary) == 0 {
		if err := h.acpNavHandler.RecordInstalledRegistryAgentServer(ctx, req.AgentServer, req.Config); err != nil {
			return methods.ACPNavInstallAgentServerOutput{}, err
		}
		return methods.ACPNavInstallAgentServerOutput{Installed: true}, nil
	}
	if _, _, _, err := acpproxy.PrepareRegistryBinary(ctx, req.AgentServer, toProxyAgentServerBinaries(req.Config.Binary)); err != nil {
		return methods.ACPNavInstallAgentServerOutput{}, err
	}
	if err := h.acpNavHandler.RecordInstalledRegistryAgentServer(ctx, req.AgentServer, req.Config); err != nil {
		return methods.ACPNavInstallAgentServerOutput{}, err
	}
	return methods.ACPNavInstallAgentServerOutput{Installed: true}, nil
}

func (h *AmberHandler) activeACPAgentServers(ctx context.Context) map[string]acpproxy.AgentServerConfig {
	if h.acpNavHandler != nil && h.acpNavHandler.HasStore() {
		agentServers, err := h.acpNavHandler.AgentServers(ctx)
		if err == nil {
			return toProxyAgentServers(agentServers)
		}
		slog.Warn("failed to load ACP agent servers from assistant config; falling back to config", "err", err)
	}
	return toProxyAgentServers(toMethodsAgentServers(h.config.ACPAgentServers))
}

func toMethodsAgentServers(agentServers map[string]acpproxy.AgentServerConfig) methods.ACPAgentServers {
	converted := methods.ACPAgentServers{}
	for name, cfg := range agentServers {
		converted[name] = toMethodsAgentServerConfig(cfg)
	}
	return converted
}

func resolveACPRegistryAgentServerConfig(ctx context.Context, agentServer string) (methods.ACPAgentServerConfig, error) {
	cfg, err := acpproxy.RegistryAgentServerConfig(ctx, agentServer)
	if err != nil {
		return methods.ACPAgentServerConfig{}, err
	}
	return toMethodsAgentServerConfig(cfg), nil
}

func toMethodsAgentServerConfig(cfg acpproxy.AgentServerConfig) methods.ACPAgentServerConfig {
	return methods.ACPAgentServerConfig{
		NativePreviewAlias:   cfg.NativePreviewAlias,
		Type:                 cfg.Type,
		Command:              cfg.Command,
		Args:                 cfg.Args,
		Env:                  cfg.Env,
		Binary:               toMethodsAgentServerBinaries(cfg.Binary),
		DefaultConfigOptions: cfg.DefaultConfigOptions,
	}
}

func toProxyAgentServers(agentServers methods.ACPAgentServers) map[string]acpproxy.AgentServerConfig {
	converted := map[string]acpproxy.AgentServerConfig{}
	for name, cfg := range agentServers {
		converted[name] = acpproxy.AgentServerConfig{
			NativePreviewAlias:   cfg.NativePreviewAlias,
			Type:                 cfg.Type,
			Command:              cfg.Command,
			Args:                 cfg.Args,
			Env:                  cfg.Env,
			Binary:               toProxyAgentServerBinaries(cfg.Binary),
			DefaultConfigOptions: cfg.DefaultConfigOptions,
		}
	}
	return converted
}

func toMethodsAgentServerBinaries(binaries map[string]acpproxy.AgentServerBinaryDistribution) map[string]methods.ACPAgentServerBinaryDistribution {
	if len(binaries) == 0 {
		return nil
	}
	converted := map[string]methods.ACPAgentServerBinaryDistribution{}
	for target, binary := range binaries {
		converted[target] = methods.ACPAgentServerBinaryDistribution(binary)
	}
	return converted
}

func toProxyAgentServerBinaries(binaries map[string]methods.ACPAgentServerBinaryDistribution) map[string]acpproxy.AgentServerBinaryDistribution {
	if len(binaries) == 0 {
		return nil
	}
	converted := map[string]acpproxy.AgentServerBinaryDistribution{}
	for target, binary := range binaries {
		converted[target] = acpproxy.AgentServerBinaryDistribution(binary)
	}
	return converted
}

type desktopConversations struct {
	authProgress     sync.Map // one private mailbox per active authenticate call
	overviewDone     chan struct{}
	projectRemovals  sync.Map // authorized, in-flight desktop callbacks by exact path
	admissions       sync.RWMutex
	settings         atomic.Pointer[control.OwnedSettings]
	connectorChanges atomic.Pointer[chan struct{}]
	endpoints        sync.Map
	debug            *acpproxy.OwnedDebug
	claims           sync.Map // subscription context -> *desktopClaim
	capability       methods.ConversationCapability
	primary          *PrimaryConversationStreams
	paired           *remoteaccess.OwnedStreamRegistry
	instance         string
	writer           *ownedwriter.Writer
	cancel           context.CancelFunc
}

func (h *AmberHandler) initializeDesktopConversations(host *glsp.Context, version string) error {
	path, err := acpNavDB()
	if err != nil {
		return err
	}
	if !h.daemon {
		path, err = acpnav.PrepareDesktopStore(host.Context, path)
		if err != nil {
			return err
		}
	}
	lifetime, cancel := context.WithCancel(context.Background())
	instance := identity.Getenv("AMBER_INSTANCE_ID")
	if instance == "" {
		instance = uuid.NewString()
	}
	mode := &desktopConversations{overviewDone: make(chan struct{}), primary: NewPrimaryConversationStreams(lifetime), paired: remoteaccess.NewOwnedStreamRegistry(), instance: instance, cancel: cancel}
	ready := make(chan struct{})
	ensureStore := func(ctx context.Context, path string, open func(context.Context, string) (*acpnav.Store, error)) error {
		return h.ensureNavStore(ctx, path, func(ctx context.Context, path string) (*acpnav.Store, error) {
			store, err := open(ctx, path)
			if err != nil {
				return nil, err
			}
			id, err := store.OwnedStoreID(ctx)
			if err != nil {
				_ = store.Close()
				return nil, err
			}
			mode.capability = methods.NewConversationCapability(id)
			return store, nil
		})
	}
	writer, err := ownedwriter.Open(path, func(canonical string) (ownedwriter.Dispatch, func(), error) {
		// The initial leader opens the store under the election lock. A
		// promoted peer already holds its read handle on the same database.
		err := ensureStore(lifetime, canonical, acpnav.OpenOwned)
		if err != nil {
			return nil, nil, err
		}
		if err = h.acpNavHandler.EnableOwnedProjections(lifetime); err != nil {
			return nil, nil, err
		}
		if err = control.RecoverOwnedWriter(lifetime, canonical, mode.capability.StoreID); err != nil {
			return nil, nil, err
		}
		if err = h.acpNavHandler.DiscardOwnedImports(lifetime); err != nil {
			return nil, nil, err
		}
		stopAgent := func() {
			if err := h.acpProxyHandler.Close(); err != nil {
				slog.Error("failed to stop owned ACP processes", "error", err)
			}
		}
		initRequest, err := control.DesktopInitializeRequest()
		if err != nil {
			return nil, nil, err
		}
		if err := h.controlHandler.SetupOwnedHost(lifetime, host, func(error) { stopAgent() }); err != nil {
			return nil, nil, err
		}
		if err := h.controlHandler.EnableOwnedInteractions(canonical); err != nil {
			return nil, nil, err
		}
		h.acpProxyHandler.EnableOwnedCallerTokens()
		if version != "" {
			initRequest.ClientInfo.Version = version
		}
		sessions := control.NewOwnedSessions(h.controlHandler, initRequest)
		settings, err := control.NewOwnedSettings(sessions, canonical)
		if err != nil {
			return nil, nil, err
		}
		if h.daemon {
			settings.ConfigureDaemonLogin(h.daemonKeychainHint)
		}
		mode.settings.Store(settings)
		mode.debug = h.acpProxyHandler.EnableOwnedDebug(nil, settings.AgentInvalidated)
		changed := make(chan struct{}, 1)
		var pending sync.Map
		h.acpNavHandler.SetConversationIdleCheck(func(id string) error {
			if sessions.HasLiveTurn(id) {
				return conversationError(methods.ConversationReasonBusy)
			}
			return nil
		})
		h.acpNavHandler.SetOwnedProjectionHooks(acpnav.OwnedProjectionHooks{CompletionViewed: sessions.OwnedCompletionViewed, SessionCommands: control.ProjectOwnedSessionCommands, CommandsCommitted: func(agent string) {
			pending.Store(agent, true)
			select {
			case changed <- struct{}{}:
			default:
			}
		}})
		idle, cancelIdle := context.WithCancel(lifetime)
		maintenanceDone := make(chan struct{})
		go func() {
			defer close(maintenanceDone)
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for {
				select {
				case <-idle.Done():
					return
				case <-changed:
					pending.Range(func(key, _ any) bool {
						pending.Delete(key)
						settings.SessionCommandsChanged(idle, key.(string))
						return true
					})
				case <-ticker.C:
					if err := h.acpNavHandler.ReleaseOwnedUploads(idle, ""); err != nil && idle.Err() == nil {
						slog.Warn("owned upload expiry failed", "error", err)
					}
				}
			}
		}()
		connectors, settled := make(chan struct{}, 1), make(chan struct{}, 1)
		wake := func(ch chan struct{}) {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
		mode.connectorChanges.Store(&connectors)
		sessions.OnTurnIdle(func(string) { wake(settled) })
		refreshDone := make(chan struct{})
		go func() { defer close(refreshDone); settings.WatchSettingsChanges(idle, connectors, settled) }()
		idleDone := make(chan struct{})
		go func() {
			defer close(idleDone)
			sessions.RunIdle(idle, func(err error) { slog.Warn("owned idle sweep", "error", err) })
		}()
		return func(ctx context.Context, r ownedwriter.Request) (json.RawMessage, error) {
				select {
				case <-ready:
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-lifetime.Done():
					return nil, lifetime.Err()
				}
				result, err := h.dispatchDesktopCommand(ctx, settings, host, r)
				return result, errorToWire(err)
			}, func() {
				cancelIdle()
				stopAgent()
				<-idleDone
				<-refreshDone
				<-maintenanceDone
				h.controlHandler.WaitOwnedTurns()
			}, nil
	})
	if err != nil {
		cancel()
		return err
	}
	mode.writer = writer
	if !h.acpNavHandler.HasStore() {
		err = ensureStore(host.Context, writer.Path(), acpnav.OpenOwnedPeer)
	}
	if err == nil && h.remoteAccess != nil {
		err = h.remoteAccess.ConfigureOwnedStreams(mode.paired, mode.capability)
	}
	if err != nil {
		cancel()
		_ = writer.Close()
		return err
	}
	h.acpNavHandler.EnableOwnedProjectionReads()
	h.desktopOwned.Store(mode)
	close(ready)
	streamPollDone := make(chan struct{})
	go func() {
		defer close(streamPollDone)
		h.acpNavHandler.RunOwnedStreamPoll(lifetime)
	}()
	go func() {
		defer close(mode.overviewDone)
		defer func() { <-streamPollDone }()
		var lastAgentRevision int64
		control.RunOwnedOverview(lifetime, h.acpNavHandler, func(change methods.ConversationOverviewDidChange) {
			changes, err := h.acpNavHandler.OwnedAgentChanges(lifetime, lastAgentRevision, change.Revision)
			if err == nil {
				for _, agent := range changes {
					h.remoteHub.NotifyAll(methods.ConversationAgentDidChangeMethod, agent)
				}
				lastAgentRevision = change.Revision
			} else if lifetime.Err() == nil {
				slog.Warn("read owned agent revisions", "error", err)
			}
			h.remoteHub.NotifyAll(methods.ConversationOverviewDidChangeMethod, change)
			h.acpNavHandler.NotifyDidChange(lifetime, host)
		}, func(err error) { slog.Warn("owned overview failed", "error", err) })
	}()
	return nil
}
