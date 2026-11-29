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

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Stateless across launches: every session/new emits a delta before replying
// with the same identity. The barrier allows a second seed before the reply.
type bindingAgent struct {
	*ownedTestAgent
	generation acpproxy.OwnedCaptureGeneration
	entered    chan struct{}
	releaseNew chan struct{}
}

func (a *bindingAgent) OwnedGeneration(string) (*acpproxy.OwnedCaptureGeneration, error) {
	return &a.generation, nil
}

func (a *bindingAgent) NewSession(ctx context.Context, p *methods.ACPNewSessionParams, g *glsp.Context) (*methods.ACPNewSessionOutput, error) {
	if err := a.capture(p.AgentServer, "session", json.RawMessage(finalFrame)); err != nil {
		return nil, err
	}
	if a.entered != nil {
		close(a.entered)
		select {
		case <-a.releaseNew:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return a.fakeAgent.NewSession(ctx, p, g)
}

func TestOwnedBindingCollision(t *testing.T) {
	for _, fixtureKind := range []string{"live", "restarted", "archived", "historical"} {
		t.Run(fixtureKind, func(t *testing.T) {
			s, f := fixture(t)
			ctx := t.Context()
			dir := t.TempDir()
			require.NoError(t, s.nav.EnableOwnedSchema(ctx))
			agent := &bindingAgent{ownedTestAgent: &ownedTestAgent{fakeAgent: f}}
			s.agent = agent
			s.SetupOwned(ctx)
			expectedCalls := []string{"new", "new"}
			if fixtureKind == "historical" || fixtureKind == "archived" {
				// Migrated spike stores can have no owned_legs row. These two
				// conflicts must be found from the nav tables alone.
				_, err := s.nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: methods.ACPNavConversation{ID: "incumbent", AgentServer: "test", SessionID: "session", WorkspacePath: dir, Cwd: dir}}, s.owned.g)
				require.NoError(t, err)
				require.NoError(t, s.nav.EnrollOwned(ctx, "incumbent", func(tx *acpnav.OwnedTx) error { _, err := tx.Append("acp", json.RawMessage(finalFrame)); return err }))
				expectedCalls = []string{"new"}
			} else {
				require.NoError(t, s.SeedOwned(ctx, "incumbent", "test", dir))
			}
			// Capture nonempty history so dropped or replaced bytes are visible.
			head, events, err := s.nav.OwnedHeadPage(ctx, "incumbent", 0, 128)
			require.NoError(t, err)
			require.Equal(t, int64(1), head)
			require.Len(t, events, 1)
			if fixtureKind == "historical" {
				_, err := s.nav.PrepareConversationHandoff(ctx, &methods.ACPNavPrepareConversationHandoffParams{
					HandoffID: "leg", ConversationID: "incumbent", SourceAgentServer: "test", SourceSessionID: "session",
					TargetAgentServer: "other", Events: json.RawMessage("[]"), Turns: json.RawMessage("[]"), Plan: json.RawMessage("null"),
				}, s.owned.g)
				require.NoError(t, err)
				require.NoError(t, s.nav.BindConversationSessionHandoff(ctx, s.owned.g, "incumbent", "other", "successor", dir, "leg"))
			}
			if fixtureKind == "archived" {
				_, err := s.nav.ArchiveConversation(ctx, &methods.ACPNavArchiveConversationParams{ConversationID: "incumbent"}, s.owned.g)
				require.NoError(t, err)
			}
			if fixtureKind != "live" {
				agent = &bindingAgent{ownedTestAgent: &ownedTestAgent{fakeAgent: f}}
				s = New(s.nav, agent, s.log, s.callers)
				s.SetupOwned(ctx)
				require.NoError(t, s.RecoverOwned(ctx))
				require.Empty(t, s.owned.routes)
			}
			before, err := s.nav.List(ctx, &methods.ACPNavListParams{}, s.owned.g)
			require.NoError(t, err)
			key := sessionKey{"test", "session"}
			approvalOwner := s.owned.routes[key]
			require.ErrorContains(t, s.SeedOwned(ctx, "candidate", "test", dir), "already in use")
			after, err := s.nav.List(ctx, &methods.ACPNavListParams{}, s.owned.g)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			assert.Equal(t, approvalOwner, s.owned.routes[key])
			assert.Equal(t, expectedCalls, f.calls)
			if fixtureKind == "archived" {
				var archived methods.ACPNavConversation
				for _, c := range before.Conversations {
					if c.ID == "incumbent" {
						archived = c
					}
				}
				require.True(t, archived.Archived)
				_, err = s.nav.RestoreConversation(ctx, &methods.ACPNavRestoreConversationParams{Conversation: archived}, s.owned.g)
				require.NoError(t, err)
			}
			afterHead, afterEvents, err := s.nav.OwnedHeadPage(ctx, "incumbent", 0, 128)
			require.NoError(t, err)
			assert.Equal(t, head, afterHead)
			assert.Equal(t, events, afterEvents)
		})
	}
}

