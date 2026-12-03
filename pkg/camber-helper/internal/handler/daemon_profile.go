package handler

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpregistry"
	"github.com/appleton/camber/pkg/camber-helper/internal/keychainstatus"
)

const keychainLoginHint = "Keychain-backed agent logins can appear signed out. Run the supplied LaunchAgent in the logged-in Aqua session, run security unlock-keychain in the launching shell, or configure a token in the agent environment such as CLAUDE_CODE_OAUTH_TOKEN from claude setup-token."

func daemonKeychainWarning(ctx context.Context) string {
	return sessionWarning(runtime.GOOS, func() bool {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "/bin/launchctl", "managername").Output()
		return err == nil && strings.TrimSpace(string(out)) == "Aqua"
	}, keychainstatus.LoginReadable)
}

func (h *CamberHandler) daemonDoctor(ctx context.Context) map[string]any {
	report := h.remoteTerminals.TerminalDiagnostics()
	live := []string{}
	for _, tab := range h.remoteTerminals.List("") {
		if tab.ExitCode == nil {
			live = append(live, tab.ID)
		}
	}
	report["liveTerminals"] = live
	if runtime.GOOS == "darwin" {
		report["loginKeychainReadable"] = keychainstatus.LoginReadable()
	} else {
		report["loginKeychainReadable"] = nil
	}
	agents := map[string]string{}
	for name, cfg := range h.activeACPAgentServers(ctx) {
		agents[name] = acpproxy.DiagnosticCommand(name, cfg)
	}
	report["agentCommands"] = agents
	return report
}

func sessionWarning(platform string, aqua, readable func() bool) string {
	if platform == "darwin" && (!aqua() || !readable()) {
		return keychainLoginHint
	}
	return ""
}

func (h *CamberHandler) watchDaemonAgentPaths(ctx context.Context, config string) func() {
	previous, _ := os.Stat(config)
	warnDaemonAgentPaths(h.activeACPAgentServers(ctx))
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				current, _ := os.Stat(config)
				if current == nil {
					previous = nil
					continue
				}
				if previous == nil || !os.SameFile(previous, current) || current.Size() != previous.Size() || current.ModTime() != previous.ModTime() {
					warnDaemonAgentPaths(h.activeACPAgentServers(ctx))
				}
				previous = current
			}
		}
	}()
	return func() { cancel(); <-done }
}

func warnDaemonAgentPaths(agents map[string]acpproxy.AgentServerConfig) {
	target, _ := acpregistry.BinaryTarget(runtime.GOOS, runtime.GOARCH)
	for name, agent := range agents {
		if binary, ok := agent.Binary[target]; ok {
			// The executable in a registry archive is installed lazily. Validate
			// the settings that will apply once this platform's binary is selected.
			env := make(map[string]string)
			maps.Copy(env, agent.Env)
			maps.Copy(env, binary.Env)
			agent.Env, agent.Args = env, binary.Args
		} else if agent.Command != "" {
			if _, err := exec.LookPath(agent.Command); err != nil {
				slog.Warn("Agent command is not executable on the daemon PATH", "agent", name, "command", agent.Command)
			}
		}
		// Identify the setting without printing env values or argument contents.
		check := func(setting, value string) {
			if filepath.IsAbs(value) {
				if _, err := os.Stat(value); err != nil {
					slog.Warn("Agent path is missing or inaccessible on this server", "agent", name, "setting", setting)
				}
			}
		}
		for k, v := range agent.Env {
			switch k {
			case "PATH", "PYTHONPATH", "NODE_PATH", "GOPATH", "MANPATH":
				for _, path := range filepath.SplitList(v) {
					check("env."+k, path)
				}
			default:
				check("env."+k, v)
			}
		}
		for i, arg := range agent.Args {
			if strings.HasPrefix(arg, "-") {
				if _, v, ok := strings.Cut(arg, "="); ok {
					arg = v
				}
			}
			check(fmt.Sprintf("args[%d]", i), arg)
		}
	}
}
