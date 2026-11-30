// Package control exposes desktop conversation orchestration to local clients.
package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	pkgerrors "github.com/pkg/errors"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/acp"
	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

type Agent interface {
	NewSession(context.Context, *methods.ACPNewSessionParams, *glsp.Context) (*methods.ACPNewSessionOutput, error)
	LoadSession(context.Context, *methods.ACPLoadSessionParams, *glsp.Context) (*methods.ACPLoadSessionOutput, error)
	CloseSession(context.Context, *methods.ACPCloseSessionParams, *glsp.Context) (*methods.ACPCloseSessionOutput, error)
	SetConfigOption(context.Context, *methods.ACPSetConfigOptionParams, *glsp.Context) (*methods.ACPSetConfigOptionOutput, error)
	SetMode(context.Context, *methods.ACPSetModeParams, *glsp.Context) (*methods.ACPSetModeOutput, error)
	Prompt(context.Context, *methods.ACPPromptParams, *glsp.Context) (*methods.ACPPromptOutput, error)
	Steer(context.Context, *methods.ACPSteerParams, *glsp.Context) (*methods.ACPSteerOutput, error)
	Cancel(context.Context, *methods.ACPCancelParams, *glsp.Context) (*methods.ACPCancelOutput, error)
}

// CallerResolver maps a caller token, delivered only in a conversation's
// per-prompt host context, back to that conversation. It is the only way a
// control request proves which conversation issued it.
type CallerResolver interface {
	ResolveCallerToken(string) (string, bool)
	// RedactCallerTokens removes minted tokens from control output.
	RedactCallerTokens([]byte) []byte
}

type Service struct {
	owned      ownedDriver
	nav        *acpnav.Server
	agent      Agent
	log        *remoteaccess.SessionLog
	callers    CallerResolver
	mu         sync.Mutex
	operations map[string]chan struct{}
	// tools backs the agents-and-tools actions (tools.go); guarded by mu.
	tools Tools
}

// New builds the control service. callers may be nil, in which case no
// request is ever a proven caller.
func New(nav *acpnav.Server, agent Agent, log *remoteaccess.SessionLog, callers CallerResolver) *Service {
	return &Service{nav: nav, agent: agent, log: log, callers: callers}
}

type Args struct {
	Name           string         `json:"name,omitempty"`
	Topic          string         `json:"topic,omitempty"`
	ConversationID string         `json:"conversationId,omitempty"`
	ParentID       string         `json:"parentId,omitempty"`
	AgentServer    string         `json:"agentServer,omitempty"`
	WorkspacePath  string         `json:"workspacePath,omitempty"`
	ProjectPath    string         `json:"projectPath,omitempty"`
	WorktreeName   string         `json:"worktreeName,omitempty"`
	Text           string         `json:"text,omitempty"`
	RequestID      string         `json:"requestId,omitempty"`
	TurnID         string         `json:"turnId,omitempty"`
	Config         map[string]any `json:"config,omitempty"`
	Model          string         `json:"model,omitempty"`
	Effort         string         `json:"effort,omitempty"`
	Mode           string         `json:"mode,omitempty"`
	Cursor         string         `json:"cursor,omitempty"`
	WaitMs         int            `json:"waitMs,omitempty"`
	// Archived and Limit page chat.list and chat.children (list.go); Cursor
	// carries their page token.
	Archived bool `json:"archived,omitempty"`
	Limit    int  `json:"limit,omitempty"`
}

type Record struct {
	PreparationEpoch string                   `json:"preparationEpoch,omitempty"`
	TurnRequestHash  string                   `json:"turnRequestHash,omitempty"`
	EndCursor        string                   `json:"endCursor,omitempty"`
	Task             string                   `json:"task,omitempty"`
	RequestHash      string                   `json:"requestHash,omitempty"`
	Status           string                   `json:"status,omitempty"`
	TurnID           string                   `json:"turnId,omitempty"`
	Cursor           string                   `json:"cursor,omitempty"`
	Error            string                   `json:"error,omitempty"`
	Result           *methods.ACPPromptOutput `json:"result,omitempty"`
	ConfigOptions    json.RawMessage          `json:"configOptions,omitempty"`
	Modes            json.RawMessage          `json:"modes,omitempty"`
	OwnsWorktree     bool                     `json:"ownsWorktree,omitempty"`
}

// View merges the navigation row with the durable control record. The parent
// and root links live only on the nav row (promoted as v.ParentID/v.RootID) so
// the flat JSON has a single parentId/rootId; they are persisted via storedRecord.
//
// OriginID names the token-proven conversation that created an independent
// conversation (chat.new). It is not a parent link: the desktop never nests,
// archives or silences by it. It only makes the origin an authority for
// permission-bypass rules, as the parent is for a sub-agent.
type View struct {
	methods.ACPNavConversation
	Record
	OriginID string `json:"originId,omitempty"`
}

// storedRecord is the persisted shape of "conversation/<id>" control state,
// which carries top-level parentId/rootId/originId alongside the Record fields.
type storedRecord struct {
	Record
	ParentID string `json:"parentId,omitempty"`
	RootID   string `json:"rootId,omitempty"`
	OriginID string `json:"originId,omitempty"`
}

var coreCommands = []string{"actions.list", "actions.describe", "skill.show", "context", "status", "agents.list", "agents.inspect", "agents.config.options", "projects.list", "worktrees.list", "worktrees.inspect", "worktrees.create", "worktrees.remove", "chat.list", "chat.inspect", "chat.children", "chat.subagent", "chat.new", "chat.spawn", "chat.send", "chat.steer", "chat.stop", "chat.poll", "chat.output", "chat.snapshot", "chat.config.list", "chat.config.set"}

// Dispatch runs one control action. Results and errors alike pass through
// caller-token redaction: an error can quote agent or nav text too.
func (s *Service) Dispatch(ctx context.Context, params *methods.ControlDispatchParams, g *glsp.Context) (json.RawMessage, error) {
	raw, err := s.dispatch(ctx, params, g, nil)
	if err != nil {
		return nil, s.redactError(err)
	}
	return raw, nil
}

