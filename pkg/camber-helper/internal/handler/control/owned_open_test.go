package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestClaudeAliasSessionMeta(t *testing.T) {
	meta := ownedSessionMeta("my-claude", &acpsdk.Implementation{Name: "@agentclientprotocol/claude-agent-acp"})
	require.NotNil(t, meta)
	assert.Equal(t, ownedSessionMeta("claude-acp", nil), meta)
	assert.Nil(t, ownedSessionMeta("my-claude", &acpsdk.Implementation{Name: "other"}))
}

type openTestAgent struct {
	*fakeAgent
	entered, release                   chan struct{}
	loads                              []bool
	replay                             []json.RawMessage
	text                               string
	promptErr, newErr, errorAfterStage error
	loadConfig                         json.RawMessage
	restoreTitle                       string
	closeErr                           error
	closed                             []string
}

func (a *openTestAgent) CloseSession(ctx context.Context, p *methods.ACPCloseSessionParams, g *glsp.Context) (*methods.ACPCloseSessionOutput, error) {
	a.closed = append(a.closed, string(p.SessionId))
	if a.closeErr != nil {
		return nil, a.closeErr
	}
	return a.fakeAgent.CloseSession(ctx, p, g)
}

func (a *openTestAgent) Initialize(context.Context, *methods.ACPInitializeParams, *glsp.Context) (*methods.ACPInitializeOutput, error) {
	var out methods.ACPInitializeOutput
	err := json.Unmarshal([]byte(`{"agentCapabilities":{"sessionCapabilities":{"resume":{},"close":{}}}}`), &out)
	return &out, err
}

func (a *openTestAgent) OwnedLoadSession(ctx context.Context, p acpproxy.OwnedLoadParams, _ *glsp.Context) (*acpproxy.OwnedLoadResult, error) {
	a.loads = append(a.loads, p.Restore)
	res := acpproxy.OwnedLoadResult{Cwd: p.Cwd, Resumed: p.Restore}
	if p.Restore {
		res.Title = a.restoreTitle
	}
	if len(a.loadConfig) > 0 {
		if err := json.Unmarshal(a.loadConfig, &res.ConfigOptions); err != nil {
			return nil, err
		}
	}
	if !p.Restore {
		if err := p.Begin(p.Cwd); err != nil {
			return nil, err
		}
		frame, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": p.SessionId, "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": a.text}}}})
		frames := a.replay
		if frames == nil {
			frames = []json.RawMessage{frame}
		}
		for _, f := range frames {
			if err := p.Stage(f); err != nil {
				return nil, err
			}
		}
		if a.errorAfterStage != nil {
			return nil, a.errorAfterStage
		}
	}
	if a.entered != nil {
		close(a.entered)
		a.entered = nil
		select {
		case <-a.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &res, p.Publish(res)
}
func (a *openTestAgent) NewSession(ctx context.Context, p *methods.ACPNewSessionParams, g *glsp.Context) (*methods.ACPNewSessionOutput, error) {
	if a.newErr != nil {
		return nil, a.newErr
	}
	return a.fakeAgent.NewSession(ctx, p, g)
}

func (a *openTestAgent) Prompt(ctx context.Context, p *methods.ACPPromptParams, g *glsp.Context) (*methods.ACPPromptOutput, error) {
	if a.promptErr != nil {
		return nil, a.promptErr
	}
	return a.fakeAgent.Prompt(ctx, p, g)
}
func probeSend(ctx context.Context, d *OwnedSessions, v View) error {
	_, err := d.s.agent.Prompt(ctx, &methods.ACPPromptParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: v.AgentServer}, PromptRequest: acpsdk.PromptRequest{SessionId: acpsdk.SessionId(v.SessionID), Prompt: content("hello")}}, d.s.owned.g)
	return err
}
func openFixture(t *testing.T) (*OwnedSessions, *openTestAgent, *sql.DB) {
	t.Helper()
	ctx := t.Context()
	s, f := fixture(t)
	path := filepath.Join(t.TempDir(), "nav.db")
	store, err := acpnav.Open(ctx, path)
	require.NoError(t, err)
	nav := acpnav.NewServer()
	nav.SetStore(store)
	t.Cleanup(func() { require.NoError(t, nav.Close()) })
	s.nav = nav
	db, err := sql.Open("sqlite3", path+"?_foreign_keys=on&_txlock=immediate")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	seed, err := os.ReadFile("../../../../camber-cli/testdata/legacy-nav/seed.sql")
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, string(seed))
	require.NoError(t, err)
	require.NoError(t, nav.EnableOwnedSchema(ctx))
	a := &openTestAgent{fakeAgent: f, text: "imported"}
	s.agent = a
	s.SetupOwned(ctx)
	d := NewOwnedSessions(s, acpsdk.InitializeRequest{})
	return d, a, db
}

