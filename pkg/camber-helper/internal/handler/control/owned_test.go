package control

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const finalFrame = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"session","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"final"},"future":{"nested":true}}}}`

// Re-arm the existing fake's channels for each sequential prompt and pass
// the last notification through the same callback installed on the proxy.
type ownedTestAgent struct {
	*fakeAgent
	prompts chan string
	release chan struct{}
	capture func(string, string, json.RawMessage) error
}

func (a *ownedTestAgent) SetOwnedCapture(f func(string, string, json.RawMessage) error) {
	a.capture = f
}

func (a *ownedTestAgent) Prompt(ctx context.Context, p *methods.ACPPromptParams, g *glsp.Context) (*methods.ACPPromptOutput, error) {
	a.started = make(chan struct{})
	a.finish = a.release
	a.prompts <- p.Prompt[0].Text.Text
	result, err := a.fakeAgent.Prompt(ctx, p, g)
	if err == nil {
		err = a.capture(p.AgentServer, string(p.SessionId), json.RawMessage(finalFrame))
	}
	return result, err
}

func TestOwnedSendDuplicateAndFIFO(t *testing.T) {
	s, f := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a := &ownedTestAgent{fakeAgent: f, prompts: make(chan string, 8), release: make(chan struct{}, 8)}
	s.agent = a
	require.NoError(t, s.nav.EnableOwnedSchema(ctx))
	s.SetupOwned(ctx)
	dir := t.TempDir()
	require.NoError(t, s.SeedOwned(ctx, "demo", "test", dir))
	require.NoError(t, s.SeedOwned(ctx, "demo", "test", dir))
	first := methods.ConversationSend{ConversationCommand: methods.ConversationCommand{ConversationID: "demo", CommandID: "12345678-0000-4000-8000-000000000001"}, Dispatch: "start", Text: "one"}
	type reply struct {
		ack methods.ConversationAck
		err error
	}
	replies := make(chan reply, 8)
	for range cap(replies) {
		go func() { ack, err := s.OwnedSend(ctx, &first); replies <- reply{ack, err} }()
	}
	for range cap(replies) {
		r := <-replies
		require.NoError(t, r.err)
		assert.Equal(t, methods.ConversationAck{CommandID: first.CommandID, Seq: 2}, r.ack)
	}
	nextPrompt := func(want string) {
		t.Helper()
		select {
		case got := <-a.prompts:
			require.Equal(t, want, got)
		case <-ctx.Done():
			require.FailNow(t, "missing prompt", want)
		}
	}
	nextPrompt("one")
	second := first
	second.CommandID = "12345678-0000-4000-8000-000000000002"
	second.Dispatch = "queue"
	second.Text = "two"
	third := second
	third.CommandID = "12345678-0000-4000-8000-000000000003"
	third.Text = "three"
	for i, cmd := range []methods.ConversationSend{second, third} {
		ack, err := s.OwnedSend(ctx, &cmd)
		require.NoError(t, err)
		assert.Equal(t, int64(i+3), ack.Seq)
	}
	stop := methods.ConversationCancel{ConversationCommand: methods.ConversationCommand{ConversationID: "demo", CommandID: "12345678-0000-4000-8000-000000000004"}, TurnID: "demo/" + first.CommandID}
	ack, err := s.OwnedCancel(ctx, &stop)
	require.NoError(t, err)
	assert.Equal(t, int64(5), ack.Seq)
	a.release <- struct{}{}
	nextPrompt("two")
	a.release <- struct{}{}
	nextPrompt("three")
	a.release <- struct{}{}
	var events []methods.ConversationEvent
	require.Eventually(t, func() bool {
		var err error
		_, events, err = s.nav.OwnedHeadPage(ctx, "demo", 0, 128)
		return err == nil && len(events) == 17
	}, 3*time.Second, 10*time.Millisecond)
	var kinds []string
	for _, e := range events {
		kinds = append(kinds, e.Kind)
		if e.Kind == "acp" {
			assert.JSONEq(t, finalFrame, string(e.Data))
		}
	}
	assert.Equal(t, []string{"turnStarted", "userMessage", "queueChanged", "queueChanged", "cancelRequested", "acp", "turnEnded", "queueChanged", "turnStarted", "userMessage", "acp", "turnEnded", "queueChanged", "turnStarted", "userMessage", "acp", "turnEnded"}, kinds)
	ack, err = s.OwnedSend(ctx, &second)
	require.NoError(t, err)
	assert.Equal(t, int64(3), ack.Seq)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, []string{"new", "prompt", "cancel", "prompt", "prompt"}, f.calls)
}

