package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/adrg/xdg"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"
)

type settingsAgent struct {
	*openTestAgent
	ownedMCPAgent
	configEntered, configRelease chan struct{}
	probeEntered, probeRelease   chan struct{}
	authErr                      error
	mutations                    int
	history                      *methods.ACPListSessionsOutput
	session                      string
}

func (a *settingsAgent) Initialize(context.Context, *methods.ACPInitializeParams, *glsp.Context) (*methods.ACPInitializeOutput, error) {
	var out methods.ACPInitializeOutput
	err := json.Unmarshal([]byte(`{"_meta":{"steering":{"supported":true}},"agentInfo":{"name":"fixture","version":"1"},"authMethods":[{"id":"login","name":"Login"}],"agentCapabilities":{"_meta":{"camber/mcp_settings":true},"auth":{"logout":{}},"sessionCapabilities":{"list":{},"resume":{},"close":{}}}}`), &out)
	return &out, err
}
func (a *settingsAgent) NewSession(ctx context.Context, p *methods.ACPNewSessionParams, g *glsp.Context) (*methods.ACPNewSessionOutput, error) {
	if p.Meta["camber/configProbe"] != true {
		panic("probe metadata missing")
	}
	if a.probeEntered != nil {
		close(a.probeEntered)
		<-a.probeRelease
	}
	return a.openTestAgent.NewSession(ctx, p, g)
}
func (a *settingsAgent) SetConfigOption(ctx context.Context, p *methods.ACPSetConfigOptionParams, g *glsp.Context) (*methods.ACPSetConfigOptionOutput, error) {
	if a.configEntered != nil {
		close(a.configEntered)
		<-a.configRelease
	}
	return a.fakeAgent.SetConfigOption(ctx, p, g)
}
func (a *settingsAgent) ListSessions(context.Context, *methods.ACPListSessionsParams, *glsp.Context) (*methods.ACPListSessionsOutput, error) {
	if a.history != nil {
		return a.history, nil
	}
	return &methods.ACPListSessionsOutput{Sessions: []acpsdk.SessionInfo{{SessionId: "session", Cwd: "/probe"}, {SessionId: "real", Cwd: "/cwd"}}}, nil
}
func (a *settingsAgent) MCPSetInputVariable(_ context.Context, p *methods.ACPMCPSetInputVariableParams, _ *glsp.Context) (*methods.ACPMCPSetInputVariableOutput, error) {
	a.mutations++
	a.session = string(p.SessionID)
	return nil, &jsonrpc2.WireError{Code: -32000, Message: "Failed to accept " + p.Value}
}
func (a *settingsAgent) Authenticate(context.Context, *methods.ACPAuthenticateParams, *glsp.Context) (*methods.ACPAuthenticateOutput, error) {
	a.mutations++
	return &methods.ACPAuthenticateOutput{}, a.authErr
}
func (a *settingsAgent) Logout(context.Context, *methods.ACPLogoutParams, *glsp.Context) (*methods.ACPLogoutOutput, error) {
	a.mutations++
	return &methods.ACPLogoutOutput{}, nil
}

func settingsFixture(t *testing.T) (*OwnedSettings, *settingsAgent, *sql.DB) {
	t.Helper()
	sessions, orig, db := openFixture(t)
	a := &settingsAgent{openTestAgent: orig}
	a.options = testOptions
	a.loadConfig = testOptions
	sessions.s.agent = a
	d, err := NewOwnedSettings(sessions, testSettingsPath(t, db))
	require.NoError(t, err)
	return d, a, db
}
func boundConfig(t *testing.T, d *OwnedSettings) methods.ConversationConfigure {
	t.Helper()
	opened, err := d.Open(t.Context(), methods.ConversationOpen{ConversationID: "legacy-native", Intent: "view"}, "legacy-native")
	require.NoError(t, err)
	require.NotNil(t, opened.Binding)
	id := "model"
	val := methods.ConversationConfigValue(`"large"`)
	return methods.ConversationConfigure{ConversationCommand: methods.ConversationCommand{ConversationID: "legacy-native", CommandID: uuid.NewString()}, ExpectedLeg: opened.Binding.LegID, OptionID: &id, Value: &val}
}

