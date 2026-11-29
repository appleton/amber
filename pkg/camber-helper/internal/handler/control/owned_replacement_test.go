package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestOwnedReplacementWatchers(t *testing.T) {
	f := newReplacementFixture(t)
	first := f.request(t.Context(), nil)
	old := f.waitForFirst(t)
	// A connected watch has consumed the original request. A reconnecting
	// watch will replay the whole history after the replacement commits.
	live, replay := newApprovalWatch(), newApprovalWatch()
	live.read(t, f)
	require.Equal(t, map[int64]string{old: "read"}, live.pending)
	second := f.request(t.Context(), nil)
	prior := receiveReplacement(t, first)
	require.NoError(t, prior.err)
	require.NotNil(t, prior.response.Outcome.Cancelled)

	tail := live.read(t, f)
	require.Len(t, tail, 2)
	assert.Equal(t, "approvalResolved", tail[0].Kind)
	var replaced methods.ConversationApprovalResolved
	require.NoError(t, json.Unmarshal(tail[0].Data, &replaced))
	assert.Equal(t, methods.ConversationApprovalResolved{RequestSeq: old, Reason: "replaced"}, replaced)
	assert.Equal(t, "approvalRequested", tail[1].Kind)
	assert.Equal(t, old+1, tail[0].Seq)
	assert.Equal(t, old+2, tail[1].Seq)

	replay.read(t, f)
	require.Equal(t, live, replay)
	require.Equal(t, map[int64]string{old + 2: "read"}, live.pending)
	_, err := f.respond(old)
	requireReplacementReason(t, err, "ALREADY_RESOLVED")
	ack, err := f.respond(live.cursor)
	require.NoError(t, err)
	assert.Equal(t, live.cursor+1, ack.Seq)
	live.read(t, f)
	replay.read(t, f)
	assert.Equal(t, live, replay)
	assert.Empty(t, live.pending)
	out := receiveReplacement(t, second)
	require.NoError(t, out.err)
	require.NotNil(t, out.response.Outcome.Selected)
	assert.EqualValues(t, "once", out.response.Outcome.Selected.OptionId)
	f.end(t)
}

func TestOwnedReplacementDiskFull(t *testing.T) {
	f := newReplacementFixture(t)
	first := f.request(t.Context(), nil)
	old := f.waitForFirst(t)
	db, err := sql.Open("sqlite3", f.path)
	require.NoError(t, err)
	defer db.Close()
	// Exhaust an AUTOINCREMENT sequence. SQLite returns SQLITE_FULL on
	// approvalRequested, after the replacement resolution has been inserted.
	_, err = db.Exec(`CREATE TABLE full_sequence (id INTEGER PRIMARY KEY AUTOINCREMENT);
		INSERT INTO full_sequence VALUES(9223372036854775807);
		CREATE TRIGGER fail_request BEFORE INSERT ON conversation_events
		WHEN NEW.kind = 'approvalRequested' BEGIN INSERT INTO full_sequence VALUES(NULL); END`)
	require.NoError(t, err)
	failed := receiveReplacement(t, f.request(t.Context(), nil))
	require.ErrorContains(t, failed.err, "database or disk is full")
	head, tail, err := f.nav.OwnedHeadPage(t.Context(), "demo", old, 128)
	require.NoError(t, err)
	assert.Equal(t, old, head)
	assert.Empty(t, tail)
	require.Len(t, f.store.Pending(), 1)
	_, err = f.respond(old)
	require.NoError(t, err)
	out := receiveReplacement(t, first)
	require.NoError(t, out.err)
	require.NotNil(t, out.response.Outcome.Selected)
	f.end(t)
}

func TestOwnedReplacementRace(t *testing.T) {
	f := newReplacementFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	first := f.request(ctx, nil)
	old := f.waitForFirst(t)
	start := make(chan struct{})
	second := f.request(t.Context(), start)
	answer := make(chan error, 1)
	go func() { <-start; _, err := f.respond(old); answer <- err }()
	go func() { <-start; cancel() }()
	go func() { <-start; close(f.agent.finish) }()
	close(start)

	before := receiveReplacement(t, first)
	after := receiveReplacement(t, second)
	require.NoError(t, before.err)
	if after.err != nil {
		requireReplacementReason(t, after.err, "STALE_TURN")
	}
	require.NotNil(t, after.response.Outcome.Cancelled)
	err := receiveReplacement(t, answer)
	if err != nil {
		requireReplacementReason(t, err, "ALREADY_RESOLVED")
		require.NotNil(t, before.response.Outcome.Cancelled)
	} else {
		require.NotNil(t, before.response.Outcome.Selected)
	}
	f.waitForEnd(t)
	_, events, err := f.nav.OwnedHeadPage(t.Context(), "demo", old-1, 128)
	require.NoError(t, err)
	// Each accepted generation has one resolution, before the next request
	// or the terminal boundary. Match the committed winner to its waiter.
	requests := 0
	var pending int64
	for i, e := range events {
		switch e.Kind {
		case "approvalRequested":
			require.Zero(t, pending)
			pending = e.Seq
			requests++
		case "approvalResolved":
			var r methods.ConversationApprovalResolved
			require.NoError(t, json.Unmarshal(e.Data, &r))
			require.NotZero(t, pending)
			assert.Equal(t, pending, r.RequestSeq)
			if pending == old && before.response.Outcome.Selected != nil {
				assert.Equal(t, "answered", r.Reason)
			} else if r.Reason == "replaced" {
				require.Equal(t, old, pending)
				require.Less(t, i+1, len(events))
				assert.Equal(t, "approvalRequested", events[i+1].Kind)
			} else {
				assert.Equal(t, "abandoned", r.Reason)
			}
			pending = 0
		case "turnEnded":
			assert.Zero(t, pending)
			assert.Equal(t, len(events)-1, i)
		default:
			require.FailNow(t, "unexpected event", "%s", e.Kind)
		}
	}
	if after.err == nil {
		assert.Equal(t, 2, requests)
	} else {
		assert.Equal(t, 1, requests)
	}
	assert.Empty(t, f.store.Pending())
}

