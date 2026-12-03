package control

import (
	"bufio"
	"encoding/json"
	"fmt"
	acpsdk "github.com/coder/acp-go-sdk"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/stretchr/testify/require"
)

// The child session/new is the only operation that releases the parent's
// prompt. Emit both sessions' output and the parent terminal before replying.
func TestOwnedSubagentProvider(t *testing.T) {
	marker := os.Getenv("CAMBER_TEST_SUBAGENT_MARKER")
	if marker == "" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	var parent json.RawMessage
	next := 0
	reply := func(id json.RawMessage, result string) {
		fmt.Printf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":%s}\n", id, result)
	}
	delta := func(id string) {
		fmt.Printf("{\"jsonrpc\":\"2.0\",\"method\":\"session/update\",\"params\":{\"sessionId\":%q,\"update\":{\"sessionUpdate\":\"agent_message_chunk\",\"content\":{\"type\":\"text\",\"text\":%q}}}}\n", id, id)
	}
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct {
				SessionID string
				Meta      map[string]any `json:"_meta"`
			}
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(2)
		}
		switch req.Method {
		case "initialize":
			if os.Getenv("CAMBER_TEST_READONLY") != "" || os.Getenv("CAMBER_TEST_LIVE_CONFIG") != "" {
				reply(req.ID, `{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}`)
				continue
			}
			reply(req.ID, `{"protocolVersion":1,"agentCapabilities":{}}`)
		case "session/load":
			if os.Getenv("CAMBER_TEST_LIVE_CONFIG") != "" {
				reply(req.ID, `{"configOptions":`+relabelSchema("small", "ask", "Auto")+`}`)
				continue
			}
			reply(req.ID, `{"_meta":{"camber/read_only":true}}`)
		case "_session/steering":
			outcome, configured := os.LookupEnv("CAMBER_TEST_IDLE_OUTCOME")
			if outcome == "providerDefault" {
				outcome = "startedNewTurn"
				if req.Params.Meta["steering"] != nil {
					outcome = "promptRequired"
				}
			}
			if !configured {
				outcome = "promptRequired"
			}
			if outcome == "" {
				reply(req.ID, "{}")
				continue
			}
			reply(req.ID, fmt.Sprintf(`{"outcome":%q}`, outcome))
		case "session/set_config_option":
			reply(req.ID, `{"configOptions":`+relabelSchema("large", "ask", "Full access")+`}`)
		case "session/new":
			if os.Getenv("CAMBER_TEST_BYPASS") != "" {
				next++
				reply(req.ID, fmt.Sprintf(`{"sessionId":"session-%d","configOptions":%s}`, next, liveBypass))
				continue
			}
			if os.Getenv("CAMBER_TEST_READONLY") != "" {
				reply(req.ID, `{"sessionId":"legacy","_meta":{"camber/read_only":true}}`)
				continue
			}
			if os.Getenv("CAMBER_TEST_LIVE_CONFIG") != "" {
				reply(req.ID, `{"sessionId":"legacy","configOptions":`+relabelSchema("small", "ask", "Auto")+`}`)
				continue
			}
			next++
			if next == 1 {
				reply(req.ID, `{"sessionId":"parent-acp"}`)
				continue
			}
			if next != 2 || parent == nil {
				os.Exit(3)
			}
			delta("child-acp")
			delta("parent-acp")
			reply(parent, `{"stopReason":"end_turn"}`)
			reply(req.ID, `{"sessionId":"child-acp"}`)
		case "session/prompt":
			if req.Params.SessionID == "parent-acp" {
				parent = req.ID
				if os.WriteFile(marker, nil, 0600) != nil {
					os.Exit(4)
				}
			} else {
				reply(req.ID, `{"stopReason":"end_turn"}`)
			}
		}
	}
	os.Exit(0)
}

