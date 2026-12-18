package acpproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os/exec"
	"slices"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"golang.org/x/mod/semver"
)

// LoginCommand uses the same provider CLI and credential environment as the
// initialized adapter. The paired viewer sends only the configured agent name.
func (h *Handler) LoginCommand(agent string) (*exec.Cmd, error) {
	h.mu.Lock()
	proc := h.procs[normalizeServerName(agent)]
	h.mu.Unlock()
	if proc != nil {
		for _, provider := range []string{"claude", "codex"} {
			if binary, env, dir, ok := proc.nativeSnapshot(provider); ok {
				args := []string{"auth", "login", "--claudeai"}
				if provider == "codex" {
					args = []string{"login", "--device-auth"}
				}
				cmd := exec.Command(binary, args...)
				cmd.Dir = dir
				cmd.Env = append(env, "BROWSER=/usr/bin/false")
				return cmd, nil
			}
		}
		for _, provider := range []struct{ names, args []string }{
			{[]string{claudeAgentPackageName, "claude-acp", "claude-code-acp"}, []string{"--cli", "auth", "login", "--claudeai"}},
			{[]string{"@agentclientprotocol/codex-acp"}, []string{"cli", "login", "--device-auth"}},
		} {
			binary, args, env, dir, _, ok := proc.commandSnapshot(provider.names...)
			if ok {
				cmd := exec.Command(binary, append(args, provider.args...)...)
				cmd.Dir = dir
				cmd.Env = append(env, "BROWSER=/usr/bin/false")
				return cmd, nil
			}
		}
		// The original Rust adapter has no bundled CLI passthrough.
		if _, _, env, dir, _, ok := proc.commandSnapshot("codex-acp", "@zed-industries/codex-acp"); ok {
			binary, err := resolveExecutablePath("codex", env)
			if err != nil {
				return nil, errors.New("install the Codex CLI on the server agent's PATH or upgrade to @agentclientprotocol/codex-acp, then try signing in again")
			}
			cmd := exec.Command(binary, "login", "--device-auth")
			cmd.Env, cmd.Dir = append(env, "BROWSER=/usr/bin/false"), dir
			return cmd, nil
		}
	}
	return nil, errors.New("login agent is unavailable; refresh its configuration and try signing in again")
}

// The Claude ACP adapter creates sessions without checking credentials — auth
// failures only surface when a prompt hits the API — so a config-probe
// session/new succeeds even for a logged-out user and the client can never
// learn auth-required state before the first message. The adapter does ship a
// headless escape hatch: running the agent command with `--cli auth status`
// prints `{"loggedIn": bool, "apiProvider": string, ...}` without any
// interaction. For config probes we run that check alongside session/new and
// convert a logged-out result into the standard ACP auth_required error,
// making Claude indistinguishable from agents that gate session/new (pool,
// codex-acp). Remove once the adapter reports auth_required at session/new.

const claudeAgentPackageName = "@agentclientprotocol/claude-agent-acp"
const claudeAuthStatusTimeout = 30 * time.Second

type verifyClaudeLoginKey struct{}

// WithClaudeLoginVerification requests a fresh, conclusive status from Claude
// when a daemon checks an agent that previously reported being signed out.
func WithClaudeLoginVerification(ctx context.Context) context.Context {
	return context.WithValue(ctx, verifyClaudeLoginKey{}, true)
}

type claudeAuthStatus struct {
	LoggedIn    bool   `json:"loggedIn"`
	AuthMethod  string `json:"authMethod"`
	APIProvider string `json:"apiProvider"`
}

