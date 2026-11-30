package handler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestConversationMethodRegistration(t *testing.T) {
	h := &CamberHandler{
		extensionHandlers: make(map[string]MethodHandler),
		concurrentMethods: make(map[string]struct{}),
		noDeadlineMethods: make(map[string]struct{}),
	}
	setupConversation(h)
	spec := h.OpenAPI().OpenAPI()
	for _, method := range []string{methods.ConversationListMethod, methods.ConversationSubscribeMethod, methods.ConversationUnsubscribeMethod, methods.ConversationSendMethod, methods.ConversationCancelMethod, methods.ConversationRespondMethod} {
		t.Run(method, func(t *testing.T) {
			assert.Contains(t, spec.Paths, "/"+method)
			fn := h.extensionHandlers[method]
			require.NotNil(t, fn)
			_, err := fn(t.Context(), &glsp.Context{Params: []byte("{}")})
			var wire *jsonrpc2.WireError
			require.ErrorAs(t, err, &wire)
			assert.EqualValues(t, -32601, wire.Code)
		})
	}
	assert.Contains(t, spec.Paths, "/"+methods.ConversationDidAppendMethod)
}

// Raw ACP session methods used to bypass the generated schema, so check the
// dispatch table as well as the published paths.
func TestConversationRPCSurface(t *testing.T) {
	h := New()
	spec := h.OpenAPI().OpenAPI()
	for _, name := range []string{"ACPCompactionNotification", "ACPElicitationParams", "ACPElicitationOutput"} {
		assert.Contains(t, spec.Components.Schemas.Map(), name)
	}
	for _, method := range []string{methods.ACPNewSessionMethod, methods.ACPLoadSessionMethod, methods.ACPPromptMethod, methods.ACPCancelMethod, methods.ACPSteerMethod, methods.ACPSetModeMethod, methods.ACPSetConfigOptionMethod, "camber/remote/resume", methods.ACPApprovalsDidChangeMethod} {
		assert.NotContains(t, h.extensionHandlers, method)
		assert.NotContains(t, spec.Paths, "/"+method)
	}
	for _, method := range []string{methods.ConversationOpenMethod, methods.ConversationSendBlocksMethod, methods.ConversationSendMethod, methods.ConversationRespondMethod, methods.ACPNavListMethod, methods.ACPNavRemoveWorktreeMethod, methods.ACPNavCreateChatMethod, methods.ControlDispatchMethod} {
		assert.Contains(t, spec.Paths, "/"+method)
	}
}

func TestConversationSubscribeBacklogThenLive(t *testing.T) {
	ctx := t.Context()
	store, err := acpnav.Open(ctx, filepath.Join(t.TempDir(), "owned.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	nav := acpnav.NewServer()
	nav.SetStore(store)
	require.NoError(t, nav.EnableOwnedSchema(ctx))
	require.NoError(t, store.UpsertConversation(ctx, methods.ACPNavConversation{ID: "demo", WorkspacePath: "/repo", AgentServer: "agent"}))
	appendEvent := func(tx *acpnav.OwnedTx) error {
		_, err := tx.Append(methods.ConversationKindTurnStarted, methods.ConversationTurnStarted{TurnID: "t"})
		return err
	}
	require.NoError(t, nav.EnrollOwned(ctx, "demo", func(tx *acpnav.OwnedTx) error {
		for range methods.ConversationPageSize + 1 {
			if err := appendEvent(tx); err != nil {
				return err
			}
		}
		return nil
	}))
	streams := &stagedTestStream{}
	h := &CamberHandler{acpNavHandler: nav, serveOptions: &ServeOptions{Streams: streams}}
	args := &methods.ConversationSubscribe{ConversationID: "demo", SubscriptionID: "cdbf1495-7216-44d1-be53-a8fe58596da6"}
	request := &glsp.Context{}
	result, err := h.conversationSubscribe(methods.WithClientOrigin(ctx, "client"), args, request)
	require.NoError(t, err)
	require.Len(t, result.Events, 128)
	assert.EqualValues(t, 128, result.Events[127].Seq)
	assert.EqualValues(t, 129, result.HeadSeq)
	assert.Equal(t, []string{"client", request.RequestID.String(), args.SubscriptionID}, streams.key)
	require.NotNil(t, streams.worker)
	streamCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	deliveries := make(chan methods.ConversationDelivery, 2)
	done := make(chan error, 1)
	go func() {
		done <- streams.worker(streamCtx, func(method string, params any) error {
			assert.Equal(t, methods.ConversationDidAppendMethod, method)
			select {
			case deliveries <- params.(methods.ConversationDelivery):
				return nil
			case <-streamCtx.Done():
				return streamCtx.Err()
			}
		})
	}()
	for _, seq := range []int64{129, 130} {
		select {
		case d := <-deliveries:
			assert.Equal(t, args.SubscriptionID, d.SubscriptionID)
			assert.Equal(t, seq, d.Event.Seq)
		case <-streamCtx.Done():
			t.Fatal("timed out waiting for event")
		}
		if seq == 129 {
			require.NoError(t, nav.OwnedWrite(ctx, "demo", appendEvent))
		}
	}
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	args.AfterSeq = 131
	_, err = h.conversationSubscribe(ctx, args, request)
	var wire *jsonrpc2.WireError
	require.ErrorAs(t, err, &wire)
	assert.EqualValues(t, -32040, wire.Code)
	require.NotNil(t, wire.Data)
	assert.JSONEq(t, `{"reason":"CURSOR_AHEAD"}`, string(*wire.Data))
}

type stagedTestStream struct {
	key    []string
	worker func(context.Context, func(string, any) error) error
}

func (s *stagedTestStream) Stage(origin, requestID, subscriptionID string, worker func(context.Context, func(string, any) error) error) error {
	s.key = []string{origin, requestID, subscriptionID}
	s.worker = worker
	return nil
}
func (*stagedTestStream) Stop(string, string) {}
