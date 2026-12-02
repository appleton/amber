package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/tliron/glsp"
)

type OwnedAgentSnapshot = methods.ConversationAgentStateResult

type ownedAgentState struct {
	authGeneration  *acpproxy.OwnedCaptureGeneration
	probeSession    string
	probeGeneration *acpproxy.OwnedCaptureGeneration
	generation      atomic.Int64
	revision        atomic.Int64
	mu              sync.Mutex
	state           *OwnedAgentSnapshot
	cacheInvalid    bool
	picks           map[string]any
}

// ConfigureDaemonLogin selects server-side login guidance before the writer starts serving.
func (d *OwnedSettings) ConfigureDaemonLogin(keychainHint string) {
	d.daemon = true
	d.keychainHint = keychainHint
}

// Device and account login run in a private server PTY. The provider owns
// credential storage. The viewing app only renders terminal input/output.
func (d *OwnedSettings) setAuthRequired(state *OwnedAgentSnapshot) {
	state.Readiness = "authenticationRequired"
	if !d.daemon {
		return
	}
	hint := d.keychainHint
	if state.Info != nil && len(state.AuthMethods) > 0 {
		var method *acpsdk.AuthMethodTerminalInline
		var instructions string
		switch state.Info.Name {
		case "@agentclientprotocol/claude-agent-acp", "claude-acp", "claude-code-acp":
			instructions = "Open the link from the login terminal on this Mac. If Claude gives you a code, paste it back into that terminal and press Return."
			method = &acpsdk.AuthMethodTerminalInline{Id: "camber-claude-account", Name: "Sign in to Claude", Type: "terminal", Args: []string{"auth", "login"}, Meta: map[string]any{"command": "claude"}}
		case "@agentclientprotocol/codex-acp", "@zed-industries/codex-acp", "codex-acp":
			instructions = "ChatGPT browser login uses a callback on the server. Open the verification link from the login terminal on this Mac and enter the displayed device code on the provider page."
			hint = ""
			if d.keychainHint != "" {
				hint = "If Codex cannot save the login, set cli_auth_credentials_store to \"file\" in the server user's CODEX_HOME/config.toml."
			}
			method = &acpsdk.AuthMethodTerminalInline{Id: "camber-codex-device", Name: "Sign in with device code", Type: "terminal", Args: []string{"login", "--device-auth"}, Meta: map[string]any{"command": "codex"}}
		}
		if method != nil {
			state.AuthMethods = []methods.ConversationAgentAuthMethod{{Terminal: method}}
			hint = strings.TrimSpace(instructions + " After the terminal reports success, choose I'm logged in. " + hint)
		}
	}
	if hint != "" {
		state.Error = &methods.ConversationFailure{Code: -32000, Message: hint, Data: json.RawMessage(`{"serverLogin":true}`)}
	}
}

func (d *OwnedSettings) agentState(name string) *ownedAgentState {
	v, _ := d.agents.LoadOrStore(name, &ownedAgentState{})
	return v.(*ownedAgentState)
}

// AgentInvalidated fences in-flight probes on server exit or a definition change.
func (d *OwnedSettings) AgentInvalidated(ctx context.Context, name string) {
	name = acpproxy.NormalizeAgentServerName(name)
	a := d.agentState(name)
	a.mu.Lock()
	a.generation.Add(1)
	a.authGeneration = nil
	a.cacheInvalid = true
	a.state = nil
	a.picks = nil
	rev := a.revision.Add(1)
	a.mu.Unlock()
	d.notifyAgent(ctx, name, rev)
}
func (d *OwnedSettings) notifyAgent(ctx context.Context, name string, rev int64) {
	if err := d.s.nav.RecordOwnedAgentChange(ctx, methods.ConversationAgentDidChange{AgentServer: name, Revision: rev}); err != nil && ctx.Err() == nil {
		slog.Warn("publish owned agent revision", "agent", name, "error", err)
	}
}