func TestOwnedSubagentBesideRunningParent(t *testing.T) {
	ctx := t.Context()
	marker := filepath.Join(t.TempDir(), "parent-prompt")
	sessions, _ := newSubagentDriver(t, map[string]string{"CAMBER_TEST_SUBAGENT_MARKER": marker})
	s := sessions.s
	_, err := cliTestDispatch(ctx, sessions, "chat.send", Args{ConversationID: "parent", Text: "parent task"}, "")
	require.NoError(t, err)
	require.Eventually(t, func() bool { _, err := os.Stat(marker); return err == nil }, 5*time.Second, 10*time.Millisecond)
	child, err := cliTestDispatch(ctx, sessions, "chat.subagent", Args{ParentID: "parent", Text: "child task"}, "")
	require.NoError(t, err)
	c := child["conversation"].(map[string]any)
	require.Equal(t, "parent", c["parentId"])
	require.Equal(t, "parent", c["rootId"])
	s.WaitOwnedTurns()
	out, err := cliTestDispatch(ctx, sessions, "chat.steer", Args{ConversationID: "parent", Text: "idle"}, "")
	require.NoError(t, err)
	require.Equal(t, "promptRequired", out["outcome"])
	for id, session := range map[string]string{"parent": "parent-acp", c["id"].(string): "child-acp"} {
		_, events, err := s.nav.OwnedHeadPage(ctx, id, 0, 128)
		require.NoError(t, err)
		var sequence []string
		for _, e := range events {
			switch e.Kind {
			case "acp":
				var msg struct{ Params struct{ SessionID string } }
				require.NoError(t, json.Unmarshal(e.Data, &msg))
				require.Equal(t, session, msg.Params.SessionID)
				sequence = append(sequence, "delta")
			case "turnEnded":
				var end methods.ConversationTurnEnded
				require.NoError(t, json.Unmarshal(e.Data, &end))
				require.Equal(t, "completed", end.Status)
				sequence = append(sequence, "end")
			}
		}
		require.Equal(t, "delta end", strings.Join(sequence, " "))
	}
}

func TestOwnedCLIConfigAdoptsHistoryBeforeMutation(t *testing.T) {
	ctx := t.Context()
	sessions, agent := newSubagentDriver(t, map[string]string{"CAMBER_TEST_LIVE_CONFIG": "1"})
	s := sessions.s
	require.NoError(t, s.initialize(ctx, "test", s.owned.g))
	_, err := agent.NewSession(ctx, &methods.ACPNewSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: "test"}, NewSessionRequest: acpsdk.NewSessionRequest{Cwd: t.TempDir(), McpServers: []acpsdk.McpServer{}, Meta: map[string]any{"camber/conversation_id": "parent"}}}, s.owned.g)
	require.NoError(t, err)
	_, err = cliTestDispatch(ctx, sessions, "chat.config.set", Args{ConversationID: "parent", Model: "large", Mode: "x-auto"}, "")
	require.ErrorContains(t, err, "PERMISSION_ESCALATION")
	options, _, live := agent.SessionConfiguration("test", "legacy")
	require.True(t, live)
	require.Equal(t, "large", recoveryValues(options)["model"])
	require.Equal(t, "ask", recoveryValues(options)["mode"])
	binding, rev, err := s.nav.OwnedImportBinding(ctx, "parent")
	require.NoError(t, err)
	require.NotNil(t, binding)
	require.Equal(t, "legacy", binding.SessionID)
	require.Positive(t, rev)
}

