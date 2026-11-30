package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/trace"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	protocol2 "github.com/appleton/camber/pkg/camber-helper/gopls/pkg/protocol"
	"github.com/appleton/camber/pkg/camber-helper/internal/filesystem"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/control"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/logging"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/appleton/camber/pkg/common/goroutine"
	"github.com/appleton/camber/pkg/common/version"
)

// initialize is the first method received by the LSP server from client. Until a response has been received no
// other methods should be called. If this fails no methods will be called, and it's likely the client will either
// try a restart or give up, so the helper will not be usable.
func (h *CamberHandler) initialize(gCtx *glsp.Context, params *protocol.InitializeParams) (any, error) {
	if h.IsInitialized() {
		return nil, errors.New("server cannot be re-initialized")
	}

	err := h.criticalPathDependencies(gCtx, params)
	if err != nil {
		// hard fail - helper out of action
		return nil, err
	}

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
	if h.serveOptions == nil {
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
			Name: "camber Helper",
			// TODO pass in the cmd version for consistency
			Version: version.Human(),
		},
	}

	if owned := h.desktopOwned.Load(); owned != nil {
		ret.Capabilities.Experimental = map[string]any{"conversation": owned.capability}
	}
	h.SetInitialized(true)
	if h.remoteAccess != nil && h.deferRemoteStartup {
		autoStartRemoteAccess(h.remoteAccess)
	}

	// N.B. think carefully about adding places that initialize can fail - see docs at top of method
	return ret, nil
}

// criticalPathDependencies are all the initialization steps which must occur for the helper to be useable.
// Think carefully about what's necessary here, especially any work involving state not under our control, or slow processes (disk, config files etc).
// Ideally make this work fail-safe, so it gracefully handles error conditions rather than returning an error which
// blocks startup
func (h *CamberHandler) criticalPathDependencies(gCtx *glsp.Context, params *protocol.InitializeParams) error {
	err := initializePhase(gCtx.Context, "configuration", func() error { return h.initializeConfiguration(gCtx, params) })
	if err != nil {
		return err
	}

	opts, _ := params.InitializationOptions.(map[string]any)
	if enabled, present := opts["serverOwnedConversations"]; present && enabled != false && h.serveOptions == nil {
		h.ownedNegotiating.Store(true)
		if h.tcpTransport || h.legacyRemoteStarted || enabled != true || opts["conversationProtocolVersion"] != float64(methods.ConversationProtocolVersion) {
			return conversationError(methods.ConversationReasonUnsupportedVersion)
		}
		var version string
		if params.ClientInfo != nil && params.ClientInfo.Version != nil {
			version = *params.ClientInfo.Version
		}
		return h.initializeDesktopConversations(gCtx, version)
	}
	if err := h.ensureACPNavStore(gCtx.Context); err != nil {
		return err
	}

	return nil
}

func clientSupportsWatchedFiles(params *protocol.InitializeParams) bool {
	if params == nil || params.Capabilities.Workspace == nil || params.Capabilities.Workspace.DidChangeWatchedFiles == nil {
		return false
	}
	dynamicRegistration := params.Capabilities.Workspace.DidChangeWatchedFiles.DynamicRegistration
	return dynamicRegistration != nil && *dynamicRegistration
}