// redactError returns err with caller tokens removed from its message,
// keeping the JSON-RPC error code and data the wire encoding uses.
func (s *Service) redactError(err error) error {
	if s.callers == nil {
		return err
	}
	redact := func(text string) string { return string(s.callers.RedactCallerTokens([]byte(text))) }
	var rpcErr *methods.JSONRPCError
	if errors.As(err, &rpcErr) {
		if message := redact(rpcErr.Message); message != rpcErr.Message {
			return &methods.JSONRPCError{Code: rpcErr.Code, Message: message, Data: rpcErr.Data}
		}
		return err
	}
	var wireErr *jsonrpc2.WireError
	if errors.As(err, &wireErr) {
		redacted := &jsonrpc2.WireError{Code: wireErr.Code, Message: redact(wireErr.Message)}
		if wireErr.Data != nil {
			data := json.RawMessage(s.callers.RedactCallerTokens(append([]byte(nil), (*wireErr.Data)...)))
			redacted.Data = &data
		}
		return redacted
	}
	if message := redact(err.Error()); message != err.Error() {
		return errors.New(message)
	}
	return err
}

func (s *Service) dispatch(ctx context.Context, params *methods.ControlDispatchParams, g *glsp.Context, sessions *OwnedSessions) (json.RawMessage, error) {
	// CLI actions arrive over the primary desktop connection but render no local
	// transcript. Tag them separately so user prompts reach every GUI surface.
	ctx = methods.WithClientOrigin(ctx, "control")
	// Bound helper work even when the desktop transport stops awaiting its response.
	ctx, cancel := context.WithTimeout(ctx, 9*time.Minute)
	defer cancel()
	// A resolved token proves the issuing conversation. Absent or unknown
	// tokens leave the request unproven; most actions do not need proof.
	caller := ""
	if s.callers != nil && params.CallerToken != "" {
		caller, _ = s.callers.ResolveCallerToken(params.CallerToken)
	}
	if sessions != nil {
		if err := checkOwnedSource(ctx); err != nil {
			return nil, err
		}
		if caller != "" {
			token := params.CallerToken
			ctx = context.WithValue(ctx, ownedCallerProofKey{}, func() bool {
				id, ok := s.callers.ResolveCallerToken(token)
				return ok && id == caller
			})
		}
		if err := s.checkCLIArguments(params); err != nil {
			return nil, err
		}
	}
	if action, ok := registeredActions[params.Command]; ok {
		var out any
		var err error
		if sessions != nil && (params.Command == "chat.archive" || params.Command == "chat.restore" || params.Command == "chat.rename" || params.Command == "chat.delete") {
			out, err = sessions.cliManage(ctx, params.Command, params.Args, caller, action)
		} else {
			out, err = action.Run(ctx, s, params.Args, caller, g)
		}
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(out)
		if err == nil && s.callers != nil {
			raw = s.callers.RedactCallerTokens(raw)
		}
		return raw, pkgerrors.WithStack(err)
	}
	var a Args
	if len(params.Args) > 0 {
		decoder := json.NewDecoder(bytes.NewReader(params.Args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&a); err != nil {
			return nil, pkgerrors.Wrap(err, "invalid control arguments")
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, pkgerrors.Errorf("arguments must contain one JSON object")
		}
	}
	if sessions != nil && s.callers != nil && cliCreateAction(params.Command) {
		a.Text = string(s.callers.RedactCallerTokens([]byte(a.Text)))
	}
	if a.WaitMs < 0 || a.WaitMs > 30000 {
		return nil, pkgerrors.Errorf("waitMs must be between 0 and 30000")
	}
	// Validate caller-supplied paths on the raw string, then use only the
	// cleaned form downstream (registration checks and agent cwd alike).
	var pathErr error
	// chat.new's chat workspace names the Chats section, not a path (chat_new.go).
	chatWorkspace := params.Command == "chat.new" && a.WorkspacePath == chatWorkspacePath
	if a.WorkspacePath, pathErr = cleanControlPath("workspacePath", a.WorkspacePath); pathErr != nil && !chatWorkspace {
		return nil, pathErr
	}
	if chatWorkspace {
		a.WorkspacePath = chatWorkspacePath
	}
	if a.ProjectPath, pathErr = cleanControlPath("projectPath", a.ProjectPath); pathErr != nil {
		return nil, pathErr
	}
	var out any
	var err error
	switch params.Command {
	case "actions.list":
		actions := []any{}
		for _, name := range allCommands() {
			if descriptor, e := s.describe(name); e == nil {
				actions = append(actions, descriptor)
			}
		}
		out = map[string]any{"commands": allCommands(), "actions": actions, "version": 1}
	case "actions.describe":
		out, err = s.describe(a.Name)
	case "skill.show":
		out, err = guide(a.Topic)
	case "context":
		out, err = s.callerContext(ctx, a, g)
	case "status":
		out = map[string]any{"ready": s.nav.HasStore(), "protocolVersion": 1}
	case "agents.list":
		var state methods.ACPNavAgentServersState
		state, err = s.nav.ListAgentServers(ctx, &methods.ACPNavListAgentServersParams{}, g)
		descriptors := []map[string]any{}
		for name, cfg := range state.AgentServers {
			descriptors = append(descriptors, map[string]any{"id": name, "type": cfg.Type, "defaultConfigOptions": cfg.DefaultConfigOptions})
		}
		sort.Slice(descriptors, func(i, j int) bool { return descriptors[i]["id"].(string) < descriptors[j]["id"].(string) })
		out = map[string]any{"agents": descriptors, "defaultAgentServer": state.DefaultAgentServer}
	case "agents.inspect", "agents.config.options":
		if sessions != nil {
			out, err = sessions.cliProbe(ctx, a)
		} else {
			out, err = s.probe(ctx, a, g)
		}
	case "projects.list", "worktrees.list", "worktrees.inspect":
		out, err = s.projects(ctx, params.Command, a, g)
	case "worktrees.create":
		out, err = s.createWorktree(ctx, a, g)
	case "worktrees.remove":
		out, err = s.removeWorktree(ctx, a, g)
	case "chat.list", "chat.children":
		out, err = s.list(ctx, a, params.Command == "chat.children", g)
	case "chat.inspect":
		if sessions != nil {
			out, err = sessions.cliDisplayView(ctx, a.ConversationID)
		} else {
			out, err = s.displayView(ctx, a.ConversationID, g)
		}
	case "chat.subagent":
		out, err = s.createWithSessions(ctx, a, caller, createSubagent, g, sessions)
	case "chat.new":
		out, err = s.createWithSessions(ctx, a, caller, createIndependent, g, sessions)
	case "chat.spawn":
		out, err = s.createWithSessions(ctx, a, caller, createLegacySpawn, g, sessions)
	case "chat.send":
		if sessions != nil {
			out, err = sessions.cliSend(ctx, a, caller)
		} else {
			out, err = s.send(ctx, a, caller, g)
		}
	case "chat.steer":
		if sessions != nil {
			out, err = sessions.cliTurnControl(ctx, a, caller, true)
		} else {
			out, err = s.steer(ctx, a, caller, g)
		}
	case "chat.stop":
		if sessions != nil {
			out, err = sessions.cliTurnControl(ctx, a, caller, false)
		} else {
			out, err = s.stop(ctx, a, g)
		}
	case "chat.poll", "chat.output", "chat.snapshot":
		out, err = s.pollWithSessions(ctx, a, params.Command, g, sessions)
	case "chat.config.list", "chat.config.set":
		if sessions != nil {
			out, err = sessions.cliConfigure(ctx, a, caller, params.Command == "chat.config.set")
		} else {
			out, err = s.configure(ctx, a, params.Command == "chat.config.set", caller, g)
		}
	default:
		err = pkgerrors.Errorf("unknown control action %q; run actions.list", params.Command)
	}
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(out)
	if err == nil && s.callers != nil {
		raw = s.callers.RedactCallerTokens(raw)
	}
	return raw, pkgerrors.WithStack(err)
}

func (s *Service) view(ctx context.Context, id string, g *glsp.Context) (View, error) {
	if id == "" {
		return View{}, pkgerrors.Errorf("conversationId is required")
	}
	c, err := s.nav.ControlConversation(ctx, id)
	if err != nil {
		return View{}, err
	}
	return s.viewFrom(ctx, c)
}

func (s *Service) viewFrom(ctx context.Context, c methods.ACPNavConversation) (View, error) {
	v := View{ACPNavConversation: c}
	var stored storedRecord
	err := s.nav.ReadControlState(ctx, "conversation/"+c.ID, &stored)
	v.Record = stored.Record
	if v.ParentID == "" {
		v.ParentID = stored.ParentID
	}
	if v.RootID == "" {
		v.RootID = stored.RootID
	}
	v.OriginID = stored.OriginID
	if err == nil && v.Status == "preparing" && v.PreparationEpoch != "" && v.PreparationEpoch != s.log.ProcessEpoch() {
		v.Status = "interrupted"
		v.Error = "helper restarted during preparation; inspect owned resources before retrying"
		err = s.save(ctx, v)
	}
	if err == nil && v.Status == "running" && v.Cursor != "" && !s.log.CursorEpochCurrent(v.Cursor) {
		v.Status = "interrupted"
		v.Error = "helper restarted; the previous turn outcome is unknown"
		err = s.save(ctx, v)
	}
	return v, err
}
func (s *Service) list(ctx context.Context, a Args, children bool, g *glsp.Context) (any, error) {
	if !children {
		return s.listSummaries(ctx, a, "", g)
	}
	parent := a.ParentID
	if parent == "" {
		parent = a.ConversationID
	}
	if parent == "" {
		return nil, pkgerrors.Errorf("parentId is required")
	}
	if a.Archived {
		return nil, pkgerrors.Errorf("chat.children always includes archived children; omit archived")
	}
	return s.listSummaries(ctx, a, parent, g)
}
func (s *Service) projects(ctx context.Context, command string, a Args, g *glsp.Context) (any, error) {
	state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, g)
	if err != nil {
		return nil, err
	}
	out := []methods.ACPNavProject{}
	for _, p := range state.Projects {
		if command == "projects.list" && p.IsWorktree {
			continue
		}
		if command != "projects.list" && !p.IsWorktree {
			continue
		}
		if a.ProjectPath != "" && p.Path != a.ProjectPath && (p.ParentPath == nil || *p.ParentPath != a.ProjectPath) {
			continue
		}
		if a.WorkspacePath != "" && p.Path != a.WorkspacePath {
			continue
		}
		out = append(out, p)
	}
	if command == "worktrees.inspect" {
		if len(out) != 1 {
			return nil, pkgerrors.Errorf("worktree selection must match exactly one worktree")
		}
		return out[0], nil
	}
	return map[string]any{"projects": out}, nil
}
func (s *Service) save(ctx context.Context, v View) error {
	return s.nav.WriteControlState(ctx, "conversation/"+v.ID, storedRecord{Record: v.Record, ParentID: v.ParentID, RootID: v.RootID, OriginID: v.OriginID})
}
func captureConfig(value any) (json.RawMessage, json.RawMessage) {
	raw, _ := json.Marshal(value)
	var m map[string]json.RawMessage
	_ = json.Unmarshal(raw, &m)
	return m["configOptions"], m["modes"]
}
func content(text string) []acpsdk.ContentBlock {
	var blocks []acpsdk.ContentBlock
	raw, _ := json.Marshal([]map[string]any{{"type": "text", "text": text}})
	_ = json.Unmarshal(raw, &blocks)
	return blocks
}
func (s *Service) probe(ctx context.Context, a Args, g *glsp.Context) (any, error) {
	if a.AgentServer == "" {
		return nil, pkgerrors.Errorf("agentServer is required")
	}
	if err := s.checkRegisteredWorkspace(ctx, a.WorkspacePath, g); err != nil {
		return nil, err
	}
	if err := s.initialize(ctx, a.AgentServer, g); err != nil {
		return nil, err
	}
	resp, err := s.agent.NewSession(ctx, &methods.ACPNewSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: a.AgentServer}, NewSessionRequest: acpsdk.NewSessionRequest{Cwd: a.WorkspacePath, McpServers: []acpsdk.McpServer{}, Meta: map[string]any{"camber/configProbe": true}}}, g)
	if err != nil {
		return nil, err
	}
	// Closing a probe is best effort: some ACP agents do not implement close.
	defer s.agent.CloseSession(context.WithoutCancel(ctx), &methods.ACPCloseSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: a.AgentServer}, CloseSessionRequest: acpsdk.CloseSessionRequest{SessionId: resp.SessionId}}, g)
	options, modes := captureConfig(resp)
	return map[string]any{"agentServer": a.AgentServer, "configOptions": options, "modes": modes}, nil
}

