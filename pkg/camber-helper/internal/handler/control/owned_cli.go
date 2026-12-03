package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/google/uuid"
	"github.com/tliron/glsp"
)

// DispatchCLI accepts native control requests on the elected writer. The
// transport must establish host visibility and native CLI origin first.
func (d *OwnedSessions) DispatchCLI(ctx context.Context, p *methods.ControlDispatchParams) (json.RawMessage, error) {
	return d.dispatchCLI(ctx, p, d.s.owned.g, nil)
}

func (d *OwnedSessions) dispatchCLI(ctx context.Context, p *methods.ControlDispatchParams, host *glsp.Context, settings *OwnedSettings) (json.RawMessage, error) {
	if p == nil {
		return nil, invalidOwned("missing control command")
	}
	out, err := d.runCLI(ctx, p, host, settings)
	if err != nil {
		return nil, d.RedactOwnedCLIError(err)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, d.RedactOwnedCLIError(err)
	}
	if d.s.callers != nil {
		raw = d.s.callers.RedactCallerTokens(raw)
	}
	return raw, nil
}

func cliCommand(id, action, request string) methods.ConversationCommand {
	if request == "" {
		request = uuid.NewString()
	}
	return methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewSHA1(uuid.NameSpaceURL, []byte("camber/control/"+action+"/"+request)).String()}
}

func (d *OwnedSessions) cliSend(ctx context.Context, a Args, caller string) (any, error) {
	s := d.s
	if strings.TrimSpace(a.Text) == "" {
		return nil, invalidOwned("text is required")
	}
	if a.RequestID == "" {
		a.RequestID = uuid.NewString()
	}
	command := cliCommand(a.ConversationID, "chat.send", a.RequestID)
	p := methods.ConversationSend{ConversationCommand: command, Dispatch: "start", Text: a.Text}
	prompt := cliPrompt(ctx, p, a.RequestID, caller)
	if err := d.validateAction(prompt.rich); err != nil {
		return nil, err
	}
	if s.callers != nil && string(s.callers.RedactCallerTokens([]byte(a.RequestID))) != a.RequestID {
		return nil, invalidOwned("private caller token in command")
	}
	source := ctx
	ctx = WithOwnedSourceCheck(ctx, func() error {
		if err := checkOwnedSource(source); err != nil {
			return err
		}
		v, err := s.view(source, a.ConversationID)
		if err != nil {
			return err
		}
		if !stillOwnsCaller(source) {
			return ownedError("FORBIDDEN", "Caller proof expired")
		}
		return s.checkPromptEscalation(source, v, caller, "sending to")
	})
	r, err := s.beginOwned(ctx, command, "chat.send", &p)
	if err != nil {
		return nil, err
	}
	turn := a.ConversationID + "/" + a.RequestID
	var saved Record
	if r.release != nil {
		defer r.release()
		v, err := s.view(ctx, a.ConversationID)
		if err != nil {
			return nil, err
		}
		if err = archivedError(v); err != nil {
			return nil, err
		}
		if err = s.nav.ReadControlState(ctx, "turn/"+turn, &saved); err != nil {
			return nil, err
		}
		if saved.TurnID != "" {
			// A genuine owned send was already handled by receipt lookup. Never
			// alias this CLI command to a UI turn with the same public suffix.
			b, err := d.cliBounds(ctx, v.ID, turn)
			if err != nil {
				return nil, err
			}
			if b.start > 0 || saved.TurnRequestHash != fmt.Sprintf("%x", sha256.Sum256([]byte(a.Text))) {
				return nil, ownedError("ID_CONFLICT", "requestId was already used for a different command")
			}
		} else if _, err = d.prepareActionLocked(ctx, &r, prompt, false); err != nil {
			return nil, err
		}
	}
	if err = s.nav.ReadControlState(ctx, "turn/"+turn, &saved); err != nil {
		return nil, err
	}
	if saved.TurnID != turn {
		return nil, ownedError("DELIVERY_UNKNOWN", "Inspect the conversation before retrying")
	}
	b, err := d.cliBounds(ctx, a.ConversationID, turn)
	if err != nil {
		return nil, err
	}
	if b.start > 0 {
		saved.Cursor = b.cursor(b.start, 0)
	}
	return map[string]any{"conversationId": a.ConversationID, "turnId": turn, "cursor": saved.Cursor}, nil
}

func cliPrompt(ctx context.Context, p methods.ConversationSend, requestID, caller string) ownedPrompt {
	block, _ := json.Marshal(content(p.Text)[0])
	rich := &methods.ConversationSendBlocks{ConversationCommand: p.ConversationCommand, Dispatch: p.Dispatch, Text: p.Text, Content: []methods.ConversationContentBlock{{RawMessage: block}}}
	prompt := ownedPrompt{ConversationSend: p, rich: rich, requestID: requestID, messageID: p.CommandID, caller: caller, origin: methods.ClientOriginFromContext(ctx), instance: acpproxy.ControlInstance(ctx)}
	prompt.checkCaller, _ = ctx.Value(ownedCallerProofKey{}).(func() bool)
	return prompt
}