func TestOwnedBindingInFlightAndRetry(t *testing.T) {
	s, f := fixture(t)
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, s.nav.EnableOwnedSchema(ctx))
	a := &bindingAgent{ownedTestAgent: &ownedTestAgent{fakeAgent: f}, entered: make(chan struct{}), releaseNew: make(chan struct{})}
	s.agent = a
	s.SetupOwned(ctx)
	first := make(chan error, 1)
	go func() { first <- s.SeedOwned(ctx, "first", "test", dir) }()
	<-a.entered
	conflict := s.SeedOwned(ctx, "other", "test", dir)
	retry := make(chan error, 1)
	go func() { retry <- s.SeedOwned(ctx, "first", "test", dir) }()
	close(a.releaseNew)
	require.NoError(t, <-first)
	require.NoError(t, <-retry)
	require.ErrorContains(t, conflict, "seed in progress")
	_, rows, err := s.nav.OwnedHeadPage(ctx, "first", 0, 128)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, finalFrame, string(rows[0].Data))
	assert.Equal(t, []string{"new"}, f.calls)
}

// Simulate a replacement process that already cached a reused session ID.
type restoredBindingAgent struct {
	*bindingAgent
	loads int
}

func (a *restoredBindingAgent) SessionConfiguration(string, string) (json.RawMessage, json.RawMessage, bool) {
	return json.RawMessage("[]"), nil, true
}

func (a *restoredBindingAgent) LoadSession(context.Context, *methods.ACPLoadSessionParams, *glsp.Context) (*methods.ACPLoadSessionOutput, error) {
	a.loads++
	return &methods.ACPLoadSessionOutput{}, nil
}

func TestOwnedBindingRestore(t *testing.T) {
	s, f := fixture(t)
	ctx := t.Context()
	dir := t.TempDir()
	f.options = json.RawMessage("[]")
	require.NoError(t, s.nav.EnableOwnedSchema(ctx))
	s.SetupOwned(ctx)
	require.NoError(t, s.SeedOwned(ctx, "demo", "test", dir))
	a := &restoredBindingAgent{bindingAgent: &bindingAgent{ownedTestAgent: &ownedTestAgent{fakeAgent: f}}}
	s = New(s.nav, a, s.log, s.callers)
	s.SetupOwned(ctx)
	require.NoError(t, s.RecoverOwned(ctx))
	require.NoError(t, s.captureOwned("test", "session", json.RawMessage(finalFrame)))
	v, err := s.view(ctx, "demo", s.owned.g)
	require.NoError(t, err)
	require.NoError(t, s.restoreOwnedBinding(ctx, &v))
	require.NoError(t, s.restoreOwnedBinding(ctx, &v))
	assert.Equal(t, 1, a.loads)
	require.NoError(t, s.captureOwned("test", "session", json.RawMessage(finalFrame)))
	head, _, err := s.nav.OwnedHeadPage(ctx, "demo", 0, 128)
	require.NoError(t, err)
	assert.Equal(t, int64(1), head)
}

func TestOwnedBindingPendingApproval(t *testing.T) {
	s, f := fixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := &permissionWaitAgent{fakeAgent: f, store: approvals.NewStore(), result: make(chan acpsdk.RequestPermissionResponse, 1)}
	s.agent = a
	s.SetupOwned(ctx)
	require.NoError(t, s.nav.EnableOwnedSchema(ctx))
	dir := t.TempDir()
	require.NoError(t, s.SeedOwned(ctx, "incumbent", "test", dir))
	send := methods.ConversationSend{ConversationCommand: methods.ConversationCommand{ConversationID: "incumbent", CommandID: uuid.NewString()}, Dispatch: "start", Text: "read"}
	_, err := s.OwnedSend(ctx, &send)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(a.store.Pending()) == 1 }, time.Second, time.Millisecond)
	pending := a.store.Pending()
	head, rows, err := s.nav.OwnedHeadPage(ctx, "incumbent", 0, 128)
	require.NoError(t, err)
	require.ErrorContains(t, s.SeedOwned(ctx, "second", "test", dir), "running owned turn")
	afterHead, afterRows, err := s.nav.OwnedHeadPage(ctx, "incumbent", 0, 128)
	require.NoError(t, err)
	assert.Equal(t, head, afterHead)
	assert.Equal(t, rows, afterRows)
	assert.Equal(t, pending, a.store.Pending())
	assert.Equal(t, []string{"new"}, f.calls)
	response := methods.ConversationRespond{ConversationCommand: methods.ConversationCommand{ConversationID: "incumbent", CommandID: uuid.NewString()}, RequestSeq: head, Answer: methods.ACPApprovalsRespondParams{AgentServer: "test", SessionID: "session", Kind: methods.ACPApprovalKindPermission, ID: "read", OptionID: "once"}}
	_, err = s.OwnedRespond(ctx, &response)
	require.NoError(t, err)
	select {
	case result := <-a.result:
		require.NotNil(t, result.Outcome.Selected)
		assert.EqualValues(t, "once", result.Outcome.Selected.OptionId)
	case <-ctx.Done():
		require.FailNow(t, "original permission did not settle")
	}
	require.Eventually(t, func() bool { _, ok := s.owned.live.Load("incumbent"); return !ok }, time.Second, time.Millisecond)
}