func TestOwnedOpenConcurrentSend(t *testing.T) {
	d, a, _ := openFixture(t)
	ctx := t.Context()
	entered := make(chan struct{})
	a.entered = entered
	a.release = make(chan struct{})
	p := methods.ConversationOpen{ConversationID: "legacy-native", Intent: "view"}
	results := make(chan error, 2)
	go func() { _, err := d.Open(ctx, p, ""); results <- err }()
	<-entered
	close(a.finish)
	sent := make(chan View, 1)
	go func() {
		results <- d.withSendSession(ctx, p.ConversationID, "", func(v View, _ *methods.ConversationContentBlock) error { sent <- v; return probeSend(ctx, d, v) })
	}()
	_, _, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, 0, 1)
	require.ErrorIs(t, err, acpnav.ErrOwnedNotFound)
	close(a.release)
	require.NoError(t, <-results)
	require.NoError(t, <-results)
	assert.Equal(t, "native-17", (<-sent).SessionID)
	assert.Equal(t, []string{"prompt"}, a.calls)
	assert.Equal(t, []bool{false}, a.loads)
	_, rows, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, 0, 128)
	require.NoError(t, err)
	assert.Equal(t, []string{"sessionBound", "acp", "sessionState", "configState", "importCompleted"}, kinds(rows))
}
func kinds(rows []methods.ConversationEvent) []string {
	var list []string
	for _, r := range rows {
		list = append(list, r.Kind)
	}
	return list
}

func TestOwnedOpenDraftAndInspect(t *testing.T) {
	d, a, db := openFixture(t)
	ctx := t.Context()
	p := methods.ConversationOpen{ConversationID: "legacy-sessionless", Intent: "view"}
	out, err := d.Open(ctx, p, "")
	require.NoError(t, err)
	assert.Nil(t, out.Binding)
	assert.Empty(t, a.loads)
	require.NoError(t, d.switchDraftAgent(ctx, p.ConversationID, "fixture-agent", "other"))
	require.ErrorIs(t, d.switchDraftAgent(ctx, p.ConversationID, "fixture-agent", "late"), acpnav.ErrOwnedImportStale)
	err = d.withSendSession(ctx, p.ConversationID, "", func(v View, _ *methods.ConversationContentBlock) error {
		assert.Equal(t, "other", v.AgentServer)
		return nil
	})
	require.NoError(t, err)
	var title string
	require.NoError(t, db.QueryRow("SELECT title FROM conversations WHERE id=?", p.ConversationID).Scan(&title))
	assert.Equal(t, "Untitled draft", title)
	agent, cwd := "fixture-agent", "/fixture"
	draft := methods.ConversationOpen{ConversationID: "local-draft", Intent: "draft", AgentServer: &agent, Cwd: &cwd}
	_, err = d.Open(ctx, draft, "")
	require.NoError(t, err)
	var updated, created string
	require.NoError(t, db.QueryRow("SELECT updated_at,created_at FROM conversations WHERE id=?", draft.ConversationID).Scan(&updated, &created))
	assert.NotEmpty(t, created)
	assert.Equal(t, created, updated, "new drafts sort by creation time in the sidebar")
	changed := draft
	changed.Cwd = &agent
	_, err = d.Open(ctx, changed, "")
	require.ErrorIs(t, err, acpnav.ErrOwnedBindingConflict)
	var count int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversations WHERE id=?", draft.ConversationID).Scan(&count))
	assert.Equal(t, 1, count)
	p = methods.ConversationOpen{ConversationID: "legacy-archived", Intent: "inspect"}
	out, err = d.Open(ctx, p, "")
	require.NoError(t, err)
	assert.True(t, out.ReadOnly)
	p.Intent = "view"
	_, err = d.Open(ctx, p, "")
	require.ErrorIs(t, err, acpnav.ErrOwnedNotFound)
}
func TestOwnedMoveDraft(t *testing.T) {
	d, _, db := openFixture(t)
	ctx := t.Context()
	agent, project, chat := "fixture-agent", "/project", "/chats/draft"
	draft := methods.ConversationOpen{
		ConversationID: "moving-draft", Intent: "draft", AgentServer: &agent,
		Cwd: &project, Workspace: &project, WorkingDirectories: []string{project},
	}
	move := draft
	move.ExpectedDraftCwd, move.Cwd, move.Workspace, move.WorkingDirectories = &project, &chat, nil, []string{chat}
	_, err := d.Open(ctx, move, "")
	require.ErrorIs(t, err, acpnav.ErrOwnedImportStale)
	_, err = d.Open(ctx, draft, "")
	require.NoError(t, err)
	_, err = db.Exec("UPDATE conversations SET title='My draft' WHERE id=?", draft.ConversationID)
	require.NoError(t, err)

	for range 2 {
		_, err = d.Open(ctx, move, "")
		require.NoError(t, err, "a lost move response can be retried")
	}
	_, err = d.Open(ctx, draft, "")
	require.ErrorIs(t, err, acpnav.ErrOwnedBindingConflict, "a stale open cannot move it back")
	stale := draft
	stale.ExpectedDraftCwd = &project
	_, err = d.Open(ctx, stale, "")
	require.ErrorIs(t, err, acpnav.ErrOwnedImportStale)

	reopen := move
	reopen.ExpectedDraftCwd = nil
	_, err = d.Open(ctx, reopen, "")
	require.NoError(t, err)
	require.NoError(t, d.withSendSession(ctx, draft.ConversationID, "", func(v View, _ *methods.ConversationContentBlock) error {
		assert.Equal(t, chatWorkspacePath, v.WorkspacePath)
		assert.Equal(t, chat, v.Cwd)
		assert.Equal(t, []string{chat}, v.WorkingDirectories)
		assert.Equal(t, "My draft", v.Title)
		return nil
	}))
	draft.ExpectedDraftCwd = &chat
	_, err = d.Open(ctx, draft, "")
	require.ErrorIs(t, err, acpnav.ErrOwnedImportStale, "a bound session cannot move")
}

