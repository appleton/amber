package control

import (
	"context"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Project instructions belong to the root project, including when the session
// runs in one of its worktrees. Never infer ownership from a path prefix.
func (s *Service) projectPrompt(ctx context.Context, path string) string {
	if path == "" || path == "IDE" || path == "CHAT" {
		return ""
	}
	if state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, nil); err == nil {
		for _, project := range state.Projects {
			if project.Path == path && project.ParentPath != nil {
				path = *project.ParentPath
				break
			}
		}
	}
	if settings, err := s.nav.GetProjectSettings(ctx, &methods.ACPNavGetProjectSettingsParams{Path: path}, nil); err == nil {
		return settings.Settings.UserPrompt
	}
	return ""
}

func (s *Service) addHostSystemPrompt(ctx context.Context, v View, meta map[string]any, initialize acpsdk.InitializeRequest) {
	code, ok := meta["claudeCode"].(map[string]any)
	if !ok {
		code = map[string]any{}
		meta["claudeCode"] = code
	}
	// Round-trip presentation options can use a typed map before JSON encoding.
	options := map[string]any{}
	if flags, ok := code["options"].(map[string]bool); ok {
		for key, value := range flags {
			options[key] = value
		}
	} else if flags, ok := code["options"].(map[string]any); ok {
		options = flags
	}
	var version string
	if initialize.ClientInfo != nil {
		version = initialize.ClientInfo.Version
	}
	options["appendSystemPrompt"] = ownedHostContext(version, s.projectPrompt(ctx, v.WorkspacePath))
	code["options"] = options
}

// Rebuild on every process creation, including load/resume after helper restart.
// Claude does not persist SDK initialize options in the conversation transcript.
func (s *Service) hostSessionMeta(ctx context.Context, v View, info *acpsdk.Implementation, initialize acpsdk.InitializeRequest) map[string]any {
	meta := ownedSessionMeta(v.AgentServer, info)
	if meta != nil {
		s.addHostSystemPrompt(ctx, v, meta, initialize)
	}
	return meta
}

func (s *Service) controlSessionMeta(ctx context.Context, v View, g *glsp.Context) (map[string]any, error) {
	request, err := DesktopInitializeRequest()
	if err != nil {
		return nil, err
	}
	var info *acpsdk.Implementation
	if initializer, ok := s.agent.(interface {
		Initialize(context.Context, *methods.ACPInitializeParams, *glsp.Context) (*methods.ACPInitializeOutput, error)
	}); ok {
		out, err := initializer.Initialize(ctx, &methods.ACPInitializeParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer}, InitializeRequest: request}, g)
		if err != nil {
			return nil, err
		}
		info = out.AgentInfo
	}
	return s.hostSessionMeta(ctx, v, info, request), nil
}