func TestOwnedSettingsConfigure(t *testing.T) {
	d, a, db := settingsFixture(t)
	p := boundConfig(t, d)
	ack, err := d.Configure(t.Context(), p)
	require.NoError(t, err)
	duplicate, err := d.Configure(t.Context(), p)
	require.NoError(t, err)
	assert.Equal(t, ack, duplicate)
	assert.Equal(t, []string{"set:model"}, a.calls)
	var stored string
	require.NoError(t, db.QueryRow(`SELECT json_extract(metadata_json,'$.sessionConfig.selections.model') FROM conversations WHERE id=?`, p.ConversationID).Scan(&stored))
	assert.Equal(t, "large", stored)
	p.CommandID = uuid.NewString()
	p.ExpectedLeg = "stale"
	_, err = d.Configure(t.Context(), p)
	assert.ErrorContains(t, err, "leg changed")
}

func TestOwnedSettingsPendingConfigExit(t *testing.T) {
	d, a, db := settingsFixture(t)
	p := boundConfig(t, d)
	a.configEntered = make(chan struct{})
	a.configRelease = make(chan struct{})
	result := make(chan error, 1)
	go func() { _, err := d.Configure(t.Context(), p); result <- err }()
	<-a.configEntered
	var receipt string
	require.NoError(t, db.QueryRow(`SELECT state FROM conversation_receipts WHERE command_id=?`, p.CommandID).Scan(&receipt))
	assert.Equal(t, "pending", receipt)
	d.AgentInvalidated(t.Context(), "fixture-agent")
	close(a.configRelease)
	require.Error(t, <-result)
	_, err := d.Configure(t.Context(), p)
	assert.Error(t, err)
	assert.Equal(t, []string{"set:model"}, a.calls)
}

func TestConnectorRefreshAfterIdleClose(t *testing.T) {
	d, agent, _ := settingsFixture(t)
	p := boundConfig(t, d)
	// The connector sweep has selected this ID. Idle eviction obtains the
	// conversation lock first and drops the warm binding.
	d.mu.Lock()
	delete(d.warm, p.ConversationID)
	d.mu.Unlock()
	refreshed, err := d.RefreshConnectors(t.Context(), p.ConversationID, true)
	require.NoError(t, err)
	assert.False(t, refreshed)
	assert.Equal(t, []bool{false}, agent.loads)
}

func TestOwnedSettingsDeferredConnectors(t *testing.T) {
	d, a, _ := settingsFixture(t)
	p := boundConfig(t, d)
	ctx := t.Context()
	d.s.owned.live.Store(p.ConversationID, &ownedTurn{id: "running"})
	ok, err := d.RefreshConnectors(ctx, p.ConversationID, true)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, []bool{false}, a.loads)
	d.s.owned.live.Delete(p.ConversationID)
	ok, err = d.RefreshConnectors(ctx, p.ConversationID, false)
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = d.RefreshConnectors(ctx, p.ConversationID, false)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Equal(t, []bool{false, true}, a.loads)
}