// createMode selects how create relates a new conversation to the
// conversation that asked for it.
type createMode int

const (
	// createLegacySpawn is chat.spawn: an optional parent link, and any
	// registered workspace. Kept unchanged for existing callers.
	createLegacySpawn createMode = iota
	// createSubagent is chat.subagent: a sub-agent that runs in its parent's
	// workspace and is nested under, archived with and silenced by the parent.
	createSubagent
	// createIndependent is chat.new: a separate conversation in an explicit
	// workspace with no parent link. Its token-proven creator is its origin.
	createIndependent
)

// create prepares a conversation, applies its configuration, then submits
// its task. chat.subagent, chat.new and the legacy chat.spawn share it; mode
// decides the workspace, the parent or origin link, and the authority for
// permission-bypass modes.
func (s *Service) create(ctx context.Context, a Args, caller string, mode createMode, g *glsp.Context) (any, error) {
	return s.createWithSessions(ctx, a, caller, mode, g, nil)
}

func (s *Service) createWithSessions(ctx context.Context, a Args, caller string, mode createMode, g *glsp.Context, sessions *OwnedSessions) (any, error) {
	if strings.TrimSpace(a.Text) == "" {
		return nil, pkgerrors.Errorf("text is required")
	}
	if err := checkCreateArgs(a, mode); err != nil {
		return nil, err
	}
	// Only a token-proven caller becomes an origin; unproven requests have none.
	origin := ""
	if mode == createIndependent {
		origin = caller
	}
	raw, _ := json.Marshal(a)
	if mode != createLegacySpawn {
		// The action is part of the request, so one requestId cannot be
		// replayed as a different kind of conversation.
		raw = append([]byte(mode.action()+"\x00"), raw...)
	}
	sum := sha256.Sum256(raw)
	requestHash := hex.EncodeToString(sum[:])
	id := uuid.NewString()
	if a.RequestID != "" {
		id = requestConversationID(a, mode, origin)
	}
	var release func()
	var lockErr error
	if sessions != nil && a.ParentID != "" && a.ParentID != id {
		ids := []string{id, a.ParentID}
		sort.Strings(ids)
		release, lockErr = s.lockCLITargets(ctx, ids)
	} else {
		release, lockErr = s.lockConversation(ctx, id)
	}
	if lockErr != nil {
		return nil, lockErr
	}
	defer release()
	if a.RequestID != "" {
		if out, done, err := s.replayCreate(ctx, id, a, mode, requestHash, g); done {
			if sessions != nil && err == nil {
				v, e := s.view(ctx, id, g)
				if e != nil {
					return nil, e
				}
				if e = s.checkPromptEscalation(ctx, v, caller, "replaying", g); e != nil {
					return nil, e
				}
				return sessions.cliCreateResult(ctx, out)
			}
			return out, err
		}
	}
	var parent View
	if a.ParentID != "" {
		var err error
		parent, err = s.view(ctx, a.ParentID, g)
		if err != nil {
			return nil, err
		}
		if parent.Archived {
			return nil, pkgerrors.Errorf("parent conversation %s is archived; restore it before spawning sub-agents", a.ParentID)
		}
	}
	// The authority for permission-bypass modes: the parent of a sub-agent,
	// the origin of an independent conversation. An origin is never a source
	// of inherited settings.
	var originView View
	if origin != "" {
		if loaded, err := s.view(ctx, origin, g); err == nil {
			originView = loaded
		}
	}
	// A child may run in a permission-bypass mode (explicit or inherited) only
	// when the token-proven caller is its parent and the parent is live in a
	// bypass mode. An independent conversation may only be given one
	// explicitly, by its live-bypass origin. Check before any side effect; the
	// schema-aware check before the final configuration repeats it with option
	// display names.
	if mode == createIndependent {
		if value := explicitDangerousValue(a); value != "" && !s.provenDangerousCaller(caller, originView) {
			return nil, escalationError("giving a new conversation "+bypassModeText(value), "the conversation creating it")
		}
	} else if err := s.checkSpawnEscalation(a, caller, parent, a.ParentID != ""); err != nil {
		return nil, err
	}
	for _, requested := range []string{a.WorkspacePath, a.ProjectPath} {
		if requested == chatWorkspacePath && mode == createIndependent {
			continue
		}
		if err := s.checkRegisteredWorkspace(ctx, requested, g); err != nil {
			return nil, err
		}
	}
	cwd := ""
	switch {
	case mode == createSubagent:
		// A sub-agent shares its parent's workspace and working directory, so
		// it renders in (and is archived with) the parent's sidebar group.
		a.WorkspacePath = parent.WorkspacePath
		cwd = parent.Cwd
		if a.AgentServer == "" {
			a.AgentServer = parent.AgentServer
		}
	case a.ParentID != "":
		// An explicit project wins over the parent's workspace, exactly as
		// without a parent: the child runs in that project (or a new worktree
		// of it) rather than silently in the parent's workspace.
		if a.WorkspacePath == "" && a.ProjectPath == "" {
			a.WorkspacePath = parent.WorkspacePath
		}
		if a.AgentServer == "" {
			a.AgentServer = parent.AgentServer
		}
		if a.ProjectPath == "" {
			a.ProjectPath = parent.WorkspacePath
			if state, e := s.nav.List(ctx, &methods.ACPNavListParams{}, g); e == nil {
				for _, p := range state.Projects {
					if p.Path == a.ProjectPath && p.ParentPath != nil {
						a.ProjectPath = *p.ParentPath
						break
					}
				}
			}
		}
	}
	if a.AgentServer == "" {
		agents, err := s.nav.ListAgentServers(ctx, &methods.ACPNavListAgentServersParams{}, g)
		if err != nil {
			return nil, err
		}
		a.AgentServer = agents.DefaultAgentServer
	}
	if a.WorkspacePath == "" {
		a.WorkspacePath = a.ProjectPath
	}
	if a.WorkspacePath == "" {
		return nil, pkgerrors.Errorf("workspacePath or parentId is required")
	}
	if cwd == "" {
		cwd = a.WorkspacePath
	}
	if a.WorkspacePath == chatWorkspacePath && mode == createIndependent {
		var err error
		if cwd, err = s.chatDirectory(ctx, id, g); err != nil {
			return nil, err
		}
	}
	if a.WorktreeName != "" {
		root, err := s.registeredRootProject(ctx, a.ProjectPath, g)
		if err != nil {
			return nil, err
		}
		a.ProjectPath = root
	}
	v := View{ACPNavConversation: methods.ACPNavConversation{ID: id, WorkspacePath: a.WorkspacePath, Cwd: cwd, AgentServer: a.AgentServer, Title: compactText(a.Text, 256), WorkingDirectories: []string{cwd}}, Record: Record{Task: compactText(a.Text, 4096), RequestHash: requestHash, Status: "preparing", PreparationEpoch: s.log.ProcessEpoch()}}
	if mode == createIndependent {
		v.OriginID = origin
	} else {
		v.ParentID, v.RootID = a.ParentID, parent.RootID
		if v.RootID == "" {
			v.RootID = a.ParentID
		}
		if v.RootID == "" {
			v.RootID = id
		}
	}
	if err := s.save(ctx, v); err != nil {
		return nil, err
	}
	if _, err := s.nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: v.ACPNavConversation}, g); err != nil {
		return nil, s.abandonSpawn(ctx, &v, err, false, g)
	}
	if a.WorktreeName != "" {
		p, err := s.nav.CreateWorktreeIsolated(ctx, &methods.ACPNavCreateWorktreeParams{ProjectPath: a.ProjectPath, WorktreeName: a.WorktreeName}, g)
		if err != nil {
			if p.Path != "" {
				v.WorkspacePath = p.Path
				v.Cwd = p.Path
				v.OwnsWorktree = true
				_, _ = s.nav.UpsertConversation(context.WithoutCancel(ctx), &methods.ACPNavUpsertConversationParams{Conversation: v.ACPNavConversation}, g)
			}
			return nil, s.abandonSpawn(ctx, &v, err, false, g)
		}
		v.WorkspacePath = p.Path
		v.Cwd = p.Path
		v.WorkingDirectories = []string{p.Path}
		v.OwnsWorktree = true
		if err = s.save(ctx, v); err != nil {
			return nil, s.abandonSpawn(ctx, &v, err, false, g)
		}
		if _, err = s.nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: v.ACPNavConversation}, g); err != nil {
			return nil, s.abandonSpawn(ctx, &v, err, false, g)
		}
		settings, settingsErr := s.nav.GetProjectSettings(ctx, &methods.ACPNavGetProjectSettingsParams{Path: a.ProjectPath}, g)
		if settingsErr == nil {
			settingsErr = runWorktreeScript(ctx, v.Cwd, settings.Settings.SetupScript)
		}
		if settingsErr != nil {
			return nil, s.abandonSpawn(ctx, &v, settingsErr, false, g)
		}
	}
	if _, err := s.nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: v.ACPNavConversation}, g); err != nil {
		return nil, s.abandonSpawn(ctx, &v, err, false, g)
	}
	var err error
	var initial spawnDefault
	if sessions == nil {
		err = s.openSession(ctx, &v, g)
	} else {
		// Worktree setup is complete. The conversation lock still excludes
		// other opens and sends while the driver binds the initial session.
		v.Status = "idle"
		if err = s.save(ctx, v); err == nil {
			err = sessions.prepareSendLocked(ctx, id, caller, &initial, nil, func(bound View, _ *methods.ConversationContentBlock) error { v = bound; return nil })
		}
	}
	if err != nil {
		return nil, s.abandonSpawn(ctx, &v, err, false, g)
	}
	if _, err = s.nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: v.ACPNavConversation}, g); err != nil {
		return nil, s.abandonSpawn(ctx, &v, err, false, g)
	}
	initialOptions, initialModes := v.ConfigOptions, v.Modes
	// Only a parent passes settings on; an independent conversation has none.
	inherit := a.ParentID != "" && parent.AgentServer == v.AgentServer
	if inherit {
		parentLive := false
		if source, ok := s.agent.(interface {
			SessionConfiguration(string, string) (json.RawMessage, json.RawMessage, bool)
		}); ok {
			if options, modes, found := source.SessionConfiguration(parent.AgentServer, parent.SessionID); found {
				parent.ConfigOptions = options
				parent.Modes = modes
				parentLive = true
			}
		}
		if !parentLive {
			if err = useSavedParentConfiguration(&parent); err != nil {
				return nil, s.abandonSpawn(ctx, &v, err, false, g)
			}
		}
	}
	if err = validateConfigKeys(v.ConfigOptions, a.Config); err != nil {
		return nil, s.abandonSpawn(ctx, &v, err, false, g)
	}
	// A setter's new schema can give a pending selection a bypass meaning;
	// applyConfig puts it to the creation rule (see checkSpawnEscalation).
	authorityProven := a.ParentID != "" && s.provenDangerousCaller(caller, parent)
	what, who := "giving a child ", "the parent conversation"
	if mode == createIndependent {
		authorityProven = s.provenDangerousCaller(caller, originView)
		what, who = "giving a new conversation ", "the conversation creating it"
	}
	guard := func(value string) error {
		if authorityProven && (sessions == nil || stillOwnsCaller(ctx)) {
			return nil
		}
		return escalationError(what+bypassModeText(value), who)
	}
	// The selected model determines which effort and mode selections can be
	// inherited. Apply it before filtering inherited dependent values.
	modelID, modelValue := "", a.Model
	for _, o := range parseOptions(v.ConfigOptions) {
		if o.Category == "model" || o.ID == "model" {
			modelID = o.ID
			if explicit, ok := a.Config[o.ID].(string); ok {
				if modelValue != "" && modelValue != explicit {
					return nil, s.abandonSpawn(ctx, &v, pkgerrors.Errorf("conflicting values for option %s", o.ID), false, g)
				}
				modelValue = explicit
			}
			if modelValue == "" && inherit {
				for _, p := range parseOptions(parent.ConfigOptions) {
					if p.ID == o.ID {
						if value, ok := p.Current.(string); ok && allowed(o.Options, value) {
							modelValue = value
						}
					}
				}
			}
			break
		}
	}
	if modelValue != "" {
		modelArgs := Args{Model: modelValue}
		if modelID != "" {
			modelArgs = Args{Config: map[string]any{modelID: modelValue}}
		}
		if err = s.applyConfig(ctx, &v, modelArgs, guard, g); err != nil {
			return nil, s.abandonSpawn(ctx, &v, err, false, g)
		}
	}
	if inherit {
		// Explicit settings win over inheritance, so only inherit the legacy
		// mode when the caller did not set a mode option through the config map.
		explicitMode := configSetsCategory(v.ConfigOptions, a.Config, "mode")
		a.Config = inheritCompatible(parent.ConfigOptions, v.ConfigOptions, a)
		if a.Mode == "" && !explicitMode && !configSetsCategory(v.ConfigOptions, a.Config, "mode") {
			var current struct {
				ID string `json:"currentModeId"`
			}
			var available struct {
				Modes []struct {
					ID string `json:"id"`
				} `json:"availableModes"`
			}
			_ = json.Unmarshal(parent.Modes, &current)
			_ = json.Unmarshal(v.Modes, &available)
			for _, m := range available.Modes {
				if current.ID != "" && current.ID == m.ID {
					a.Mode = current.ID
				}
			}
		}
	}

	// a now holds explicit and inherited selections; resolve them against the
	// child's schema (value and display name) before applying any of them.
	escalation, err := schemaDangerousValue(v.ConfigOptions, v.Modes, a)
	if err == nil && escalation != "" {
		err = guard(escalation)
	}
	if err != nil {
		return nil, s.abandonSpawn(ctx, &v, err, false, g)
	}
	if err = s.applyConfig(ctx, &v, a, guard, g); err != nil {
		return nil, s.abandonSpawn(ctx, &v, err, false, g)
	}
	// Preparation can take minutes; the parent may have been archived
	// meanwhile. Never start a task under an archived parent.
	if a.ParentID != "" {
		latest, viewErr := s.view(ctx, a.ParentID, g)
		if viewErr != nil {
			return nil, s.abandonSpawn(ctx, &v, viewErr, false, g)
		}
		if latest.Archived {
			return nil, s.abandonSpawn(ctx, &v, pkgerrors.Errorf("parent conversation %s was archived while the child was being prepared; the child was archived and its task was not sent", a.ParentID), true, g)
		}
	}
	if sessions != nil {
		if !bytes.Equal(initialOptions, v.ConfigOptions) || !bytes.Equal(initialModes, v.Modes) {
			err = sessions.publishCLIConfig(ctx, v)
		}
		if err == nil {
			err = sessions.launchCreateLocked(ctx, &v, a, mode, caller, &initial)
		}
	} else {
		err = s.launch(ctx, &v, a, g)
	}
	if err != nil {
		// launch fails only before the prompt starts, so the session is idle.
		return nil, s.abandonSpawn(ctx, &v, err, false, g)
	}
	out := map[string]any{"conversation": v, "turnId": v.TurnID, "cursor": v.Cursor, "configOptions": v.ConfigOptions}
	if sessions != nil {
		return sessions.cliCreateResult(ctx, out)
	}
	return out, nil
}

