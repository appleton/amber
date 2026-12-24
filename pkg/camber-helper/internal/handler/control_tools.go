package handler

import (
	"context"
	"encoding/json"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/tliron/glsp"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/control"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// controlTools hands the control service the same handlers the desktop's
// agents, connectors, and skills JSON-RPC methods run, so a CLI
// change and an app change take one path (and send the same notifications).
// Agent-server mutations share h.appAgentServers, and with it its lock.
func (h *CamberHandler) controlTools() control.Tools {
	return control.Tools{
		AgentServers: control.AgentServerTools{
			List:          h.ACPNavListAgentServers,
			CheckRuntimes: h.CheckACPNavAgentRuntimes,
			Restart:       h.acpProxyHandler.RestartServer,
			Ops:           h.appAgentServers,
		},
		MCPServers: h.mcpServersHandler,
		ListSkills: func(workspacePaths []string) []control.InstalledSkill {
			if workspacePaths == nil {
				workspacePaths = h.workspaceFolderPaths()
			}
			found := installedSkills(workspacePaths)
			skills := make([]control.InstalledSkill, 0, len(found))
			for _, skill := range found {
				skills = append(skills, control.InstalledSkill{Name: skill.Name, Description: skill.Description, Location: skill.Location, DirPath: skill.DirPath})
			}
			return skills
		},
	}
}

// notifyAgentServersChanged tells every surface to re-read the agent server
// store after camber/acpNav/setAgentServers changed it, so an open desktop
// reflects changes made by another surface or by a control action.
func (h *CamberHandler) notifyAgentServersChanged() {
	if h.remoteHub == nil {
		return
	}
	params := methods.ACPNavAgentServersDidChangeParams{}
	h.remoteHub.NotifyAll(params.MethodName(), params)
}

// These native actions either consume the verified shared profile, or send an
// explicit callback to the instance which requested them.
func sharedProfileCLI(command string) bool {
	switch command {
	case "actions.list", "actions.describe", "skill.show", "skills.list", "context", "status", "agents.list", "projects.list", "worktrees.list", "worktrees.inspect", "chat.list", "chat.children", "agents.inspect", "agents.config.options", "chat.spawn", "chat.subagent", "chat.new", "projects.remove":
		return true
	}
	return false
}

const finishProjectRemoval = "internal/removeAuthorizedProject"

type ownedHostCall struct {
	Method string
	Params json.RawMessage
	Result json.RawMessage
}

func expectedHostMethod(command string) string {
	switch command {
	case "chat.open":
		return methods.DesktopAppOpenConversationMethod
	case "projects.remove":
		return methods.DesktopAppRemoveProjectMethod
	}
	return ""
}

// Both actions finish with one synchronous host request. The writer validates
// the native caller and resolves the target. The origin waits for its window
// before returning the CLI result. A removal's nav write checks authority
// again under admission at the actual point of deletion.
func (h *CamberHandler) prepareCLIHostCall(ctx context.Context, d *control.OwnedSettings, p *methods.ControlDispatchParams, host *glsp.Context, finish bool) (json.RawMessage, error) {
	var callback ownedHostCall
	var navState methods.ACPNavState
	result, err := d.DispatchCLIHost(ctx, p, func(ctx context.Context, method string, params, out any) error {
		if method != expectedHostMethod(p.Command) || callback.Method != "" {
			return conversationError(methods.ConversationReasonForbidden)
		}
		callback.Method = method
		var err error
		callback.Params, err = json.Marshal(params)
		if err != nil {
			return err
		}
		if finish {
			target, ok := params.(methods.DesktopAppRemoveProjectParams)
			if !ok {
				return conversationError(methods.ConversationReasonForbidden)
			}
			navState, err = h.removeIdleProject(ctx, d, &methods.ACPNavRemoveProjectParams{Path: target.Path}, host)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if callback.Method == "" {
		return nil, conversationError(methods.ConversationReasonUnsupported)
	}
	if finish {
		return json.Marshal(navState)
	}
	callback.Result = result
	return json.Marshal(callback)
}

// removeIdleProject runs with exclusive admissions held so a new turn cannot
// start between checking the project's conversations and deleting their rows.
func (h *CamberHandler) removeIdleProject(ctx context.Context, d *control.OwnedSettings, p *methods.ACPNavRemoveProjectParams, host *glsp.Context) (methods.ACPNavState, error) {
	busy, err := d.HasLiveProjectTurns(ctx, p.Path)
	if err != nil {
		return methods.ACPNavState{}, err
	}
	if busy {
		return methods.ACPNavState{}, conversationError(methods.ConversationReasonBusy)
	}
	return h.acpNavHandler.RemoveProject(ctx, p, host)
}

func (m *desktopConversations) completeCLIHostCall(ctx context.Context, req *glsp.Context, forward ownedwriter.Request, command string, raw json.RawMessage) (json.RawMessage, error) {
	var callback ownedHostCall
	if json.Unmarshal(raw, &callback) != nil || callback.Method != expectedHostMethod(command) || req.Call == nil {
		return nil, conversationError(methods.ConversationReasonUnsupported)
	}
	if callback.Method == methods.DesktopAppRemoveProjectMethod {
		var target methods.DesktopAppRemoveProjectParams
		if json.Unmarshal(callback.Params, &target) != nil || target.Path == "" {
			return nil, primaryInvalid()
		}
		forward.Method = finishProjectRemoval
		if _, busy := m.projectRemovals.LoadOrStore(target.Path, &forward); busy {
			return nil, conversationError(methods.ConversationReasonBusy)
		}
		defer m.projectRemovals.CompareAndDelete(target.Path, &forward)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var response json.RawMessage
	if err := req.Call(ctx, callback.Method, callback.Params, &response); err != nil {
		return nil, err
	}
	return callback.Result, nil
}

func ownedAgentSettingMethod(method string) bool {
	switch method {
	case methods.AppSetDefaultAgentServerMethod, methods.AppSetAgentDefaultConfigOptionMethod,
		methods.AppInstallAgentServerMethod, methods.ACPNavInstallAgentServerMethod, methods.AppRemoveAgentServerMethod, methods.AppUpdateAgentServerMethod, methods.AppSaveCustomAgentServerMethod, methods.ACPNavSetAgentServersMethod:
		return true
	}
	return false
}

// Run legacy settings through the elected helper. A replacement can stop a
// process or cascade archives across agents. Refuse it while any admission
// is in progress or a turn still owns a process.
func (h *CamberHandler) applyOwnedAgentSetting(ctx context.Context, m *desktopConversations, sessions *control.OwnedSettings, host *glsp.Context, r ownedwriter.Request) (json.RawMessage, error) {
	switch r.Method {
	case methods.AppRemoveAgentServerMethod, methods.AppUpdateAgentServerMethod, methods.AppSaveCustomAgentServerMethod, methods.ACPNavSetAgentServersMethod:
		if !m.admissions.TryLock() {
			return nil, conversationError(methods.ConversationReasonBusy)
		}
		defer m.admissions.Unlock()
		if sessions.HasLiveTurns() {
			return nil, conversationError(methods.ConversationReasonBusy)
		}
	default:
		m.admissions.RLock()
		defer m.admissions.RUnlock()
	}
	ctx, err := h.authorizeOwnedSource(ctx, r, r.Method, r.Params, "")
	if err != nil {
		return nil, err
	}
	// Bulk edits can contain multiple definitions, including private environment
	// variables. Only the full desktop host owns the whole configuration map.
	if r.Method == methods.ACPNavSetAgentServersMethod && (h.config.AssistantHost != "desktop" || r.Source.Instance != m.instance) {
		return nil, conversationError(methods.ConversationReasonForbidden)
	}
	switch r.Method {
	case methods.AppSetDefaultAgentServerMethod:
		return runOwnedAgentSetting(ctx, r.Params, host, h.appAgentServers.SetDefaultAgentServer)
	case methods.AppSetAgentDefaultConfigOptionMethod:
		return runOwnedAgentSetting(ctx, r.Params, host, h.appAgentServers.SetAgentDefaultConfigOption)
	case methods.AppInstallAgentServerMethod:
		return runOwnedAgentSetting(ctx, r.Params, host, h.appAgentServers.InstallAgentServer)
	case methods.ACPNavInstallAgentServerMethod:
		return runOwnedAgentSetting(ctx, r.Params, host, h.InstallACPNavAgentServer)
	case methods.AppUpdateAgentServerMethod:
		return runOwnedAgentSetting(ctx, r.Params, host, h.updateAppAgentServer)
	case methods.AppSaveCustomAgentServerMethod:
		return runOwnedAgentSetting(ctx, r.Params, host, h.appAgentServers.SaveCustomAgentServer)
	case methods.AppRemoveAgentServerMethod:
		return runOwnedAgentSetting(ctx, r.Params, host, h.appAgentServers.RemoveAgentServer)
	case methods.ACPNavSetAgentServersMethod:
		return runOwnedAgentSetting(ctx, r.Params, host, h.SetACPNavAgentServers)
	}
	return nil, conversationError(methods.ConversationReasonUnsupported)
}

func runOwnedAgentSetting[P, R any](ctx context.Context, raw json.RawMessage, host *glsp.Context, apply func(context.Context, *P, *glsp.Context) (R, error)) (json.RawMessage, error) {
	p, err := decodeDesktop[P](raw)
	if err != nil {
		return nil, err
	}
	return marshalOwnedResult(apply(ctx, &p, host))
}

// Recording the new distribution changes the resolved config before the store
// compares old and new definitions. Stop the existing process explicitly.
func (h *CamberHandler) updateAppAgentServer(ctx context.Context, p *methods.ACPAgentServerParams, g *glsp.Context) (struct{}, error) {
	if _, err := h.appAgentServers.UpdateAgentServer(ctx, p, g); err != nil {
		return struct{}{}, err
	}
	if mode := h.desktopOwned.Load(); mode != nil {
		if settings := mode.settings.Load(); settings != nil {
			settings.AgentInvalidated(ctx, p.AgentServer)
		}
	}
	_, err := h.acpProxyHandler.RestartServer(ctx, p, g)
	return struct{}{}, err
}
