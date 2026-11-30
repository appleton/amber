package control

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"
)

func cliTestDispatch(ctx context.Context, d *OwnedSessions, command string, args any, token string) (map[string]any, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	result, err := d.DispatchCLI(ctx, &methods.ControlDispatchParams{Command: command, Args: raw, CallerToken: token})
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = json.Unmarshal(result, &out)
	return out, err
}

func TestOwnedCLIConcurrentAdmissionAndFollow(t *testing.T) {
	d, agent, _ := openFixture(t)
	ctx := t.Context()
	follower := &cliFollowAgent{openTestAgent: agent, checked: make(chan struct{}, 1)}
	d.s.agent = follower
	entered := make(chan struct{})
	agent.entered = entered
	agent.release = make(chan struct{})
	id := "legacy-native"
	args := Args{ConversationID: id, RequestID: "foreign id/with spaces", Text: "go"}
	type result struct {
		out map[string]any
		err error
	}
	first := make(chan result, 1)
	go func() { out, err := cliTestDispatch(ctx, d, "chat.send", args, ""); first <- result{out, err} }()
	<-entered
	racing := make(chan error, 1)
	go func() {
		_, err := d.SendBlocks(ctx, &methods.ConversationSendBlocks{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, Dispatch: "start", Text: "ui", Content: []methods.ConversationContentBlock{{RawMessage: json.RawMessage(`{"type":"text","text":"ui"}`)}}}, id)
		racing <- err
	}()
	close(agent.release)
	sent := <-first
	require.NoError(t, sent.err)
	require.Error(t, <-racing)
	<-agent.started
	t.Cleanup(func() { close(agent.finish); d.s.WaitOwnedTurns() })
	assert.Equal(t, id+"/"+args.RequestID, sent.out["turnId"])
	retry, err := cliTestDispatch(ctx, d, "chat.send", args, "")
	require.NoError(t, err)
	assert.Equal(t, sent.out, retry)
	args.Text = "different"
	_, err = cliTestDispatch(ctx, d, "chat.send", args, "")
	require.ErrorContains(t, err, "different")
	pageArgs := Args{ConversationID: id, TurnID: sent.out["turnId"].(string), Cursor: sent.out["cursor"].(string)}
	page, err := cliTestDispatch(ctx, d, "chat.poll", pageArgs, "")
	require.NoError(t, err)
	require.Len(t, page["events"], 1)
	assert.Equal(t, true, page["turnActive"])
	pageArgs.Cursor = page["nextCursor"].(string)
	pageArgs.WaitMs = 30000
	<-follower.checked // the first page inspected pending cards
	reader, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { _, err := cliTestDispatch(reader, d, "chat.poll", pageArgs, ""); done <- err }()
	select {
	case <-follower.checked:
	case <-time.After(time.Second):
		require.FailNow(t, "reader did not enter long poll")
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	v, err := d.s.view(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "running", v.Status)
	pageArgs.WaitMs = 0
	page, err = cliTestDispatch(ctx, d, "chat.poll", pageArgs, "")
	require.NoError(t, err)
	assert.Empty(t, page["events"])
	assert.Equal(t, true, page["turnActive"])
}

type cliFollowAgent struct {
	*openTestAgent
	checked chan struct{}
}

func (a *cliFollowAgent) ListApprovals(context.Context, *struct{}, *glsp.Context) (methods.ACPApprovalsDidChangeParams, error) {
	select {
	case a.checked <- struct{}{}:
	default:
	}
	return methods.ACPApprovalsDidChangeParams{}, nil
}

func TestOwnedCLIHistoricalOutput(t *testing.T) {
	d, _, _ := openFixture(t)
	ctx := t.Context()
	id := "legacy-native"
	_, err := d.Open(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
	require.NoError(t, err)
	v, err := d.s.view(ctx, id)
	require.NoError(t, err)
	for _, word := range []string{"first", "second"} {
		v.TurnID = id + "/" + word
		v.Status = "completed"
		require.NoError(t, d.s.nav.OwnedWrite(ctx, id, func(tx *acpnav.OwnedTx) error {
			if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: v.TurnID}); err != nil {
				return err
			}
			for range 2 {
				frame := map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": v.SessionID, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": strings.Repeat(word, 50000)}}}}
				if _, err := tx.Append("acp", frame); err != nil {
					return err
				}
			}
			if _, err := tx.Append("turnEnded", methods.ConversationTurnEnded{TurnID: v.TurnID, Status: "completed"}); err != nil {
				return err
			}
			return tx.SetControlRecord("turn/"+v.TurnID, v.Record)
		}))
	}
	require.NoError(t, d.s.save(ctx, v))
	a := Args{ConversationID: id, TurnID: id + "/first"}
	page, err := cliTestDispatch(ctx, d, "chat.output", a, "")
	require.NoError(t, err)
	assert.Equal(t, true, page["terminal"])
	assert.Equal(t, float64(2), page["reducedEvents"])
	assert.False(t, strings.Contains(page["text"].(string), "second"))
	assert.Equal(t, false, page["complete"])
	a.Cursor = page["nextCursor"].(string)
	next, err := cliTestDispatch(ctx, d, "chat.output", a, "")
	require.NoError(t, err)
	assert.Empty(t, next["events"])
	a.TurnID = id + "/second"
	_, err = cliTestDispatch(ctx, d, "chat.output", a, "")
	require.ErrorContains(t, err, "different")
	a.Cursor = d.s.log.ControlCursor(v.AgentServer, v.SessionID)
	page, err = cliTestDispatch(ctx, d, "chat.output", a, "")
	require.NoError(t, err)
	assert.Equal(t, true, page["resetRequired"])
}