func (d *OwnedSessions) cliCreateResult(ctx context.Context, out any) (any, error) {
	response := out.(map[string]any)
	v := response["conversation"].(View)
	b, err := d.cliBounds(ctx, v.ID, response["turnId"].(string))
	if err != nil {
		return nil, err
	}
	if b.start > 0 {
		response["cursor"] = b.cursor(b.start, 0)
		if v.TurnID == b.turn {
			if b.end > 0 {
				v.EndCursor = b.cursor(b.end, 0)
			}
			v.Cursor = b.cursor(b.start, 0)
			response["conversation"] = v
		}
	}
	return response, nil
}

// spawnDefault is private to one native create and its first synchronous
// admission. Never persist it or reconstruct it on retry or restore.
type spawnDefault struct {
	conversation, agent, session string
	options, modes               json.RawMessage
	generation                   *acpproxy.OwnedCaptureGeneration
}

// Config setters and nav persistence may re-encode JSON and synchronize the
// legacy mode mirror. Compare the effective permission schema, including
// display names, independently of unrelated model and effort changes.
func spawnMode(options, modes json.RawMessage) string {
	var permissions []option
	for _, option := range parseOptions(options) {
		if optionInCategory(option, "mode") {
			permissions = append(permissions, option)
		}
	}
	if len(permissions) > 0 {
		raw, _ := json.Marshal(permissions)
		return string(raw)
	}
	var legacy any
	if json.Unmarshal(modes, &legacy) != nil {
		return ""
	}
	raw, _ := json.Marshal(legacy)
	return string(raw)
}

func (p ownedPrompt) checkEscalation(ctx context.Context, s *Service, v View) error {
	if !stillOwnsCaller(ctx) {
		return ownedError("FORBIDDEN", "Caller proof expired")
	}
	proof := p.spawnDefault
	if proof != nil && !p.restored && v.ID == proof.conversation && v.AgentServer == proof.agent && v.SessionID == proof.session {
		options, modes, live := s.liveConfiguration(v)
		if !live {
			if proof.generation != nil {
				return ownedError("STALE_REVISION", "Provider configuration unavailable before first prompt")
			}
			options, modes = v.ConfigOptions, v.Modes
		}
		if spawnMode(options, modes) == spawnMode(proof.options, proof.modes) {
			return nil
		}
	}
	return s.checkPromptEscalation(ctx, v, p.caller, "sending to")
}

// The create request digest and preparation record are already durable. Keep
// the same conversation reservation through configuration and first admission.
func (d *OwnedSessions) launchCreateLocked(ctx context.Context, v *View, a Args, mode createMode, caller string, initial *spawnDefault) error {
	if err := checkOwnedSource(ctx); err != nil {
		return err
	}
	if a.RequestID == "" {
		a.RequestID = uuid.NewString()
	}
	command := cliCommand(v.ID, mode.action(), a.RequestID)
	p := methods.ConversationSend{ConversationCommand: command, Text: a.Text, Dispatch: "start"}
	r := ownedReceipt{driver: &d.s.owned, command: command, digest: v.RequestHash}
	prompt := cliPrompt(ctx, p, a.RequestID, caller)
	if a.Mode == "" && !configSetsCategory(v.ConfigOptions, a.Config, "mode") && optionsDangerous(initial.options, initial.modes) {
		prompt.spawnDefault = initial
		prompt.generation = initial.generation
	}
	if _, err := d.s.admitOwnedLocked(ctx, &r, *v, prompt); err != nil {
		return err
	}
	current, err := d.s.view(ctx, v.ID)
	if err == nil {
		*v = current
	}
	return err
}