func (d *OwnedSettings) AgentState(ctx context.Context, p methods.ConversationAgentState) (OwnedAgentSnapshot, error) {
	name := acpproxy.NormalizeAgentServerName(p.AgentServer)
	a := d.agentState(name)
	a.mu.Lock()
	if a.state != nil {
		state := *a.state
		a.mu.Unlock()
		return d.withLatestCommands(ctx, state)
	}
	cacheInvalid := a.cacheInvalid
	revision := a.revision.Load()
	a.mu.Unlock()
	out := OwnedAgentSnapshot{AvailableCommands: []methods.ConversationAvailableCommand{}, AgentServer: name, Readiness: "idle", Revision: revision, Options: []methods.ConversationConfigOption{}, AuthMethods: []methods.ConversationAgentAuthMethod{}}
	if cacheInvalid {
		return out, nil
	}
	cached, err := d.s.nav.GetConfigCache(ctx, &methods.ACPNavGetConfigCacheParams{AgentServer: name}, d.s.owned.g)
	if err != nil {
		return out, err
	}
	if e := cached.Entry; e != nil {
		for _, item := range []struct {
			raw json.RawMessage
			dst any
		}{{e.ConfigOptions, &out.Options}, {e.AvailableCommands, &out.AvailableCommands}, {e.Modes, &out.Modes}, {e.AgentInfo, &out.Info}, {e.PromptCapabilities, &out.Capabilities.PromptCapabilities}} {
			if len(item.raw) > 0 {
				if err = json.Unmarshal(item.raw, item.dst); err != nil {
					return out, err
				}
			}
		}
	}
	return d.withLatestCommands(ctx, out)
}

func (d *OwnedSettings) initializeAgent(ctx context.Context, name string) (*methods.ACPInitializeOutput, error) {
	a, ok := d.s.agent.(interface {
		Initialize(context.Context, *methods.ACPInitializeParams, *glsp.Context) (*methods.ACPInitializeOutput, error)
	})
	if !ok {
		return nil, ownedError("UNSUPPORTED", "Agent initialization unavailable")
	}
	return a.Initialize(ctx, &methods.ACPInitializeParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: name}, InitializeRequest: d.initialize}, d.s.owned.g)
}

func (d *OwnedSettings) RefreshConfig(ctx context.Context, p methods.ConversationAgentRefreshConfig) (OwnedAgentSnapshot, error) {
	name := acpproxy.NormalizeAgentServerName(p.AgentServer)
	if err := checkOwnedSource(ctx); err != nil {
		return OwnedAgentSnapshot{}, err
	}
	ch := d.probes.DoChan(name, func() (any, error) {
		return d.refreshConfig(ctx, name, p)
	})
	select {
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return OwnedAgentSnapshot{}, fmt.Errorf("timed out waiting for %s to report its configuration. Check the agent command with camber-helper daemon doctor and retry: %w", name, ctx.Err())
		}
		return OwnedAgentSnapshot{}, ctx.Err()
	case r := <-ch:
		if r.Err != nil {
			return OwnedAgentSnapshot{}, r.Err
		}
		if err := checkOwnedSource(ctx); err != nil {
			return OwnedAgentSnapshot{}, err
		}
		return r.Val.(OwnedAgentSnapshot), nil
	}
}