func TestOwnedDraftRejectsDeletedID(t *testing.T) {
	d, _, _ := openFixture(t)
	ctx := t.Context()
	require.NoError(t, d.s.nav.EnableOwnedProjections(ctx))
	require.NoError(t, d.s.nav.WriteControlState(ctx, "ownedDelete/deleted", OwnedDeleteReceipt{Outcome: "succeeded"}))
	agent, cwd := "fixture-agent", "/fixture"
	_, err := d.Open(ctx, methods.ConversationOpen{Intent: "draft", ConversationID: "deleted", AgentServer: &agent, Cwd: &cwd}, "")
	require.ErrorIs(t, err, acpnav.ErrOwnedBindingConflict)
}

func TestOwnedAdoptEmptyDraftTitleAndRecency(t *testing.T) {
	d, _, db := openFixture(t)
	ctx := t.Context()
	agent := "fixture-agent"
	p := methods.ConversationOpen{ConversationID: "legacy-sessionless", Intent: "draft", AgentServer: &agent}
	now := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	d.now = func() time.Time { return now }
	check := func(agent string, when time.Time) {
		t.Helper()
		var title, updated, server string
		require.NoError(t, db.QueryRow("SELECT title,updated_at,agent_server FROM conversations WHERE id=?", p.ConversationID).Scan(&title, &updated, &server))
		assert.Equal(t, "New conversation", title)
		assert.Equal(t, when.Format(time.RFC3339Nano), updated)
		assert.Equal(t, agent, server)
	}
	_, err := d.Open(ctx, p, "")
	require.NoError(t, err)
	first := now
	check(agent, first)
	now = now.Add(time.Hour)
	_, err = d.Open(ctx, p, "")
	require.NoError(t, err)
	check(agent, first)
	require.NoError(t, d.switchDraftAgent(ctx, p.ConversationID, agent, "local"))
	check("local", now)
}