func (d *OwnedSessions) cliTurnControl(ctx context.Context, a Args, caller string, steer bool) (any, error) {
	v, err := d.s.view(ctx, a.ConversationID)
	if err != nil {
		return nil, err
	}
	if steer {
		if a.RequestID != "" {
			return nil, errors.New("steering does not support requestId; inspect the turn before retrying an uncertain delivery")
		}
		if strings.TrimSpace(a.Text) == "" {
			return nil, errors.New("text is required")
		}
		if err := archivedError(v); err != nil {
			return nil, err
		}
		if err := d.s.checkPromptEscalation(ctx, v, caller, "steering"); err != nil {
			return nil, err
		}
	}
	turn := a.TurnID
	if turn == "" {
		turn = v.TurnID
	}
	if steer {
		if a.TurnID == "" && (turn == "" || v.Status != "running") {
			return d.cliIdleSteer(ctx, v, a, caller)
		}
		block, _ := json.Marshal(content(a.Text)[0])
		p := methods.ConversationSendBlocks{ConversationCommand: cliCommand(v.ID, "chat.steer", ""), Text: a.Text, Content: []methods.ConversationContentBlock{{RawMessage: block}}, TurnID: &turn, Dispatch: "steer"}
		return d.SteerCLI(ctx, &p, caller)
	}
	// Resolve an omitted target while admission is locked. If no owned turn
	// exists (including archived legacy rows), keep the reservation until the
	// native cancellation returns so it cannot hit a newly admitted turn.
	release, err := d.s.lockOwnedCommand(ctx, v.ID, "chat.stop")
	if err != nil {
		return nil, err
	}
	if err = checkOwnedSource(ctx); err != nil {
		release()
		return nil, err
	}
	current, live := d.s.owned.live.Load(v.ID)
	if !live || v.Archived {
		defer release()
		v, err = d.s.view(ctx, a.ConversationID)
		if err != nil {
			return nil, err
		}
		if v.SessionID == "" {
			return nil, errors.New("conversation has no agent session")
		}
		return d.s.stop(ctx, a, d.s.owned.g)
	}
	if a.TurnID == "" {
		turn = current.(*ownedTurn).id
	}
	release()
	command := cliCommand(v.ID, "chat.stop", a.RequestID)
	_, err = d.CancelTurn(ctx, &methods.ConversationCancelTurn{ConversationCommand: command, TurnID: turn, QueuePolicy: "drain"})
	return map[string]any{"conversationId": v.ID, "cancelRequested": err == nil}, err
}

// DispatchCLI on the settings facade also enables shared agent probes.
func (d *OwnedSettings) DispatchCLI(ctx context.Context, p *methods.ControlDispatchParams) (json.RawMessage, error) {
	return d.dispatchCLI(ctx, p, d.s.owned.g, d)
}

// DispatchCLIHost runs the ordinary native authority and action checks while
// directing its synchronous desktop request to the originating host.
func (d *OwnedSettings) DispatchCLIHost(ctx context.Context, p *methods.ControlDispatchParams, call glsp.CallFunc) (json.RawMessage, error) {
	host := *d.s.owned.g
	host.Call = call
	return d.dispatchCLI(ctx, p, &host, nil)
}

func (d *OwnedSessions) cliProbe(ctx context.Context, a Args, settings *OwnedSettings) (any, error) {
	if a.AgentServer == "" {
		return nil, errors.New("agentServer is required")
	}
	if err := d.s.checkRegisteredWorkspace(ctx, a.WorkspacePath, d.s.owned.g); err != nil {
		return nil, err
	}
	if settings == nil {
		return nil, ownedError("UNSUPPORTED", "Agent settings service unavailable")
	}
	state, err := settings.RefreshConfig(ctx, methods.ConversationAgentRefreshConfig{AgentServer: a.AgentServer, Cwd: &a.WorkspacePath})
	if err != nil {
		return nil, err
	}
	if state.Error != nil {
		return nil, errors.New(state.Error.Message)
	}
	return map[string]any{"agentServer": a.AgentServer, "configOptions": state.Options, "modes": state.Modes}, nil
}

func (d *OwnedSessions) cliDisplayView(ctx context.Context, id string) (View, error) {
	v, err := d.s.displayView(ctx, id)
	if err != nil || v.TurnID == "" {
		return v, err
	}
	b, err := d.cliBounds(ctx, id, v.TurnID)
	if err != nil {
		return v, err
	}
	if b.start > 0 {
		v.Cursor = b.cursor(b.start, 0)
	}
	if b.end > 0 {
		v.EndCursor = b.cursor(b.end, 0)
	}
	return v, nil
}

func cliCreateAction(command string) bool {
	return command == "chat.spawn" || command == "chat.new" || command == "chat.subagent"
}

// Check decoded strings too: a JSON escape must not hide a private token
// in a persisted ID, workspace name, or configuration selection. Creation
// redacts its free-text task before preparing the child.
func (s *Service) checkCLIArguments(p *methods.ControlDispatchParams) error {
	if s.callers == nil || len(p.Args) == 0 {
		return nil
	}
	var args map[string]any
	decoder := json.NewDecoder(bytes.NewReader(p.Args))
	decoder.UseNumber()
	if err := decoder.Decode(&args); err != nil {
		return err
	}
	if cliCreateAction(p.Command) {
		delete(args, "text")
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, s.callers.RedactCallerTokens(bytes.Clone(raw))) {
		return invalidOwned("private caller token in command")
	}
	return nil
}