func TestOwnedCLIIdleSteerFromLiveOrigin(t *testing.T) {
	for _, outcome := range []string{"promptRequired", "startedNewTurn", "providerDefault", ""} {
		name := outcome
		if name == "" {
			name = "emptyReply"
		}
		t.Run(name, func(t *testing.T) {
			sessions, agent := newSubagentDriver(t, map[string]string{"CAMBER_TEST_BYPASS": "1", "CAMBER_TEST_IDLE_OUTCOME": outcome})
			ctx := t.Context()
			s := sessions.s
			args := Args{AgentServer: "test", WorkspacePath: registerProject(t, s), Text: "first prompt"}
			// Bootstrap the origin through the desktop draft/send path.
			originID := "desktop-origin"
			name := "test"
			_, err := sessions.Open(ctx, methods.ConversationOpen{ConversationID: originID, Intent: "draft", AgentServer: &name, Workspace: &args.WorkspacePath, Cwd: &args.WorkspacePath}, originID)
			require.NoError(t, err)
			_, err = sessions.SendBlocks(ctx, &methods.ConversationSendBlocks{ConversationCommand: methods.ConversationCommand{ConversationID: originID, CommandID: "3c51aa4c-f962-4bf5-ace9-ccc72b85568e"}, Dispatch: "start", Text: "first prompt", Content: []methods.ConversationContentBlock{{RawMessage: json.RawMessage(`{"type":"text","text":"first prompt"}`)}}}, originID)
			require.NoError(t, err)
			s.WaitOwnedTurns()
			token := agent.CallerToken(originID)
			target, err := cliTestDispatch(ctx, sessions, "chat.new", args, token)
			require.NoError(t, err)
			s.WaitOwnedTurns()
			targetID := target["conversation"].(map[string]any)["id"].(string)
			steer := Args{ConversationID: targetID, Text: "idle steer"}
			_, err = cliTestDispatch(ctx, sessions, "chat.steer", steer, "")
			require.ErrorContains(t, err, "PERMISSION_ESCALATION")
			result, err := cliTestDispatch(ctx, sessions, "chat.steer", steer, token)
			if outcome == "" {
				require.ErrorContains(t, err, "no verified terminal outcome")
			} else {
				require.NoError(t, err)
				expected := outcome
				if outcome == "providerDefault" {
					expected = "startedNewTurn"
				}
				require.Equal(t, expected, result["outcome"])
			}
			current, running := s.owned.live.Load(targetID)
			require.Equal(t, outcome != "promptRequired", running)
			if running {
				require.True(t, current.(*ownedTurn).detached)
				require.True(t, current.(*ownedTurn).permissionsOpen.Load())
				_, err = cliTestDispatch(ctx, sessions, "chat.send", Args{ConversationID: targetID, Text: "next"}, token)
				require.ErrorContains(t, err, "running turn")
			}
		})
	}
}

func newSubagentDriver(t *testing.T, env map[string]string) (*OwnedSessions, *acpproxy.Handler) {
	t.Helper()
	s, _ := fixture(t)
	exe, err := os.Executable()
	require.NoError(t, err)
	if env["CAMBER_TEST_SUBAGENT_MARKER"] == "" {
		env["CAMBER_TEST_SUBAGENT_MARKER"] = "enabled"
	}
	agent := acpproxy.NewHandler(func() acpproxy.HandlerConfig {
		return acpproxy.HandlerConfig{AgentServers: map[string]acpproxy.AgentServerConfig{"test": {Command: exe, Args: []string{"-test.run=^TestOwnedSubagentProvider$"}, Env: env}}}
	}, nil, s.nav)
	s.agent, s.callers = agent, agent
	require.NoError(t, s.nav.EnableOwnedSchema(t.Context()))
	s.SetupOwned(t.Context())
	t.Cleanup(func() { require.NoError(t, agent.Close()); s.WaitOwnedTurns() })
	init, err := DesktopInitializeRequest()
	require.NoError(t, err)
	return NewOwnedSessions(s, init), agent
}

func TestOwnedCLIReadOnlySessionRefusesConfig(t *testing.T) {
	sessions, agent := newSubagentDriver(t, map[string]string{"CAMBER_TEST_READONLY": "1"})
	ctx := t.Context()
	s := sessions.s
	require.NoError(t, s.initialize(ctx, "test", s.owned.g))
	_, err := agent.NewSession(ctx, &methods.ACPNewSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: "test"}, NewSessionRequest: acpsdk.NewSessionRequest{Cwd: t.TempDir(), McpServers: []acpsdk.McpServer{}, Meta: map[string]any{"camber/conversation_id": "parent"}}}, s.owned.g)
	require.NoError(t, err)
	_, _, live := agent.SessionConfiguration("test", "legacy")
	require.True(t, live)
	_, err = sessions.cliConfigure(ctx, Args{ConversationID: "parent", Mode: "plan", RequestID: "test-read-only"}, "", true)
	require.ErrorContains(t, err, "read-only")
}