func TestOwnedAdoptRetainsSavedDraftTitle(t *testing.T) {
	d, a, db := openFixture(t)
	require.NoError(t, d.s.nav.EnableOwnedProjections(t.Context()))
	d.s.nav.SetOwnedProjectionHooks(acpnav.OwnedProjectionHooks{CompletionViewed: func(string) bool { return false }})
	const id = "legacy-sessionless"
	_, err := db.Exec("UPDATE conversations SET title=? WHERE id=?", "Original draft", id)
	require.NoError(t, err)
	agent := "fixture-agent"
	_, err = d.Open(t.Context(), methods.ConversationOpen{ConversationID: id, Intent: "draft", AgentServer: &agent}, "")
	require.NoError(t, err)
	var title string
	require.NoError(t, db.QueryRow("SELECT title FROM conversations WHERE id=?", id).Scan(&title))
	assert.Equal(t, "Original draft", title)
	close(a.finish)
	_, err = d.SendBlocks(t.Context(), actionSend("start", "First actual message"), "")
	require.NoError(t, err)
	d.s.WaitOwnedTurns()
	require.NoError(t, db.QueryRow("SELECT title FROM conversations WHERE id=?", id).Scan(&title))
	assert.Equal(t, "First actual message", title)
}

func TestCodexReplayTitleOnlyForClippedComposerLabel(t *testing.T) {
	v := View{ACPNavConversation: methods.ACPNavConversation{AgentServer: "codex-acp", Title: strings.Repeat("😀", 38) + "x..."}}
	assert.True(t, needsCodexLoadTitle(v))
	v.Nickname = "Custom"
	assert.False(t, needsCodexLoadTitle(v))
	v.Nickname = ""
	v.AgentServer = "fixture"
	assert.False(t, needsCodexLoadTitle(v))
	v.AgentServer = "codex"
	v.Title = "short..."
	assert.False(t, needsCodexLoadTitle(v))
}

func TestOwnedViewAfterHelperRestartDefersLoadUntilSend(t *testing.T) {
	d, agent, db := openFixture(t)
	ctx := t.Context()
	require.NoError(t, d.s.nav.EnableOwnedProjections(ctx))
	d.s.nav.SetOwnedProjectionHooks(acpnav.OwnedProjectionHooks{CompletionViewed: func(string) bool { return false }})
	p := methods.ConversationOpen{ConversationID: "legacy-native", Intent: "view"}
	first, err := d.Open(ctx, p, "")
	require.NoError(t, err)
	restarted := NewOwnedSessions(d.s, d.initialize)
	for range 2 {
		view, err := restarted.Open(ctx, p, "")
		require.NoError(t, err)
		assert.Equal(t, first, view)
	}
	assert.Equal(t, []bool{false}, agent.loads)
	agent.restoreTitle = "The full title the provider supplied when restoring the session"
	close(agent.finish)
	require.NoError(t, restarted.withSendSession(ctx, p.ConversationID, "", func(v View, _ *methods.ConversationContentBlock) error {
		return probeSend(ctx, restarted, v)
	}))
	assert.Equal(t, []bool{false, true}, agent.loads)
	assert.Contains(t, agent.calls, "prompt")
	var title string
	require.NoError(t, db.QueryRow("SELECT title FROM conversations WHERE id=?", p.ConversationID).Scan(&title))
	assert.Equal(t, agent.restoreTitle, title)
}

func TestOwnedOpenIdleTwoViewersAndRestore(t *testing.T) {
	d, a, db := openFixture(t)
	ctx := t.Context()
	now := time.Now()
	d.now = func() time.Time { return now }
	p := methods.ConversationOpen{ConversationID: "legacy-native", Intent: "view"}
	a.loadConfig = json.RawMessage(testOptions)
	_, err := db.Exec("UPDATE conversations SET metadata_json=? WHERE id=?", `{"sessionConfig":{"selections":{"model":"large"}}}`, p.ConversationID)
	require.NoError(t, err)
	_, err = d.Open(ctx, p, "")
	require.NoError(t, err)
	for _, id := range []string{"desktop/sub", "phone/sub"} {
		require.NoError(t, d.SetVisible(ctx, p.ConversationID, id, true))
	}
	require.NoError(t, d.SetVisible(ctx, p.ConversationID, "desktop/sub", false))
	now = now.Add(time.Hour)
	require.NoError(t, d.CloseIdle(ctx, now))
	assert.NotContains(t, a.calls, "close")
	require.NoError(t, d.SetVisible(ctx, p.ConversationID, "phone/sub", false))
	now = now.Add(10 * time.Minute)
	d.s.owned.live.Store(p.ConversationID, &ownedTurn{})
	require.NoError(t, d.CloseIdle(ctx, now))
	assert.NotContains(t, a.calls, "close")
	d.s.owned.live.Delete(p.ConversationID)
	now = now.Add(10 * time.Minute)
	require.NoError(t, d.CloseIdle(ctx, now))
	assert.Contains(t, a.calls, "close")
	_, err = d.Open(ctx, p, "")
	require.NoError(t, err)
	assert.Equal(t, []bool{false, true}, a.loads)
	_, rows, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, 0, 128)
	require.NoError(t, err)
	var n int
	for _, row := range rows {
		if row.Kind == "acp" {
			n++
		}
	}
	assert.Equal(t, 1, n)
	assert.Contains(t, a.calls, "set:model")
}

