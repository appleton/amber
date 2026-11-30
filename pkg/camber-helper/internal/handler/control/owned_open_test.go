package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

type openTestAgent struct {
	*fakeAgent
	entered, release                   chan struct{}
	loads                              []bool
	replay                             []json.RawMessage
	text                               string
	promptErr, newErr, errorAfterStage error
	loadConfig                         json.RawMessage
}

func (a *openTestAgent) Initialize(context.Context, *methods.ACPInitializeParams, *glsp.Context) (*methods.ACPInitializeOutput, error) {
	var out methods.ACPInitializeOutput
	err := json.Unmarshal([]byte(`{"agentCapabilities":{"sessionCapabilities":{"resume":{},"close":{}}}}`), &out)
	return &out, err
}

func (a *openTestAgent) OwnedLoadSession(ctx context.Context, p acpproxy.OwnedLoadParams, _ *glsp.Context) (*acpproxy.OwnedLoadResult, error) {
	a.loads = append(a.loads, p.Restore)
	res := acpproxy.OwnedLoadResult{Cwd: p.Cwd, Resumed: p.Restore}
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
		results <- d.WithSendSession(ctx, p.ConversationID, "", func(v View, _ *methods.ConversationContentBlock) error { sent <- v; return probeSend(ctx, d, v) })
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
	require.NoError(t, d.SwitchDraftAgent(ctx, p.ConversationID, "fixture-agent", "other"))
	require.ErrorIs(t, d.SwitchDraftAgent(ctx, p.ConversationID, "fixture-agent", "late"), acpnav.ErrOwnedImportStale)
	err = d.WithSendSession(ctx, p.ConversationID, "", func(v View, _ *methods.ConversationContentBlock) error {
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
	require.NoError(t, d.SwitchDraftAgent(ctx, p.ConversationID, agent, "local"))
	check("local", now)
}

func TestOwnedOpenRebase(t *testing.T) {
	d, a, _ := openFixture(t)
	ctx := t.Context()
	p := methods.ConversationOpen{ConversationID: "legacy-multileg", Intent: "view"}
	a.errorAfterStage = errors.New("failed load")
	_, err := d.Open(ctx, p, "")
	require.ErrorIs(t, err, a.errorAfterStage)
	a.errorAfterStage = nil
	out, err := d.Open(ctx, p, "")
	require.NoError(t, err)
	assert.EqualValues(t, 1, out.Revision)
	head, rows, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, 0, 128)
	require.NoError(t, err)
	assert.Equal(t, []string{"legacyLeg", "legacyLeg", "sessionBound", "acp", "sessionState", "configState", "importCompleted"}, kinds(rows))
	require.NoError(t, d.Seal(ctx, p.ConversationID))
	a.text = "different"
	_, err = d.Open(ctx, p, "")
	require.ErrorContains(t, err, "diverges")
	next, _, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, 0, 128)
	require.NoError(t, err)
	assert.Equal(t, head, next)
	a.text = "imported"
	out, err = d.Open(ctx, p, "")
	require.NoError(t, err)
	assert.EqualValues(t, 2, out.Revision)
	next, rows, err = d.s.nav.OwnedHeadPage(ctx, p.ConversationID, head, 128)
	require.NoError(t, err)
	require.Equal(t, []string{"sessionBound", "acp", "historyRebased", "sessionState", "configState", "importCompleted"}, kinds(rows))
	var rebase methods.ConversationHistoryRebased
	require.NoError(t, json.Unmarshal(rows[2].Data, &rebase))
	assert.Len(t, rebase.LegacyLegs, 2)
	require.NotNil(t, rebase.StagedReplayRange)
	assert.Equal(t, rows[1].Seq, rebase.StagedReplayRange.FirstSeq)
	_, err = d.Open(ctx, p, "")
	require.NoError(t, err)
	final, _, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, next, 1)
	require.NoError(t, err)
	assert.Equal(t, next, final)
}

