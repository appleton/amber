package acpnav

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/appleton/camber/pkg/common/userconfig"
)

func TestProjectWebPRejectsAnAnimationFrameOutsideTheCanvas(t *testing.T) {
	// A one-pixel lossy WebP chunk, wrapped as one frame on a one-pixel canvas.
	pixels, err := base64.StdEncoding.DecodeString("VlA4IDIAAADQAQCdASoBAAEAAUAmJaACdLoB+AADsAD+6SIf+8+fufP3Pn/Rn/+U/fI4/kcf/KBAAA==")
	require.NoError(t, err)
	data := []byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x02\x00\x00\x00\x00\x00\x00\x00\x00\x00ANIM\x06\x00\x00\x00\x00\x00\x00\x00\x00\x00ANMF")
	data = binary.LittleEndian.AppendUint32(data, uint32(16+len(pixels)))
	frameStart := len(data)
	data = append(data, make([]byte, 16)...)
	data = append(data, pixels...)
	binary.LittleEndian.PutUint32(data[4:8], uint32(len(data)-8))
	_, err = projectIconFromBytes("animated.webp", data)
	require.NoError(t, err)

	data[frameStart] = 1 // Encoded x = 1 places the frame at pixel x = 2.
	_, err = projectIconFromBytes("animated.webp", data)
	assert.Error(t, err)
}