// replayCreate answers a retried requestId from the conversation it already
// created. done is false when the request is new and creation should proceed.
func (s *Service) replayCreate(ctx context.Context, id string, a Args, mode createMode, requestHash string, g *glsp.Context) (any, bool, error) {
	label := mode.label()
	var saved Record
	if e := s.nav.ReadControlState(ctx, "conversation/"+id, &saved); e != nil {
		return nil, true, e
	}
	if saved.RequestHash != "" && saved.RequestHash != requestHash {
		return nil, true, pkgerrors.Errorf("requestId was already used with different arguments")
	}
	existing, e := s.view(ctx, id, g)
	if e != nil && saved.Status != "" {
		return nil, true, pkgerrors.Errorf("previous %s %s did not finish preparation: %s", label, id, saved.Error)
	}
	if e != nil {
		return nil, false, nil
	}
	if existing.RequestHash != requestHash {
		return nil, true, pkgerrors.Errorf("requestId was already used with different arguments")
	}
	// Retries refer to the initial task even after the conversation has
	// received further turns through the desktop or CLI.
	var initial Record
	if readErr := s.nav.ReadControlState(ctx, "turn/"+id+"/"+a.RequestID, &initial); readErr != nil {
		return nil, true, readErr
	}
	if initial.TurnID != "" {
		if initial.Status == "failed" {
			return nil, true, pkgerrors.Errorf("previous %s %s failed: %s", label, id, initial.Error)
		}
		return map[string]any{"conversation": existing, "turnId": initial.TurnID, "cursor": initial.Cursor, "configOptions": initial.ConfigOptions}, true, nil
	}
	if existing.Status == "failed" {
		return nil, true, pkgerrors.Errorf("previous %s %s failed: %s", label, id, existing.Error)
	}
	if existing.Status == "preparing" || (existing.Status == "interrupted" && existing.TurnID == "") {
		return nil, true, pkgerrors.Errorf("%s preparation was interrupted; inspect conversation %s before retrying", label, id)
	}
	return nil, true, pkgerrors.Errorf("initial %s turn for conversation %s is unavailable; inspect the conversation before retrying", label, id)
}