type replacementAgent struct {
	*fakeAgent
	store *approvals.Store
}

func (a *replacementAgent) ApprovalStore() *approvals.Store { return a.store }

type replacementFixture struct {
	*Service
	agent *replacementAgent
	store *approvals.Store
	path  string
}

func newReplacementFixture(t *testing.T) *replacementFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "private", "nav.db")
	db, err := acpnav.OpenOwned(t.Context(), path)
	require.NoError(t, err)
	nav := acpnav.NewServer()
	nav.SetStore(db)
	t.Cleanup(func() { require.NoError(t, nav.Close()) })
	log := remoteaccess.NewSessionLog(remoteaccess.NewHub())
	fake := &fakeAgent{options: testOptions, log: log, started: make(chan struct{}), finish: make(chan struct{})}
	agent := &replacementAgent{fakeAgent: fake, store: approvals.NewStore()}
	s := New(nav, agent, log, fakeCallers{})
	s.SetupOwned(t.Context())
	require.NoError(t, s.SeedOwned(t.Context(), "demo", "test", t.TempDir()))
	_, err = s.OwnedSend(t.Context(), &methods.ConversationSend{ConversationCommand: replacementCommand(), Text: "read", Dispatch: "start"})
	require.NoError(t, err)
	receiveReplacement(t, fake.started)
	return &replacementFixture{Service: s, agent: agent, store: agent.store, path: path}
}

type permissionResult struct {
	response acpsdk.RequestPermissionResponse
	err      error
}

func (f *replacementFixture) request(ctx context.Context, start <-chan struct{}) <-chan permissionResult {
	result := make(chan permissionResult, 1)
	go func() {
		if start != nil {
			<-start
		}
		resp, err := f.store.RequestPermission(ctx, "test", acpsdk.RequestPermissionRequest{
			SessionId: "session", ToolCall: acpsdk.ToolCallUpdate{ToolCallId: "read"},
			Options: []acpsdk.PermissionOption{{OptionId: "once", Name: "Allow once", Kind: "allow_once"}},
		})
		result <- permissionResult{resp, err}
	}()
	return result
}

func (f *replacementFixture) waitForFirst(t *testing.T) int64 {
	t.Helper()
	require.Eventually(t, func() bool { return len(f.store.Pending()) == 1 }, time.Second, time.Millisecond)
	head, events, err := f.nav.OwnedHeadPage(t.Context(), "demo", 0, 128)
	require.NoError(t, err)
	require.NotEmpty(t, events)
	require.Equal(t, "approvalRequested", events[len(events)-1].Kind)
	return head
}

func replacementCommand() methods.ConversationCommand {
	return methods.ConversationCommand{ConversationID: "demo", CommandID: uuid.NewString()}
}

func (f *replacementFixture) respond(seq int64) (methods.ConversationAck, error) {
	return f.OwnedRespond(f.owned.ctx, &methods.ConversationRespond{
		ConversationCommand: replacementCommand(), RequestSeq: seq,
		Answer: methods.ACPApprovalsRespondParams{AgentServer: "test", SessionID: "session", Kind: methods.ACPApprovalKindPermission, ID: "read", OptionID: "once"},
	})
}

func requireReplacementReason(t *testing.T, err error, reason string) {
	t.Helper()
	var wire *jsonrpc2.WireError
	require.ErrorAs(t, err, &wire)
	require.NotNil(t, wire.Data)
	var data struct{ Reason string }
	require.NoError(t, json.Unmarshal(*wire.Data, &data))
	assert.Equal(t, reason, data.Reason)
}

func receiveReplacement[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for approval lifecycle")
	}
	var zero T
	return zero
}

func (f *replacementFixture) end(t *testing.T) {
	t.Helper()
	close(f.agent.finish)
	f.waitForEnd(t)
}

func (f *replacementFixture) waitForEnd(t *testing.T) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, events, err := f.nav.OwnedHeadPage(t.Context(), "demo", 0, 128)
		return err == nil && len(events) > 0 && events[len(events)-1].Kind == "turnEnded"
	}, 3*time.Second, 5*time.Millisecond)
}

type approvalWatch struct {
	cursor  int64
	pending map[int64]string
}

func newApprovalWatch() *approvalWatch {
	return &approvalWatch{pending: make(map[int64]string)}
}

func (w *approvalWatch) read(t *testing.T, f *replacementFixture) []methods.ConversationEvent {
	t.Helper()
	_, rows, err := f.nav.OwnedHeadPage(t.Context(), "demo", w.cursor, methods.ConversationPageSize)
	require.NoError(t, err)
	for _, row := range rows {
		require.Equal(t, w.cursor+1, row.Seq)
		switch row.Kind {
		case "approvalRequested":
			var request methods.ConversationApprovalRequested
			require.NoError(t, json.Unmarshal(row.Data, &request))
			w.pending[row.Seq] = request.Approval.ID
		case "approvalResolved":
			var resolution methods.ConversationApprovalResolved
			require.NoError(t, json.Unmarshal(row.Data, &resolution))
			require.Contains(t, w.pending, resolution.RequestSeq)
			delete(w.pending, resolution.RequestSeq)
		}
		w.cursor = row.Seq
	}
	return rows
}