func (d *OwnedSettings) refreshConfig(origin context.Context, name string, p methods.ConversationAgentRefreshConfig) (any, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(origin), time.Minute)
	defer cancel()
	stop := context.AfterFunc(d.s.owned.ctx, cancel)
	defer stop()
	release, err := d.reserveAgent(ctx, name)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := checkOwnedSource(ctx); err != nil {
		return nil, err
	}
	a := d.agentState(name)
	epoch := a.generation.Load()
	state, err := d.AgentState(ctx, p)
	if err != nil {
		return nil, err
	}
	init, callErr := d.initializeAgent(ctx, name)
	if callErr == nil {
		previousInfo := state.Info
		applyAgentInitialize(&state, init)
		if previousInfo != nil && !reflect.DeepEqual(previousInfo, init.AgentInfo) {
			state.AvailableCommands = []methods.ConversationAvailableCommand{}
			state.Options = []methods.ConversationConfigOption{}
			state.Modes = nil
		}
		probeCtx := ctx
		if d.daemon && (state.Readiness == "authenticationRequired" || state.Readiness == "failed") {
			probeCtx = acpproxy.WithClaudeLoginVerification(ctx)
		}
		callErr = d.probeConfig(probeCtx, name, p.Cwd, a, init, &state)
	}
	state.Readiness = "ready"
	state.Error = nil
	if callErr != nil {
		state.Readiness = "failed"
		state.Error = agentFailure(d.s.redactError(callErr))
		if d.daemon && strings.Contains(state.Error.Message, context.DeadlineExceeded.Error()) {
			state.Error.Message = name + ": " + state.Error.Message + ". The server agent did not finish checking its configuration. Check the login terminal and the agent executable on the server, then retry."
		}
		if ownedAuthRequired(callErr) {
			d.setAuthRequired(&state)
		}
	}
	a.mu.Lock()
	if a.generation.Load() != epoch {
		a.mu.Unlock()
		return nil, ownedError("STALE_REVISION", "Agent changed during configuration probe")
	}
	if src, ok := d.s.agent.(ownedGenerationSource); ok && init != nil {
		if gen, err := src.OwnedGeneration(name); err == nil {
			status, changed := gen.AuthState()
			if status == "unauthenticated" && callErr == nil {
				d.setAuthRequired(&state)
			}
			if a.authGeneration != gen && changed != nil {
				a.authGeneration = gen
				go d.watchAuthStatus(d.s.owned.ctx, name, a, gen, changed)
			}
		}
	}
	if callErr == nil {
		err = d.persistAgentCache(ctx, state)
		if err != nil {
			a.mu.Unlock()
			return nil, err
		}
	}
	state.Revision = a.revision.Add(1)
	a.cacheInvalid = false
	a.state = &state
	a.mu.Unlock()
	d.notifyAgent(ctx, name, state.Revision)
	return state, nil
}

// A provider can sign in or out between prompts. Repeated notifications with
// the same state produce no revisions. Recheck configuration after sign-in.
func (d *OwnedSettings) watchAuthStatus(ctx context.Context, name string, a *ownedAgentState, gen *acpproxy.OwnedCaptureGeneration, changed <-chan struct{}) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
		status, next := gen.AuthState()
		a.mu.Lock()
		if next == nil || a.authGeneration != gen || a.state == nil {
			a.mu.Unlock()
			return
		}
		changed = next
		state := *a.state
		required := state.Readiness == "authenticationRequired"
		if status == "unauthenticated" && !required {
			d.setAuthRequired(&state)
			state.Revision = a.revision.Add(1)
			a.state = &state
			a.mu.Unlock()
			d.notifyAgent(ctx, name, state.Revision)
		} else {
			a.mu.Unlock()
			if status != "unauthenticated" && required {
				_, _ = d.refreshConfig(ctx, name, methods.ConversationAgentRefreshConfig{AgentServer: name})
			}
		}
	}
}

func applyAgentInitialize(state *OwnedAgentSnapshot, init *methods.ACPInitializeOutput) {
	state.Info = init.AgentInfo
	applyCapabilities(&state.Capabilities, init)
	state.AuthMethods = []methods.ConversationAgentAuthMethod{}
	for _, m := range init.AuthMethods {
		state.AuthMethods = append(state.AuthMethods, methods.ConversationAgentAuthMethod(m))
	}
}