// checkCreateArgs enforces each action's shape before any lookup: a sub-agent
// always runs in its parent's workspace, and an independent conversation
// always names its own.
func checkCreateArgs(a Args, mode createMode) error {
	switch mode {
	case createSubagent:
		if a.ParentID == "" {
			return pkgerrors.Errorf("parentId is required: chat.subagent creates a sub-agent of an existing conversation (usually your own conversationId)")
		}
		if a.WorkspacePath != "" || a.ProjectPath != "" || a.WorktreeName != "" {
			return pkgerrors.Errorf("chat.subagent always runs in the parent's workspace and does not accept workspacePath, projectPath or worktreeName (CLI --workspace, --project, --new-worktree); use chat.new (camber chat new) to start a separate conversation elsewhere, for example in its own worktree")
		}
	case createIndependent:
		if a.ParentID != "" {
			return pkgerrors.Errorf("chat.new creates an independent conversation and does not accept parentId; use chat.subagent (camber chat subagent PARENT) for a sub-agent of your own conversation")
		}
		if a.WorkspacePath == "" && a.ProjectPath == "" {
			return pkgerrors.Errorf("workspacePath or projectPath is required: chat.new runs in an explicit workspace (CLI --workspace PATH, or --project PATH with optional --new-worktree NAME)")
		}
		if a.WorkspacePath != "" && a.ProjectPath != "" {
			return pkgerrors.Errorf("pass workspacePath or projectPath, not both (CLI --workspace or --project)")
		}
		if a.WorktreeName != "" && a.ProjectPath == "" {
			return pkgerrors.Errorf("worktreeName needs projectPath, the registered root project to create the worktree in (CLI --project with --new-worktree)")
		}
	}
	return nil
}

