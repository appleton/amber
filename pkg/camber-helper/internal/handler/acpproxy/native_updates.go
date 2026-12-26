package acpproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/methods"
	"golang.org/x/mod/semver"
)

// NativeOffers never installs or changes provider settings. A missing CLI
// needs no network request until the user actually chooses Install.
func NativeOffers(ctx context.Context, profiles methods.ACPAgentServers) []methods.NativeProviderOffer {
	offers := []methods.NativeProviderOffer{}
	for _, provider := range []string{"claude", "codex"} {
		for id, config := range nativeProfiles(profiles, provider) {
			plan, err := nativePlan(ctx, id, config)
			if err == nil && plan.offer.Action != "" {
				offers = append(offers, plan.offer)
			}
		}
	}
	return offers
}

// Recompute ownership, version and download location on the helper. Never
// accept an executable, environment, package URL or digest from the webview.
func InstallNativeProvider(ctx context.Context, profiles methods.ACPAgentServers, req methods.NativeProviderOffer) error {
	if (req.Provider != "codex" && req.Provider != "claude") || (req.Action != "install" && req.Action != "update") {
		return errors.New("invalid CLI request")
	}
	config, ok := nativeProfiles(profiles, req.Provider)[req.AgentServer]
	if !ok {
		return errors.New("CLI profile changed")
	}
	// Separate desktop helper processes can share this user's installation.
	root := managedRoot(req.Provider)
	if root == "" {
		return errors.New("unsupported platform")
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(root, ".install.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.New("another CLI installation is in progress")
	}
	plan, err := nativePlan(ctx, req.AgentServer, config)
	if err != nil {
		return err
	}
	if plan.offer != req {
		return errors.New("CLI or release changed. Check for updates again")
	}
	if req.Action == "install" {
		plan.release, err = latestNativeRelease(ctx, req.Provider, plan.channel)
		if err != nil {
			return err
		}
	}
	if plan.managed {
		if err := plan.install(ctx); err != nil {
			return err
		}
	} else {
		// Only the vendor's standard standalone installation can update itself.
		timeout, cancel := context.WithTimeout(ctx, registryDownloadTimeout)
		defer cancel()
		cmd := exec.CommandContext(timeout, plan.binary, "update")
		cmd.Dir, cmd.Env = envValue(plan.env, "HOME"), plan.env
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s update failed. Run %s update in Terminal for details: %w", req.Provider, req.Provider, err)
		}
	}
	path, ok := nativeExecutable(req.Provider, plan.env)
	if !ok {
		return errors.New("installed CLI could not be located")
	}
	version, err := signedVersion(ctx, req.Provider, path)
	if err != nil {
		return err
	}
	if semver.Compare("v"+version, "v"+plan.release.version) < 0 {
		return errors.New("the selected CLI still reports the old version")
	}
	return nil
}

func nativeProfiles(profiles methods.ACPAgentServers, provider string) methods.ACPAgentServers {
	result := methods.ACPAgentServers{}
	for id, config := range profiles {
		if config.Type == "native" && config.Command == provider {
			result[id] = config
		}
	}
	id := provider + "-native"
	if _, conflict := profiles[id]; !conflict && len(result) == 0 {
		result[id] = methods.ACPAgentServerConfig{Type: "native", Command: provider}
	}
	return result
}

type nativeInstallPlan struct {
	offer           methods.NativeProviderOffer
	release         nativeRelease
	binary, channel string
	env             []string
	managed         bool
}

func nativePlan(ctx context.Context, id string, cfg methods.ACPAgentServerConfig) (nativeInstallPlan, error) {
	provider := cfg.Command
	p := nativeInstallPlan{offer: methods.NativeProviderOffer{AgentServer: id, Provider: provider}, channel: "latest"}
	env, err := buildProcessEnv(startConfig{native: true, binary: provider, env: cfg.Env})
	if err != nil {
		return p, err
	}
	p.env = env
	path, exists := nativeExecutable(provider, env)
	override := envValue(env, strings.ToUpper(provider)+"_PATH") != ""
	if provider == "claude" {
		channel, disabled := claudeUpdateSettings(env)
		p.channel = channel
		if exists && disabled {
			return p, nil
		}
	}
	if !exists {
		if !override && managedRoot(provider) != "" {
			p.managed = true
			p.offer.Action = "install"
		}
		return p, nil
	}
	version, err := signedVersion(ctx, provider, path)
	if err != nil {
		return p, err
	}
	release, err := latestNativeRelease(ctx, provider, p.channel)
	if err != nil {
		return p, err
	}
	if semver.Compare("v"+version, "v"+release.version) >= 0 {
		return p, nil
	}
	p.offer.CurrentVersion, p.offer.Version = version, release.version
	p.release, p.binary = release, path
	p.offer.Action = "guide"
	p.managed = isManagedCLI(path, provider)
	if !override && (p.managed || standaloneCLI(provider, path, env, version)) {
		p.offer.Action = "update"
	}
	return p, nil
}

func claudeUpdateSettings(env []string) (string, bool) {
	dir := envValue(env, "CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(envValue(env, "HOME"), ".claude")
	}
	var settings struct {
		Channel string            `json:"autoUpdatesChannel"`
		Env     map[string]string `json:"env"`
	}
	if filepath.IsAbs(dir) {
		if data, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
			if json.Unmarshal(data, &settings) != nil {
				return "latest", true
			}
		}
	}
	if settings.Channel == "" {
		settings.Channel = "latest"
	}
	for _, key := range []string{"DISABLE_AUTOUPDATER", "DISABLE_UPDATES", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"} {
		for _, v := range []string{envValue(env, key), settings.Env[key]} {
			if v == "1" || strings.EqualFold(v, "true") {
				return settings.Channel, true
			}
		}
	}
	return settings.Channel, false
}

