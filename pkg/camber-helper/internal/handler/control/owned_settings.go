package control

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"log/slog"
	"maps"
	"math"
	"path/filepath"
	"sync"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"golang.org/x/sync/singleflight"
)

// OwnedSettings shares the elected driver's conversation and agent gates.
// Construct once, after acquiring the writer lease.
type OwnedSettings struct {
	*OwnedSessions
	daemon       bool
	keychainHint string
	key          []byte
	probes       singleflight.Group
	quota        singleflight.Group
	agents       sync.Map // normalized server -> *ownedAgentState
}

func NewOwnedSettings(sessions *OwnedSessions, canonicalDB string) (*OwnedSettings, error) {
	if !filepath.IsAbs(canonicalDB) {
		return nil, errors.New("owned settings require canonical database path")
	}
	key, err := interactionReceiptKey(canonicalDB + ".owned-answer-key")
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("camber/settings/v2"))
	d := &OwnedSettings{OwnedSessions: sessions, key: mac.Sum(nil)}
	if err := d.migrateProbeIDs(sessions.s.owned.ctx); err != nil {
		return nil, err
	}
	changes, err := sessions.s.nav.OwnedAgentChanges(sessions.s.owned.ctx, -1, math.MaxInt64)
	if err != nil {
		return nil, err
	}
	for _, change := range changes {
		d.agentState(change.AgentServer).revision.Store(change.Revision)
	}
	return d, nil
}

func (d *OwnedSettings) sensitiveDigest(p any) (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, d.key)
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

type settingTarget struct {
	releaseAgent func()
	view         View
	open         methods.ConversationOpenResult
}

func (d *OwnedSettings) targetLocked(ctx context.Context, id, leg, caller string) (settingTarget, error) {
	var t settingTarget
	if leg != "" {
		current, _, err := d.s.nav.OwnedImportBinding(ctx, id)
		if err != nil {
			return t, err
		}
		if current == nil || current.LegID != leg {
			return t, ownedError("STALE_REVISION", "Conversation leg changed")
		}
	}
	opened, err := d.openLocked(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, caller)
	if err != nil {
		return t, err
	}
	if opened.ReadOnly {
		return t, ownedError("READ_ONLY", "Conversation is read-only")
	}
	if leg != "" && (opened.Binding == nil || leg != opened.Binding.LegID) {
		return t, ownedError("STALE_REVISION", "Conversation leg changed")
	}
	t.open = opened
	t.view, err = d.s.view(ctx, id)
	if err != nil {
		return t, err
	}
	if opened.Binding == nil {
		// Only MCP methods omit expectedLeg. A persisted draft can use the
		// agent's throwaway settings session without binding the conversation.
		t.view.AgentServer = acpproxy.NormalizeAgentServerName(t.view.AgentServer)
		state, err := d.AgentState(ctx, methods.ConversationAgentState{AgentServer: t.view.AgentServer})
		if err != nil {
			return t, err
		}
		if state.Readiness != "ready" || !d.hasProbe(t.view.AgentServer) {
			state, err = d.RefreshConfig(ctx, methods.ConversationAgentState{AgentServer: t.view.AgentServer})
			if err != nil {
				return t, err
			}
		}
		if state.Error != nil {
			return t, &jsonrpc2.WireError{Code: state.Error.Code, Message: state.Error.Message}
		}
		t.open.State.Capabilities = state.Capabilities
	}
	if opened.Binding != nil {
		t.view.AgentServer = opened.Binding.AgentServer
	}
	return t, nil
}

func (d *OwnedSettings) hasProbe(name string) bool {
	a := d.agentState(name)
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.probeSession != ""
}

// Called with the agent gate held so a restart or replacement probe cannot
// redirect a request after resolving the conversation.
func (d *OwnedSettings) currentTarget(t *settingTarget) bool {
	if t.open.Binding != nil {
		return d.isWarm(t.view.ID, t.open.Binding.ConversationBindingIdentity)
	}
	a := d.agentState(t.view.AgentServer)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.probeSession == "" || a.state == nil || a.state.Readiness != "ready" {
		return false
	}
	if a.probeGeneration != nil {
		_, live := a.probeGeneration.ProbeCommands(a.probeSession)
		if live == nil {
			return false
		}
	}
	t.open.State.Capabilities = a.state.Capabilities
	t.view.SessionID = a.probeSession
	return true
}

// apply returns a projection to commit with the receipt. No external call runs
// inside the transaction. Errors after an ambiguous dispatch stay uncertain.
type settingsProjection func(*acpnav.OwnedTx, *sql.Tx) error
type settingsAction func(settingTarget) (settingsProjection, error)