// requestConversationID derives a retried request's conversation id. Legacy
// spawn keeps its original derivation so existing request ids still replay.
func requestConversationID(a Args, mode createMode, origin string) string {
	switch mode {
	case createSubagent:
		digest := sha256.Sum256([]byte(mode.action() + "\x00" + a.ParentID + "\x00" + a.RequestID))
		return "child-" + hex.EncodeToString(digest[:16])
	case createIndependent:
		digest := sha256.Sum256([]byte(mode.action() + "\x00" + origin + "\x00" + a.RequestID))
		return "chat-" + hex.EncodeToString(digest[:16])
	default:
		digest := sha256.Sum256([]byte(a.ParentID + "\x00" + a.RequestID))
		return "child-" + hex.EncodeToString(digest[:16])
	}
}

func (m createMode) action() string {
	switch m {
	case createSubagent:
		return "chat.subagent"
	case createIndependent:
		return "chat.new"
	default:
		return "chat.spawn"
	}
}

// label names the request in retry errors.
func (m createMode) label() string {
	switch m {
	case createSubagent:
		return "sub-agent request"
	case createIndependent:
		return "chat.new request"
	default:
		return "spawn"
	}
}

// abandonSpawn fails a prepared child before its prompt: it records the error,
// optionally archives the child, and closes its agent session.
func (s *Service) abandonSpawn(ctx context.Context, v *View, cause error, archive bool, g *glsp.Context) error {
	ctx = context.WithoutCancel(ctx)
	v.Status = "failed"
	v.Error = cause.Error()
	_ = s.save(ctx, *v)
	if archive {
		_, _ = s.nav.ArchiveConversation(ctx, &methods.ACPNavArchiveConversationParams{ConversationID: v.ID}, g)
	}
	if v.SessionID != "" {
		// Best effort: some ACP agents do not implement close.
		_, _ = s.agent.CloseSession(ctx, &methods.ACPCloseSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer}, CloseSessionRequest: acpsdk.CloseSessionRequest{SessionId: acpsdk.SessionId(v.SessionID)}, CancelInFlight: true}, g)
	}
	return cause
}