func TestOwnedRecover(t *testing.T) {
	s, f := fixture(t)
	ctx := context.Background()
	require.NoError(t, s.nav.EnableOwnedSchema(ctx))
	s.SetupOwned(ctx)
	require.NoError(t, s.SeedOwned(ctx, "demo", "test", t.TempDir()))
	require.NoError(t, s.nav.OwnedWrite(ctx, "demo", func(tx *acpnav.OwnedTx) error {
		if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: "demo/old"}); err != nil {
			return err
		}
		if _, err := tx.Append("approvalRequested", methods.ConversationApprovalRequested{}); err != nil {
			return err
		}
		if _, err := tx.Append("queueChanged", methods.ConversationQueueChanged{CommandID: "queued", Text: "later", Action: "added"}); err != nil {
			return err
		}
		return tx.PutReceipt("cancel", "hash", "pending", nil)
	}))
	for range 2 {
		require.NoError(t, s.RecoverOwned(ctx))
	}
	_, events, err := s.nav.OwnedHeadPage(ctx, "demo", 3, 128)
	require.NoError(t, err)
	require.Len(t, events, 3)
	assert.JSONEq(t, `{"requestSeq":2,"reason":"abandoned"}`, string(events[0].Data))
	assert.JSONEq(t, `{"turnId":"demo/old","status":"interrupted"}`, string(events[1].Data))
	assert.JSONEq(t, `{"commandId":"queued","text":"later","action":"dropped"}`, string(events[2].Data))
	require.NoError(t, s.nav.OwnedWrite(ctx, "demo", func(tx *acpnav.OwnedTx) error {
		_, state, result, err := tx.Receipt("cancel")
		assert.Equal(t, "error", state)
		assert.Contains(t, string(result), "DELIVERY_UNKNOWN")
		return err
	}))
	assert.Equal(t, []string{"new"}, f.calls)
}

// permissionAgent can finish its prompt while a separate ACP permission
// request is still waiting, as well as settle normally after an answer.
type permissionWaitAgent struct {
	*fakeAgent
	store  *approvals.Store
	result chan acpsdk.RequestPermissionResponse
}

func (a *permissionWaitAgent) ApprovalStore() *approvals.Store { return a.store }