func (d *OwnedSettings) probeConfig(ctx context.Context, name string, requestedCwd *string, a *ownedAgentState, init *methods.ACPInitializeOutput, state *OwnedAgentSnapshot) error {
	cwd := "/"
	if requestedCwd != nil {
		cwd = *requestedCwd
	}
	req := methods.ACPNewSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: name}, NewSessionRequest: acpsdk.NewSessionRequest{Cwd: cwd, McpServers: []acpsdk.McpServer{}, Meta: map[string]any{"camber/configProbe": true}}}
	var err error
	var generation *acpproxy.OwnedCaptureGeneration
	if src, ok := d.s.agent.(ownedGenerationSource); ok {
		generation, err = src.OwnedGeneration(name)
		if err != nil {
			return err
		}
	}
	reply, callErr := d.s.agent.NewSession(ctx, &req, d.s.owned.g)
	if callErr != nil {
		return callErr
	}
	if err := d.s.nav.WriteOwnedBinding(ctx, "", func(_ *acpnav.OwnedTx, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO owned_agent_probes(agent,session) VALUES(?,?)", name, string(reply.SessionId))
		return err
	}); err != nil {
		return err
	}
	a.mu.Lock()
	previous := a.probeSession
	previousGen := a.probeGeneration
	a.probeSession = string(reply.SessionId)
	a.probeGeneration = generation
	a.mu.Unlock()
	if generation != nil {
		if cmds, changed := generation.ProbeCommands(string(reply.SessionId)); changed != nil {
			if cmds != nil {
				state.AvailableCommands = cmds
				if err := d.s.nav.WriteControlState(ctx, "ownedAgentCommands/"+name, cmds); err != nil {
					return err
				}
			}
			go d.watchProbeCommands(d.s.owned.ctx, name, string(reply.SessionId), generation, changed)
		}
	}
	if previous != "" && previous != string(reply.SessionId) && generation == previousGen && init.AgentCapabilities.SessionCapabilities.Close != nil {
		_, err = d.s.agent.CloseSession(ctx, &methods.ACPCloseSessionParams{ACPAgentServerParams: req.ACPAgentServerParams, CloseSessionRequest: acpsdk.CloseSessionRequest{SessionId: acpsdk.SessionId(previous)}}, d.s.owned.g)
		if err != nil {
			return err
		}
	}
	if _, reportsStatus := init.AgentCapabilities.Meta["authStatus"]; d.daemon && reportsStatus && generation != nil && init.AgentInfo != nil && init.AgentInfo.Name == "@agentclientprotocol/codex-acp" {
		// Modern Codex allows session/new while logged out. Its account read
		// completes asynchronously after initialize.
		if status, changed := generation.AuthState(); status == "" {
			statusCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			select {
			case <-changed:
			case <-statusCtx.Done():
				return errors.New("could not verify the server login with Codex; check login again")
			}
			if status, _ := generation.AuthState(); status == "" {
				return errors.New("the Codex agent exited before reporting its login status")
			}
		}
	}
	options, err := d.optionsWithLocalModels(ctx, name, reply.ConfigOptions)
	if err != nil {
		return err
	}
	defaults, err := d.agentDefaults(ctx, name)
	if err != nil {
		return err
	}
	a.mu.Lock()
	picks := maps.Clone(a.picks)
	a.mu.Unlock()
	// Agent-level picks survive probes, but may never override a pinned default on a new draft.
	for key := range defaults {
		delete(picks, key)
	}
	state.Options = ownedDraftOptions(options, defaults, picks)
	state.Modes = ownedDraftModes(reply.Modes, state.Options, "")
	return nil
}
func (d *OwnedSettings) persistAgentCache(ctx context.Context, state OwnedAgentSnapshot) error {
	commands, err := json.Marshal(state.AvailableCommands)
	if err != nil {
		return err
	}
	p := methods.ACPNavUpsertConfigCacheParams{AgentServer: state.AgentServer, AvailableCommands: commands}
	for _, item := range []struct {
		v   any
		dst *json.RawMessage
	}{{state.Info, &p.AgentInfo}, {state.Options, &p.ConfigOptions}, {state.Modes, &p.Modes}, {state.Capabilities.PromptCapabilities, &p.PromptCapabilities}} {
		*item.dst, err = json.Marshal(item.v)
		if err != nil {
			return err
		}
	}
	_, err = d.s.nav.UpsertConfigCache(ctx, &p, d.s.owned.g)
	return err
}

func agentFailure(err error) *methods.ConversationFailure {
	var w *jsonrpc2.WireError
	if errors.As(err, &w) {
		return &methods.ConversationFailure{Code: w.Code, Message: w.Message}
	}
	return &methods.ConversationFailure{Code: -32603, Message: err.Error()}
}