func (h *CamberHandler) initializeConfiguration(_ *glsp.Context, params *protocol.InitializeParams) error {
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

func (h *CamberHandler) initialized(gLsp *glsp.Context, params *protocol.InitializedParams) error {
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

func acpNavDB() (string, error) {
	if dbPath := os.Getenv("CAMBER_ACP_NAV_DB_PATH"); dbPath != "" {
		return dbPath, nil
	}

	camberCache, err := filesystem.CamberCacheDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(camberCache, fmt.Sprintf("%s.db", acpnav.DBName)), nil
}

func (h *CamberHandler) ensureACPNavStore(ctx context.Context) error {
	return h.ensureNavStore(ctx, acpnav.Open)
}

func (h *CamberHandler) ensureNavStore(ctx context.Context, open func(context.Context, string) (*acpnav.Store, error)) error {
	if h.serveOptions != nil {
		if !h.acpNavHandler.HasStore() {
			if h.serveOptions.StateDir == "" {
				return errors.New("standalone helper requires a state directory")
			}
			store, err := acpnav.OpenOwned(ctx, filepath.Join(h.serveOptions.StateDir, "owned-nav.db"))
			if err != nil {
				return err
			}
			h.acpNavHandler.SetStore(store)
		}
		h.acpNavHandler.SetAgentServerStore(readOnlyAgentConfig{
			acpnav.NewAssistantConfigAgentServerStore(acpnav.AssistantConfigPath()),
		})
		return nil
	}

	var assistantConfigStore *acpnav.AssistantConfigAgentServerStore
	assistantConfigUsable := true
	if !h.acpNavHandler.HasStore() {
		acpNavDBName, err := acpNavDB()
		if err != nil {
			return err
		}
		var acpNavStore *acpnav.Store
		err = initializePhase(ctx, "navigation_database", func() error {
			var openErr error
			acpNavStore, openErr = open(ctx, acpNavDBName)
			return openErr
		})
		if err != nil {
			return err
		}
		h.acpNavHandler.SetStore(acpNavStore)
		assistantConfigStore = acpnav.NewAssistantConfigAgentServerStore(acpnav.AssistantConfigPath())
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
	if assistantConfigUsable && assistantConfigStore != nil {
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

func (h *CamberHandler) SetACPNavAgentServers(ctx context.Context, req *methods.ACPNavSetAgentServersParams, gCtx *glsp.Context) (methods.ACPNavAgentServersState, error) {
	before := h.activeACPAgentServers(ctx)
	state, err := h.acpNavHandler.SetAgentServers(ctx, req, gCtx)
	if err != nil {
		return methods.ACPNavAgentServersState{}, err
	}
	state = h.agentServersForHost(state)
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
func (h *CamberHandler) CheckACPNavAgentRuntimes(_ context.Context, _ *methods.ACPNavCheckAgentRuntimesParams, _ *glsp.Context) (methods.ACPNavAgentRuntimesState, error) {
	path, available := acpproxy.LookupExecutable("npx")
	return methods.ACPNavAgentRuntimesState{
		NPX: methods.ACPNavAgentRuntimeStatus{Available: available, Path: path},
	}, nil
}

func (h *CamberHandler) InstallACPNavAgentServer(ctx context.Context, req *methods.ACPNavInstallAgentServerParams, _ *glsp.Context) (methods.ACPNavInstallAgentServerOutput, error) {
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

func (h *CamberHandler) activeACPAgentServers(ctx context.Context) map[string]acpproxy.AgentServerConfig {
	if h.acpNavHandler != nil && h.acpNavHandler.HasStore() {
		agentServers, err := h.acpNavHandler.AgentServers(ctx)
		if err == nil {
			state := h.agentServersForHost(methods.ACPNavAgentServersState{AgentServers: agentServers})
			return toProxyAgentServers(state.AgentServers)
		}
		slog.Warn("failed to load ACP agent servers from assistant config; falling back to config", "err", err)
	}
	state := h.agentServersForHost(methods.ACPNavAgentServersState{
		AgentServers: toMethodsAgentServers(h.config.ACPAgentServers),
	})
	return toProxyAgentServers(state.AgentServers)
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
		converted[target] = methods.ACPAgentServerBinaryDistribution{
			Archive: binary.Archive,
			SHA256:  binary.SHA256,
			Cmd:     binary.Cmd,
			Args:    binary.Args,
			Env:     binary.Env,
		}
	}
	return converted
}

func toProxyAgentServerBinaries(binaries map[string]methods.ACPAgentServerBinaryDistribution) map[string]acpproxy.AgentServerBinaryDistribution {
	if len(binaries) == 0 {
		return nil
	}
	converted := map[string]acpproxy.AgentServerBinaryDistribution{}
	for target, binary := range binaries {
		converted[target] = acpproxy.AgentServerBinaryDistribution{
			Archive: binary.Archive,
			SHA256:  binary.SHA256,
			Cmd:     binary.Cmd,
			Args:    binary.Args,
			Env:     binary.Env,
		}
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

func (h *CamberHandler) initializeDesktopConversations(host *glsp.Context, version string) error {
	path, err := acpNavDB()
	if err != nil {
		return err
	}
	// The legacy opener creates the application cache directory with the
	// user's umask. Tighten only our own default directory on first opt-in.
	// An explicit DB path must already have a private parent.
	if os.Getenv("CAMBER_ACP_NAV_DB_PATH") == "" {
		dir, err := os.OpenFile(filepath.Dir(path), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_DIRECTORY, 0)
		if err != nil {
			return err
		}
		info, err := dir.Stat()
		if err == nil && info.Mode().Perm()&0077 != 0 {
			if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0022 != 0 {
				err = errors.New("unsafe default navigation cache directory")
			} else {
				err = dir.Chmod(0700)
			}
		}
		err = errors.Join(err, dir.Close())
		if err != nil {
			return err
		}
	}
	lifetime, cancel := context.WithCancel(context.Background())
	instance := os.Getenv("CAMBER_INSTANCE_ID")
	if instance == "" {
		instance = uuid.NewString()
	}
	mode := &desktopConversations{overviewDone: make(chan struct{}), primary: NewPrimaryConversationStreams(lifetime), paired: remoteaccess.NewOwnedStreamRegistry(), instance: instance, cancel: cancel}
	ready := make(chan struct{})
	writer, err := ownedwriter.Open(path, func(canonical string) (ownedwriter.Dispatch, func(), error) {
		// The initial leader opens the store under the election lock. A
		// promoted peer already holds its read handle on the same database.
		err := h.ensureNavStore(lifetime, func(ctx context.Context, _ string) (*acpnav.Store, error) {
			store, err := acpnav.OpenOwned(ctx, canonical)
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
		mode.settings.Store(settings)
		mode.debug = h.acpProxyHandler.EnableOwnedDebug(nil, settings.AgentInvalidated)
		changed := make(chan struct{}, 1)
		var pending sync.Map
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
		connectors, models, settled := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{}, 1)
		wake := func(ch chan struct{}) {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
		mode.connectorChanges.Store(&connectors)
		sessions.OnTurnIdle(func(string) { wake(settled) })
		h.localInferenceHandler.SetOwnedCatalogNotifier(func() { wake(models) })
		refreshDone := make(chan struct{})
		go func() { defer close(refreshDone); settings.WatchSettingsChanges(idle, connectors, models, settled) }()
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
		err = h.ensureNavStore(host.Context, func(ctx context.Context, _ string) (*acpnav.Store, error) {
			store, err := acpnav.OpenOwnedPeer(ctx, writer.Path())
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
	if err == nil && h.remoteAccess != nil {
		err = h.remoteAccess.ConfigureOwnedStreams(mode.paired, mode.capability)
	}
	if err != nil {
		cancel()
		_ = writer.Close()
		return err
	}
	h.acpNavHandler.EnableOwnedProjectionReads()
	h.remoteHub.UseOwnedDelivery()
	h.desktopOwned.Store(mode)
	close(ready)
	go func() {
		defer close(mode.overviewDone)
		var lastAgentRevision int64
		control.RunOwnedOverview(lifetime, h.acpNavHandler, func(change methods.ConversationOverviewDidChange) {
			changes, err := h.acpNavHandler.OwnedAgentChanges(lifetime, lastAgentRevision, change.Revision)
			if err == nil {
				for _, agent := range changes {
					if len(h.acpNavStateForHost(methods.ACPNavState{Conversations: []methods.ACPNavConversation{{AgentServer: agent.AgentServer}}}).Conversations) > 0 {
						h.remoteHub.NotifyAll(methods.ConversationAgentDidChangeMethod, agent)
					}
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
