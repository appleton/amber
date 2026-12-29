package control

import (
	"context"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestHostSystemPromptProjectAndWorktree(t *testing.T) {
	d, _, _ := openFixture(t)
	ctx := t.Context()
	root, worktree := "/fixture/project", "/fixture/worktree"
	_, err := d.s.nav.UpsertProject(ctx, &methods.ACPNavUpsertProjectParams{Path: root}, nil)
	require.NoError(t, err)
	_, err = d.s.nav.UpsertProject(ctx, &methods.ACPNavUpsertProjectParams{Path: worktree, IsWorktree: true, ParentPath: &root}, nil)
	require.NoError(t, err)
	_, err = d.s.nav.SetProjectSettings(ctx, &methods.ACPNavSetProjectSettingsParams{Path: root, UserPrompt: "Root project instructions"}, nil)
	require.NoError(t, err)
	request, err := DesktopInitializeRequest()
	require.NoError(t, err)
	agent := &hostContextAgent{Agent: d.s.agent}
	d.s.agent = agent
	for _, path := range []string{root, worktree} {
		v := View{ACPNavConversation: methods.ACPNavConversation{AgentServer: "claude-native", WorkspacePath: path}}
		meta := d.s.hostSessionMeta(ctx, v, nil, request)
		require.NotNil(t, meta)
		code := meta["claudeCode"].(map[string]any)
		options := code["options"].(map[string]any)
		assert.Equal(t, true, options["promptSuggestions"])
		assert.Equal(t, ownedHostContext("local", "Root project instructions"), options["appendSystemPrompt"])
		// CLI cold restore uses the same metadata as UI creation and resume.
		restored, err := d.s.controlSessionMeta(ctx, v, nil)
		require.NoError(t, err)
		assert.Equal(t, meta, restored)
		require.NoError(t, d.s.openOwnedSeed(ctx, &v))
		assert.Equal(t, meta, agent.created)
		require.NoError(t, d.s.restoreSessionReserved(ctx, &v, "", nil))
		assert.Equal(t, meta, agent.loaded)
		v.AgentServer = "other"
		assert.Nil(t, d.s.hostSessionMeta(ctx, v, nil, request))
	}
}

type hostContextAgent struct {
	Agent
	created, loaded map[string]any
}

func (a *hostContextAgent) NewSession(_ context.Context, p *methods.ACPNewSessionParams, _ *glsp.Context) (*methods.ACPNewSessionOutput, error) {
	a.created = p.Meta
	return &methods.ACPNewSessionOutput{SessionId: acpsdk.SessionId("test-session")}, nil
}

func (a *hostContextAgent) LoadSession(_ context.Context, p *methods.ACPLoadSessionParams, _ *glsp.Context) (*methods.ACPLoadSessionOutput, error) {
	a.loaded = p.Meta
	return &methods.ACPLoadSessionOutput{}, nil
}
