package handler

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"
	pkgerrors "github.com/pkg/errors"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/appleton/camber/pkg/camber-helper/internal/filesystem"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/control"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/appleton/camber/pkg/common/userconfig"
	"github.com/appleton/camber/pkg/common/version"
)

const DefaultServePort = 17874

// Serve initializes the dedicated helper and exposes its owned conversations.
func Serve(parent context.Context, opts ServeOptions) error {
	if opts.Daemon {
		return serveDaemon(parent, opts)
	}
	token := opts.Token
	if token == "" {
		token = os.Getenv("CAMBER_SERVE_TOKEN")
	}
	if err := os.Unsetenv("CAMBER_SERVE_TOKEN"); err != nil {
		return pkgerrors.Wrap(err, "remove CAMBER_SERVE_TOKEN from subprocess environment")
	}
	opts.Token = ""
	if err := validateServeOptions(&opts, token); err != nil {
		return err
	}
	// Prepare before acquiring this process's writer lease; otherwise the
	// migration guard would correctly refuse our own live standalone store.
	if err := userconfig.PrepareStorage(opts.StateDir); err != nil {
		return err
	}

	dir, unlock, err := lockServeStateDir(opts.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	opts.StateDir = dir

	navPath, err := prepareServeNavDB(dir)
	if err != nil {
		return err
	}
	// Hold the same election lock used by a desktop sidecar opening this database.
	releaseWriter, err := lockServeFile(navPath + ".owned.lock")
	if err != nil {
		return err
	}
	defer releaseWriter()

	previousNavPath, hadNavPath := os.LookupEnv(navPathOverride)
	if err := os.Setenv(navPathOverride, navPath); err != nil {
		return pkgerrors.Wrap(err, "set standalone navigation database path")
	}
	defer func() {
		if hadNavPath {
			_ = os.Setenv(navPathOverride, previousNavPath)
		} else {
			_ = os.Unsetenv(navPathOverride)
		}
	}()

	streams := remoteaccess.NewOwnedStreamRegistry()
	opts.Streams = streams
	h := NewWithOptions(&opts)
	defer func() { _ = h.shutdown(nil) }()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()

	// Standalone has a single listener. Initialization normally starts pprof.
	h.pprofStarted.Do(func() {})
	initCtx := &glsp.Context{
		Context: ctx,
		Notify:  func(context.Context, string, any) error { return nil },
		Call: func(context.Context, string, any, any) error {
			return errors.New("headless helper has no primary client")
		},
	}
	if _, err := h.initialize(initCtx, &protocol.InitializeParams{
		InitializationOptions: map[string]any{"assistantEnvironment": "production"},
	}); err != nil {
		return pkgerrors.Wrap(err, "initialize standalone helper")
	}
	if err := h.initialized(initCtx, &protocol.InitializedParams{}); err != nil {
		return pkgerrors.Wrap(err, "finish standalone initialization")
	}
	if err := h.prepareOwnedDriver(ctx, &opts); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}

	srv, err := remoteaccess.NewOwnedServer(remoteaccess.Options{
		StatePath: filepath.Join(dir, "remote-access.json"),
		Dispatch: func(origin string, req *glsp.Context) (any, bool, bool, error) {
			return h.handleCore(req, origin)
		},
		IsConcurrentMethod: h.IsConcurrentMethod,
	}, streams, token, opts.WebOrigin)
	if err != nil {
		return err
	}
	return srv.ServeOwned(ctx, opts.Port)
}

func (h *CamberHandler) prepareOwnedDriver(ctx context.Context, opts *ServeOptions) error {
	if err := h.controlHandler.RecoverOwned(ctx); err != nil {
		return pkgerrors.Wrap(err, "recover owned conversations")
	}
	if opts.SeedID != "" {
		return pkgerrors.Wrap(h.controlHandler.SeedOwned(ctx, opts.SeedID, opts.Agent, opts.Workspace), "seed owned conversation")
	}
	return nil
}

func validateServeOptions(opts *ServeOptions, token string) error {
	if decoded, err := hex.DecodeString(token); err != nil || len(decoded) < 32 {
		return pkgerrors.New("CAMBER_SERVE_TOKEN must contain at least 32 random bytes encoded as hex")
	}
	if opts.StateDir == "" {
		return pkgerrors.New("--state-dir is required")
	}
	if opts.Port == 0 {
		opts.Port = DefaultServePort
	}
	if opts.Port < 1 || opts.Port > 65535 {
		return pkgerrors.New("--port must be between 1 and 65535")
	}
	if opts.SeedID != "" || opts.Agent != "" || opts.Workspace != "" {
		if opts.SeedID == "" || opts.Agent == "" || !filepath.IsAbs(opts.Workspace) {
			return pkgerrors.New("--seed, --agent, and an absolute --workspace must be supplied together")
		}
	}
	if origin := opts.WebOrigin; origin != "" {
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
			u.Hostname() == "" || origin != u.Scheme+"://"+u.Host {
			return pkgerrors.New("--web-origin must be an HTTP or HTTPS origin without a path")
		}
	}
	return nil
}