func standaloneCLI(provider, path string, env []string, version string) bool {
	home, err := os.UserHomeDir()
	if err != nil || envValue(env, "HOME") != home || path != filepath.Join(home, ".local", "bin", provider) {
		return false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	if provider == "claude" {
		return real == filepath.Join(home, ".local", "share", "claude", "versions", version)
	}
	// codex update can restart the user's managed app-server. Leave daemon,
	// nonstandard home, app bundle and package manager installs to their owner.
	root := filepath.Join(home, ".codex")
	if d := envValue(env, "CODEX_HOME"); d != "" && d != root {
		return false
	}
	if _, err := os.Stat(filepath.Join(root, "packages", "app-server-daemon")); !os.IsNotExist(err) {
		return false
	}
	current := filepath.Join(root, "packages", "standalone", "current", "bin", "codex")
	expected, err := filepath.EvalSymlinks(current)
	return err == nil && expected == real && strings.HasPrefix(real, filepath.Join(root, "packages", "standalone", "releases")+string(filepath.Separator))
}

func signedVersion(ctx context.Context, provider, path string) (string, error) {
	// Never execute arbitrary wrappers on a background update check.
	timeout, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req := map[string]string{
		"codex":  `anchor apple generic and certificate leaf[subject.OU] = "2DC432GLL2" and identifier "codex"`,
		"claude": `anchor apple generic and certificate leaf[subject.OU] = "Q6L2SF6YDW" and identifier "com.anthropic.claude-code"`,
	}[provider]
	binary, err := filepath.EvalSymlinks(path)
	if err != nil || req == "" || !filepath.IsAbs(binary) {
		return "", errors.New("invalid CLI path")
	}
	if err = exec.CommandContext(timeout, "/usr/bin/codesign", "--verify", "--strict", "-R="+req, binary).Run(); err != nil {
		return "", fmt.Errorf("could not verify %s signature: %w", provider, err)
	}
	dir, err := os.MkdirTemp("", "amber-cli-version-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	cmd := exec.CommandContext(timeout, binary, "--version")
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "DISABLE_UPDATES=1"}
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("checking %s version: %w", provider, err)
	}
	parts := strings.Fields(strings.TrimPrefix(string(out), "codex-cli "))
	if len(parts) == 0 || !stableVersion(parts[0]) {
		return "", fmt.Errorf("unrecognized %s version", provider)
	}
	return parts[0], nil
}

func managedRoot(provider string) string {
	base, err := os.UserConfigDir()
	if runtime.GOOS != "darwin" || err != nil || !filepath.IsAbs(base) || (provider != "codex" && provider != "claude") {
		return ""
	}
	return filepath.Join(base, "Amber", "native-providers", provider)
}

func isManagedCLI(path, provider string) bool {
	root := managedRoot(provider)
	return root != "" && path == filepath.Join(root, "current", "bin", provider)
}

func (p nativeInstallPlan) install(ctx context.Context) error {
	provider := p.offer.Provider
	root := managedRoot(provider)
	stage, err := os.MkdirTemp(root, ".install-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	dir := filepath.Join(stage, "package")
	if err = p.release.download(ctx, provider, dir); err != nil {
		return err
	}
	version, err := signedVersion(ctx, provider, filepath.Join(dir, "bin", provider))
	if err != nil {
		return err
	}
	if version != p.release.version {
		return errors.New("downloaded CLI version does not match release")
	}
	if provider == "codex" {
		for _, name := range []string{"bin/codex-code-mode-host", "bin/codex-exec-server", "codex-path/rg"} {
			if !isExecutableFile(filepath.Join(dir, name)) {
				return fmt.Errorf("incomplete Codex package: missing %s", name)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	selected, found := nativeExecutable(provider, p.env)
	if found != (p.offer.Action == "update") || (found && !isManagedCLI(selected, provider)) {
		return errors.New("CLI changed during download")
	}
	if found {
		v, err := signedVersion(ctx, provider, selected)
		if err != nil || v != p.offer.CurrentVersion {
			return errors.New("CLI version changed during download")
		}
	}
	return activateNative(root, stage, version)
}

// Stage and switch on one volume. Preserve the previous package so an
// interrupted download or failed verification cannot break the active CLI.
func activateNative(root, stage, version string) error {
	current := filepath.Join(root, "current")
	previous := filepath.Join(root, "previous")
	old, err := os.Readlink(current)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	expired, _ := os.Readlink(previous)
	link := filepath.Join(stage, "link")
	if old != "" {
		if err = os.Symlink(old, link); err != nil {
			return err
		}
		if err = os.Rename(link, previous); err != nil {
			return err
		}
	}
	name := "release-" + version + "-" + strings.TrimPrefix(filepath.Base(stage), ".install-")
	if err = os.Symlink(name, link); err != nil {
		return err
	}
	dest := filepath.Join(root, name)
	if err = os.Rename(filepath.Join(stage, "package"), dest); err != nil {
		return err
	}
	if err = os.Rename(link, current); err != nil {
		_ = os.RemoveAll(dest)
		return err
	}
	if old != "" && expired != old && expired != name && filepath.Base(expired) == expired && strings.HasPrefix(expired, "release-") {
		_ = os.RemoveAll(filepath.Join(root, expired))
	}
	return nil
}