func TestProjectIconSelection(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "nav.db")
	store, err := Open(ctx, dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	server := NewServer()
	server.SetStore(store)
	project := t.TempDir()
	_, err = server.UpsertProject(ctx, &methods.ACPNavUpsertProjectParams{Path: project, Name: "Project"}, nil)
	require.NoError(t, err)

	const svg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16"><circle r="6" cx="8" cy="8"/></svg>`
	for _, relative := range []string{"apps/web/app/icon.svg", "brand/mark.svg", "node_modules/pkg/favicon.svg"} {
		file := filepath.Join(project, relative)
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o700))
		require.NoError(t, os.WriteFile(file, []byte(svg), 0o600))
	}
	external := filepath.Join(t.TempDir(), "logo.svg")
	require.NoError(t, os.WriteFile(external, []byte(svg), 0o600))
	require.NoError(t, os.Symlink(external, filepath.Join(project, "logo.svg")))

	result, err := server.ListProjectIcons(ctx, &methods.ACPNavListProjectIconsParams{Path: project}, nil)
	require.NoError(t, err)
	require.Len(t, result.Icons, 1)
	assert.Equal(t, "apps/web/app/icon.svg", result.Icons[0].Path)
	assert.Contains(t, result.Icons[0].DataURL, "data:image/svg+xml;base64,")

	for _, path := range []string{external, "../logo.svg", "logo.svg"} {
		_, err := server.SetProjectIcon(ctx, &methods.ACPNavSetProjectIconParams{Path: project, IconPath: path}, nil)
		require.Error(t, err, "%s must stay inside the project", path)
	}
	saved, err := server.SetProjectIcon(ctx, &methods.ACPNavSetProjectIconParams{Path: project, IconPath: "brand/mark.svg"}, nil)
	require.NoError(t, err)
	require.NotNil(t, saved.Icon)
	require.NoError(t, os.Remove(filepath.Join(project, "brand", "mark.svg")))
	require.NoError(t, store.Close())

	reopened, err := Open(ctx, dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	server.SetStore(reopened)
	state, err := reopened.List(ctx)
	require.NoError(t, err)
	require.Len(t, state.Projects, 1)
	assert.Equal(t, saved.Icon, state.Projects[0].Icon)

	encoded := base64.StdEncoding.EncodeToString([]byte(svg))
	uploaded, err := server.SetProjectIcon(ctx, &methods.ACPNavSetProjectIconParams{
		Path: project, IconPath: "imported.svg", IconData: &encoded,
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, uploaded.Icon)
	assert.Equal(t, "imported.svg", uploaded.Icon.Path)
	assert.Equal(t, saved.Icon.DataURL, uploaded.Icon.DataURL)
	_, err = os.Stat(filepath.Join(project, "imported.svg"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	invalid := "invalid base64"
	_, err = server.SetProjectIcon(ctx, &methods.ACPNavSetProjectIconParams{
		Path: project, IconPath: "imported.svg", IconData: &invalid,
	}, nil)
	require.Error(t, err)
	state, err = reopened.List(ctx)
	require.NoError(t, err)
	require.Len(t, state.Projects, 1)
	assert.Equal(t, uploaded.Icon, state.Projects[0].Icon)
	assert.Greater(t, uploaded.IconRevision, saved.IconRevision)

	for name, data := range map[string]string{
		"truncated.ico":  "\x00\x00\x01\x00\x01\x00",
		"truncated.webp": "RIFF\x0c\x00\x00\x00WEBPVP8 \x01\x00\x00\x00",
	} {
		encoded := base64.StdEncoding.EncodeToString([]byte(data))
		_, err := server.SetProjectIcon(ctx, &methods.ACPNavSetProjectIconParams{
			Path: project, IconPath: name, IconData: &encoded,
		}, nil)
		assert.Error(t, err, "%s must not replace a working icon", name)
	}
	state, err = reopened.List(ctx)
	require.NoError(t, err)
	require.Len(t, state.Projects, 1)
	assert.Equal(t, uploaded.Icon, state.Projects[0].Icon)

	cleared, err := server.SetProjectIcon(ctx, &methods.ACPNavSetProjectIconParams{Path: project}, nil)
	require.NoError(t, err)
	state, err = reopened.List(ctx)
	require.NoError(t, err)
	require.Len(t, state.Projects, 1)
	assert.Nil(t, state.Projects[0].Icon)
	assert.Equal(t, cleared.IconRevision, state.Projects[0].IconRevision)
	assert.Greater(t, cleared.IconRevision, uploaded.IconRevision)
}

func TestCreateChatCreatesSessionDirectoryInCamberState(t *testing.T) {
	setTestStateHome(t)
	server := NewServer()

	output, err := server.CreateChat(context.Background(), &methods.ACPNavCreateChatParams{
		SessionID: "conversation:session-123",
	}, nil)

	require.NoError(t, err)
	require.Len(t, filepath.Base(output.Path), 64)
	require.Equal(t, chatStorageDirectoryName, filepath.Base(filepath.Dir(output.Path)))
	require.Equal(t, "amber", filepath.Base(filepath.Dir(filepath.Dir(output.Path))))
	info, err := os.Stat(output.Path)
	require.NoError(t, err)
	require.True(t, info.IsDir())
}

func TestCreateChatUsesDistinctIsolatedPaths(t *testing.T) {
	setTestStateHome(t)
	server := NewServer()
	ctx := context.Background()

	plain, err := server.CreateChat(ctx, &methods.ACPNavCreateChatParams{SessionID: "foo"}, nil)
	require.NoError(t, err)
	prefixed, err := server.CreateChat(ctx, &methods.ACPNavCreateChatParams{SessionID: "conversation:foo"}, nil)
	require.NoError(t, err)
	reserved, err := server.CreateChat(ctx, &methods.ACPNavCreateChatParams{SessionID: "conversation:logs"}, nil)
	require.NoError(t, err)

	require.NotEqual(t, plain.Path, prefixed.Path)
	require.Equal(t, filepath.Join(userconfig.StateDirectory(), chatStorageDirectoryName), filepath.Dir(reserved.Path))
	require.NotEqual(t, filepath.Join(userconfig.StateDirectory(), "logs"), reserved.Path)
}

func TestCreateChatRejectsEmptySessionID(t *testing.T) {
	_, err := NewServer().CreateChat(context.Background(), &methods.ACPNavCreateChatParams{}, nil)
	require.ErrorContains(t, err, "sessionId is required")
}

func TestDeleteConversationDeletesOnlyChatWorkingDirectory(t *testing.T) {
	setTestStateHome(t)
	ctx := context.Background()
	server := newTestServer(t, ctx)

	logsPath := filepath.Join(userconfig.StateDirectory(), "logs")
	require.NoError(t, os.MkdirAll(logsPath, 0o700))
	logFile := filepath.Join(logsPath, "keep.log")
	require.NoError(t, os.WriteFile(logFile, []byte("important log"), 0o600))

	const chatID = "conversation:logs"
	chat, err := server.CreateChat(ctx, &methods.ACPNavCreateChatParams{SessionID: chatID}, nil)
	require.NoError(t, err)
	require.NotEqual(t, logsPath, chat.Path)
	chatFile := filepath.Join(chat.Path, "draft.txt")
	require.NoError(t, os.WriteFile(chatFile, []byte("chat draft"), 0o600))
	require.NoError(t, server.store.UpsertConversation(ctx, methods.ACPNavConversation{
		ID:            chatID,
		WorkspacePath: chatWorkspacePath,
		AgentServer:   "poolside",
		SessionID:     "chat-session",
		Cwd:           chat.Path,
		Title:         "Standalone chat",
	}))

	projectCwd := t.TempDir()
	projectFile := filepath.Join(projectCwd, "keep.txt")
	require.NoError(t, os.WriteFile(projectFile, []byte("project file"), 0o600))
	const projectID = "conversation:project-to-delete"
	require.NoError(t, server.store.UpsertConversation(ctx, methods.ACPNavConversation{
		ID:            projectID,
		WorkspacePath: projectCwd,
		AgentServer:   "poolside",
		SessionID:     "project-session",
		Cwd:           projectCwd,
		Title:         "Project conversation",
	}))

	_, err = server.DeleteConversation(ctx, &methods.ACPNavDeleteConversationParams{
		ConversationID: chatID,
	}, nil)
	require.NoError(t, err)
	require.NoDirExists(t, chat.Path)
	require.FileExists(t, logFile)

	_, err = server.DeleteConversation(ctx, &methods.ACPNavDeleteConversationParams{
		ConversationID: projectID,
	}, nil)
	require.NoError(t, err)
	require.DirExists(t, projectCwd)
	require.FileExists(t, projectFile)
}

func TestDeleteChatInServerHome(t *testing.T) {
	setTestStateHome(t)
	ctx := context.Background()
	server := newTestServer(t, ctx)
	home := t.TempDir()
	t.Setenv("HOME", home)
	keep := filepath.Join(home, "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("home contents"), 0600))
	const id = "remote-chat"
	require.NoError(t, server.store.UpsertConversation(ctx, methods.ACPNavConversation{
		ID: id, WorkspacePath: chatWorkspacePath, Cwd: home, AgentServer: "fixture",
	}))
	// Even a managed path redirected to the home must never authorize its removal.
	managed := chatStoragePath(id)
	require.NoError(t, os.MkdirAll(filepath.Dir(managed), 0700))
	require.NoError(t, os.Symlink(home, managed))
	_, err := server.DeleteConversation(ctx, &methods.ACPNavDeleteConversationParams{ConversationID: id}, nil)
	require.NoError(t, err)
	state, err := server.List(ctx, &methods.ACPNavListParams{}, nil)
	require.NoError(t, err)
	require.Empty(t, state.Conversations)
	data, err := os.ReadFile(keep)
	require.NoError(t, err)
	require.Equal(t, "home contents", string(data))
}

func TestServerListIncludesCheckoutBranches(t *testing.T) {
	ctx := context.Background()
	server := newTestServer(t, ctx)
	root, git := gitRepo(t, nil)
	git(root, "branch", "-m", "team/base")
	linked := filepath.Join(t.TempDir(), "random-workspace-name")
	git(root, "worktree", "add", "-b", "team/topic", linked)
	_, err := server.store.UpsertProject(ctx, methods.ACPNavUpsertProjectParams{Path: linked})
	require.NoError(t, err)
	snapshot := func() map[string]string {
		t.Helper()
		state, err := server.List(ctx, &methods.ACPNavListParams{}, nil)
		require.NoError(t, err)
		branches := map[string]string{}
		for _, project := range state.Projects {
			branches[project.Path] = project.Branch
		}
		return branches
	}
	assert.Equal(t, map[string]string{cleanPath(root): "team/base", cleanPath(linked): "team/topic"}, snapshot())
	git(linked, "switch", "--detach")
	assert.Equal(t, map[string]string{cleanPath(root): "team/base", cleanPath(linked): ""}, snapshot())
	assert.Empty(t, checkoutBranch(t.TempDir()))
}

func TestServerLiveStatusOverlay(t *testing.T) {
	ctx := context.Background()
	server := newTestServer(t, ctx)
	upsertTestConversation(t, ctx, server, "poolside", "s-1")

	require.NoError(t, server.SetConversationLiveStatus(ctx, nil, "poolside", "s-1", ConversationLiveStatusPatch{
		Working: Bool(true),
	}))

	state, err := server.List(ctx, &methods.ACPNavListParams{}, nil)
	require.NoError(t, err)
	require.Len(t, state.Conversations, 1)
	require.NotNil(t, state.Conversations[0].LiveStatus)
	require.True(t, state.Conversations[0].LiveStatus.Working)

	require.NoError(t, server.CompletePrompt(ctx, nil, "poolside", "s-1"))
	state, err = server.List(ctx, &methods.ACPNavListParams{}, nil)
	require.NoError(t, err)
	require.NotNil(t, state.Conversations[0].LiveStatus)
	require.False(t, state.Conversations[0].LiveStatus.Working)
	require.True(t, state.Conversations[0].LiveStatus.Unread)
}

func TestServerLiveStatusIsNotPersisted(t *testing.T) {
	ctx := context.Background()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "acpnav.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	server := NewServer()
	server.SetStore(store)
	upsertTestConversation(t, ctx, server, "poolside", "s-1")
	require.NoError(t, server.SetConversationLiveStatus(ctx, nil, "poolside", "s-1", ConversationLiveStatusPatch{
		Working: Bool(true),
	}))

	restarted := NewServer()
	restarted.SetStore(store)
	state, err := restarted.List(ctx, &methods.ACPNavListParams{}, nil)
	require.NoError(t, err)
	require.Len(t, state.Conversations, 1)
	require.Nil(t, state.Conversations[0].LiveStatus)
}

func TestClearAgentServerInFlightStatusPreservesUnread(t *testing.T) {
	ctx := context.Background()
	server := newTestServer(t, ctx)
	upsertTestConversation(t, ctx, server, "poolside", "s-1")

	require.NoError(t, server.SetConversationLiveStatus(ctx, nil, "poolside", "s-1", ConversationLiveStatusPatch{
		Working:        Bool(true),
		WaitingForUser: Bool(true),
		Unread:         Bool(true),
	}))
	require.NoError(t, server.ClearAgentServerInFlightStatus(ctx, nil, "poolside"))

	state, err := server.List(ctx, &methods.ACPNavListParams{}, nil)
	require.NoError(t, err)
	require.Len(t, state.Conversations, 1)
	require.NotNil(t, state.Conversations[0].LiveStatus)
	require.False(t, state.Conversations[0].LiveStatus.Working)
	require.False(t, state.Conversations[0].LiveStatus.WaitingForUser)
	require.True(t, state.Conversations[0].LiveStatus.Unread)
}

func newTestServer(t *testing.T, ctx context.Context) *Server {
	t.Helper()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "acpnav.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	server := NewServer()
	server.SetStore(store)
	return server
}

func upsertTestConversation(
	t *testing.T,
	ctx context.Context,
	server *Server,
	agentServer string,
	sessionID string,
) {
	t.Helper()
	_, err := server.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{
		Conversation: methods.ACPNavConversation{
			ID:            "conversation:" + sessionID,
			WorkspacePath: "/repo",
			AgentServer:   agentServer,
			SessionID:     sessionID,
			Cwd:           "/repo",
			Title:         "Build nav",
		},
	}, nil)
	require.NoError(t, err)
}