func lockServeStateDir(path string) (string, func(), error) {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return "", nil, pkgerrors.Wrap(err, "create serve state directory")
	}
	dir, err := filepath.Abs(path)
	if err != nil {
		return "", nil, pkgerrors.WithStack(err)
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", nil, pkgerrors.Wrap(err, "resolve serve state directory")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", nil, pkgerrors.WithStack(err)
	}
	if !info.IsDir() || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return "", nil, fmt.Errorf("--state-dir %q must be a directory owned by the service account", dir)
	}
	if info.Mode().Perm() != 0700 {
		quoted := "'" + strings.ReplaceAll(dir, "'", "'\\''") + "'"
		return "", nil, fmt.Errorf("--state-dir %q must be a private directory (mode 0700), current mode %04o; run: chmod 0700 %s", dir, info.Mode().Perm(), quoted)
	}

	release, err := lockServeFile(filepath.Join(dir, ".camber-serve.lock"))
	return dir, release, err
}

// InitDaemonProfile initializes a profile without replacing an operator's configuration.
func InitDaemonProfile(path string) error {
	dir, release, err := lockServeStateDir(path)
	if err != nil {
		return err
	}
	defer release()
	config := filepath.Join(dir, "assistant.json")
	if info, err := os.Lstat(config); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%q must be a regular file", config)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Publish a complete file exclusively, even if another tool creates one during init.
	tmp, err := os.CreateTemp(dir, ".assistant-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(`{
  "$comment": "Configure ACP agents installed on this server. Each custom entry needs type custom and a command on the service PATH.",
  "agent_servers": {}
}
`)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Link(tmp.Name(), config)
}

func lockServeFile(lockPath string) (func(), error) {
	file, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, pkgerrors.Wrap(err, "open serve lock")
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		return nil, pkgerrors.Wrap(err, "acquire serve lock")
	}
	return func() { _ = file.Close() }, nil
}

func prepareServeNavDB(dir string) (string, error) {
	cacheDir, err := filesystem.CamberCacheDir()
	if err != nil {
		return "", pkgerrors.Wrap(err, "locate desktop navigation database")
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		return "", pkgerrors.WithStack(err)
	}
	cacheInfo, err := os.Stat(cacheDir)
	if err != nil {
		return "", pkgerrors.WithStack(err)
	}
	if os.SameFile(dirInfo, cacheInfo) {
		return "", pkgerrors.New("--state-dir must be separate from the desktop cache directory")
	}

	navPath := filepath.Join(dir, "owned-nav.db")
	for _, path := range []string{navPath, navPath + "-wal", navPath + "-shm", filepath.Join(dir, "remote-access.json")} {
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", pkgerrors.WithStack(err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return "", pkgerrors.Errorf("serve state file must be a private regular file: %s", path)
		}
	}
	navInfo, err := os.Stat(navPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	legacy := filepath.Join(cacheDir, acpnav.DBName+".db")
	for _, source := range []string{legacy, os.Getenv(navPathOverride)} {
		if source == "" {
			continue
		}
		for _, profile := range []string{source, acpnav.DesktopStorePath(source)} {
			absolute, err := filepath.Abs(profile)
			if err != nil {
				return "", err
			}
			if absolute == navPath {
				return "", pkgerrors.New("standalone navigation database resolves to the desktop database")
			}
			desktopInfo, err := os.Stat(profile)
			if err == nil && navInfo != nil && os.SameFile(navInfo, desktopInfo) {
				return "", pkgerrors.New("standalone navigation database resolves to the desktop database")
			}
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return "", pkgerrors.Wrap(err, "check desktop navigation database")
			}
		}
	}
	file, err := os.OpenFile(navPath, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", pkgerrors.Wrap(err, "open standalone navigation database")
	}
	return navPath, file.Close()
}

// Resolve the daemon config once, through directories where only the operator
// (or root) can replace entries. Root-owned sticky ancestors include /tmp.
func daemonConfigPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return "", err
	}
	for dir := parent; ; dir = filepath.Dir(dir) {
		info, err := os.Stat(dir)
		if err != nil {
			return "", err
		}
		uid := int(info.Sys().(*syscall.Stat_t).Uid)
		stickyAncestor := dir != parent && uid == 0 && info.Mode()&os.ModeSticky != 0
		if !info.IsDir() || (uid != 0 && uid != os.Geteuid()) || (info.Mode().Perm()&0022 != 0 && !stickyAncestor) {
			return "", fmt.Errorf("--agent-config directory %q must be protected from other users", dir)
		}
		if dir == filepath.Dir(dir) {
			break
		}
	}
	path = filepath.Join(parent, filepath.Base(abs))
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	uid := int(info.Sys().(*syscall.Stat_t).Uid)
	if !info.Mode().IsRegular() || (uid != 0 && uid != os.Geteuid()) || info.Mode().Perm()&0022 != 0 {
		return "", fmt.Errorf("--agent-config %q must be a regular file protected from other users", path)
	}
	return path, nil
}

func serveDaemon(ctx context.Context, opts ServeOptions) error {
	if opts.TerminalShell != "" {
		if !filepath.IsAbs(opts.TerminalShell) {
			return fmt.Errorf("--terminal-shell requires an absolute path")
		}
		if _, err := exec.LookPath(opts.TerminalShell); err != nil {
			return fmt.Errorf("--terminal-shell: %w", err)
		}
	}
	dir, unlock, err := lockServeStateDir(opts.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	if opts.AgentConfig == "" {
		opts.AgentConfig = filepath.Join(dir, "assistant.json")
	}
	config, err := daemonConfigPath(opts.AgentConfig)
	if err != nil {
		return err
	}
	for _, key := range []string{"CAMBER_SERVE_TOKEN", "CAMBER_CALLER_TOKEN"} {
		if err := os.Unsetenv(key); err != nil {
			return err
		}
	}
	// All provider processes inherit these paths from their owning daemon.
	for name, path := range map[string]string{
		"CAMBER_SECRET_STORE_DIR":           filepath.Join(dir, "secrets"),
		"CAMBER_ACP_NPM_CACHE_DIR":          filepath.Join(dir, "npm-cache"),
		"CAMBER_INSTANCE_ID":                uuid.NewString(),
		"CAMBER_SKIP_LOGIN_SHELL":           "1",
		navPathOverride:                     filepath.Join(dir, "nav.db"),
		"CAMBER_ASSISTANT_CONFIG_PATH":      config,
		"CAMBER_CONTROL_DIR":                filepath.Join(dir, "control"),
		"CAMBER_REMOTE_ACCESS_STATE":        filepath.Join(dir, "remote-access.json"),
		"CAMBER_ACP_AGENTS_DIR":             filepath.Join(dir, "agents"),
		"CAMBER_SHELL_ENV_CACHE_PATH":       filepath.Join(dir, "shell.json"),
		"CAMBER_LOCAL_INFERENCE_MODELS_DIR": filepath.Join(dir, "models"),
		"CAMBER_VOICE_INPUT_MODELS_DIR":     filepath.Join(dir, "speech-models"),
	} {
		if err := os.Setenv(name, path); err != nil {
			return err
		}
	}
	h := NewWithOptions(&opts)
	h.daemonKeychainHint = daemonKeychainWarning(ctx)
	if h.daemonKeychainHint != "" {
		slog.Warn(h.daemonKeychainHint)
	}
	tools := h.controlTools()
	tools.MCPServers = daemonMCPServers{tools.MCPServers}
	h.controlHandler.SetTools(tools)
	defer h.shutdown(nil)
	h.pprofStarted.Do(func() {})
	host := &glsp.Context{Context: ctx, Call: daemonHostCall, Notify: h.remoteHub.WrapNotify(remoteaccess.PrimaryOrigin, func(context.Context, string, any) error { return nil })}
	if _, err := h.initialize(host, &protocol.InitializeParams{InitializationOptions: map[string]any{"assistantEnvironment": "production", "assistantHost": "desktop"}}); err != nil {
		return err
	}
	if h.remoteAccess == nil {
		return fmt.Errorf("cannot open daemon remote access profile")
	}
	stopWatching := h.watchDaemonAgentPaths(ctx, config)
	defer stopWatching()
	mode := h.desktopOwned.Load()
	stopControl, err := remoteaccess.StartDaemonControl(ctx, filepath.Join(dir, "control"), mode.instance, version.Human(), func(ctx context.Context, params json.RawMessage) (any, error) {
		req := *host
		req.Method = methods.ControlDispatchMethod
		req.Params = params
		ctx = methods.WithClientOrigin(ctx, methods.PrimaryClientOrigin)
		_, result, err := h.handleDesktopConversation(ctx, mode, &req, methods.PrimaryClientOrigin)
		return result, err
	})
	if err != nil {
		return err
	}
	defer stopControl()
	bind := remoteaccess.BindLoopback
	if opts.Tailscale {
		bind = remoteaccess.BindTailscale
	}
	return h.remoteAccess.ServeDaemon(ctx, filepath.Join(dir, "operator.sock"), bind, opts.ListenIP, opts.Port, h.daemonDoctor)
}

// Keep the normal local CLI caller checks. Once admitted, a command that
// needs a browser on the helper machine gets an immediate typed result.
type daemonMCPServers struct{ control.MCPServerTools }

func (daemonMCPServers) Authenticate(context.Context, *methods.MCPServersAuthenticateParams, *glsp.Context) (*methods.MCPServersAuthenticateOutput, error) {
	return nil, conversationError(methods.ConversationReasonUnsupported)
}

func daemonHostCall(_ context.Context, method string, _ any, result any) error {
	switch method {
	case "camber/searchSymbolDefinitions":
		if result != nil {
			return json.Unmarshal([]byte(`{"defs":[]}`), result)
		}
		return nil
	case "camber/getDiagnostics":
		if result != nil {
			return json.Unmarshal([]byte(`{"diagnostics":[]}`), result)
		}
		return nil
	case "workspace/configuration":
		if result != nil {
			return json.Unmarshal([]byte("[]"), result)
		}
		return nil
	case "window/workDoneProgress/create", "client/registerCapability":
		return nil
	default:
		return conversationError(methods.ConversationReasonUnsupported)
	}
}