func (d *OwnedSettings) AgentHistory(ctx context.Context, p methods.ConversationAgentHistory) (methods.ConversationAgentHistoryResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	name := acpproxy.NormalizeAgentServerName(p.AgentServer)
	a := d.agentState(name)
	out := methods.ConversationAgentHistoryResult{Revision: a.revision.Load(), Sessions: []acpsdk.SessionInfo{}}
	release, err := d.reserveAgent(ctx, name)
	if err != nil {
		return out, err
	}
	defer release()
	if err := checkOwnedSource(ctx); err != nil {
		return out, err
	}
	out.Revision = a.revision.Load()
	init, err := d.initializeAgent(ctx, name)
	if err != nil {
		out.Error = agentFailure(err)
		return out, nil
	}
	if init.AgentCapabilities.SessionCapabilities.List == nil {
		return out, nil
	}
	l, ok := d.s.agent.(interface {
		ListSessions(context.Context, *methods.ACPListSessionsParams, *glsp.Context) (*methods.ACPListSessionsOutput, error)
	})
	if !ok {
		return out, ownedError("UNSUPPORTED", "Agent history unavailable")
	}
	if p.Cwd != nil && (*p.Cwd == "/" || *p.Cwd == "") {
		p.Cwd = nil
	}
	page, err := l.ListSessions(ctx, &methods.ACPListSessionsParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: name}, ListSessionsRequest: acpsdk.ListSessionsRequest{Cwd: p.Cwd, Cursor: p.Cursor}}, d.s.owned.g)
	if err != nil {
		out.Error = agentFailure(err)
		return out, nil
	}
	private, err := d.pageProbeIDs(ctx, name, page.Sessions)
	if err != nil {
		return out, err
	}
	var bound map[string]bool
	for _, session := range page.Sessions {
		id := string(session.SessionId)
		if private[id] {
			// Providers may reuse an ID after restart. An actual user binding takes
			// precedence over a historical probe marker.
			if bound == nil {
				nav, err := d.s.nav.List(ctx, &methods.ACPNavListParams{}, d.s.owned.g)
				if err != nil {
					return out, err
				}
				bound = map[string]bool{}
				for _, v := range nav.Conversations {
					if acpproxy.NormalizeAgentServerName(v.AgentServer) == name {
						bound[v.SessionID] = true
					}
				}
			}
			if !bound[id] {
				continue
			}
		}
		out.Sessions = append(out.Sessions, session)
	}
	if a.revision.Load() != out.Revision {
		return out, ownedError("STALE_REVISION", "Agent changed during history discovery")
	}
	out.NextCursor = page.NextCursor
	out.Complete = out.NextCursor == nil || *out.NextCursor == ""
	// An empty provider page makes no progress. Filtered private-probe pages still advance.
	if len(page.Sessions) == 0 {
		out.NextCursor = nil
	}
	return out, nil
}

func (d *OwnedSettings) Authenticate(ctx context.Context, p methods.ConversationAgentAuthenticate) (methods.ConversationAgentOperationResult, error) {
	return d.agentOperation(ctx, p.ConversationAgentOperation, "authenticate", p)
}
func (d *OwnedSettings) Logout(ctx context.Context, p methods.ConversationAgentLogout) (methods.ConversationAgentOperationResult, error) {
	return d.agentOperation(ctx, p, "logout", methods.ConversationAgentAuthenticate{})
}
func (d *OwnedSettings) Restart(ctx context.Context, p methods.ConversationAgentRestart) (methods.ConversationAgentOperationResult, error) {
	return d.agentOperation(ctx, p, "restart", methods.ConversationAgentAuthenticate{})
}

type agentReceipt struct {
	Digest string
	Result methods.ConversationAgentOperationResult
}