func TestOwnedSettingsSecrets(t *testing.T) {
	d, a, db := settingsFixture(t)
	p := boundConfig(t, d)
	ctx := t.Context()
	secret, id, url, variable := "unique-sensitive-fixture-936", "server", "https://example.invalid", "KEY"
	op := methods.ConversationMCPChange{ConversationID: p.ConversationID, CommandID: p.CommandID, Operation: methods.ConversationMCPOperation{Type: "setInputVariable", ServerID: &id, ServerURL: &url, VariableName: &variable, Value: &secret}}
	_, err := d.MCPChange(ctx, op)
	require.ErrorContains(t, err, "Agent rejected MCP operation")
	again, err := NewOwnedSettings(d.OwnedSessions, testSettingsPath(t, db))
	require.NoError(t, err)
	_, err = again.MCPChange(ctx, op)
	require.ErrorContains(t, err, "Agent rejected MCP operation")
	other := "different"
	op.Operation.Value = &other
	_, err = again.MCPChange(ctx, op)
	assert.ErrorContains(t, err, "different parameters")
	assert.Equal(t, "native-17", a.session)
	assert.Equal(t, 1, a.mutations)
	auth := methods.ConversationAgentAuthenticate{ConversationAgentOperation: methods.ConversationAgentOperation{AgentServer: "fixture-agent", RequestID: uuid.NewString()}, MethodID: "login", Options: map[string]any{"test": secret}}
	result, err := d.Authenticate(ctx, auth)
	require.NoError(t, err)
	assert.Equal(t, "succeeded", result.Outcome)
	result2, err := again.Authenticate(ctx, auth)
	require.NoError(t, err)
	assert.Equal(t, result, result2)
	assert.Equal(t, 2, a.mutations)
	for _, q := range []string{"SELECT value FROM metadata", "SELECT data_json FROM conversation_events", "SELECT digest || coalesce(result_json,'') FROM conversation_receipts"} {
		rows, err := db.Query(q)
		require.NoError(t, err)
		for rows.Next() {
			var raw string
			require.NoError(t, rows.Scan(&raw))
			assert.False(t, strings.Contains(raw, secret))
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
	}
}

func TestOwnedSettingsCacheHistory(t *testing.T) {
	d, _, db := settingsFixture(t)
	ctx := t.Context()
	p := methods.ConversationAgentState{AgentServer: "fixture-agent"}
	_, err := d.s.nav.UpsertConfigCache(ctx, &methods.ACPNavUpsertConfigCacheParams{AgentServer: p.AgentServer, AvailableCommands: json.RawMessage(`[{"name":"saved","description":"prior"}]`)}, d.s.owned.g)
	require.NoError(t, err)
	cold, err := d.AgentState(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, "idle", cold.Readiness)
	require.Len(t, cold.AvailableCommands, 1)
	var before, after int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversations").Scan(&before))
	require.NoError(t, d.s.nav.WriteControlState(ctx, "ownedAgentProbes/"+p.AgentServer, map[string]bool{"legacy-probe": true}))
	d, err = NewOwnedSettings(d.OwnedSessions, testSettingsPath(t, db))
	require.NoError(t, err)
	fresh, err := d.RefreshConfig(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, "ready", fresh.Readiness)
	var markers int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM owned_agent_probes WHERE agent=? AND session IN ('legacy-probe','session')", p.AgentServer).Scan(&markers))
	require.Equal(t, 2, markers)
	assert.Equal(t, cold.AvailableCommands, fresh.AvailableCommands)
	require.Len(t, fresh.Options, 3)
	reopened, err := NewOwnedSettings(d.OwnedSessions, testSettingsPath(t, db))
	require.NoError(t, err)
	page, err := reopened.AgentHistory(ctx, methods.ConversationAgentHistory{ConversationAgentState: p})
	require.NoError(t, err)
	assert.True(t, page.Complete)
	require.Len(t, page.Sessions, 1)
	assert.Equal(t, "real", string(page.Sessions[0].SessionId))
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversations").Scan(&after))
	assert.Equal(t, before, after)
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversation_events").Scan(&after))
	assert.Zero(t, after)
}

func TestOwnedSettingsDraftPrecedence(t *testing.T) {
	var opts []acpsdk.SessionConfigOption
	require.NoError(t, json.Unmarshal(testOptions, &opts))
	var plan acpsdk.SessionConfigOption
	require.NoError(t, json.Unmarshal([]byte(`{"type":"select","id":"agent_mode","category":"collaboration_mode","name":"Mode","currentValue":"alpha","options":[{"group":"modes","name":"Modes","options":[{"name":"Plan mode","value":"alpha"},{"name":"Build","value":"beta"}]}]}`), &plan))
	opts = append(opts, plan)
	defaults := map[string]string{"model": "large", "reasoning_effort": "obsolete", "toggle": "true", "agent_mode": "alpha"}
	assert.Equal(t, map[string]any{"model": "small", "reasoning_effort": "medium", "toggle": true, "agent_mode": "beta"}, draftTestValues(opts, defaults, map[string]any{"model": "small"}))
	assert.Equal(t, "alpha", draftTestValues(opts, defaults, map[string]any{"agent_mode": "alpha"})["agent_mode"])
	assert.Equal(t, "large", draftTestValues(opts, defaults, nil)["model"])
	for _, tc := range []struct {
		id, typ, category string
		want              bool
	}{{"fast", "boolean", "", true}, {"permissionMode", "select", "", false}, {"provider", "select", "", false}, {"reasoning_effort", "select", "", true}, {"model_access_mode", "select", "mode", false}, {"temperature", "select", "model_config", true}} {
		assert.Equal(t, tc.want, rememberOwnedOption(ownedNamedOption{option: option{ID: tc.id, Type: tc.typ, Category: tc.category}}), tc.id)
	}
}

func testSettingsPath(t *testing.T, db *sql.DB) string {
	t.Helper()
	var seq int
	var name, path string
	require.NoError(t, db.QueryRow("pragma database_list").Scan(&seq, &name, &path))
	return path
}

func TestOwnedSettingsConfigAndRestart(t *testing.T) {
	d, a, _ := settingsFixture(t)
	ctx := t.Context()
	p := boundConfig(t, d)
	store := newFakeAgentStore()
	store.state.AgentServers["fixture-agent"] = methods.ACPAgentServerConfig{DefaultConfigOptions: map[string]string{"model": "small"}, PinnedConfigOptions: []string{"model"}}
	d.s.SetTools(Tools{AgentServers: store.tools(d.s)})
	a.configEntered = make(chan struct{})
	a.configRelease = make(chan struct{})
	result := make(chan error, 1)
	go func() { _, err := d.Configure(ctx, p); result <- err }()
	<-a.configEntered
	restart := methods.ConversationAgentRestart{AgentServer: "fixture-agent", RequestID: uuid.NewString()}
	restarted := make(chan methods.ConversationAgentOperationResult, 1)
	go func() { r, err := d.Restart(ctx, restart); result <- err; restarted <- r }()
	close(a.configRelease)
	require.NoError(t, <-result)
	require.NoError(t, <-result)
	assert.Equal(t, "succeeded", (<-restarted).Outcome)
	assert.Equal(t, []string{"fixture-agent"}, store.restarted)
	assert.Equal(t, "small", store.state.AgentServers["fixture-agent"].DefaultConfigOptions["model"])
	fresh, err := d.RefreshConfig(ctx, methods.ConversationAgentState{AgentServer: "fixture-agent"})
	require.NoError(t, err)
	require.NotEmpty(t, fresh.Options)
	assert.Equal(t, "small", string(fresh.Options[0].Select.CurrentValue))
	duplicate, err := d.Restart(ctx, restart)
	require.NoError(t, err)
	assert.Equal(t, "succeeded", duplicate.Outcome)
	assert.Len(t, store.restarted, 1)
}

func TestOwnedSettingsProbeInvalidated(t *testing.T) {
	d, a, _ := settingsFixture(t)
	a.probeEntered = make(chan struct{})
	a.probeRelease = make(chan struct{})
	result := make(chan error, 1)
	p := methods.ConversationAgentState{AgentServer: "fixture-agent"}
	go func() { _, err := d.RefreshConfig(t.Context(), p); result <- err }()
	<-a.probeEntered
	d.AgentInvalidated(t.Context(), p.AgentServer)
	close(a.probeRelease)
	require.ErrorContains(t, <-result, "changed during configuration probe")
	cached, err := d.AgentState(t.Context(), p)
	require.NoError(t, err)
	assert.Empty(t, cached.Options)
	assert.Equal(t, "idle", cached.Readiness)
}

func TestOwnedSettingsGoal(t *testing.T) {
	d, a, _ := settingsFixture(t)
	ctx := t.Context()
	p := boundConfig(t, d)
	agent := &settingsGoalAgent{settingsAgent: a}
	d.s.agent = agent
	req := methods.ConversationGoalAction{ConversationCommand: p.ConversationCommand, ExpectedLeg: p.ExpectedLeg, Action: "pause"}
	_, err := d.GoalAction(ctx, req)
	require.ErrorContains(t, err, "unavailable")
	require.NoError(t, d.s.nav.OwnedWrite(ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
		_, err := tx.Append("acp", json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"native-17","update":{"sessionUpdate":"session_info_update","_meta":{"codex":{"goal":{"objective":"fixture","status":"paused","controlMethod":"_codex/session/goal_control"}}}}}}`))
		return err
	}))
	req.CommandID = uuid.NewString()
	_, err = d.GoalAction(ctx, req)
	require.NoError(t, err)
	_, err = d.GoalAction(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, 1, agent.count)
	req.Action = "resume"
	req.CommandID = uuid.NewString()
	ack, err := d.GoalAction(ctx, req)
	require.NoError(t, err)
	<-a.started
	duplicate, err := d.GoalAction(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, ack, duplicate)
	agent.entered, agent.reply = make(chan struct{}), make(chan struct{})
	req.CommandID = uuid.NewString()
	done := make(chan error, 1)
	go func() { _, err := d.GoalAction(ctx, req); done <- err }()
	select {
	case <-agent.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("goal steer was not dispatched")
	}
	read, cancel := context.WithTimeout(ctx, 2*time.Second)
	_, readErr := d.MCPSettings(read, methods.ConversationMCPSettings{ConversationID: p.ConversationID})
	cancel()
	close(agent.reply)
	assert.NoError(t, readErr)
	require.NoError(t, receiveAction(t, done))
	close(a.finish)
	d.s.owned.turns.Wait()
	assert.Equal(t, []string{"prompt"}, a.calls)
}

type settingsGoalAgent struct {
	*settingsAgent
	count          int
	entered, reply chan struct{}
}

func (a *settingsGoalAgent) Steer(ctx context.Context, _ *methods.ACPSteerParams, _ *glsp.Context) (*methods.ACPSteerOutput, error) {
	close(a.entered)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-a.reply:
		return &methods.ACPSteerOutput{Outcome: methods.ACPSteerOutcomeInjected}, nil
	}
}

func (a *settingsGoalAgent) CodexGoalControl(context.Context, *methods.ACPCodexGoalControlParams, *glsp.Context) (*methods.ACPCodexGoalControlOutput, error) {
	a.count++
	return &methods.ACPCodexGoalControlOutput{}, nil
}

func (a *settingsAgent) MCPSettings(_ context.Context, p *methods.ACPMCPSettingsParams, _ *glsp.Context) (*methods.ACPMCPSettingsOutput, error) {
	a.session = string(p.SessionID)
	return &methods.ACPMCPSettingsOutput{}, nil
}
func TestOwnedSettingsDraftMCP(t *testing.T) {
	d, a, db := settingsFixture(t)
	ctx := t.Context()
	id := "legacy-sessionless"
	_, err := d.MCPSettings(ctx, methods.ConversationMCPSettings{ConversationID: id})
	require.NoError(t, err)
	assert.Equal(t, "session", a.session)
	var binding string
	require.NoError(t, db.QueryRow("SELECT coalesce(session_id,'') FROM conversations WHERE id=?", id).Scan(&binding))
	assert.Empty(t, binding)
	assert.Equal(t, []string{"new"}, a.calls)
}

func TestOwnedSettingsAuthentication(t *testing.T) {
	d, a, db := settingsFixture(t)
	ctx := t.Context()
	name := "fixture-agent"
	_, err := d.RefreshConfig(ctx, methods.ConversationAgentState{AgentServer: name})
	require.NoError(t, err)
	p := methods.ConversationAgentAuthenticate{ConversationAgentOperation: methods.ConversationAgentOperation{AgentServer: name, RequestID: uuid.NewString()}, MethodID: "login"}
	a.authErr = &jsonrpc2.WireError{Code: -32603, Message: "upstream 401 private-fixture-string"}
	r, err := d.Authenticate(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, "failed", r.Outcome)
	state, err := d.AgentState(ctx, methods.ConversationAgentState{AgentServer: name})
	require.NoError(t, err)
	assert.Equal(t, "authenticationRequired", state.Readiness)
	a.authErr = nil
	p.RequestID = uuid.NewString()
	r, err = d.Authenticate(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, "succeeded", r.Outcome)
	state, err = d.AgentState(ctx, methods.ConversationAgentState{AgentServer: name})
	require.NoError(t, err)
	assert.Equal(t, "ready", state.Readiness)
	p.RequestID = uuid.NewString()
	r, err = d.Logout(ctx, p.ConversationAgentOperation)
	require.NoError(t, err)
	assert.Equal(t, "succeeded", r.Outcome)
	state, err = d.AgentState(ctx, methods.ConversationAgentState{AgentServer: name})
	require.NoError(t, err)
	assert.Equal(t, "authenticationRequired", state.Readiness)
	var leak int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM metadata WHERE instr(value,'private-fixture-string')>0").Scan(&leak))
	assert.Zero(t, leak)
}

func TestOwnedSettingsConcurrentProbe(t *testing.T) {
	d, a, _ := settingsFixture(t)
	p := methods.ConversationAgentState{AgentServer: "fixture-agent"}
	a.probeEntered = make(chan struct{})
	a.probeRelease = make(chan struct{})
	first := make(chan error, 1)
	go func() { _, err := d.RefreshConfig(t.Context(), p); first <- err }()
	<-a.probeEntered
	// A second caller joins the same in-flight request and leaves independently.
	waiter, cancel := context.WithCancel(t.Context())
	ctx := WithOwnedSourceCheck(waiter, func() error { cancel(); return nil })
	_, err := d.RefreshConfig(ctx, p)
	require.ErrorIs(t, err, context.Canceled)
	close(a.probeRelease)
	require.NoError(t, <-first)
	assert.Equal(t, []string{"new"}, a.calls)
}

func TestOwnedSettingsDraftConfiguration(t *testing.T) {
	d, _, _ := settingsFixture(t)
	var response methods.ACPNewSessionOutput
	require.NoError(t, json.Unmarshal([]byte(`{"sessionId":"target","configOptions":[],"modes":{"currentModeId":"plan","availableModes":[{"id":"plan","name":"Plan"},{"id":"default","name":"Build"}]}}`), &response))
	view := View{}
	view.ConfigOptions, view.Modes = captureConfig(&response)
	require.NoError(t, d.prepareDraftConfig(&view, &response, nil, Args{}))
	choices, found, err := savedConfiguration(view.Metadata)
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, "default", choices.Mode)
	require.NoError(t, d.prepareDraftConfig(&view, &response, nil, Args{Mode: "plan"}))
	choices, _, err = savedConfiguration(view.Metadata)
	require.NoError(t, err)
	assert.Equal(t, "plan", choices.Mode)
}

func TestDraftEffortFollowsSelectedModel(t *testing.T) {
	var response methods.ACPNewSessionOutput
	require.NoError(t, json.Unmarshal([]byte(`{
		"sessionId":"target",
		"configOptions":[
			{"id":"model","name":"Model","category":"model","type":"select","currentValue":"gpt-6-luna","options":[
				{"value":"gpt-6-luna","name":"GPT-6 Luna"},
				{"value":"gpt-6.3-astra","name":"GPT-6.3 Astra","_meta":{"camber/modelEffort":{
					"id":"reasoning_effort","name":"Reasoning effort","category":"thought_level","type":"select",
					"currentValue":"high","options":[{"value":"high","name":"High"},{"value":"ultra","name":"Ultra"}]
				}}},
				{"value":"none","name":"No effort","_meta":{"camber/modelEffort":null}}
			]},
			{"id":"reasoning_effort","name":"Reasoning effort","category":"thought_level","type":"select",
			 "currentValue":"medium","options":[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"}]}
		]
	}`), &response))
	view := View{}
	view.ConfigOptions, view.Modes = captureConfig(&response)
	var d OwnedSessions
	require.NoError(t, d.prepareDraftConfig(&view, &response, map[string]string{"model": "gpt-6.3-astra", "reasoning_effort": "ultra"}, Args{}))
	saved, _, err := savedConfiguration(view.Metadata)
	require.NoError(t, err)
	assert.Equal(t, "gpt-6.3-astra", saved.Config["model"])
	assert.Equal(t, "ultra", saved.Config["reasoning_effort"])

	defaults := map[string]string{"model": "gpt-6.3-astra", "reasoning_effort": "medium"}
	assert.Equal(t, "high", draftTestValues(response.ConfigOptions, defaults, nil)["reasoning_effort"])
	assert.Equal(t, "ultra", draftTestValues(response.ConfigOptions, defaults, map[string]any{"reasoning_effort": "ultra"})["reasoning_effort"])
	assert.NotContains(t, draftTestValues(response.ConfigOptions, defaults, map[string]any{"model": "none"}), "reasoning_effort")
	assert.Equal(t, "medium", draftTestValues(response.ConfigOptions, defaults, map[string]any{"model": "gpt-6-luna"})["reasoning_effort"])
	assert.Equal(t, "medium", draftTestValues(response.ConfigOptions, nil, nil)["reasoning_effort"])
}

func TestDraftSpeedFollowsSelectedModel(t *testing.T) {
	var response methods.ACPNewSessionOutput
	require.NoError(t, json.Unmarshal([]byte(`{"sessionId":"target","configOptions":[
		{"id":"model","name":"Model","type":"select","category":"model","currentValue":"a","options":[
			{"value":"a","name":"A","_meta":{"camber/modelSpeed":null}},
			{"value":"b","name":"B","_meta":{"camber/modelSpeed":{
				"id":"fast-mode","name":"Speed","type":"select","category":"speed","currentValue":"off",
				"options":[{"value":"off","name":"Standard"},{"value":"on","name":"Fast"}]
			}}}
		]}
	]}`), &response))
	defaults := map[string]string{"model": "b", "fast-mode": "on"}
	var d OwnedSessions
	view := View{}
	view.ConfigOptions, view.Modes = captureConfig(&response)
	require.NoError(t, d.prepareDraftConfig(&view, &response, defaults, Args{}))
	saved, _, err := savedConfiguration(view.Metadata)
	require.NoError(t, err)
	assert.Equal(t, "b", saved.Config["model"])
	assert.Equal(t, "on", saved.Config["fast-mode"])
	assert.Equal(t, "off", draftTestValues(response.ConfigOptions, defaults, map[string]any{"fast-mode": "off"})["fast-mode"])
	assert.Equal(t, "off", draftTestValues(response.ConfigOptions, map[string]string{"model": "b", "fast-mode": "ultrafast"}, nil)["fast-mode"])

	// Switching back must drop the previous model's speed option.
	switched := draftModelOptions(response.ConfigOptions, defaults, nil)
	switched[0].Select.CurrentValue = "b"
	assert.NotContains(t, draftTestValues(switched, defaults, map[string]any{"model": "a"}), "fast-mode")
}

func TestOwnedSettingsLiveCommands(t *testing.T) {
	d, _, _ := settingsFixture(t)
	ctx := t.Context()
	p := boundConfig(t, d)
	snapshot := methods.ConversationAgentState{AgentServer: "fixture-agent"}
	for _, commands := range []string{`[{"name":"go","description":"Go"}]`, `[]`} {
		err := d.s.nav.OwnedWrite(ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
			frame := json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"native-17","update":{"sessionUpdate":"available_commands_update","availableCommands":` + commands + `}}}`)
			_, err := tx.Append("acp", frame)
			if err != nil {
				return err
			}
			changed, err := ProjectOwnedSessionCommands(tx, p.ConversationID, snapshot.AgentServer, frame)
			assert.True(t, changed)
			return err
		})
		require.NoError(t, err)
		d.SessionCommandsChanged(ctx, snapshot.AgentServer)
		result, err := d.AgentState(ctx, snapshot)
		require.NoError(t, err)
		raw, err := json.Marshal(result.AvailableCommands)
		require.NoError(t, err)
		assert.JSONEq(t, commands, string(raw))
	}
}