func (d *OwnedSettings) mutate(ctx context.Context, c methods.ConversationCommand, method, leg, caller string, params any, apply settingsAction) (methods.ConversationAck, error) {
	return d.withSettingTarget(ctx, c, method, leg, caller, params, func(r *ownedReceipt, t settingTarget) (methods.ConversationAck, error) {
		if method == "syncLocalModel" {
			if _, busy := d.s.owned.live.Load(t.view.ID); busy || ownedBusy(t.view) {
				return methods.ConversationAck{}, nil
			}
		}
		ack, err := d.settleSetting(ctx, r, method, func() (settingsProjection, error) { return apply(t) })
		if err == nil && (method == "configure" || method == "syncLocalModel") {
			finish := context.WithoutCancel(ctx)
			if err := d.cacheConfiguredSession(finish, t); err != nil {
				d.AgentInvalidated(finish, t.view.AgentServer)
			}
			d.s.nav.NotifyDidChange(finish, d.s.owned.g)
		}
		return ack, err
	})
}

func (d *OwnedSettings) withSettingTarget(ctx context.Context, c methods.ConversationCommand, method, leg, caller string, params any, dispatch func(*ownedReceipt, settingTarget) (methods.ConversationAck, error)) (methods.ConversationAck, error) {
	r, err := d.s.beginOwned(ctx, c, method, params)
	if r.release == nil {
		return r.ack, err
	}
	defer r.release()
	t, err := d.targetLocked(ctx, c.ConversationID, leg, caller)
	if err != nil && method == "configure" {
		t, err = d.recoverMissingConfigTargetLocked(ctx, c.ConversationID, leg, caller, err)
	}
	if err != nil {
		var refusal *jsonrpc2.WireError
		if errors.As(err, &refusal) {
			r.rejection = refusal
			return r.result(d.s.nav.OwnedWrite(ctx, c.ConversationID, func(tx *acpnav.OwnedTx) error { return r.save(tx, 0) }))
		}
		return r.ack, err
	}
	unlock, err := d.reserveAgent(ctx, acpproxy.NormalizeAgentServerName(t.view.AgentServer))
	if err != nil {
		return r.ack, err
	}
	t.releaseAgent = sync.OnceFunc(unlock)
	defer t.releaseAgent()
	if err = checkOwnedSource(ctx); err != nil {
		return r.ack, err
	}
	if !d.currentTarget(&t) {
		return r.ack, ownedError("STALE_REVISION", "Agent session changed")
	}
	return dispatch(&r, t)
}