func TestOwnedCLICreateAndReplay(t *testing.T) {
	for _, command := range []string{"chat.spawn", "chat.subagent", "chat.new"} {
		t.Run(command, func(t *testing.T) {
			s, agent := fixture(t)
			ctx := t.Context()
			require.NoError(t, s.nav.EnableOwnedSchema(ctx))
			s.SetupOwned(ctx)
			d := NewOwnedSessions(s, acpsdk.InitializeRequest{})
			s.callers = fakeCallers{"proof": "parent"}
			args := Args{ParentID: "parent", Text: "task", RequestID: "arbitrary-key", Model: "large", Effort: "high"}
			if command == "chat.new" {
				args.ParentID = ""
				state, err := s.nav.List(ctx, &methods.ACPNavListParams{}, nil)
				require.NoError(t, err)
				require.NotEmpty(t, state.Projects)
				args.WorkspacePath = state.Projects[0].Path
				args.AgentServer = "test"
			}
			out, err := cliTestDispatch(ctx, d, command, args, "proof")
			require.NoError(t, err)
			<-agent.started
			t.Cleanup(func() { close(agent.finish); d.s.WaitOwnedTurns() })
			v := out["conversation"].(map[string]any)
			if command == "chat.new" {
				assert.Equal(t, "parent", v["originId"])
				assert.Empty(t, v["parentId"])
			} else {
				assert.Equal(t, "parent", v["parentId"])
			}
			replay, err := cliTestDispatch(ctx, d, command, args, "proof")
			require.NoError(t, err)
			assert.Equal(t, out["turnId"], replay["turnId"])
			assert.Equal(t, out["cursor"], replay["cursor"])
			args.Effort = "different"
			_, err = cliTestDispatch(ctx, d, command, args, "proof")
			require.ErrorContains(t, err, "different arguments")
			_, rows, err := s.nav.OwnedHeadPage(ctx, v["id"].(string), 0, 128)
			require.NoError(t, err)
			assert.Contains(t, kinds(rows), "sessionBound")
			assert.Contains(t, kinds(rows), "userMessage")
			agent.mu.Lock()
			assert.Equal(t, 1, agent.next)
			agent.mu.Unlock()
		})
	}
}

func TestOwnedCLIArchivedStop(t *testing.T) {
	s, agent := driftFixture(t, savedSafe)
	ctx := t.Context()
	require.NoError(t, s.nav.EnableOwnedSchema(ctx))
	s.SetupOwned(ctx)
	d := NewOwnedSessions(s, acpsdk.InitializeRequest{})
	_, err := s.nav.ArchiveConversation(ctx, &methods.ACPNavArchiveConversationParams{ConversationID: "parent"}, nil)
	require.NoError(t, err)
	for _, command := range []string{"chat.send", "chat.steer", "chat.config.set"} {
		_, err = cliTestDispatch(ctx, d, command, Args{ConversationID: "parent", Text: "go", Mode: "plan"}, "")
		require.ErrorContains(t, err, "archived")
	}
	assert.Empty(t, agent.callList())
	out, err := cliTestDispatch(ctx, d, "chat.stop", Args{ConversationID: "parent"}, "")
	require.NoError(t, err)
	assert.Equal(t, true, out["cancelRequested"])
}