func TestIdleSweepAfterAutonomousOutput(t *testing.T) {
	for _, agent := range []string{"fixture-agent", "claude-acp"} {
		t.Run(agent, func(t *testing.T) {
			d, a, db := openFixture(t)
			ctx := t.Context()
			const id = "legacy-native"
			_, err := db.Exec("UPDATE conversations SET agent_server=? WHERE id=?", agent, id)
			require.NoError(t, err)
			now := time.Now().Add(-time.Hour)
			d.now = func() time.Time { return now }
			_, err = d.Open(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
			require.NoError(t, err)

			// A host that has never claimed a pane cannot identify inactive sessions.
			require.NoError(t, d.CloseIdle(ctx, now.Add(2*time.Hour)))
			require.NotContains(t, a.calls, "close")
			require.NoError(t, d.SetVisible(ctx, id, "pane", true))
			require.NoError(t, d.SetVisible(ctx, id, "pane", false))

			// Age the imported history too, so only a new provider frame can
			// protect the unclaimed non-Claude binding from the next sweep.
			_, err = db.Exec("UPDATE conversation_events SET at=? WHERE conversation_id=?", now.UTC().Format(time.RFC3339Nano), id)
			require.NoError(t, err)
			now = time.Now()
			frame := json.RawMessage(strings.Replace(finalFrame, `"sessionId":"session"`, `"sessionId":"native-17"`, 1))
			require.NoError(t, d.s.captureOwnedTurnFrame(agent, "native-17", frame))
			_, rows, err := d.s.nav.OwnedHeadPage(ctx, id, 0, 128)
			require.NoError(t, err)
			require.NotEmpty(t, rows)
			assert.JSONEq(t, string(frame), string(rows[len(rows)-1].Data))
			require.NoError(t, d.CloseIdle(ctx, now.Add(9*time.Minute)))
			require.NotContains(t, a.calls, "close")

			// Claude may still have a silent background shell hours after its last frame.
			require.NoError(t, d.CloseIdle(ctx, now.Add(2*time.Hour)))
			if agent == "claude-acp" {
				assert.NotContains(t, a.calls, "close")
			} else {
				assert.Contains(t, a.calls, "close")
			}
		})
	}
}

func TestOwnedHandoffReturnAndRejectedTarget(t *testing.T) {
	d, a, _ := openFixture(t)
	ctx := t.Context()
	const id = "legacy-native"
	out, err := d.Open(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
	require.NoError(t, err)
	stage := func(target string) {
		head, _, err := d.s.nav.OwnedHeadPage(ctx, id, 0, 1)
		require.NoError(t, err)
		block := methods.ConversationContentBlock{RawMessage: json.RawMessage(`{"type":"text","text":"<camber-handoff>history</camber-handoff>"}`)}
		p := methods.ConversationStageHandoff{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, ExpectedLeg: out.Binding.LegID, SourceHeadSeq: head, TargetAgentServer: target, Snapshot: &methods.ConversationHandoffSnapshot{ConversationMaterializedHistory: methods.ConversationMaterializedHistory{SchemaVersion: 1, Events: []json.RawMessage{json.RawMessage(`{"eventKind":"agent_message","content":[]}`)}, Turns: []json.RawMessage{}}, Context: &block}}
		ack, err := d.StageHandoff(ctx, p)
		require.NoError(t, err)
		duplicate, err := d.StageHandoff(ctx, p)
		require.NoError(t, err)
		assert.Equal(t, ack, duplicate)
	}
	stage("target")
	stage("redirect")
	stage("fixture-agent")
	require.NoError(t, d.withSendSession(ctx, id, "", func(v View, b *methods.ConversationContentBlock) error {
		assert.Equal(t, "native-17", v.SessionID)
		assert.Nil(t, b)
		return nil
	}))
	stage("target")
	a.newErr = errors.New("target refused new")
	err = d.withSendSession(ctx, id, "", func(View, *methods.ConversationContentBlock) error { return fmt.Errorf("unexpected admission") })
	require.ErrorIs(t, err, a.newErr)
	history, err := d.s.nav.GetConversationHistory(ctx, &methods.ACPNavGetConversationHistoryParams{ConversationID: id}, nil)
	require.NoError(t, err)
	assert.Empty(t, history.Legs)
	a.newErr = nil
	denied := errors.New("target refused prompt")
	a.promptErr = denied
	require.Empty(t, a.closed)
	a.closeErr = errors.New("busy")
	err = d.withSendSession(ctx, id, "", func(v View, b *methods.ConversationContentBlock) error {
		assert.Equal(t, "target", v.AgentServer)
		assert.NotNil(t, b)
		return probeSend(ctx, d, v)
	})
	require.ErrorIs(t, err, denied)
	history, err = d.s.nav.GetConversationHistory(ctx, &methods.ACPNavGetConversationHistoryParams{ConversationID: id}, nil)
	require.NoError(t, err)
	require.Len(t, history.Legs, 1)
	assert.Equal(t, "native-17", history.Legs[0].SessionID)
	assert.Equal(t, "session", history.Legs[0].TargetSessionID)
	v, err := d.s.view(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "target", v.AgentServer)
	require.Equal(t, []string{"native-17"}, a.closed)
	a.closeErr = nil
	require.NoError(t, d.CloseIdle(ctx, d.now()))
	require.NoError(t, d.CloseIdle(ctx, d.now()))
	assert.Equal(t, []string{"native-17", "native-17"}, a.closed, "retry only the failed source close")
	assert.Equal(t, "Native history", v.Title)
	// The successor committed, but probeSend never admitted a durable turn.
	reopened := NewOwnedSessions(d.s, d.initialize)
	send := actionSend("start", "after restart")
	send.ConversationID = id
	_, err = reopened.SendBlocks(ctx, send, "")
	require.NoError(t, err)
	d.s.WaitOwnedTurns()
	var attempt retryAttempt
	require.NoError(t, d.s.nav.ReadControlState(ctx, "ownedRetry/"+id, &attempt))
	require.NotNil(t, attempt.Context)
	assert.Contains(t, string(attempt.Context.Block.RawMessage), "camber-handoff")
}

func TestOwnedHandoffStorageFailure(t *testing.T) {
	d, _, db := openFixture(t)
	ctx := t.Context()
	id := "legacy-native"
	opened, err := d.Open(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
	require.NoError(t, err)
	head, _, err := d.s.nav.OwnedHeadPage(ctx, id, 0, 1)
	require.NoError(t, err)
	p := methods.ConversationStageHandoff{
		ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()},
		ExpectedLeg:         opened.Binding.LegID, TargetAgentServer: "second", SourceHeadSeq: head,
		Snapshot: &methods.ConversationHandoffSnapshot{ConversationMaterializedHistory: methods.ConversationMaterializedHistory{SchemaVersion: 1, Events: []json.RawMessage{}, Turns: []json.RawMessage{}}},
	}
	ack, err := d.StageHandoff(ctx, p)
	require.NoError(t, err)
	_, err = db.Exec(`CREATE TRIGGER reject_commit BEFORE INSERT ON conversation_events WHEN new.kind='handoffChanged' AND json_extract(new.data_json,'$.phase')='committed' BEGIN SELECT RAISE(ABORT,'commit failed'); END`)
	require.NoError(t, err)
	attempted := false
	err = d.withSendSession(ctx, id, "", func(View, *methods.ConversationContentBlock) error { attempted = true; return nil })
	require.ErrorContains(t, err, "commit failed")
	assert.False(t, attempted)
	b, revision, err := d.s.nav.OwnedImportBinding(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, b)
	assert.Equal(t, opened.Binding.ConversationBindingIdentity, *b)
	assert.Equal(t, opened.Revision, revision)
	newHead, _, err := d.s.nav.OwnedHeadPage(ctx, id, 0, 1)
	require.NoError(t, err)
	assert.Equal(t, ack.Seq, newHead)
	history, err := d.s.nav.GetConversationHistory(ctx, &methods.ACPNavGetConversationHistoryParams{ConversationID: id}, nil)
	require.NoError(t, err)
	assert.Empty(t, history.Legs)
}

func (d *OwnedSessions) switchDraftAgent(ctx context.Context, id, expected, target string) error {
	_, err := d.Open(ctx, methods.ConversationOpen{Intent: "draft", ConversationID: id, AgentServer: &target, ExpectedDraftAgentServer: &expected}, "")
	return err
}

func (d *OwnedSessions) withSendSession(ctx context.Context, id, caller string, admit func(View, *methods.ConversationContentBlock) error) error {
	release, err := d.s.lockConversation(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	return d.prepareSendLocked(ctx, id, caller, nil, nil, admit)
}

func TestOwnedColdHandoffSend(t *testing.T) {
	for _, kind := range []string{"clean", "configState", "summaryChanged", "turnStarted"} {
		t.Run(kind, func(t *testing.T) {
			d, a, _ := openFixture(t)
			ctx := t.Context()
			const id = "legacy-native"
			out, err := d.Open(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
			require.NoError(t, err)
			require.NotNil(t, out.Binding)
			head, _, err := d.s.nav.OwnedHeadPage(ctx, id, 0, 1)
			require.NoError(t, err)
			_, err = d.StageHandoff(ctx, methods.ConversationStageHandoff{
				ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()},
				ExpectedLeg:         out.Binding.LegID, SourceHeadSeq: head, TargetAgentServer: "target",
				Snapshot: &methods.ConversationHandoffSnapshot{ConversationMaterializedHistory: methods.ConversationMaterializedHistory{SchemaVersion: 1, Events: []json.RawMessage{}, Turns: []json.RawMessage{}}},
			})
			require.NoError(t, err)
			if kind != "clean" {
				require.NoError(t, d.s.nav.OwnedWrite(ctx, id, func(tx *acpnav.OwnedTx) error {
					var data any = methods.ConversationConfigState{LegID: out.Binding.LegID}
					if kind == "summaryChanged" {
						data = map[string]any{"changedFields": []string{"unreadThrough"}, "unreadThrough": 0}
					}
					if kind == "turnStarted" {
						data = map[string]string{"turnId": uuid.NewString()}
					}
					_, err := tx.Append(kind, data)
					return err
				}))
			}
			reopened := NewOwnedSessions(d.s, d.initialize)
			close(a.finish)
			send := actionSend("start", "continue")
			send.ConversationID = id
			_, err = reopened.SendBlocks(ctx, send, "")
			d.s.WaitOwnedTurns()
			assert.Equal(t, []bool{false}, a.loads)
			if kind == "turnStarted" {
				require.Error(t, err)
				assert.NotContains(t, a.calls, "prompt")
				return
			}
			require.NoError(t, err)
			assert.Contains(t, a.calls, "prompt")
			v, err := d.s.view(ctx, id)
			require.NoError(t, err)
			assert.Equal(t, "target", v.AgentServer)
		})
	}
}

func TestHandoffHeadRejectsTranscriptAndUnrelatedChanges(t *testing.T) {
	p := ownedHandoff{StageSeq: 3, Source: methods.ConversationBindingIdentity{LegID: "leg", SessionID: "session"}}
	rows := []methods.ConversationEvent{{Seq: 4, Kind: "acp", Data: json.RawMessage(`{"method":"session/update","params":{"sessionId":"session","update":{"sessionUpdate":"config_option_update"}}}`)}}
	assert.True(t, p.acceptsHead(4, rows))
	assert.False(t, p.acceptsHead(5, rows))
	p.Source.SessionID = "different"
	assert.False(t, p.acceptsHead(4, rows))
	rows[0].Kind = "configState"
	rows[0].Data = json.RawMessage(`{"legId":"other"}`)
	assert.False(t, p.acceptsHead(4, rows))
	rows[0].Kind = "summaryChanged"
	rows[0].Data = json.RawMessage(`{"changedFields":["unreadThrough","liveStatus"],"unreadThrough":0,"liveStatus":"running"}`)
	assert.False(t, p.acceptsHead(4, rows))
	rows[0].Kind = "userMessage"
	assert.False(t, p.acceptsHead(4, rows))
}

func TestStagedHandoffViewDefersCodexTitleRestore(t *testing.T) {
	d, agent, db := openFixture(t)
	ctx := t.Context()
	const id = "legacy-native"
	_, err := db.Exec("UPDATE conversations SET agent_server='codex-acp' WHERE id=?", id)
	require.NoError(t, err)
	require.NoError(t, d.s.nav.EnableOwnedProjections(ctx))
	d.s.nav.SetOwnedProjectionHooks(acpnav.OwnedProjectionHooks{CompletionViewed: func(string) bool { return false }})
	p := methods.ConversationOpen{ConversationID: id, Intent: "view"}
	out, err := d.Open(ctx, p, "")
	require.NoError(t, err)
	require.NotNil(t, out.Binding)
	_, err = db.Exec("UPDATE conversations SET title=? WHERE id=?", strings.Repeat("a", 77)+"...", id)
	require.NoError(t, err)
	head, _, err := d.s.nav.OwnedHeadPage(ctx, id, 0, 1)
	require.NoError(t, err)
	_, err = d.StageHandoff(ctx, methods.ConversationStageHandoff{
		ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()},
		ExpectedLeg:         out.Binding.LegID, SourceHeadSeq: head, TargetAgentServer: "target",
		Snapshot: &methods.ConversationHandoffSnapshot{ConversationMaterializedHistory: methods.ConversationMaterializedHistory{SchemaVersion: 1, Events: []json.RawMessage{}, Turns: []json.RawMessage{}}},
	})
	require.NoError(t, err)
	restarted := NewOwnedSessions(d.s, d.initialize)
	agent.restoreTitle = strings.Repeat("a", 100)
	_, err = restarted.Open(ctx, p, "")
	require.NoError(t, err)
	close(agent.finish)
	send := actionSend("start", "continue")
	send.ConversationID = id
	_, err = restarted.SendBlocks(ctx, send, "")
	d.s.WaitOwnedTurns()
	require.NoError(t, err)
	assert.Equal(t, []bool{false}, agent.loads)
	v, err := d.s.view(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "target", v.AgentServer)
}

func TestClaudeStatusPersistsPlanExitForRestore(t *testing.T) {
	d, _, db := openFixture(t)
	ctx := t.Context()
	const id = "legacy-native"
	_, err := db.Exec("UPDATE conversations SET agent_server='claude-acp' WHERE id=?", id)
	require.NoError(t, err)
	require.NoError(t, d.s.nav.EnableOwnedProjections(ctx))
	d.s.nav.SetOwnedProjectionHooks(acpnav.OwnedProjectionHooks{CompletionViewed: func(string) bool { return false }})
	_, err = d.Open(ctx, methods.ConversationOpen{ConversationID: id, Intent: "view"}, "")
	require.NoError(t, err)
	_, err = db.Exec(`UPDATE conversations SET metadata_json='{"sessionConfig":{"modeId":"plan","selections":{"mode":"plan","model":"opus"}},"other":42}' WHERE id=?`, id)
	require.NoError(t, err)
	for _, tc := range []struct {
		session, mode string
		marked        bool
		want          string
	}{
		{"wrong", "default", true, "plan"},
		{"native-17", "default", false, "plan"},
		{"native-17", "default", true, "default"},
		{"native-17", "bypassPermissions", true, "default"},
		{"native-17", "plan", true, "plan"},
	} {
		frame := json.RawMessage(fmt.Sprintf(`{"method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"current_mode_update","currentModeId":%q,"_meta":{"claudeCode":{"permissionModeChanged":%t}}}}}`, tc.session, tc.mode, tc.marked))
		require.NoError(t, d.s.nav.OwnedWrite(ctx, id, func(tx *acpnav.OwnedTx) error {
			_, err := tx.Append("acp", frame)
			return err
		}))
		v, err := d.s.view(ctx, id)
		require.NoError(t, err)
		saved, found, err := savedConfiguration(v.Metadata)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, tc.want, saved.Mode)
		assert.Equal(t, tc.want, saved.Config["mode"])
		assert.Equal(t, "opus", saved.Config["model"])
		assert.Contains(t, string(v.Metadata), `"other":42`)
	}
}