func draftTestValues(options []acpsdk.SessionConfigOption, defaults map[string]string, explicit map[string]any) map[string]any {
	out := map[string]any{}
	for _, opt := range ownedDraftOptions(options, defaults, explicit) {
		if opt.Select != nil {
			out[string(opt.Select.Id)] = string(opt.Select.CurrentValue)
		}
		if opt.Boolean != nil {
			out[string(opt.Boolean.Id)] = opt.Boolean.CurrentValue
		}
	}
	return out
}

func TestOwnedSettingsWithoutConversation(t *testing.T) {
	d, a, db := settingsFixture(t)
	ctx := t.Context()
	var initial, after int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversations").Scan(&initial))
	_, err := d.MCPSettings(ctx, methods.ConversationMCPSettings{AgentServer: "fixture-agent"})
	require.NoError(t, err)
	assert.Equal(t, "session", a.session)
	server, url, variable, secret := "mail", "https://example.test", "account", "private-input-value"
	p := methods.ConversationMCPChange{AgentServer: "fixture-agent", CommandID: uuid.NewString(), Operation: methods.ConversationMCPOperation{Type: "setInputVariable", ServerID: &server, ServerURL: &url, VariableName: &variable, Value: &secret}}
	for range 2 {
		_, err = d.MCPChange(ctx, p)
		require.ErrorContains(t, err, "Agent rejected MCP operation")
	}
	assert.Equal(t, 1, a.mutations)
	secret = "replacement"
	_, err = d.MCPChange(ctx, p)
	require.ErrorContains(t, err, "MCP command ID reused")
	p.ConversationID = "legacy-sessionless"
	_, err = d.MCPChange(ctx, p)
	require.Error(t, err)
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversations").Scan(&after))
	assert.Equal(t, initial, after)
	var leaked int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM metadata WHERE instr(value,'private-input-value')>0").Scan(&leaked))
	assert.Zero(t, leaked)
}