func (s *Service) openSession(ctx context.Context, v *View, g *glsp.Context) error {
	if err := s.initialize(ctx, v.AgentServer, g); err != nil {
		return err
	}
	resp, err := s.agent.NewSession(ctx, &methods.ACPNewSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer}, NewSessionRequest: acpsdk.NewSessionRequest{Cwd: v.Cwd, McpServers: []acpsdk.McpServer{}, Meta: map[string]any{acp.MetaKeySessionConversationID: v.ID}}}, g)
	if err != nil {
		return err
	}
	// From here on the child has an open agent session: every failure must
	// go through abandonSpawn so the session is closed and the status recorded.
	v.SessionID = string(resp.SessionId)
	v.ConfigOptions, v.Modes = captureConfig(resp)
	return nil
}

func (s *Service) launch(ctx context.Context, v *View, a Args, g *glsp.Context) error {
	return s.launchTurn(ctx, v, a, g, nil)
}

// settled runs with the conversation lock after Prompt and its event drain.
func (s *Service) launchTurn(ctx context.Context, v *View, a Args, g *glsp.Context, settled func(View), hidden ...acpsdk.ContentBlock) error {
	if v.SessionID == "" {
		return pkgerrors.Errorf("conversation has no agent session")
	}
	turn := a.RequestID
	if turn == "" {
		turn = uuid.NewString()
	}
	turn = v.ID + "/" + turn
	textHash := sha256.Sum256([]byte(a.Text))
	v.TurnRequestHash = hex.EncodeToString(textHash[:])
	v.Status = "running"
	v.TurnID = turn
	v.Cursor = s.log.ControlCursor(v.AgentServer, v.SessionID)
	v.Error = ""
	v.Result = nil
	v.EndCursor = ""
	if err := s.nav.WriteControlState(ctx, "turn/"+turn, v.Record); err != nil {
		return err
	}
	if err := s.save(ctx, *v); err != nil {
		return err
	}
	copyView := *v
	taskPrompt := append(content(a.Text), hidden...)
	settingsPath := v.WorkspacePath
	if state, e := s.nav.List(ctx, &methods.ACPNavListParams{}, g); e == nil {
		for _, p := range state.Projects {
			if p.Path == v.WorkspacePath && p.ParentPath != nil {
				settingsPath = *p.ParentPath
			}
		}
	}
	if settings, err := s.nav.GetProjectSettings(ctx, &methods.ACPNavGetProjectSettingsParams{Path: settingsPath}, g); err == nil && strings.TrimSpace(settings.Settings.UserPrompt) != "" {
		taskPrompt = append(taskPrompt, acpsdk.TextBlock("<camber-system-instructions>\n<project-instructions>\n"+settings.Settings.UserPrompt+"\n</project-instructions>\n</camber-system-instructions>"))
	}
	// Legacy control detaches once preparation has finished. Owned turns
	// already run on the helper lifetime.
	if settled == nil {
		ctx = context.WithoutCancel(ctx)
	}
	go func() {
		resp, err := s.agent.Prompt(ctx, &methods.ACPPromptParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: copyView.AgentServer}, PromptRequest: acpsdk.PromptRequest{SessionId: acpsdk.SessionId(copyView.SessionID), Prompt: taskPrompt, Meta: map[string]any{"camber/turnId": turn}}}, g)
		endCursor := s.log.ControlCursor(copyView.AgentServer, copyView.SessionID)
		if boundaries, ok := s.agent.(interface {
			TurnEndCursor(context.Context, string, string, string) (string, int64, bool, error)
		}); ok {
			epoch, seq, found, boundaryErr := boundaries.TurnEndCursor(ctx, copyView.AgentServer, copyView.SessionID, turn)
			if boundaryErr != nil && err == nil {
				err = boundaryErr
			}
			if found {
				endCursor = s.log.CursorAt(copyView.AgentServer, copyView.SessionID, epoch, seq)
			}
		}
		release, lockErr := s.lockConversation(context.Background(), copyView.ID)
		if lockErr != nil {
			return
		}
		defer release()
		latest := copyView
		if settled == nil {
			var e error
			latest, e = s.view(context.Background(), copyView.ID, g)
			if e != nil || latest.TurnID != turn {
				return
			}
		}
		latest.EndCursor = endCursor
		latest.Result = resp
		latest.Status = "completed"
		if resp != nil && resp.StopReason == acpsdk.StopReasonCancelled {
			latest.Status = "cancelled"
		}
		if err != nil {
			latest.Status = "failed"
			latest.Error = err.Error()
		}
		if settled != nil {
			settled(latest)
			return
		}
		_ = s.nav.WriteControlState(context.Background(), "turn/"+turn, latest.Record)
		_ = s.save(context.Background(), latest)
	}()
	return nil
}
func (s *Service) send(ctx context.Context, a Args, caller string, g *glsp.Context) (any, error) {
	release, lockErr := s.lockConversation(ctx, a.ConversationID)
	if lockErr != nil {
		return nil, lockErr
	}
	defer release()
	if strings.TrimSpace(a.Text) == "" {
		return nil, pkgerrors.Errorf("text is required")
	}
	v, err := s.view(ctx, a.ConversationID, g)
	if err != nil {
		return nil, err
	}
	if err = archivedError(v); err != nil {
		return nil, err
	}
	if a.RequestID != "" {
		var saved Record
		if err = s.nav.ReadControlState(ctx, "turn/"+v.ID+"/"+a.RequestID, &saved); err != nil {
			return nil, err
		}
		if saved.TurnID != "" {
			digest := sha256.Sum256([]byte(a.Text))
			if saved.TurnRequestHash != hex.EncodeToString(digest[:]) {
				return nil, pkgerrors.Errorf("requestId was already used with different text")
			}
			return map[string]any{"conversationId": v.ID, "turnId": saved.TurnID, "cursor": saved.Cursor}, nil
		}
	}

	// Gate before restoring, so an unproven caller can neither prompt a bypass
	// conversation nor have a restore re-apply its saved bypass selection.
	if err = s.checkPromptEscalation(ctx, v, caller, "sending to", g); err != nil {
		return nil, err
	}
	if v.Status == "running" || s.log.Cursor(v.AgentServer, v.SessionID).TurnActive {
		return nil, pkgerrors.Errorf("conversation already has a running turn")
	}
	if err = s.restoreIfCold(ctx, &v, caller, g); err != nil {
		return nil, err
	}
	if err = s.launch(ctx, &v, a, g); err != nil {
		return nil, err
	}
	return map[string]any{"conversationId": v.ID, "turnId": v.TurnID, "cursor": v.Cursor}, nil
}
func (s *Service) restoreIfCold(ctx context.Context, v *View, caller string, g *glsp.Context) error {
	if source, ok := s.agent.(interface {
		SessionConfiguration(string, string) (json.RawMessage, json.RawMessage, bool)
	}); ok {
		if _, _, found := source.SessionConfiguration(v.AgentServer, v.SessionID); !found {
			return s.restoreSession(ctx, v, caller, g)
		}
	}

	return nil
}