func (d *OwnedSettings) agentOperation(ctx context.Context, p methods.ConversationAgentOperation, action string, auth methods.ConversationAgentAuthenticate) (methods.ConversationAgentOperationResult, error) {
	result := methods.ConversationAgentOperationResult{RequestID: p.RequestID, Outcome: "deliveryUnknown"}
	if p.AgentServer == "" || uuid.Validate(p.RequestID) != nil {
		return result, invalidOwned("Invalid agent operation")
	}
	name := acpproxy.NormalizeAgentServerName(p.AgentServer)
	release, err := d.reserveAgent(ctx, name)
	if err != nil {
		return result, err
	}
	defer release()
	if err = checkOwnedSource(ctx); err != nil {
		return result, err
	}
	digest, err := d.sensitiveDigest([]any{action, p, auth})
	if err != nil {
		return result, err
	}
	key := "ownedAgentReceipt/" + name + "/" + p.RequestID
	var record *agentReceipt
	if err = d.s.nav.ReadControlState(ctx, key, &record); err != nil {
		return result, err
	}
	if record != nil {
		if record.Digest != digest {
			return result, ownedError("ID_CONFLICT", "Agent request ID already used")
		}
		return record.Result, nil
	}
	record = &agentReceipt{digest, result}
	if err = d.s.nav.WriteControlState(ctx, key, record); err != nil {
		return result, err
	}
	err = d.runAgentOperation(ctx, name, action, auth)
	if context.Cause(d.s.owned.ctx) != nil {
		return result, context.Cause(d.s.owned.ctx)
	}
	if err == nil {
		record.Result.Outcome = "succeeded"
	} else {
		var rpc *jsonrpc2.WireError
		if errors.As(err, &rpc) {
			record.Result.Outcome = "failed"
			record.Result.Error = &methods.ConversationFailure{Code: rpc.Code, Message: "Agent rejected " + action}
		}
	}
	if action == "restart" && record.Result.Outcome != "failed" {
		d.AgentInvalidated(ctx, name)
	} else {
		a := d.agentState(name)
		state, readErr := d.AgentState(ctx, methods.ConversationAgentState{AgentServer: name})
		if readErr == nil {
			if record.Result.Outcome == "succeeded" && action == "logout" || ownedAuthRequired(err) {
				d.setAuthRequired(&state)
			} else if record.Result.Outcome == "succeeded" {
				state.Readiness = "ready"
			}
			a.mu.Lock()
			state.Revision = a.revision.Add(1)
			a.state = &state
			a.mu.Unlock()
			d.notifyAgent(ctx, name, state.Revision)
		}
	}
	return record.Result, d.s.nav.WriteControlState(context.WithoutCancel(ctx), key, record)
}

func (d *OwnedSettings) runAgentOperation(ctx context.Context, name, action string, p methods.ConversationAgentAuthenticate) error {
	if action == "restart" {
		var busy bool
		var readErr error
		d.s.owned.live.Range(func(id, _ any) bool {
			var v View
			v, readErr = d.s.view(ctx, id.(string))
			busy = readErr == nil && acpproxy.NormalizeAgentServerName(v.AgentServer) == name
			return !busy && readErr == nil
		})
		if readErr != nil {
			return readErr
		}
		if busy {
			return ownedError("BUSY", "Agent has working conversations")
		}
		_, err := d.s.restartAgentServer(ctx, agentRestartArgs{AgentServer: name}, d.s.owned.g)
		return err
	}
	init, err := d.initializeAgent(ctx, name)
	if err != nil {
		return err
	}
	agent := methods.ACPAgentServerParams{AgentServer: name}
	if action == "logout" {
		a, ok := d.s.agent.(interface {
			Logout(context.Context, *methods.ACPLogoutParams, *glsp.Context) (*methods.ACPLogoutOutput, error)
		})
		if !ok || init.AgentCapabilities.Auth.Logout == nil {
			return ownedError("UNSUPPORTED", "Agent does not support logout")
		}
		_, err = a.Logout(ctx, &methods.ACPLogoutParams{ACPAgentServerParams: agent}, d.s.owned.g)
		return err
	}
	for _, m := range init.AuthMethods {
		if (m.Agent != nil && m.Agent.Id == p.MethodID) || (m.Terminal != nil && m.Terminal.Id == p.MethodID) || (m.EnvVar != nil && m.EnvVar.Id == p.MethodID) {
			a, ok := d.s.agent.(interface {
				Authenticate(context.Context, *methods.ACPAuthenticateParams, *glsp.Context) (*methods.ACPAuthenticateOutput, error)
			})
			if !ok {
				return ownedError("UNSUPPORTED", "Agent login unavailable")
			}
			_, err = a.Authenticate(ctx, &methods.ACPAuthenticateParams{ACPAgentServerParams: agent, AuthenticateRequest: acpsdk.AuthenticateRequest{MethodId: p.MethodID, Meta: p.Options}}, d.s.owned.g)
			return err
		}
	}
	return invalidOwned("Unknown authentication method")
}

func (d *OwnedSettings) ReadQuota(ctx context.Context, name string) (*methods.ACPReadQuotaOutput, error) {
	name = acpproxy.NormalizeAgentServerName(name)
	value, err, _ := d.quota.Do(name, func() (any, error) {
		if _, err := d.initializeAgent(ctx, name); err != nil {
			return nil, err
		}
		q, ok := d.s.agent.(interface {
			ReadQuota(context.Context, *methods.ACPAgentServerParams, *glsp.Context) (*methods.ACPReadQuotaOutput, error)
		})
		if !ok {
			return nil, ownedError("UNSUPPORTED", "Quota unavailable")
		}
		return q.ReadQuota(ctx, &methods.ACPAgentServerParams{AgentServer: name}, d.s.owned.g)
	})
	if err != nil {
		return nil, err
	}
	return value.(*methods.ACPReadQuotaOutput), nil
}

