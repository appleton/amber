package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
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

func TestOverviewIncludesVisibleRowsAtReportedRevision(t *testing.T) {
	ctx := t.Context()
	store, err := acpnav.OpenOwned(ctx, filepath.Join(t.TempDir(), "profile", "owned.db"))
	require.NoError(t, err)
	nav := acpnav.NewServer()
	nav.SetStore(store)
	t.Cleanup(func() { require.NoError(t, nav.Close()) })
	require.NoError(t, nav.EnableOwnedProjections(ctx))
	h := &CamberHandler{acpNavHandler: nav, config: &Config{}}
	require.NoError(t, store.UpsertConversation(ctx, methods.ACPNavConversation{ID: "hidden", AgentServer: methods.LocalAgentServerName, WorkspacePath: "/repo"}))
	visible := 0
	nav.SetStateFilter(func(state methods.ACPNavState) methods.ACPNavState {
		// Commit a visible row immediately after each separate navigation list.
		visible++
		require.NoError(t, store.UpsertConversation(ctx, methods.ACPNavConversation{ID: fmt.Sprint("chat-", visible), AgentServer: "fixture", WorkspacePath: "/repo"}))
		return h.acpNavStateForHost(state)
	})
	_, err = nav.List(ctx, nil, nil)
	require.NoError(t, err)
	_, result, err := h.handleDesktopConversation(ctx, &desktopConversations{}, &glsp.Context{Method: methods.ConversationOverviewMethod, Params: []byte("{}")}, "remote:test")
	require.NoError(t, err)
	page := result.(methods.ConversationOverviewResult)
	revision, err := nav.OwnedOverviewRevision(ctx)
	require.NoError(t, err)
	require.Equal(t, revision, page.Revision)
	require.Len(t, page.Summaries, visible)
	for _, row := range page.Summaries {
		assert.Equal(t, "fixture", row.AgentServer)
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

// A request in flight fences the subscription cursor. Replacing the endpoint
// before its ack must replay from the previous batch, including live appends.
func TestConversationBatchReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store, err := acpnav.OpenOwned(ctx, filepath.Join(t.TempDir(), "profile", "nav.db"))
	require.NoError(t, err)
	nav := acpnav.NewServer()
	nav.SetStore(store)
	t.Cleanup(func() { require.NoError(t, nav.Close()) })
	appendRows := func(count int, payload string) func(*acpnav.OwnedTx) error {
		return func(tx *acpnav.OwnedTx) error {
			for range count {
				if _, err := tx.Append("turnStarted", methods.ConversationTurnStarted{TurnID: payload}); err != nil {
					return err
				}
			}
			return nil
		}
	}
	require.NoError(t, nav.CreateOwnedSeed(ctx, methods.ACPNavConversation{ID: "demo", AgentServer: "agent", SessionID: "s", WorkspacePath: "/repo"}, "leg", appendRows(256, "t")))
	require.NoError(t, nav.OwnedWrite(ctx, "demo", appendRows(10, strings.Repeat("z", 200<<10))))
	h := &CamberHandler{acpNavHandler: nav}
	h.desktopOwned.Store(&desktopConversations{})
	r := NewPrimaryConversationStreams(ctx)
	type delivery struct {
		batch methods.ConversationBatchV2
		ack   chan int64
	}
	deliveries := make(chan delivery, 4)
	subscribe := func(endpoint string, after int64) methods.ConversationSubscriptionV2 {
		_, _, _, err := r.Handle(&glsp.Context{Method: primaryPrefix + "attach", Params: primaryJSON(t, primaryEnvelope{Endpoint: endpoint}), Call: func(write context.Context, _ string, params, result any) error {
			batch := params.(map[string]any)["params"].(methods.ConversationBatchV2)
			d := delivery{batch: batch, ack: make(chan int64, 1)}
			select {
			case deliveries <- d:
			case <-write.Done():
				return write.Err()
			}
			select {
			case seq := <-d.ack:
				result.(*methods.ConversationBatchAck).AppliedSeq = seq
				return nil
			case <-write.Done():
				return write.Err()
			}
		}}, nil)
		require.NoError(t, err)
		p := methods.ConversationSubscribeV2{BatchDelivery: true, StoreID: primaryTestStore, ConversationSubscribe: methods.ConversationSubscribe{SubscriptionID: primaryTestSub, ConversationID: "demo", AfterSeq: after}}
		page, err := h.subscribeDesktop(ctx, p, r, "window/"+endpoint, "1")
		require.NoError(t, err)
		require.NoError(t, r.Activate("window/"+endpoint, primaryTestSub))
		return page
	}
	next := func() delivery {
		select {
		case d := <-deliveries:
			return d
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return delivery{}
		}
	}
	cursor := int64(0)
	check := func(rows []methods.ConversationEventV2) {
		require.NotEmpty(t, rows)
		require.LessOrEqual(t, len(rows), 128)
		encoded, err := json.Marshal(rows)
		require.NoError(t, err)
		require.LessOrEqual(t, len(encoded), methods.ConversationInlinePageBytes)
		for _, row := range rows {
			cursor++
			require.Equal(t, cursor, row.Seq)
		}
	}
	page := subscribe("first", 0)
	require.Len(t, page.Events, 128)
	cursor = page.Events[127].Seq
	d := next()
	require.Len(t, d.batch.Events, 128)
	check(d.batch.Events)
	d.ack <- cursor
	stalled := next()
	require.Len(t, stalled.batch.Events, 5)
	require.NoError(t, nav.OwnedWrite(ctx, "demo", appendRows(2, "live")))
	select {
	case <-deliveries:
		t.Fatal("read ahead of acknowledgement")
	case <-time.After(20 * time.Millisecond):
	}
	r.detach("window/first")
	page = subscribe("second", cursor)
	require.Len(t, page.Events, 5)
	for i, row := range page.Events {
		require.Equal(t, stalled.batch.Events[i], row)
		cursor++
	}
	for cursor < 268 {
		d = next()
		check(d.batch.Events)
		d.ack <- cursor
	}
	require.NoError(t, nav.OwnedWrite(ctx, "demo", appendRows(1, "single")))
	d = next()
	require.Len(t, d.batch.Events, 1)
	check(d.batch.Events)
	d.ack <- cursor
	r.Stop("window/second", primaryTestSub)
}

func TestPayloadSubscriptionStaysOnDeliveryEndpoint(t *testing.T) {
	raw := json.RawMessage(`{"conversationId":"chat","eventSeq":2,"offset":0,"length":12,"subscriptionId":"51b6e822-949b-45eb-87d8-4265796a192d"}`)
	id, err := prepareWriterParams(methods.ConversationReadPayloadMethod, &raw)
	require.NoError(t, err)
	assert.Equal(t, "chat", id)
	assert.JSONEq(t, `{"conversationId":"chat","eventSeq":2,"offset":0,"length":12}`, string(raw))
}