func (s *Service) steer(ctx context.Context, a Args, caller string, g *glsp.Context) (any, error) {
	if a.RequestID != "" {
		return nil, pkgerrors.Errorf("steering does not support requestId; inspect the turn before retrying an uncertain delivery")
	}
	v, err := s.view(ctx, a.ConversationID, g)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Text) == "" {
		return nil, pkgerrors.Errorf("text is required")
	}
	if err = archivedError(v); err != nil {
		return nil, err
	}
	if err = s.checkPromptEscalation(ctx, v, caller, "steering", g); err != nil {
		return nil, err
	}

	return s.agent.Steer(ctx, &methods.ACPSteerParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer}, ACPSteerRequest: methods.ACPSteerRequest{SessionID: acpsdk.SessionId(v.SessionID), Prompt: content(a.Text), Meta: expectedTurnMeta(a.TurnID)}}, g)
}

// stop is unscoped and works on archived conversations: cancelling a turn
// never grants an agent anything.
func (s *Service) stop(ctx context.Context, a Args, g *glsp.Context) (any, error) {
	v, err := s.view(ctx, a.ConversationID, g)
	if err != nil {
		return nil, err
	}

	_, err = s.agent.Cancel(ctx, &methods.ACPCancelParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer}, CancelNotification: acpsdk.CancelNotification{SessionId: acpsdk.SessionId(v.SessionID), Meta: expectedTurnMeta(a.TurnID)}}, g)
	return map[string]any{"conversationId": v.ID, "cancelRequested": err == nil}, err
}

// archivedError rejects actions that would put an archived conversation back
// to work.
func archivedError(v View) error {
	if v.Archived {
		return pkgerrors.Errorf("conversation %s is archived; restore it first", v.ID)
	}
	return nil
}

func compactText(text string, max int) string {
	r := []rune(text)
	if len(r) > max {
		return string(r[:max]) + "…"
	}
	return text
}

func expectedTurnMeta(id string) map[string]any {
	if id == "" {
		return nil
	}
	return map[string]any{"camber/expectedTurnId": id}
}

// DesktopInitializeRequest matches the capabilities used by the desktop ACP client.
func DesktopInitializeRequest() (acpsdk.InitializeRequest, error) {
	var request acpsdk.InitializeRequest
	err := json.Unmarshal([]byte(`{"protocolVersion":1,"clientInfo":{"name":"camber-desktop","version":"local"},"clientCapabilities":{"fs":{"readTextFile":true,"writeTextFile":true},"terminal":false,"auth":{"terminal":true},"_meta":{"terminal-auth":true,"subagent-transcript":true}},"_meta":{"terminal-auth":true}}`), &request)
	return request, err
}

// initialize uses the desktop's existing ACP capabilities. Initialize is a
// cached no-op when another surface has already started the agent process.
func (s *Service) initialize(ctx context.Context, agent string, g *glsp.Context) error {
	if initializer, ok := s.agent.(interface {
		Initialize(context.Context, *methods.ACPInitializeParams, *glsp.Context) (*methods.ACPInitializeOutput, error)
	}); ok {
		request, err := DesktopInitializeRequest()
		if err != nil {
			return pkgerrors.WithStack(err)
		}
		_, err = initializer.Initialize(ctx, &methods.ACPInitializeParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: agent}, InitializeRequest: request}, g)
		return err
	}
	return nil
}

// displayView combines durable lineage/results with actual live UI or CLI
// session state, without overwriting orchestration records owned by a turn.
func (s *Service) displayView(ctx context.Context, id string, g *glsp.Context) (View, error) {
	v, err := s.view(ctx, id, g)
	if err != nil {
		return v, err
	}
	return s.withLiveState(v), nil
}

func (s *Service) withLiveState(v View) View {
	if source, ok := s.agent.(interface {
		CurrentTurn(string, string) (string, string, bool)
	}); ok {
		if turn, status, found := source.CurrentTurn(v.AgentServer, v.SessionID); found {
			if turn != v.TurnID {
				v.TurnID = turn
				v.Cursor = s.log.TurnCursor(v.AgentServer, v.SessionID)
				v.EndCursor = ""
				v.Result = nil
				v.Error = ""
			}
			v.Status = status
		}
	}
	if source, ok := s.agent.(interface {
		SessionConfiguration(string, string) (json.RawMessage, json.RawMessage, bool)
	}); ok {
		if options, modes, found := source.SessionConfiguration(v.AgentServer, v.SessionID); found {
			v.ConfigOptions = options
			v.Modes = modes
		}
	}
	if v.LiveStatus != nil && v.LiveStatus.WaitingForUser {
		v.Status = "waiting_for_input"
	}
	return v
}

func (s *Service) reserveIdle(ctx context.Context, agent, session string) (func(), error) {
	if source, ok := s.agent.(interface {
		ReserveIdleSession(context.Context, string, string) (func(), error)
	}); ok {
		return source.ReserveIdleSession(ctx, agent, session)
	}
	return func() {}, nil
}

// lockConversation serializes one conversation's preparation and mutations.
// Waiting is cancellable; unrelated conversations and stop/steer remain usable.
func (s *Service) lockConversation(ctx context.Context, id string) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if done, busy := s.operations[id]; busy {
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-done:
				continue
			}
		}
		if s.operations == nil {
			s.operations = make(map[string]chan struct{})
		}
		done := make(chan struct{})
		s.operations[id] = done
		s.mu.Unlock()
		var once sync.Once
		return func() { once.Do(func() { s.mu.Lock(); delete(s.operations, id); close(done); s.mu.Unlock() }) }, nil
	}
}