// A missing session can be replaced only for the exact previously authorized
// leg, before the conversation has prompt history. The replacement transaction
// checks the same log head again before publishing the successor.
func (d *OwnedSettings) recoverMissingConfigTargetLocked(ctx context.Context, id, leg, caller string, cause error) (settingTarget, error) {
	var t settingTarget
	var rpc *jsonrpc2.WireError
	if !errors.As(cause, &rpc) || rpc.Code != -32002 || rpc.Data == nil {
		return t, cause
	}
	var missing struct {
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(*rpc.Data, &missing) != nil || missing.SessionID == "" {
		return t, cause
	}
	b, _, err := d.s.nav.OwnedImportBinding(ctx, id)
	if err != nil {
		return t, err
	}
	if b == nil || b.LegID != leg || b.SessionID != missing.SessionID {
		return t, cause
	}
	var prior methods.ConversationOpenResult
	if err = d.s.nav.ReadControlState(ctx, "ownedOpen/"+id, &prior); err != nil {
		return t, err
	}
	if prior.ReadOnly || prior.State.HistoryState != "empty" {
		return t, cause
	}
	var head int64
	var prompted bool
	err = d.s.nav.ReadOwnedBinding(ctx, id, func(_ *acpnav.OwnedTx, tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT coalesce(max(seq),0),coalesce(max(kind IN ('turnStarted','turnEnded','userMessage','legacyLeg','historyRebased')),0) FROM conversation_events WHERE conversation_id=?`, id).Scan(&head, &prompted)
	})
	if err != nil {
		return t, err
	}
	if prompted {
		return t, cause
	}
	v, err := d.s.view(ctx, id)
	if err != nil {
		return t, err
	}
	if _, err = d.rebindEmptySessionLocked(ctx, v, *b, head, caller); err != nil {
		return t, err
	}
	return d.targetLocked(ctx, id, "", caller)
}

func (d *OwnedSettings) settleSetting(ctx context.Context, r *ownedReceipt, method string, apply func() (settingsProjection, error)) (methods.ConversationAck, error) {
	c := r.command
	err := d.s.nav.OwnedWrite(ctx, c.ConversationID, r.savePending)
	if err != nil {
		return r.result(err)
	}
	projection, callErr := apply()
	settled := methods.ConversationOperationSettled{CommandID: c.CommandID, Operation: method, Outcome: "succeeded"}
	if callErr != nil {
		var rpc *jsonrpc2.WireError
		if errors.As(callErr, &rpc) {
			r.rejection = rpc
			settled.Outcome = "failed"
		} else {
			r.rejection = ownedError("DELIVERY_UNKNOWN", "Agent operation could not be confirmed")
			settled.Outcome = "deliveryUnknown"
		}
		settled.Error = &methods.ConversationFailure{Code: r.rejection.Code, Message: r.rejection.Message}
	}
	finish := context.WithoutCancel(ctx)
	err = d.s.nav.WriteOwnedBinding(finish, c.ConversationID, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
		if projection != nil {
			if err := projection(tx, db); err != nil {
				return err
			}
		}
		seq, err := tx.Append("operationSettled", settled)
		if err != nil {
			return err
		}
		return r.save(tx, seq)
	})
	return r.result(err)
}

// Configure is for authorized interactive endpoints. A CLI adapter must
// enforce the token-based config escalation policy independently.
func (d *OwnedSettings) Configure(ctx context.Context, p methods.ConversationConfigure) (methods.ConversationAck, error) {
	if err := d.validateAction(&p); err != nil {
		return methods.ConversationAck{}, err
	}
	return d.configure(ctx, p, false)
}

// SyncLocalModel reconciles a catalog change on a warm, bound local session.
// Return applied=false for a draft, a cold session or a busy conversation.
// On idle, retry a deferred catalog change with the same command identity.
func (d *OwnedSettings) SyncLocalModel(ctx context.Context, c methods.ConversationCommand, expectedLeg string) (methods.ConversationAck, bool, error) {
	b, _, err := d.s.nav.OwnedImportBinding(ctx, c.ConversationID)
	if err != nil {
		return methods.ConversationAck{}, false, err
	}
	if b == nil || b.AgentServer != "local" || !d.isWarm(c.ConversationID, *b) {
		return methods.ConversationAck{}, false, nil
	}
	if expectedLeg == "" || b.LegID != expectedLeg {
		return methods.ConversationAck{}, false, ownedError("STALE_REVISION", "Local session changed")
	}
	p := methods.ConversationConfigure{ConversationCommand: c, ExpectedLeg: expectedLeg}
	ack, err := d.configure(ctx, p, true)
	return ack, err == nil && ack.CommandID != "", err
}

func (d *OwnedSettings) configure(ctx context.Context, p methods.ConversationConfigure, machine bool) (methods.ConversationAck, error) {
	method := "configure"
	if machine {
		method = "syncLocalModel"
	}
	return d.mutate(ctx, p.ConversationCommand, method, p.ExpectedLeg, p.ConversationID, p, func(t settingTarget) (settingsProjection, error) {
		v := t.view
		if opts, modes, ok := d.s.liveConfiguration(v); ok {
			v.ConfigOptions, v.Modes = opts, modes
		}
		agentState := d.agentState(t.open.Binding.AgentServer)
		epoch := agentState.generation.Load()
		if machine {
			if err := d.syncLocalCatalog(ctx, &v, p); err != nil {
				return nil, err
			}
		} else if err := d.changeSetting(ctx, &v, p); err != nil {
			return nil, err
		}
		if agentState.generation.Load() != epoch || !d.isWarm(v.ID, t.open.Binding.ConversationBindingIdentity) {
			return nil, errors.New("agent restarted during configure")
		}
		config := methods.ConversationConfigState{LegID: t.open.Binding.LegID, RequestID: &p.CommandID, AvailableCommands: []methods.ConversationAvailableCommand{}, Options: []methods.ConversationConfigOption{}}
		if len(v.ConfigOptions) > 0 {
			if err := json.Unmarshal(v.ConfigOptions, &config.Options); err != nil {
				return nil, err
			}
		}
		if len(v.Modes) > 0 {
			if err := json.Unmarshal(v.Modes, &config.Modes); err != nil {
				return nil, err
			}
		}
		if err := d.s.nav.ReadControlState(ctx, "ownedCommands/"+v.ID, &config.AvailableCommands); err != nil {
			return nil, err
		}
		if !machine && p.OptionID != nil {
			var options []ownedNamedOption
			if err := json.Unmarshal(v.ConfigOptions, &options); err != nil {
				return nil, err
			}
			for _, o := range options {
				if o.ID == *p.OptionID && rememberOwnedOption(o) {
					agentState.mu.Lock()
					if agentState.picks == nil {
						agentState.picks = map[string]any{}
					}
					agentState.picks[o.ID] = o.Current
					agentState.mu.Unlock()
					if ops := d.s.currentTools().AgentServers.Ops; ops != nil {
						if _, err := ops.SetAgentDefaultConfigOption(ctx, &methods.AppSetAgentDefaultConfigOptionParams{AgentServer: v.AgentServer, OptionID: o.ID, Value: fmt.Sprint(o.Current)}, d.s.owned.g); err != nil {
							return nil, err
						}
					}
				}
			}
		}
		var snapshot struct {
			Selections map[string]any `json:"selections"`
			ModeID     any            `json:"modeId"`
		}
		snapshot.Selections = map[string]any{}
		for _, o := range parseOptions(v.ConfigOptions) {
			snapshot.Selections[o.ID] = o.Current
		}
		if config.Modes != nil {
			snapshot.ModeID = config.Modes.CurrentModeId
		}
		raw, err := json.Marshal(snapshot)
		if err != nil {
			return nil, err
		}
		return func(tx *acpnav.OwnedTx, db *sql.Tx) error {
			res, err := db.ExecContext(context.WithoutCancel(ctx), `UPDATE conversations SET metadata_json=json_set(COALESCE(NULLIF(metadata_json,''),'{}'),'$.sessionConfig',json(?)) WHERE id=? AND session_id=? AND archived=0`, string(raw), v.ID, v.SessionID)
			if err = oneOwnedRow(res, err); err != nil {
				return err
			}
			if err := saveOpenProjection(tx, v, t.open, false, nil); err != nil {
				return err
			}
			_, err = tx.Append("configState", config)
			return err
		}, nil
	})
}

func (d *OwnedSettings) changeSetting(ctx context.Context, v *View, p methods.ConversationConfigure) error {
	agent := methods.ACPAgentServerParams{AgentServer: v.AgentServer}
	if p.ModeID != nil {
		var modes acpsdk.SessionModeState
		if json.Unmarshal(v.Modes, &modes) != nil {
			return invalidOwned("Session has no mode picker")
		}
		for _, m := range modes.AvailableModes {
			if string(m.Id) == *p.ModeID {
				_, err := d.s.agent.SetMode(ctx, &methods.ACPSetModeParams{ACPAgentServerParams: agent, SetSessionModeRequest: acpsdk.SetSessionModeRequest{SessionId: acpsdk.SessionId(v.SessionID), ModeId: m.Id}}, d.s.owned.g)
				if err != nil {
					return err
				}
				modes.CurrentModeId = m.Id
				v.Modes, err = json.Marshal(modes)
				return err
			}
		}
		return invalidOwned("Unsupported session mode")
	}
	var value any
	if err := json.Unmarshal([]byte(*p.Value), &value); err != nil {
		return invalidOwned("Invalid option value")
	}
	values := map[string]any{*p.OptionID: value}
	if err := validateConfigKeys(parseOptions(v.ConfigOptions), values); err != nil {
		return invalidOwned(err.Error())
	}
	res, err := d.s.setConfigOption(ctx, *v, *p.OptionID, value, d.s.owned.g)
	if err != nil {
		return err
	}
	if res != nil && res.ConfigOptions != nil {
		v.ConfigOptions, err = json.Marshal(res.ConfigOptions)
	} else {
		overlaySelections(v, Args{Config: values})
	}
	syncLegacyMode(v)
	return err
}

// The conversation transaction is authoritative. The agent cache is shared
// draft presentation, rebuilt by a probe if its independent write fails.
func (d *OwnedSettings) cacheConfiguredSession(ctx context.Context, t settingTarget) error {
	name := t.view.AgentServer
	v, err := d.s.view(ctx, t.view.ID)
	if err != nil {
		return err
	}
	epoch := d.agentState(name).generation.Load()
	state, err := d.AgentState(ctx, methods.ConversationAgentState{AgentServer: name})
	if err != nil {
		return err
	}
	var options []acpsdk.SessionConfigOption
	if len(v.ConfigOptions) > 0 {
		if err = json.Unmarshal(v.ConfigOptions, &options); err != nil {
			return err
		}
	}
	state.Modes = nil
	if len(v.Modes) > 0 {
		if err = json.Unmarshal(v.Modes, &state.Modes); err != nil {
			return err
		}
	}
	defaults, err := d.agentDefaults(ctx, name)
	if err != nil {
		return err
	}
	options, err = d.optionsWithLocalModels(ctx, name, options)
	if err != nil {
		return err
	}
	state.Options = ownedDraftOptions(options, defaults, nil)
	state.Modes = ownedDraftModes(state.Modes, state.Options, "")
	state.Capabilities = t.open.State.Capabilities
	a := d.agentState(name)
	a.mu.Lock()
	if a.generation.Load() != epoch || !d.isWarm(v.ID, t.open.Binding.ConversationBindingIdentity) {
		a.mu.Unlock()
		return errors.New("agent changed before config cache update")
	}
	if err = d.persistAgentCache(ctx, state); err != nil {
		a.mu.Unlock()
		return err
	}
	state.Revision = a.revision.Add(1)
	a.state = &state
	a.mu.Unlock()
	d.notifyAgent(ctx, name, state.Revision)
	return nil
}

func localOptionSelection(options []acpsdk.SessionConfigOption) string {
	for _, o := range options {
		if o.Select != nil && (o.Select.Id == "model" || o.Select.Category != nil && *o.Select.Category == "model") {
			return string(o.Select.CurrentValue)
		}
	}
	return ""
}

func (d *OwnedSettings) syncLocalCatalog(ctx context.Context, v *View, p methods.ConversationConfigure) error {
	if v.AgentServer != "local" {
		return ownedError("STALE_REVISION", "Local session changed")
	}
	var reported []acpsdk.SessionConfigOption
	if len(v.ConfigOptions) > 0 {
		if err := json.Unmarshal(v.ConfigOptions, &reported); err != nil {
			return err
		}
	}
	service := d.s.currentTools().LocalInference
	if service == nil {
		return ownedError("UNSUPPORTED", "Local model catalog unavailable")
	}
	local, err := service.GetState(ctx, &methods.LocalInferenceGetStateParams{}, d.s.owned.g)
	if err != nil {
		return err
	}
	previous := localOptionSelection(reported)
	resolved := ownedLocalOptions(reported, local)
	v.ConfigOptions, err = json.Marshal(resolved)
	if err != nil {
		return err
	}
	next := localOptionSelection(resolved)
	if next != "" && next != previous {
		id := "model"
		value, _ := json.Marshal(next)
		typed := methods.ConversationConfigValue(value)
		p.OptionID = &id
		p.Value = &typed
		if err := d.changeSetting(ctx, v, p); err != nil {
			return err
		}
		var updated []acpsdk.SessionConfigOption
		if err := json.Unmarshal(v.ConfigOptions, &updated); err != nil {
			return err
		}
		v.ConfigOptions, err = json.Marshal(ownedLocalOptions(updated, local))
		if err != nil {
			return err
		}
	}
	return nil
}

// WatchSettingsChanges serializes background reconfiguration outside turn,
// transport and storage locks. Coalesce catalog changes while a turn runs.
func (d *OwnedSettings) WatchSettingsChanges(ctx context.Context, connectors, models <-chan struct{}, idle <-chan struct{}) {
	pending := map[string]methods.ConversationCommand{}
	for {
		var refresh, model bool
		select {
		case <-ctx.Done():
			return
		case <-connectors:
			refresh = true
		case <-models:
			model = true
		case <-idle:
		}
		d.mu.Lock()
		warm := maps.Clone(d.warm)
		d.mu.Unlock()
		for id := range pending {
			if _, ok := warm[id]; !ok {
				delete(pending, id)
			}
		}
		for id, w := range warm {
			if _, err := d.RefreshConnectors(ctx, id, refresh); err != nil && ctx.Err() == nil {
				slog.Warn("owned connector refresh failed", "error", err)
			}
			if w.binding.AgentServer != "local" {
				continue
			}
			if model {
				pending[id] = methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}
			}
			if c, ok := pending[id]; ok {
				_, applied, err := d.SyncLocalModel(ctx, c, w.binding.LegID)
				if applied || err != nil {
					delete(pending, id)
				}
				if err != nil && ctx.Err() == nil {
					slog.Warn("owned local model refresh failed", "error", err)
				}
			}
		}
	}
}
func (d *OwnedSessions) OnTurnIdle(f func(string)) { d.s.owned.onIdle = f }