func TestDaemonLoginShowsWhereToEnterProviderCode(t *testing.T) {
	settings := &OwnedSettings{}
	settings.ConfigureDaemonLogin("Claude keychain troubleshooting")
	for _, tc := range []struct {
		name, instructions, credentialHint string
	}{
		{"@agentclientprotocol/claude-agent-acp", "paste it back into that terminal", "Claude keychain troubleshooting"},
		{"@agentclientprotocol/codex-acp", "on the provider page", "cli_auth_credentials_store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := OwnedAgentSnapshot{Info: &acpsdk.Implementation{Name: tc.name}, AuthMethods: []methods.ConversationAgentAuthMethod{{}}}
			settings.setAuthRequired(&state)
			require.NotNil(t, state.Error)
			assert.Contains(t, state.Error.Message, tc.instructions)
			assert.Contains(t, state.Error.Message, tc.credentialHint)
		})
	}
}

type missingSettingsSession struct {
	*settingsAgent
	restores int
}

func (a *missingSettingsSession) OwnedLoadSession(ctx context.Context, p acpproxy.OwnedLoadParams, g *glsp.Context) (*acpproxy.OwnedLoadResult, error) {
	if !p.Restore {
		return a.openTestAgent.OwnedLoadSession(ctx, p, g)
	}
	a.restores++
	e := &jsonrpc2.WireError{Code: -32002, Message: "Resource not found"}
	e.SetError(map[string]any{"sessionId": p.SessionId})
	return nil, e
}
func (a *missingSettingsSession) NewSession(ctx context.Context, p *methods.ACPNewSessionParams, g *glsp.Context) (*methods.ACPNewSessionOutput, error) {
	return a.fakeAgent.NewSession(ctx, p, g)
}
func TestConfigureMissingEmptySession(t *testing.T) {
	d, a, db := settingsFixture(t)
	agent := &missingSettingsSession{settingsAgent: a}
	d.s.agent = agent
	a.replay = []json.RawMessage{}
	p := boundConfig(t, d)
	_, err := db.Exec(`UPDATE conversations SET metadata_json=json_set(metadata_json,'$.sessionConfig.selections.reasoning_effort','high') WHERE id=?`, p.ConversationID)
	require.NoError(t, err)
	delete(d.warm, p.ConversationID)
	var title string
	require.NoError(t, db.QueryRow("SELECT title FROM conversations WHERE id=?", p.ConversationID).Scan(&title))
	_, err = d.Configure(t.Context(), p)
	require.NoError(t, err)
	assert.Equal(t, 1, agent.restores)
	var session, after, model, effort string
	require.NoError(t, db.QueryRow(`SELECT session_id,title,json_extract(metadata_json,'$.sessionConfig.selections.model'),json_extract(metadata_json,'$.sessionConfig.selections.reasoning_effort') FROM conversations WHERE id=?`, p.ConversationID).Scan(&session, &after, &model, &effort))
	assert.Equal(t, "session", session)
	assert.Equal(t, title, after)
	assert.Equal(t, "large", model)
	assert.Equal(t, "high", effort)
}