func (a *permissionWaitAgent) Prompt(ctx context.Context, p *methods.ACPPromptParams, _ *glsp.Context) (*methods.ACPPromptOutput, error) {
	done := make(chan error, 1)
	go func() {
		result, err := a.store.RequestPermission(ctx, p.AgentServer, acpsdk.RequestPermissionRequest{
			SessionId: p.SessionId,
			ToolCall:  acpsdk.ToolCallUpdate{ToolCallId: "read"},
			Options:   []acpsdk.PermissionOption{{OptionId: "once", Name: "Allow once", Kind: "allow_once"}},
		})
		a.result <- result
		done <- err
	}()
	select {
	case err := <-done:
		return &methods.ACPPromptOutput{StopReason: acpsdk.StopReasonEndTurn}, err
	case <-a.finish:
		return &methods.ACPPromptOutput{StopReason: acpsdk.StopReasonEndTurn}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestOwnedPermission(t *testing.T) {
	for _, action := range []string{"answer", "cancel", "finish"} {
		t.Run(action, func(t *testing.T) {
			s, f := fixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			a := &permissionWaitAgent{fakeAgent: f, store: approvals.NewStore(), result: make(chan acpsdk.RequestPermissionResponse, 1)}
			s.agent = a
			require.NoError(t, s.nav.EnableOwnedSchema(ctx))
			s.SetupOwned(ctx)
			require.NoError(t, s.SeedOwned(ctx, "demo", "test", t.TempDir()))
			command := func() methods.ConversationCommand {
				return methods.ConversationCommand{ConversationID: "demo", CommandID: uuid.NewString()}
			}
			send := methods.ConversationSend{ConversationCommand: command(), Text: "read a file", Dispatch: "start"}
			ack, err := s.OwnedSend(ctx, &send)
			require.NoError(t, err)
			var events []methods.ConversationEvent
			require.Eventually(t, func() bool {
				_, events, err = s.nav.OwnedHeadPage(ctx, "demo", ack.Seq, 8)
				return err == nil && len(events) == 1
			}, time.Second, time.Millisecond*5)
			request := events[0]
			require.Equal(t, "approvalRequested", request.Kind)
			var card methods.ConversationApprovalRequested
			require.NoError(t, json.Unmarshal(request.Data, &card))
			assert.Equal(t, "read", card.Approval.ID)
			require.NotNil(t, card.Approval.Permission)
			assert.Contains(t, string(card.Approval.Permission.Options), "Allow once")
			response := methods.ConversationRespond{ConversationCommand: command(), RequestSeq: request.Seq, Answer: methods.ACPApprovalsRespondParams{
				AgentServer: card.Approval.AgentServer, SessionID: card.Approval.SessionID, Kind: card.Approval.Kind, ID: card.Approval.ID, OptionID: "once",
			}}
			reason := "abandoned"
			switch action {
			case "answer":
				invalid := response
				invalid.CommandID = uuid.NewString()
				invalid.Answer.OptionID = "other"
				_, err := s.OwnedRespond(ctx, &invalid)
				var rpc *jsonrpc2.WireError
				require.ErrorAs(t, err, &rpc)
				assert.EqualValues(t, -32602, rpc.Code)
				stale := response
				stale.CommandID = uuid.NewString()
				stale.RequestSeq++
				_, err = s.OwnedRespond(ctx, &stale)
				require.ErrorAs(t, err, &rpc)
				require.NotNil(t, rpc.Data)
				assert.JSONEq(t, `{"reason":"ALREADY_RESOLVED"}`, string(*rpc.Data))

				reason = "answered"
				accepted, err := s.OwnedRespond(ctx, &response)
				require.NoError(t, err)
				assert.Equal(t, request.Seq+1, accepted.Seq)
				again, err := s.OwnedRespond(ctx, &response)
				require.NoError(t, err)
				assert.Equal(t, accepted, again)
			case "cancel":
				_, err := s.OwnedCancel(ctx, &methods.ConversationCancel{ConversationCommand: command(), TurnID: "demo/" + send.CommandID})
				require.NoError(t, err)
			case "finish":
				close(f.finish)
			}
			select {
			case result := <-a.result:
				if action == "answer" {
					require.NotNil(t, result.Outcome.Selected)
					assert.EqualValues(t, "once", result.Outcome.Selected.OptionId)
				} else {
					assert.NotNil(t, result.Outcome.Cancelled)
				}
			case <-ctx.Done():
				t.Fatal("permission waiter did not settle")
			}
			require.Eventually(t, func() bool {
				_, events, err = s.nav.OwnedHeadPage(ctx, "demo", request.Seq, 8)
				return err == nil && len(events) > 0 && events[len(events)-1].Kind == "turnEnded"
			}, time.Second, 5*time.Millisecond)
			var resolutions []methods.ConversationApprovalResolved
			for _, event := range events {
				if event.Kind == "approvalResolved" {
					var resolved methods.ConversationApprovalResolved
					require.NoError(t, json.Unmarshal(event.Data, &resolved))
					resolutions = append(resolutions, resolved)
				}
			}
			assert.Equal(t, []methods.ConversationApprovalResolved{{RequestSeq: request.Seq, Reason: reason}}, resolutions)
			response.CommandID = uuid.NewString()
			_, err = s.OwnedRespond(ctx, &response)
			var rpc *jsonrpc2.WireError
			require.ErrorAs(t, err, &rpc)
			require.NotNil(t, rpc.Data)
			assert.JSONEq(t, `{"reason":"ALREADY_RESOLVED"}`, string(*rpc.Data))
		})
	}
}
