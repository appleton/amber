package acpproxy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/native"
)

// NativeAvailable checks the launch environment without running the CLI.
func NativeAvailable(name string, overrides map[string]string) bool {
	profile, err := buildProcessEnv(startConfig{native: true, binary: name, env: overrides})
	if err != nil {
		return false
	}
	_, ok := nativeExecutable(name, profile)
	return ok
}

// ReadCodexSubagent uses the parent's configured CLI and profile, including
// CODEX_HOME, even when its interactive provider process is no longer loaded.
func ReadCodexSubagent(ctx context.Context, cfg AgentServerConfig, parent, child, cursor string) ([]map[string]any, string, error) {
	if cfg.Type != "native" || cfg.Command != "codex" {
		return nil, "", errors.New("native Codex history unavailable")
	}
	env, err := buildProcessEnv(startConfig{native: true, binary: "codex", env: cfg.Env})
	if err != nil {
		return nil, "", err
	}
	binary, ok := nativeExecutable("codex", env)
	if !ok {
		return nil, "", errors.New("cannot find the Codex CLI")
	}
	return native.ReadCodexSubagent(ctx, binary, env, parent, child, cursor)
}

func nativeExecutable(provider string, env []string) (string, bool) {
	if path := envValue(env, strings.ToUpper(provider)+"_PATH"); path != "" {
		return path, filepath.IsAbs(path) && isExecutableFile(path)
	}
	// A relative PATH entry can resolve to an executable in an untrusted
	// workspace. Never use it for implicit provider discovery.
	dirs := filepath.SplitList(envValue(env, "PATH"))
	if home := envValue(env, "HOME"); filepath.IsAbs(home) {
		dirs = append(dirs, filepath.Join(home, ".local", "bin"))
	}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
		if provider == "codex" {
			dirs = append(dirs, "/Applications/Codex.app/Contents/Resources")
		}
	}
	// Prefer the user's CLI, even when it was installed after Amber's copy.
	if root := managedRoot(provider); root != "" {
		dirs = append(dirs, filepath.Join(root, "current", "bin"))
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, name := range executableCandidateNames(provider, env) {
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && (runtime.GOOS == "windows" || info.Mode()&0111 != 0) {
				return candidate, true
			}
		}
	}
	return "", false
}

func nativeLaunch(provider string, env []string, args []string) (string, []string, error) {
	if provider != "claude" && provider != "codex" {
		return "", nil, fmt.Errorf("unsupported native provider %q", provider)
	}
	if len(args) > 0 {
		return "", nil, errors.New("native provider commands do not accept adapter arguments")
	}
	executable, ok := nativeExecutable(provider, env)
	if !ok {
		label := "Claude Code"
		if provider == "codex" {
			label = "Codex CLI"
		}
		return "", nil, fmt.Errorf("install %s and make %q available on PATH, then retry", label, provider)
	}
	helper, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	return helper, []string{"native-provider", provider, executable}, nil
}

// Only trust a provider path from our own launch, never agent-reported data.
func (p *process) nativeSnapshot(provider string) (binary string, env []string, dir string, ok bool) {
	helper, args, env, dir, _, ok := p.commandSnapshot("amber-" + provider)
	if !ok || len(args) != 3 || args[0] != "native-provider" || args[1] != provider || !filepath.IsAbs(args[2]) {
		return "", nil, "", false
	}
	self, err := os.Executable()
	if err != nil || helper != self {
		return "", nil, "", false
	}
	return args[2], env, dir, true
}