func TestConfigureMissingSessionWithHistoryKeepsBinding(t *testing.T) {
	d, a, _ := settingsFixture(t)
	agent := &missingSettingsSession{settingsAgent: a}
	d.s.agent = agent
	p := boundConfig(t, d)
	delete(d.warm, p.ConversationID)
	_, err := d.Configure(t.Context(), p)
	require.ErrorContains(t, err, "Resource not found")
	assert.Equal(t, 1, agent.restores)
	assert.NotContains(t, a.calls, "new")
}

func TestOwnedHistoryLargeFinalPage(t *testing.T) {
	d, a, _ := settingsFixture(t)
	a.history = &methods.ACPListSessionsOutput{Sessions: make([]acpsdk.SessionInfo, 2001)}
	a.history.Sessions[2000].SessionId = "last"
	page, err := d.AgentHistory(t.Context(), methods.ConversationAgentHistory{ConversationAgentState: methods.ConversationAgentState{AgentServer: "fixture-agent"}})
	require.NoError(t, err)
	require.Len(t, page.Sessions, 2001)
	assert.True(t, page.Complete)
	assert.EqualValues(t, "last", page.Sessions[2000].SessionId)
}

type busyWorkspaceAgent struct{ *settingsAgent }

func (busyWorkspaceAgent) AdmitWorkspaceBinding(...string) (func(), error) {
	return nil, errors.New("workspace reserved")
}