func TestOwnedCLIPartialConfigRestore(t *testing.T) {
	s, base := fixture(t)
	ctx := t.Context()
	agent := &configurationRecoveryAgent{fakeAgent: base, live: true, modes: recoveryModes()}
	s.agent = agent
	setRecoveryParent(t, s)
	v, err := s.view(ctx, "parent")
	require.NoError(t, err)
	s.SetupOwned(ctx)
	d := NewOwnedSessions(s, acpsdk.InitializeRequest{})
	var opts []map[string]any
	require.NoError(t, json.Unmarshal(testOptions, &opts))
	for _, opt := range opts {
		if opt["id"] == "reasoning_effort" {
			opt["options"] = []map[string]string{{"value": "medium", "name": "Medium"}}
		}
	}
	filtered, err := json.Marshal(opts)
	require.NoError(t, err)
	base.options = filtered
	v.ConfigOptions = filtered
	v.Modes = recoveryModes()
	err = d.restoreCLIConfig(ctx, &v, "")
	require.ErrorContains(t, err, "unsupported value")
	assert.Contains(t, base.calls, "set:model")
	assert.NotContains(t, base.calls, "prompt")
	assert.False(t, agent.live)
	stored, err := s.view(ctx, "parent")
	require.NoError(t, err)
	assert.JSONEq(t, string(v.Metadata), string(stored.Metadata))
}

func TestOwnedCLIConfigReceipt(t *testing.T) {
	d, agent, _ := openFixture(t)
	agent.loadConfig = testOptions
	ctx := t.Context()
	args := Args{ConversationID: "legacy-native", Model: "large", RequestID: "settings/4"}
	first, err := cliTestDispatch(ctx, d, "chat.config.set", args, "")
	require.NoError(t, err)
	second, err := cliTestDispatch(ctx, d, "chat.config.set", args, "")
	require.NoError(t, err)
	assert.Equal(t, first, second)
	args.Model = "small"
	_, err = cliTestDispatch(ctx, d, "chat.config.set", args, "")
	require.ErrorContains(t, err, "different parameters")
	assert.Equal(t, []string{"set:model"}, agent.calls)
}

func TestOwnedCLIArchiveWaitsForSettlement(t *testing.T) {
	d, agent, _ := openFixture(t)
	ctx := t.Context()
	id := "legacy-native"
	out, err := cliTestDispatch(ctx, d, "chat.send", Args{ConversationID: id, Text: "go"}, "")
	require.NoError(t, err)
	<-agent.started
	done := make(chan error, 1)
	go func() { _, err := cliTestDispatch(ctx, d, "chat.archive", Args{ConversationID: id}, ""); done <- err }()
	require.Eventually(t, func() bool { agent.mu.Lock(); defer agent.mu.Unlock(); return slices.Contains(agent.calls, "cancel") }, time.Second, 5*time.Millisecond)
	v, err := d.s.view(ctx, id)
	require.NoError(t, err)
	assert.False(t, v.Archived)
	close(agent.finish)
	require.NoError(t, <-done)
	d.s.WaitOwnedTurns()
	page, err := cliTestDispatch(ctx, d, "chat.poll", Args{ConversationID: id, TurnID: out["turnId"].(string)}, "")
	require.NoError(t, err)
	assert.Equal(t, true, page["terminal"])
	assert.Equal(t, true, page["conversation"].(map[string]any)["archived"])
}

func TestOwnedCLIRequestIDCannotReplayUITurn(t *testing.T) {
	d, agent, _ := openFixture(t)
	ctx := t.Context()
	id, request := "legacy-native", uuid.NewString()
	close(agent.finish)
	_, err := d.SendBlocks(ctx, &methods.ConversationSendBlocks{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: request}, Dispatch: "start", Text: "same", Content: []methods.ConversationContentBlock{{RawMessage: json.RawMessage(`{"type":"text","text":"same"}`)}}}, id)
	require.NoError(t, err)
	d.s.WaitOwnedTurns()
	_, err = cliTestDispatch(ctx, d, "chat.send", Args{ConversationID: id, RequestID: request, Text: "same"}, "")
	require.ErrorContains(t, err, "different command")
	assert.Equal(t, []string{"prompt"}, agent.calls)
}