func TestOwnedOpenSealedPrefix(t *testing.T) {
	d, agent, db := openFixture(t)
	ctx := t.Context()
	p := methods.ConversationOpen{ConversationID: "legacy-native", Intent: "view"}
	// Adopt an empty history, then append the same record shapes as a live send.
	agent.replay = []json.RawMessage{}
	out, err := d.Open(ctx, p, "")
	require.NoError(t, err)
	session := out.Binding.SessionID
	chunk := func(kind, id, block string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":%q,"messageId":%q,"_meta":{"provider":true},"content":%s}}}`, session, kind, id, block))
	}
	const question = `{"type":"text","text":"look"}`
	const image = `{"type":"image","mimeType":"image/png","data":"YWJj"}`
	const answer = `{"type":"text","text":"done"}`
	user := func(id, block string) json.RawMessage { return chunk("user_message_chunk", id, block) }
	reply := func(id, block string) json.RawMessage { return chunk("agent_message_chunk", id, block) }
	require.NoError(t, d.s.nav.WriteOwnedBinding(ctx, p.ConversationID, func(tx *acpnav.OwnedTx, _ *sql.Tx) error {
		_, err := tx.Append("userMessage", json.RawMessage(`{"messageId":"command","content":[`+question+","+image+`]}`))
		if err != nil {
			return err
		}
		_, err = tx.Append("acp", reply("live-answer", answer))
		return err
	}))
	head, original, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, 0, 128)
	require.NoError(t, err)
	require.NoError(t, d.Seal(ctx, p.ConversationID))
	q, img, a := user("replay-user", question), user("replay-user", image), reply("replay-answer", answer)
	for _, tc := range []struct {
		name   string
		replay []json.RawMessage
	}{
		{"changed text", []json.RawMessage{user("replay-user", answer), img, a}},
		{"changed attachment", []json.RawMessage{q, user("replay-user", `{"type":"image","mimeType":"image/png","data":"ZGVm"}`), a}},
		{"reordered blocks", []json.RawMessage{img, q, a}},
		{"reordered messages", []json.RawMessage{a, q, img}},
		{"missing answer", []json.RawMessage{q, img}},
		{"missing turn", []json.RawMessage{}},
		{"inserted turn", []json.RawMessage{user("extra", answer), reply("extra-answer", question), q, img, a}},
		{"split user message", []json.RawMessage{q, user("separate", image), a}},
		{"reparented reply", []json.RawMessage{q, img, bytes.Replace(a, []byte(`"provider":true`), []byte(`"claudeCode":{"parentToolUseId":"another-tool"}`), 1)}},
		{"changed steer marker", []json.RawMessage{bytes.Replace(q, []byte(`"provider":true`), []byte(`"camber/steer":true`), 1), img, a}},
		{"extended sealed answer", []json.RawMessage{q, img, a, reply("replay-answer", question)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent.replay = tc.replay
			_, err := d.Open(ctx, p, "")
			require.ErrorContains(t, err, "diverges")
			gotHead, rows, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, 0, 128)
			require.NoError(t, err)
			assert.Equal(t, head, gotHead)
			assert.Equal(t, original, rows)
		})
	}
	// The legacy writer can change saved selections while ownership is off.
	_, err = db.Exec("UPDATE conversations SET metadata_json=? WHERE id=?", `{"sessionConfig":{"selections":{"model":"large"}}}`, p.ConversationID)
	require.NoError(t, err)
	agent.replay = []json.RawMessage{
		q, img, reply("replay-answer", `{"type":"text","text":"do"}`), reply("replay-answer", `{"type":"text","text":"ne"}`),
		user("off-user", answer), reply("off-answer", question),
	}
	reopened, err := d.Open(ctx, p, "")
	require.NoError(t, err)
	assert.Equal(t, out.Revision+1, reopened.Revision)
	var model string
	require.NoError(t, db.QueryRow("SELECT json_extract(metadata_json,'$.sessionConfig.selections.model') FROM conversations WHERE id=?", p.ConversationID).Scan(&model))
	assert.Equal(t, "large", model)
	_, rows, err := d.s.nav.OwnedHeadPage(ctx, p.ConversationID, head, 128)
	require.NoError(t, err)
	var frames []json.RawMessage
	for _, row := range rows {
		if row.Kind == "acp" {
			frames = append(frames, row.Data)
		}
	}
	require.Len(t, frames, len(agent.replay))
	for i, f := range frames {
		assert.JSONEq(t, string(agent.replay[i]), string(f))
	}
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
	require.NoError(t, d.WithSendSession(ctx, id, "", func(v View, b *methods.ConversationContentBlock) error {
		assert.Equal(t, "native-17", v.SessionID)
		assert.Nil(t, b)
		return nil
	}))
	stage("target")
	a.newErr = errors.New("target refused new")
	err = d.WithSendSession(ctx, id, "", func(View, *methods.ConversationContentBlock) error { return fmt.Errorf("unexpected admission") })
	require.ErrorIs(t, err, a.newErr)
	history, err := d.s.nav.GetConversationHistory(ctx, &methods.ACPNavGetConversationHistoryParams{ConversationID: id}, nil)
	require.NoError(t, err)
	assert.Empty(t, history.Legs)
	a.newErr = nil
	denied := errors.New("target refused prompt")
	a.promptErr = denied
	err = d.WithSendSession(ctx, id, "", func(v View, b *methods.ConversationContentBlock) error {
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
	v, err := d.s.view(ctx, id, nil)
	require.NoError(t, err)
	assert.Equal(t, "target", v.AgentServer)
	assert.Equal(t, "Native history", v.Title)
	require.NoError(t, d.WithSendSession(ctx, id, "", func(v View, b *methods.ConversationContentBlock) error { assert.Nil(t, b); return nil }))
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
	err = d.WithSendSession(ctx, id, "", func(View, *methods.ConversationContentBlock) error { attempted = true; return nil })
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