func TestCreationAndDiscoveryRespectWorkspaceReservation(t *testing.T) {
	d, a, db := settingsFixture(t)
	d.s.agent = busyWorkspaceAgent{a}
	root := registerProject(t, d.s)
	agent, session := "fixture-agent", "real"
	_, err := d.InspectDiscovered(t.Context(), methods.ConversationOpen{ConversationID: "unpublished", Intent: "inspect", AgentServer: &agent, Workspace: &root, DiscoveredSessionID: &session})
	require.ErrorContains(t, err, "workspace reserved")
	var wire *jsonrpc2.WireError
	require.ErrorAs(t, err, &wire)
	require.JSONEq(t, `{"reason":"BUSY"}`, string(*wire.Data))
	_, err = d.create(t.Context(), Args{AgentServer: agent, WorkspacePath: root, Text: "task"}, "", createIndependent, nil)
	require.ErrorContains(t, err, "workspace reserved")
	var n int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversations WHERE id='unpublished'").Scan(&n))
	require.Zero(t, n)
}

func TestStandaloneWorktreeCreationAndRenameRespectReservation(t *testing.T) {
	t.Setenv("HOME", resolvedTempDir(t))
	t.Cleanup(xdg.Reload)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	xdg.Reload()
	d, a, _ := settingsFixture(t)
	d.s.agent = busyWorkspaceAgent{a}
	root := registerProject(t, d.s)
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-qm", "fixture")
	p, err := d.s.createWorktree(t.Context(), Args{ProjectPath: root, WorktreeName: "under-setup"}, nil)
	require.ErrorContains(t, err, "workspace reserved")
	require.DirExists(t, p.Path)
	_, err = dispatchRaw(d.s, "", "worktrees.rename", map[string]any{"workspacePath": p.Path, "name": "new"}, nil)
	require.ErrorContains(t, err, "workspace reserved")
}