func (d *OwnedSettings) watchProbeCommands(ctx context.Context, name, session string, gen *acpproxy.OwnedCaptureGeneration, changed <-chan struct{}) {
	for changed != nil {
		select {
		case <-ctx.Done():
			return
		case <-changed:
		}
		release, err := d.reserveAgent(ctx, name)
		if err != nil {
			return
		}
		cmds, next := gen.ProbeCommands(session)
		a := d.agentState(name)
		a.mu.Lock()
		if a.state == nil || next == nil || a.probeGeneration != gen || a.probeSession != session {
			a.mu.Unlock()
			release()
			return
		}
		state := *a.state
		state.AvailableCommands = cmds
		err = d.s.nav.WriteControlState(ctx, "ownedAgentCommands/"+name, cmds)
		if err == nil {
			err = d.persistAgentCache(ctx, state)
		}
		if err == nil {
			state.Revision = a.revision.Add(1)
			a.state = &state
		}
		a.mu.Unlock()
		release()
		if err != nil {
			return
		}
		d.notifyAgent(ctx, name, state.Revision)
		changed = next
	}
}

// Initialize the index and migrate legacy aggregate markers atomically.
func (d *OwnedSettings) migrateProbeIDs(ctx context.Context) error {
	return d.s.nav.WriteOwnedBinding(ctx, "", func(_ *acpnav.OwnedTx, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS owned_agent_probes (
 agent TEXT NOT NULL, session TEXT NOT NULL, PRIMARY KEY(agent,session)) WITHOUT ROWID;
 INSERT OR IGNORE INTO owned_agent_probes SELECT substr(m.key,length('control/ownedAgentProbes/')+1),p.key
 FROM metadata m,json_each(m.value) p WHERE m.key GLOB 'control/ownedAgentProbes/*' AND p.value=1;
 DELETE FROM metadata WHERE key GLOB 'control/ownedAgentProbes/*';`)
		return err
	})
}

func (d *OwnedSettings) pageProbeIDs(ctx context.Context, name string, page []acpsdk.SessionInfo) (map[string]bool, error) {
	ids := make([]string, len(page))
	for i, session := range page {
		ids[i] = string(session.SessionId)
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	found := map[string]bool{}
	err = d.s.nav.WriteOwnedBinding(ctx, "", func(_ *acpnav.OwnedTx, tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT value FROM json_each(?) WHERE EXISTS (
 SELECT 1 FROM owned_agent_probes WHERE agent=? AND session=json_each.value)`, string(raw), name)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			found[id] = true
		}
		return rows.Err()
	})
	return found, err
}

var ownedAuthMessage = regexp.MustCompile(`(?i)\b(401|unauthori[sz]ed|auth[_ -]?required|failed to authenticate|could not authenticate|invalid authentication credentials)\b|authentication[_ -]?failed`)

func ownedAuthRequired(err error) bool {
	if err == nil {
		return false
	}
	var rpc *jsonrpc2.WireError
	return errors.As(err, &rpc) && (rpc.Code == -32000 || rpc.Data != nil && ownedAuthMessage.Match(*rpc.Data)) || ownedAuthMessage.MatchString(err.Error())
}

// ProjectOwnedSessionCommands is called in the live ACP append transaction,
// after routing and sanitizing the frame. A replacement may be empty.
func ProjectOwnedSessionCommands(tx *acpnav.OwnedTx, id, agent string, frame json.RawMessage) (bool, error) {
	var info replaySessionInfo
	info.observe(frame)
	if info.Commands == nil {
		return false, nil
	}
	if err := tx.SetControlRecord("ownedCommands/"+id, info.Commands); err != nil {
		return false, err
	}
	return true, tx.SetControlRecord("ownedAgentCommands/"+agent, info.Commands)
}
func (d *OwnedSettings) withLatestCommands(ctx context.Context, state OwnedAgentSnapshot) (OwnedAgentSnapshot, error) {
	var commands []methods.ConversationAvailableCommand
	err := d.s.nav.ReadControlState(ctx, "ownedAgentCommands/"+state.AgentServer, &commands)
	if commands != nil {
		state.AvailableCommands = commands
	}
	return state, err
}

