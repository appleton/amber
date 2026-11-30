package handler

import (
	"context"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"syscall"

	pkgerrors "github.com/pkg/errors"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/appleton/camber/pkg/camber-helper/internal/filesystem"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
)

const DefaultServePort = 17874

// Serve initializes the dedicated helper and exposes its owned conversations.
func Serve(parent context.Context, opts ServeOptions) error {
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
	if h.ownedDriver == nil {
		return errors.New("standalone conversation driver unavailable")
	}
	if err := h.ownedDriver.RecoverOwned(ctx); err != nil {
		return pkgerrors.Wrap(err, "recover owned conversations")
	}
	if opts.SeedID != "" {
		return pkgerrors.Wrap(h.ownedDriver.SeedOwned(ctx, opts.SeedID, opts.Agent, opts.Workspace), "seed owned conversation")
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
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return "", nil, pkgerrors.New("--state-dir must be a private directory (mode 0700)")
	}

	release, err := lockServeFile(filepath.Join(dir, ".camber-serve.lock"))
	return dir, release, err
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