// maybeProbeClaudeAuthStatus starts a background auth-status check for a
// config-probe session/new against the Claude adapter. It returns nil when the
// check does not apply (not a probe, not Claude, no client-facing auth methods,
// or a previous check on this subprocess already verified a usable state —
// login or a non-first-party provider); otherwise it returns a channel that
// yields either an auth_required error to surface in place of the session/new
// result, or nil to proceed. Ordinary discovery tolerates an inconclusive
// status check. Verifying a server login requires a readable status document.
func (h *Handler) maybeProbeClaudeAuthStatus(ctx context.Context, proc *process, agentServer string, meta any) <-chan error {
	verify, _ := ctx.Value(verifyClaudeLoginKey{}).(bool)
	if !isConfigProbeSession(meta) || (!verify && !proc.needsClaudeAuthStatusCheck()) {
		return nil
	}
	binary, args, env, dir, snapshotCmd, ok := proc.commandSnapshot(claudeAgentPackageName, "claude-acp", "claude-code-acp")
	if !ok {
		return nil
	}

	result := make(chan error, 1)
	go func() {
		// Keep the parent's cancellation: if session/new fails or the client
		// cancels, nobody reads this result and the spawned status process
		// should die with the request rather than run out its timeout.
		statusCtx, cancel := context.WithTimeout(ctx, claudeAuthStatusTimeout)
		defer cancel()

		cmd := exec.CommandContext(statusCtx, binary, append(args, "--cli", "auth", "status")...)
		configureProcessCommand(cmd)
		cmd.Env = env
		cmd.Dir = dir
		cmd.Cancel = func() error { return killProcessTree(cmd) }
		cmd.WaitDelay = time.Second
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		// A logged-out status exits non-zero, so only treat the run as failed
		// when stdout carries no parseable status document.
		runErr := cmd.Run()

		var status claudeAuthStatus
		if err := json.Unmarshal(stdout.Bytes(), &status); err != nil {
			slog.Warn("acpproxy: claude auth status check inconclusive",
				"server", agentServer, "runErr", runErr, "parseErr", err)
			if verify {
				result <- errors.New("could not verify the server login with Claude. Check the login terminal and the daemon user's credential store, then check login again")
			} else {
				result <- nil
			}
			return
		}
		if status.LoggedIn {
			proc.markClaudeAuthStatusVerified(snapshotCmd)
			result <- nil
			return
		}
		// A non-first-party provider (Bedrock, Vertex, gateway) can be usable
		// without a Claude login; never block those. That routing is stable
		// configuration, not a login state that can change out from under a
		// live subprocess, so cache it exactly like a positive login result —
		// otherwise every recurring config probe respawns this 30s subprocess
		// for no reason.
		if status.APIProvider != "" && status.APIProvider != "firstParty" {
			proc.markClaudeAuthStatusVerified(snapshotCmd)
			result <- nil
			return
		}
		slog.Info("acpproxy: claude reports logged out; converting config probe to auth_required",
			"server", agentServer)
		result <- preserveACPError("acpproxy: claude auth status",
			acpsdk.NewAuthRequired(map[string]string{
				"message": "Log in to Claude to start a session.",
			}))
	}()
	return result
}

// needsClaudeAuthStatusCheck reports whether the running subprocess is the
// Claude ACP adapter with client-facing auth methods and no usable auth check
// recorded for this subprocess instance yet. Only usable results (a login or
// a non-first-party provider) are cached (on the process, cleared on
// restart): a logged-out firstParty user may log in through the terminal auth
// flow without the adapter restarting, so that result must be re-checked on
// the next probe.
func (p *process) needsClaudeAuthStatusCheck() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.claudeAuthVerified || p.initResp == nil {
		return false
	}
	if p.initResp.AgentInfo == nil || p.initResp.AgentInfo.Name != claudeAgentPackageName {
		return false
	}
	// No auth methods means the adapter hid auth on purpose (e.g. Bedrock or
	// Vertex routing) — there is nothing the user could log in to.
	return len(p.initResp.AuthMethods) > 0
}

// claudeSteeredPromptSettlesEarlyBefore is the first Claude adapter version
// (@agentclientprotocol/claude-agent-acp) that holds a steered session/prompt
// open itself. Versions 0.61.0 through 0.64.x settled the prompt at the
// interrupted generation's result and streamed the steered continuation
// afterwards, so the helper extends the turn by counting terminal usage
// trailers. From 0.65.0 the adapter settles only after the steered work's
// result and the SDK idle (a steer during a tool call can even join the
// running cycle, yielding a single result), so the prompt response ends the
// logical turn and trailer counting would wait forever.
const claudeSteeredPromptSettlesEarlyBefore = "v0.65.0"

// claudeSettlesSteeredPromptEarly reports whether this is a Claude adapter that
// returns from session/prompt before a steered continuation finishes. A
// missing or invalid version reports false: ending at the prompt response is
// safer than a turn that never completes. The identity check reads the
// adapter's own name, never the user-configured server name.
func (p *process) claudeSettlesSteeredPromptEarly() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.initResp == nil || p.initResp.AgentInfo == nil || p.initResp.AgentInfo.Name != claudeAgentPackageName {
		return false
	}
	version := "v" + p.initResp.AgentInfo.Version
	return semver.IsValid(version) && semver.Compare(version, claudeSteeredPromptSettlesEarlyBefore) < 0
}

// markClaudeAuthStatusVerified records a positive result, but only when the
// subprocess the status command was snapshotted from is still the live one: a
// restart in between means the result describes a dead process and must not
// exempt its replacement from checking.
func (p *process) markClaudeAuthStatusVerified(snapshotCmd *exec.Cmd) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.cmd != snapshotCmd {
		return
	}
	p.claudeAuthVerified = true
}

// commandSnapshot verifies the adapter's reported identity and copies its
// launch parameters under the same lock. The returned cmd identifies the
// subprocess the snapshot belongs to.
func (p *process) commandSnapshot(agentNames ...string) (binary string, args []string, env []string, dir string, cmd *exec.Cmd, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if !p.isRunningLocked() || p.cmd == nil || len(p.cmd.Args) == 0 ||
		p.initResp == nil || p.initResp.AgentInfo == nil ||
		!slices.Contains(agentNames, p.initResp.AgentInfo.Name) {
		return "", nil, nil, "", nil, false
	}
	return p.cmd.Args[0], append([]string{}, p.cmd.Args[1:]...), append([]string{}, p.cmd.Env...), p.cmd.Dir, p.cmd, true
}