// SessionCommandsChanged publishes an agent invalidation only after the live
// append commits. It does not enter the conversation or agent ACP gate.
func (d *OwnedSettings) SessionCommandsChanged(ctx context.Context, name string) {
	a := d.agentState(name)
	a.mu.Lock()
	rev := a.revision.Add(1)
	if a.state != nil {
		s := *a.state
		s.Revision = rev
		a.state = &s
	}
	a.mu.Unlock()
	d.notifyAgent(ctx, name, rev)
}

// InspectDiscovered verifies provider membership before reserving a navigation identity.
// Previews remain archived. Restore and delete use the ordinary checked management commands.
func (d *OwnedSettings) InspectDiscovered(ctx context.Context, p methods.ConversationOpen) (methods.ConversationOpenResult, error) {
	var out methods.ConversationOpenResult
	if p.Intent != "inspect" || p.AgentServer == nil || p.DiscoveredSessionID == nil || p.Workspace == nil || p.Setup != nil || p.ExpectedDraftAgentServer != nil || len(p.WorkingDirectories) != 0 {
		return out, invalidOwned("History inspection requires an agent, provider session and workspace")
	}
	agent := acpproxy.NormalizeAgentServerName(*p.AgentServer)
	release, err := d.s.lockConversation(ctx, p.ConversationID)
	if err != nil {
		return out, err
	}
	defer release()
	if err := checkOwnedSource(ctx); err != nil {
		return out, err
	}
	if row, err := d.s.nav.ControlConversation(ctx, p.ConversationID); err == nil {
		if acpproxy.NormalizeAgentServerName(row.AgentServer) != agent || row.SessionID != *p.DiscoveredSessionID {
			return out, ownedError("STALE_REVISION", "History identity changed")
		}
		return d.openLocked(ctx, p, "")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	request := methods.ConversationAgentHistory{ConversationAgentState: methods.ConversationAgentState{AgentServer: agent, Cwd: p.Cwd}}
	var revision int64
	for page := 0; page < 100; page++ {
		result, err := d.AgentHistory(ctx, request)
		if err != nil {
			return out, err
		}
		if result.Error != nil {
			return out, ownedError("AGENT_REJECTED", "Provider history unavailable")
		}
		if page != 0 && result.Revision != revision {
			return out, ownedError("STALE_REVISION", "Provider history changed")
		}
		revision = result.Revision
		for _, item := range result.Sessions {
			if string(item.SessionId) != *p.DiscoveredSessionID || p.Cwd != nil && *p.Cwd != "/" && item.Cwd != *p.Cwd {
				continue
			}
			if err := checkOwnedSource(ctx); err != nil {
				return out, err
			}
			row := methods.ACPNavConversation{ID: p.ConversationID, WorkspacePath: *p.Workspace, AgentServer: agent, SessionID: string(item.SessionId), Cwd: item.Cwd}
			readOnly, explicit := item.Meta["camber/read_only"].(bool)
			if readOnly || !explicit && item.Meta["camber/source"] == "conversation" {
				row.Metadata = json.RawMessage(`{"providerHistoryReadOnly":true}`)
			}
			if item.Title != nil {
				row.Title = *item.Title
			}
			if item.UpdatedAt != nil {
				row.UpdatedAt = *item.UpdatedAt
			}
			releaseBinding, err := d.s.admitWorkspaceBinding(row.WorkspacePath, row.Cwd)
			if err != nil {
				return out, err
			}
			defer releaseBinding()
			if err := d.s.nav.StageDiscoveredHistory(ctx, row); err != nil {
				return out, err
			}
			out, err = d.openLocked(ctx, p, "")
			if err != nil {
				err = errors.Join(err, d.s.nav.DiscardDiscoveredHistory(context.WithoutCancel(ctx), row.ID))
			}
			return out, err
		}
		if result.NextCursor == nil {
			break
		}
		request.Cursor = result.NextCursor
	}
	return out, ownedError("NOT_FOUND", "Session not found in provider history")
}
