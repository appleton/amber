package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/acp"
	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const actionID = "legacy-sessionless"

type actionAgent struct {
	emptyLoad bool
	*openTestAgent
	prompts      chan *methods.ACPPromptParams
	finishPrompt chan error
	steerEntered chan *methods.ACPSteerParams
	steerReply   chan methods.ACPSteerOutcome
	capture      func(string, string, json.RawMessage) error
}

func (a *actionAgent) Prompt(ctx context.Context, p *methods.ACPPromptParams, _ *glsp.Context) (*methods.ACPPromptOutput, error) {
	a.prompts <- p
	select {
	case err := <-a.finishPrompt:
		if err != nil {
			return nil, err
		}
		return &methods.ACPPromptOutput{StopReason: acpsdk.StopReasonEndTurn}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *actionAgent) Steer(ctx context.Context, p *methods.ACPSteerParams, _ *glsp.Context) (*methods.ACPSteerOutput, error) {
	if err := a.capture(p.AgentServer, string(p.SessionID), json.RawMessage(finalFrame)); err != nil {
		return nil, err
	}
	a.steerEntered <- p
	select {
	case out := <-a.steerReply:
		return &methods.ACPSteerOutput{Outcome: out}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func actionFixture(t *testing.T) (*OwnedSessions, *actionAgent) {
	t.Helper()
	d, base, _ := openFixture(t)
	a := &actionAgent{openTestAgent: base, prompts: make(chan *methods.ACPPromptParams, 8), finishPrompt: make(chan error, 8), steerEntered: make(chan *methods.ACPSteerParams, 1), steerReply: make(chan methods.ACPSteerOutcome, 1), capture: d.s.captureOwnedTurnFrame}
	d.s.agent = a
	ctx, cancel := context.WithCancel(t.Context())
	d.s.SetupOwned(ctx)
	t.Cleanup(func() { cancel(); d.s.WaitOwnedTurns() })
	return d, a
}

func actionCmd() methods.ConversationCommand {
	return methods.ConversationCommand{ConversationID: actionID, CommandID: uuid.NewString()}
}

func actionSend(dispatch, text string) *methods.ConversationSendBlocks {
	raw, _ := json.Marshal(acpsdk.TextBlock(text))
	return &methods.ConversationSendBlocks{ConversationCommand: actionCmd(), Dispatch: dispatch, Text: text, Content: []methods.ConversationContentBlock{{RawMessage: raw}}}
}

func receiveAction[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case got := <-ch:
		return got
	case <-time.After(5 * time.Second):
		require.FailNow(t, "missing agent action")
		var zero T
		return zero
	}
}

func actionEvents(t *testing.T, d *OwnedSessions, after int64) []methods.ConversationEvent {
	t.Helper()
	_, rows, err := d.s.nav.OwnedHeadPage(t.Context(), actionID, after, 128)
	require.NoError(t, err)
	return rows
}

func TestOwnedTurnProjectInstructionsByOrigin(t *testing.T) {
	for _, origin := range []string{methods.PrimaryClientOrigin, "remote:phone/test", "control"} {
		t.Run(origin, func(t *testing.T) {
			ctx := methods.WithClientOrigin(t.Context(), origin)
			d, a := actionFixture(t)
			const project = "/fixture/project"
			_, err := d.s.nav.UpsertProject(ctx, &methods.ACPNavUpsertProjectParams{Path: project}, nil)
			require.NoError(t, err)
			_, err = d.s.nav.SetProjectSettings(ctx, &methods.ACPNavSetProjectSettingsParams{Path: project, UserPrompt: "Project instructions"}, nil)
			require.NoError(t, err)
			start := actionSend("start", "first")
			if origin != "control" {
				start.Content = append(start.Content, methods.ConversationContentBlock{RawMessage: json.RawMessage(`{"type":"resource","resource":{"uri":"camber://host-context.md","mimeType":"text/markdown","text":"Project instructions"}}`)})
			}
			_, err = d.SendBlocks(ctx, start, "")
			require.NoError(t, err)
			first := receiveAction(t, a.prompts)
			require.Len(t, first.Prompt, 2)
			_, err = d.SendBlocks(ctx, actionSend("queue", "next"), "")
			require.NoError(t, err)
			a.finishPrompt <- nil
			next := receiveAction(t, a.prompts)
			if origin == "control" {
				require.NotNil(t, first.Prompt[1].Text)
				assert.Contains(t, first.Prompt[1].Text.Text, "Project instructions")
				require.Len(t, next.Prompt, 2)
				assert.Equal(t, first.Prompt[1], next.Prompt[1])
			} else {
				require.NotNil(t, first.Prompt[1].Resource)
				assert.Len(t, next.Prompt, 1)
			}
			a.finishPrompt <- nil
			d.s.WaitOwnedTurns()
		})
	}
}

func TestOwnedTurnConcurrentQueue(t *testing.T) {
	ctx := t.Context()
	d, a := actionFixture(t)
	start := actionSend("start", "")
	start.Content = []methods.ConversationContentBlock{{RawMessage: json.RawMessage(`{"type":"image","mimeType":"image/png","data":"YQ=="}`)}}
	var wg sync.WaitGroup
	acks := make([]methods.ConversationAck, 2)
	errs := make([]error, 2)
	for i := range acks {
		wg.Add(1)
		go func(i int) { defer wg.Done(); acks[i], errs[i] = d.SendBlocks(ctx, start, "") }(i)
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, acks[0], acks[1])
	sent := receiveAction(t, a.prompts)
	require.Len(t, sent.Prompt, 1)
	require.NotNil(t, sent.Prompt[0].Image)
	first, second := actionSend("queue", "one"), actionSend("queue", "two")
	itemID := uuid.NewString()
	second.ItemID = &itemID
	_, err := d.SendBlocks(ctx, first, "")
	require.NoError(t, err)
	added, err := d.SendBlocks(ctx, second, "")
	require.NoError(t, err)
	edit := methods.ConversationUpdateQueue{ConversationCommand: actionCmd(), ItemID: itemID, Action: "edit", ExpectedQueueRevision: added.Seq}
	text := "edited"
	edit.Text = &text
	move := methods.ConversationUpdateQueue{ConversationCommand: actionCmd(), ItemID: itemID, BeforeItemID: &first.CommandID, Action: "move", ExpectedQueueRevision: added.Seq}
	mutations := []*methods.ConversationUpdateQueue{&edit, &move}
	for i, p := range mutations {
		wg.Add(1)
		go func(i int, p *methods.ConversationUpdateQueue) {
			defer wg.Done()
			acks[i], errs[i] = d.UpdateQueue(ctx, p, "")
		}(i, p)
	}
	wg.Wait()
	require.NotEqual(t, errs[0] == nil, errs[1] == nil)
	loser, winner := 0, 1
	if errs[1] != nil {
		loser, winner = 1, 0
	}
	require.ErrorContains(t, errs[loser], "Queue changed")
	mutations[loser].CommandID = uuid.NewString()
	mutations[loser].ExpectedQueueRevision = acks[winner].Seq
	edited, err := d.UpdateQueue(ctx, mutations[loser], "")
	require.NoError(t, err)
	interrupt := "interrupt"
	dispatch := methods.ConversationUpdateQueue{ConversationCommand: actionCmd(), ItemID: itemID, Action: "dispatch", DispatchPolicy: &interrupt, ExpectedQueueRevision: edited.Seq}
	_, err = d.UpdateQueue(ctx, &dispatch, "")
	require.NoError(t, err)
	a.finishPrompt <- nil
	next := receiveAction(t, a.prompts)
	require.Equal(t, "edited", next.Prompt[0].Text.Text)
	old := actionID + "/" + start.CommandID
	_, err = d.CancelTurn(ctx, &methods.ConversationCancelTurn{ConversationCommand: actionCmd(), TurnID: old, QueuePolicy: "drop"})
	require.ErrorContains(t, err, "no longer running")
	steer := actionSend("steer", "stale")
	steer.TurnID = &old
	_, err = d.SendBlocks(ctx, steer, "")
	require.ErrorContains(t, err, "no longer running")
	_, err = d.CancelTurn(ctx, &methods.ConversationCancelTurn{ConversationCommand: actionCmd(), TurnID: actionID + "/" + second.CommandID, QueuePolicy: "drop"})
	require.NoError(t, err)
	a.finishPrompt <- nil
	d.s.WaitOwnedTurns()
	assert.Empty(t, a.prompts)
	assert.Empty(t, a.steerEntered)
	rows := actionEvents(t, d, acks[0].Seq)
	assert.Contains(t, kinds(rows), "turnEnded")
}

func TestOwnedTurnSteerOutcomes(t *testing.T) {
	for _, out := range []methods.ACPSteerOutcome{"injected", "failed", "promptRequired", "startedNewTurn", "futureOutcome"} {
		t.Run(string(out), func(t *testing.T) {
			ctx := t.Context()
			d, a := actionFixture(t)
			start := actionSend("start", "one")
			_, err := d.SendBlocks(ctx, start, "")
			require.NoError(t, err)
			receiveAction(t, a.prompts)
			queue := actionSend("queue", "later")
			ack, err := d.SendBlocks(ctx, queue, "")
			require.NoError(t, err)
			turn := actionID + "/" + start.CommandID
			steer := actionSend("steer", "two")
			steer.TurnID = &turn
			reply := make(chan error, 1)
			go func() { _, err := d.SendBlocks(ctx, steer, ""); reply <- err }()
			got := receiveAction(t, a.steerEntered)
			assert.Equal(t, turn, got.Meta["camber/expectedTurnId"])
			require.Empty(t, actionEvents(t, d, ack.Seq))
			a.finishPrompt <- nil
			a.steerReply <- out
			err = receiveAction(t, reply)
			if out == "futureOutcome" {
				require.ErrorContains(t, err, string(out))
				_, duplicate := d.SendBlocks(ctx, steer, "")
				require.ErrorContains(t, duplicate, string(out))
				return
			}
			if out == "failed" {
				require.ErrorContains(t, err, "could not apply")
			} else {
				require.NoError(t, err)
			}
			if out == "startedNewTurn" {
				require.Empty(t, a.prompts)
				_, err = d.SendBlocks(ctx, actionSend("start", "collision"), "")
				require.Error(t, err)
			} else {
				if out == "promptRequired" {
					fallback := receiveAction(t, a.prompts)
					assert.Equal(t, "two", fallback.Prompt[0].Text.Text)
					assert.Equal(t, true, fallback.Meta[methods.ACPSteerFallbackMetaKey])
					a.finishPrompt <- nil
				}
				next := receiveAction(t, a.prompts)
				assert.Equal(t, "later", next.Prompt[0].Text.Text)
				a.finishPrompt <- nil
				d.s.WaitOwnedTurns()
			}
			messages, frames := 0, 0
			for _, row := range actionEvents(t, d, ack.Seq) {
				switch row.Kind {
				case "userMessage":
					var m methods.ConversationUserMessageV2
					require.NoError(t, json.Unmarshal(row.Data, &m))
					if m.CommandID == steer.CommandID {
						messages++
					}
				case "acp":
					frames++
					assert.Equal(t, 1, messages)
				}
			}
			assert.Equal(t, 1, messages)
			assert.Equal(t, 1, frames)
			_, dupErr := d.SendBlocks(ctx, steer, "")
			assert.Equal(t, out != "failed", dupErr == nil)
		})
	}
}

func TestOwnedTurnRetry(t *testing.T) {
	ctx := t.Context()
	d, a := actionFixture(t)
	agents := newFakeAgentStore()
	agents.state.AgentServers["fixture-agent"] = agents.state.AgentServers["custom-a"]
	d.s.SetTools(Tools{AgentServers: agents.tools(d.s)})
	start := actionSend("start", "try")
	a.options = testOptions
	start.DraftConfig = &methods.ConversationDraftConfig{Selections: map[string]methods.ConversationConfigValue{"model": methods.ConversationConfigValue(`"large"`)}}
	_, err := d.SendBlocks(ctx, start, "")
	require.NoError(t, err)
	receiveAction(t, a.prompts)
	a.finishPrompt <- errors.New("agent failed")
	d.s.WaitOwnedTurns()
	turn := actionID + "/" + start.CommandID
	retry := methods.ConversationRetry{ConversationCommand: actionCmd(), FailedTurnID: &turn, Intent: "resend"}
	ack, err := d.Retry(ctx, &retry, "")
	require.NoError(t, err)
	dup, err := d.Retry(ctx, &retry, "")
	require.NoError(t, err)
	assert.Equal(t, ack, dup)
	msg := receiveAction(t, a.prompts)
	assert.Equal(t, "try", msg.Prompt[0].Text.Text)
	a.finishPrompt <- nil
	d.s.WaitOwnedTurns()
	rows := actionEvents(t, d, ack.Seq-1)
	require.NotEmpty(t, rows)
	var event methods.ConversationUserMessageV2
	require.NoError(t, json.Unmarshal(rows[0].Data, &event))
	assert.Equal(t, start.CommandID, event.MessageID)
	assert.Equal(t, &turn, event.RetryOf)
}

func TestOwnedTurnDraftRetry(t *testing.T) {
	ctx := t.Context()
	d, a := actionFixture(t)
	agents := newFakeAgentStore()
	agents.state.AgentServers["fixture-agent"] = agents.state.AgentServers["custom-a"]
	d.s.SetTools(Tools{AgentServers: agents.tools(d.s)})
	cwd := "/fixture"
	server := "fixture-agent"
	p := methods.ConversationOpen{Intent: "draft", ConversationID: "draft-4a", AgentServer: &server, Cwd: &cwd}
	_, err := d.Open(ctx, p, "")
	require.NoError(t, err)
	send := actionSend("start", "draft attempt")
	send.ConversationID = p.ConversationID
	sandbox := "isolated"
	send.SandboxDefinitionID = &sandbox
	a.newErr = errors.New("creation failed")
	_, err = d.SendBlocks(ctx, send, "")
	require.Error(t, err)
	_, err = d.Open(ctx, p, "")
	require.NoError(t, err)
	a.newErr = nil
	_, err = d.SendBlocks(ctx, send, "")
	require.Error(t, err)
	require.Empty(t, a.prompts)
	retry := methods.ConversationRetry{ConversationCommand: actionCmd(), Intent: "restore", DraftAttemptID: &send.CommandID}
	retry.ConversationID = p.ConversationID
	// If setup fails a second time the user still sees the same draft.
	a.newErr = errors.New("still unavailable")
	_, err = d.Retry(ctx, &retry, "")
	require.Error(t, err)
	a.newErr = nil
	retry.CommandID = actionCmd().CommandID
	_, err = d.Retry(ctx, &retry, "")
	require.NoError(t, err)
	got := receiveAction(t, a.prompts)
	assert.Equal(t, send.Text, got.Prompt[0].Text.Text)
	a.finishPrompt <- nil
	d.s.WaitOwnedTurns()
	_, err = d.Open(ctx, p, "")
	require.NoError(t, err)
}

func TestMergedPreviewRetryUsesOriginalProcessKey(t *testing.T) {
	d, _ := actionFixture(t)
	agents := newFakeAgentStore()
	agents.state.AgentServers["codex-acp"] = methods.ACPAgentServerConfig{Type: "native", Command: "codex", NativePreviewAlias: true, DefaultConfigOptions: map[string]string{"model": "custom"}}
	d.s.SetTools(Tools{AgentServers: agents.tools(d.s)})
	require.NoError(t, d.restartForRetry(t.Context(), "codex-native"))
	defaults, err := d.agentDefaults(t.Context(), "codex-native")
	require.NoError(t, err)
	assert.Equal(t, "custom", defaults["model"])
	require.ErrorContains(t, d.restartForRetry(t.Context(), "claude-native"), "not configured")
}

func TestNativePromptRecoveryCodes(t *testing.T) {
	assert.True(t, staleOwnedSession(&jsonrpc2.WireError{Code: acp.NativeSessionUnavailable, Message: "pre-dispatch"}))
	failure := &jsonrpc2.WireError{Code: acp.NativePromptFailed, Message: "session not found after execution"}
	assert.False(t, staleOwnedSession(failure))
	assert.False(t, unresumableOwnedSession(failure))
}

func TestOwnedTurnStaleSessionRestore(t *testing.T) {
	ctx := t.Context()
	d, a := actionFixture(t)
	p := actionSend("start", "same message")
	ack, err := d.SendBlocks(ctx, p, "")
	require.NoError(t, err)
	original := receiveAction(t, a.prompts)
	stale := &jsonrpc2.WireError{Code: -32603, Message: "Session not found"}
	a.finishPrompt <- stale
	retried := receiveAction(t, a.prompts)
	require.NotEqual(t, original.Meta["camber/turnId"], retried.Meta["camber/turnId"])
	require.Equal(t, original.Prompt, retried.Prompt)
	a.finishPrompt <- stale
	d.s.WaitOwnedTurns()
	rows := actionEvents(t, d, ack.Seq)
	require.NotContains(t, kinds(rows), "userMessage")
	require.NotContains(t, kinds(rows), "turnStarted")
	require.Equal(t, []bool{true}, a.loads)
	require.Contains(t, string(rows[len(rows)-1].Data), "failed")
}

func TestOwnedTurnUploadedContent(t *testing.T) {
	ctx := t.Context()
	d, a := actionFixture(t)
	require.NoError(t, d.s.nav.EnableOwnedProjections(ctx))
	_, err := d.Open(ctx, methods.ConversationOpen{Intent: "view", ConversationID: actionID}, "")
	require.NoError(t, err)
	identity := methods.ConversationUploadIdentity{ConversationID: actionID, UploadID: uuid.NewString()}
	data := strings.Repeat("YWFh", methods.ConversationInlinePageBytes/4+1)
	raw := []byte(`[{"type":"image","mimeType":"image/png","data":"` + data + `"}]`)
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	const owner = "desktop/primary"
	require.NoError(t, d.s.nav.BeginOwnedUpload(ctx, owner, methods.ConversationBeginUpload{ConversationUploadIdentity: identity, Size: int64(len(raw)), Digest: digest}))
	for i := 0; i < len(raw); i += methods.ConversationPayloadChunkBytes {
		require.NoError(t, d.s.nav.WriteOwnedUpload(ctx, owner, methods.ConversationWriteUpload{ConversationUploadIdentity: identity, Offset: int64(i), Bytes: raw[i:min(i+methods.ConversationPayloadChunkBytes, len(raw))]}))
	}
	finish, err := d.s.nav.FinishOwnedUpload(ctx, owner, methods.ConversationFinishUpload{ConversationUploadIdentity: identity, Digest: digest})
	require.NoError(t, err)
	p := actionSend("start", "")
	p.Content = []methods.ConversationContentBlock{}
	p.UploadHandle = &finish.Handle
	_, err = d.SendBlocks(WithOwnedUploadOwner(ctx, "other"), p, "")
	require.Error(t, err)
	require.Empty(t, a.prompts)
	ack, err := d.SendBlocks(WithOwnedUploadOwner(ctx, owner), p, "")
	require.NoError(t, err)
	sent := receiveAction(t, a.prompts)
	require.Len(t, sent.Prompt, 1)
	require.NotNil(t, sent.Prompt[0].Image)
	require.Equal(t, data, sent.Prompt[0].Image.Data)
	a.finishPrompt <- nil
	d.s.WaitOwnedTurns()
	again, err := d.SendBlocks(WithOwnedUploadOwner(ctx, owner), p, "")
	require.NoError(t, err)
	assert.Equal(t, ack, again)
	assert.Empty(t, a.prompts)
}

func TestOwnedTurnDispatchQueuedSteer(t *testing.T) {
	ctx := t.Context()
	d, a := actionFixture(t)
	start := actionSend("start", "prompt")
	_, err := d.SendBlocks(ctx, start, "")
	require.NoError(t, err)
	receiveAction(t, a.prompts)
	first := actionSend("queue", "drop")
	_, err = d.SendBlocks(ctx, first, "")
	require.NoError(t, err)
	second := actionSend("queue", "steer")
	ack, err := d.SendBlocks(ctx, second, "")
	require.NoError(t, err)
	removed, err := d.UpdateQueue(ctx, &methods.ConversationUpdateQueue{ConversationCommand: actionCmd(), ItemID: first.CommandID, Action: "remove", ExpectedQueueRevision: ack.Seq}, "")
	require.NoError(t, err)
	policy := "steer"
	p := methods.ConversationUpdateQueue{ConversationCommand: actionCmd(), ItemID: second.CommandID, Action: "dispatch", DispatchPolicy: &policy, ExpectedQueueRevision: removed.Seq}
	done := make(chan error, 1)
	go func() { _, err := d.UpdateQueue(ctx, &p, ""); done <- err }()
	got := receiveAction(t, a.steerEntered)
	require.Equal(t, second.Text, got.Prompt[0].Text.Text)
	// A provider can request an approval while its extension reply is pending.
	guard, err := d.s.lockOwnedCommand(ctx, actionID, "respond")
	require.NoError(t, err)
	guard()
	a.finishPrompt <- nil
	a.steerReply <- methods.ACPSteerOutcomeInjected
	require.NoError(t, receiveAction(t, done))
	d.s.WaitOwnedTurns()
	assert.Empty(t, a.prompts)
	_, err = d.UpdateQueue(ctx, &p, "")
	require.NoError(t, err)
}

func TestOwnedTurnEmptyRebind(t *testing.T) {
	for _, empty := range []bool{true, false} {
		t.Run(fmt.Sprintf("empty=%t", empty), func(t *testing.T) {
			ctx := t.Context()
			d, a := actionFixture(t)
			a.emptyLoad = empty
			p := actionSend("start", "retained prompt")
			p.ConversationID = "legacy-native"
			_, err := d.SendBlocks(ctx, p, "")
			require.NoError(t, err)
			first := receiveAction(t, a.prompts)
			a.finishPrompt <- &jsonrpc2.WireError{Code: -32603, Message: "agent_session_pkey"}
			if empty {
				sent := receiveAction(t, a.prompts)
				assert.NotEqual(t, first.SessionId, sent.SessionId)
				a.finishPrompt <- nil
			}
			d.s.WaitOwnedTurns()
			binding, _, err := d.s.nav.OwnedImportBinding(ctx, p.ConversationID)
			require.NoError(t, err)
			require.NotNil(t, binding)
			assert.Equal(t, empty, binding.SessionID != string(first.SessionId))
			_, rows, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, 0, 128)
			require.NoError(t, err)
			messages := 0
			for _, row := range rows {
				if row.Kind == "userMessage" {
					messages++
				}
			}
			assert.Equal(t, 1, messages)
		})
	}
}

func (a *actionAgent) OwnedLoadSession(ctx context.Context, p acpproxy.OwnedLoadParams, g *glsp.Context) (*acpproxy.OwnedLoadResult, error) {
	if !a.emptyLoad || p.Restore {
		return a.openTestAgent.OwnedLoadSession(ctx, p, g)
	}
	if err := p.Begin(p.Cwd); err != nil {
		return nil, err
	}
	res := &acpproxy.OwnedLoadResult{Cwd: p.Cwd}
	return res, p.Publish(*res)
}

// The legacy desktop moves a conversation up the sidebar when a UI surface
// starts a turn. A control CLI prompt, including its queued successor, leaves
// the row where it was (6K-attention phase 7).
func TestOwnedTurnRecencyByOrigin(t *testing.T) {
	for _, origin := range []string{methods.PrimaryClientOrigin, "remote:phone/test", "control"} {
		t.Run(origin, func(t *testing.T) {
			ctx := methods.WithClientOrigin(t.Context(), origin)
			d, a := actionFixture(t)
			require.NoError(t, d.s.nav.EnableOwnedProjections(ctx))
			d.s.nav.SetOwnedProjectionHooks(acpnav.OwnedProjectionHooks{CompletionViewed: d.OwnedCompletionViewed, SessionCommands: ProjectOwnedSessionCommands, CommandsCommitted: func(string) {}})
			updated := func() string {
				state, err := d.s.nav.List(ctx, &methods.ACPNavListParams{}, nil)
				require.NoError(t, err)
				for _, c := range state.Conversations {
					if c.ID == actionID {
						return c.UpdatedAt
					}
				}
				require.FailNow(t, "missing conversation")
				return ""
			}
			before := updated()
			_, err := d.SendBlocks(ctx, actionSend("start", "first"), "")
			require.NoError(t, err)
			receiveAction(t, a.prompts)
			_, err = d.SendBlocks(ctx, actionSend("queue", "next"), "")
			require.NoError(t, err)
			a.finishPrompt <- nil
			receiveAction(t, a.prompts)
			if origin == "control" {
				assert.Equal(t, before, updated())
			} else {
				assert.NotEqual(t, before, updated())
			}
			a.finishPrompt <- nil
			d.s.WaitOwnedTurns()
		})
	}
}

func TestOwnedSendTitleResetConflict(t *testing.T) {
	d, a := actionFixture(t)
	start := actionSend("start", "title")
	_, err := d.SendBlocks(t.Context(), start, "")
	require.NoError(t, err)
	receiveAction(t, a.prompts)
	start.DraftTitleReset = &methods.ConversationDraftTitleReset{SessionID: "session", ExpectedTitle: "old"}
	_, err = d.SendBlocks(t.Context(), start, "")
	require.ErrorContains(t, err, "different parameters")
	a.finishPrompt <- nil
}

func TestOwnedRetryRetainsHandoffContext(t *testing.T) {
	ctx := t.Context()
	d, a := actionFixture(t)
	agents := newFakeAgentStore()
	agents.state.AgentServers["fixture-agent"] = agents.state.AgentServers["custom-a"]
	d.s.SetTools(Tools{AgentServers: agents.tools(d.s)})
	id := "legacy-native"
	opened, err := d.Open(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
	require.NoError(t, err)
	head, _, err := d.s.nav.OwnedHeadPage(ctx, id, 0, 1)
	require.NoError(t, err)
	target := "custom-a"
	stage := methods.ConversationStageHandoff{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, ExpectedLeg: opened.Binding.LegID, SourceHeadSeq: head, TargetAgentServer: target, Snapshot: &methods.ConversationHandoffSnapshot{ConversationMaterializedHistory: methods.ConversationMaterializedHistory{SchemaVersion: 1, Events: []json.RawMessage{}, Turns: []json.RawMessage{}}, Context: &methods.ConversationContentBlock{RawMessage: json.RawMessage(`{"type":"text","text":"frozen history"}`)}}}
	_, err = d.StageHandoff(ctx, stage)
	require.NoError(t, err)
	start := actionSend("start", "public")
	start.ConversationID = id
	_, err = d.SendBlocks(ctx, start, "")
	require.NoError(t, err)
	first := receiveAction(t, a.prompts)
	require.Len(t, first.Prompt, 2)
	require.Equal(t, "frozen history", first.Prompt[1].Text.Text)
	var pending *firstPromptContext
	require.NoError(t, d.s.nav.ReadControlState(ctx, "ownedFirstPrompt/"+id, &pending))
	require.Nil(t, pending)
	a.finishPrompt <- errors.New("refused")
	d.s.WaitOwnedTurns()
	failed := id + "/" + start.CommandID
	_, err = d.Retry(ctx, &methods.ConversationRetry{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, FailedTurnID: &failed, Intent: "resend"}, "")
	require.NoError(t, err)
	next := receiveAction(t, a.prompts)
	assert.Equal(t, first.Prompt, next.Prompt)
	a.finishPrompt <- nil
	d.s.WaitOwnedTurns()
}
