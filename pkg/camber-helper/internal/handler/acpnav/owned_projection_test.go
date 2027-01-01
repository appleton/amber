package acpnav

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestOwnedToolIndexUpgradeAndReplacement(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	// A v2 projection can contain many calls with the same display key.
	down, err := ownedMigrations.ReadFile("migrations_owned/003.down.sql")
	require.NoError(t, err)
	_, err = s.store.db.Exec(string(down))
	require.NoError(t, err)
	for i := 1; i <= 10; i++ {
		_, err := s.store.db.Exec(`INSERT INTO owned_summary_tools VALUES('chat','leg',?,?,?)`, strconv.Itoa(i), i, []byte(`{"Kind":"read","InputPath":"same.go"}`))
		require.NoError(t, err)
	}
	require.NoError(t, s.EnableOwnedSchema(ctx))
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		c, err := tx.projectionConversation()
		require.NoError(t, err)
		c.leg = "leg"
		var change methods.ConversationSummaryChanged
		err = tx.projectOwnedTool(c, 11, ownedProjectionUpdate{ToolCallID: "10", RawInput: json.RawMessage(`{"path":"other.go"}`)}, &change)
		require.NoError(t, err)
		assert.Equal(t, []string{"other.go", "same.go"}, change.Metadata["explored"])
		return nil
	}))
	require.Equal(t, 9, storageCount(t, s.store, `SELECT first_seq FROM owned_tool_items WHERE category='explored' AND display_key='same.go' AND latest=1`))
}

func TestOwnedSubagentSummaries(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		for i, frame := range []string{
			`{"toolCallId":"a","status":"in_progress","_meta":{"claudeCode":{"subagent":true,"parentToolUseId":"root"}}}`,
			`{"toolCallId":"a","rawInput":{"description":"Check tests","prompt":"private"}}`,
			`{"toolCallId":"a","status":"completed"}`,
			`{"toolCallId":"spawn","_meta":{"codex":{"collaboration":{"tool":"spawnAgent","receiverThreadIds":["b"],"prompt":"private"}}}}`,
			`{"toolCallId":"start","_meta":{"codex":{"subagent":{"threadId":"b","activity":"started","path":"/root/reviewer"}}}}`,
			`{"toolCallId":"done","_meta":{"codex":{"subagent":{"threadId":"b","activity":"completed","path":"/root/reviewer"}}}}`,
		} {
			c, err := tx.projectionConversation()
			require.NoError(t, err)
			var update ownedProjectionUpdate
			require.NoError(t, json.Unmarshal([]byte(frame), &update))
			require.NoError(t, tx.projectOwnedTool(c, int64(i+1), update, &methods.ConversationSummaryChanged{}))
		}
		c, err := tx.projectionConversation()
		require.NoError(t, err)
		var metadata struct{ Subagents []ownedSubagent }
		require.NoError(t, json.Unmarshal([]byte(c.metadata), &metadata))
		assert.Equal(t, []ownedSubagent{
			{Key: "codex:b", Title: "reviewer", Status: "completed"},
			{Key: "claude:a", ParentKey: "claude:root", Title: "Check tests", Status: "completed"},
		}, metadata.Subagents)
		assert.NotContains(t, c.metadata, "private")
		return nil
	}))
}

func BenchmarkOwnedReadOnlyToolProjection(b *testing.B) {
	ctx := b.Context()
	store, err := OpenOwned(ctx, filepath.Join(b.TempDir(), "state", "nav.db"))
	require.NoError(b, err)
	defer store.Close()
	s := NewServer()
	s.SetStore(store)
	require.NoError(b, s.EnableOwnedProjections(ctx))
	require.NoError(b, store.UpsertConversation(ctx, methods.ACPNavConversation{ID: "chat", AgentServer: "agent", SessionID: "session", WorkspacePath: "/repo"}))
	require.NoError(b, s.EnrollOwned(ctx, "chat", nil))
	kind := "read"
	i := 0
	for b.Loop() {
		i++
		id := strconv.Itoa(i)
		require.NoError(b, s.OwnedWrite(ctx, "chat", func(t *OwnedTx) error {
			c, err := t.projectionConversation()
			if err != nil {
				return err
			}
			return t.projectOwnedTool(c, int64(i), ownedProjectionUpdate{Kind: &kind, ToolCallID: id, RawInput: json.RawMessage(`{"path":"` + id + `.go"}`)}, &methods.ConversationSummaryChanged{})
		}))
	}
}

func TestProjectPromptTitlesUseAvailableSpace(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	prompt := strings.Repeat("A longer project conversation title ", 5) + "end"
	short := limitOwnedText(prompt, 80)
	for _, tc := range []struct{ id, workspace, title, nickname, want string }{
		{"project", "/repo", "New conversation", "", prompt},
		{"legacy", "/repo", short, "", prompt},
		{"renamed", "/repo", short, "my title", short},
		{"provider", "/repo", "Other title...", "", "Other title..."},
		{"chat", chatWorkspacePath, "New conversation", "", short},
	} {
		t.Run(tc.id, func(t *testing.T) {
			require.NoError(t, s.store.UpsertConversation(ctx, methods.ACPNavConversation{ID: tc.id, WorkspacePath: tc.workspace, Cwd: "/repo", AgentServer: "agent", SessionID: tc.id, Title: tc.title, Nickname: tc.nickname}))
			require.NoError(t, s.EnrollOwned(ctx, tc.id, nil))
			require.NoError(t, s.OwnedWrite(ctx, tc.id, func(tx *OwnedTx) error {
				projectTestEvent(t, tx, "userMessage", methods.ConversationUserMessage{Text: prompt}, false)
				return nil
			}))
			state, err := s.listWithLiveStatus(ctx)
			require.NoError(t, err)
			for _, row := range state.Conversations {
				if row.ID == tc.id {
					assert.Equal(t, tc.want, row.Title)
					assert.Equal(t, tc.nickname, row.Nickname)
					return
				}
			}
			t.Fatal("missing conversation")
		})
	}
}

func TestOwnedDraftTitleResetMatchesBindingAndPriorTitle(t *testing.T) {
	s := projectionServer(t)
	s.SetOwnedProjectionHooks(OwnedProjectionHooks{})
	ctx := t.Context()
	const id = "project-chat"
	require.NoError(t, s.store.UpsertConversation(ctx, methods.ACPNavConversation{ID: id, AgentServer: "agent", SessionID: "s", Title: "New conversation", WorkspacePath: "/project", Cwd: "/project"}))
	require.NoError(t, s.EnrollOwned(ctx, id, nil))
	require.NoError(t, s.OwnedWrite(ctx, id, func(tx *OwnedTx) error {
		_, err := tx.Append("userMessage", methods.ConversationUserMessage{Text: "First prompt"})
		require.NoError(t, err)
		for _, stale := range []methods.ConversationDraftTitleReset{{SessionID: "other", ExpectedTitle: "First prompt"}, {SessionID: "s", ExpectedTitle: "stale"}} {
			require.NoError(t, tx.ApplyOwnedDraftTitleReset(stale))
			c, err := tx.projectionConversation()
			require.NoError(t, err)
			assert.Equal(t, "First prompt", c.title)
		}
		require.NoError(t, tx.ApplyOwnedDraftTitleReset(methods.ConversationDraftTitleReset{SessionID: "s", ExpectedTitle: "First prompt"}))
		_, err = tx.Append("userMessage", methods.ConversationUserMessage{Text: "Later prompt"})
		return err
	}))
	out, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	require.Len(t, out.Summaries, 1)
	assert.Equal(t, "New conversation", out.Summaries[0].Title)
}

func TestOwnedProjectionReadAfterCommit(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	require.NoError(t, s.store.UpsertConversation(ctx, methods.ACPNavConversation{
		ID: "chat", Title: "New conversation", AgentServer: "devin", SessionID: "session", Cwd: "/workspace", WorkspacePath: "/workspace",
		Metadata: json.RawMessage(`{"sessionConfig":{"selections":{"model":"chosen"},"modeId":null},"preserve":true}`),
	}))
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	initial, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	require.Len(t, initial.Summaries, 1)
	wake, stop := s.WatchOwnedAppends("chat")
	defer stop()
	unrelated, stopOther := s.WatchOwnedAppends("other")
	defer stopOther()
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		projectTestEvent(t, tx, "turnStarted", methods.ConversationTurnStarted{TurnID: "turn"}, false)
		projectTestEvent(t, tx, "userMessage", methods.ConversationUserMessage{Text: "First   prompt"}, false)
		other, readErr := s.OwnedOverview(ctx, nil, nil)
		require.NoError(t, readErr)
		assert.Equal(t, initial, other)
		select {
		case <-wake:
			t.Fatal("wake occurred before commit")
		default:
		}
		return nil
	}))
	select {
	case <-wake:
	default:
		t.Fatal("committed update did not wake readers")
	}
	select {
	case <-unrelated:
		t.Fatal("unrelated conversation woke on commit")
	default:
	}
	running, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	require.Len(t, running.Summaries, 1)
	assert.Greater(t, running.Revision, initial.Revision)
	assert.Equal(t, "First prompt", running.Summaries[0].Title)
	assert.Equal(t, "running", running.Summaries[0].LiveStatus)
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		for _, u := range []string{
			`{"sessionUpdate":"agent_message_chunk","messageId":"1","content":{"type":"text","text":"**Tit"}}`,
			`{"sessionUpdate":"agent_message_chunk","messageId":"1","content":{"type":"text","text":"le: Agent title**\n\nAnswer"}}`,
			`{"sessionUpdate":"tool_call","toolCallId":"read","kind":"read","title":"Read main","locations":[{"path":"/workspace/main.go"}]}`,
			`{"sessionUpdate":"tool_call","toolCallId":"edit","kind":"edit","title":"Edit main","rawInput":{"filePath":"/workspace/old.go"}}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"edit","locations":[{"path":"/workspace/main.go"}]}`,
		} {
			projectTestEvent(t, tx, "acp", projectionTestFrame("session", u), false)
		}
		projectTestEvent(t, tx, "turnEnded", methods.ConversationTurnEnded{TurnID: "turn", Status: "completed"}, false)
		return nil
	}))
	completed, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	item := completed.Summaries[0]
	assert.Positive(t, item.UnreadThrough)
	assert.Equal(t, "idle", item.LiveStatus)
	assert.Equal(t, "Agent title", item.Title)
	nav, err := s.List(ctx, nil, nil)
	require.NoError(t, err)
	require.Len(t, nav.Conversations, 1)
	require.NotNil(t, nav.Conversations[0].LiveStatus)
	assert.True(t, nav.Conversations[0].LiveStatus.Unread)
	assert.JSONEq(t, `{"processes":["Edit main","Read main"],"explored":["main.go"],"edited":[{"fileName":"main.go","filePath":"main.go"}],"sessionConfig":{"selections":{"model":"chosen"},"modeId":null},"preserve":true}`, string(nav.Conversations[0].Metadata))
	require.NoError(t, s.store.RenameConversation(ctx, "chat", "Explicit name", ""))
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		projectTestEvent(t, tx, "acp", projectionTestFrame("session", `{"sessionUpdate":"session_info_update","title":"New agent title"}`), false)
		projectTestEvent(t, tx, "turnEnded", methods.ConversationTurnEnded{TurnID: "turn2", Status: "completed"}, false)
		return nil
	}))
	p := methods.ConversationMarkRead{ConversationCommand: methods.ConversationCommand{ConversationID: "chat", CommandID: uuid.NewString()}, ThroughSeq: item.UnreadThrough}
	ack, err := s.MarkOwnedRead(ctx, p)
	require.NoError(t, err)
	repeat, err := s.MarkOwnedRead(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, ack, repeat)
	state, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	item = state.Summaries[0]
	assert.Greater(t, item.UnreadThrough, p.ThroughSeq)
	assert.Equal(t, "Explicit name", item.Title)
	p.CommandID, p.ThroughSeq = uuid.NewString(), item.UnreadThrough
	_, err = s.MarkOwnedRead(ctx, p)
	require.NoError(t, err)
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		projectTestEvent(t, tx, "turnEnded", methods.ConversationTurnEnded{TurnID: "turn3", Status: "completed"}, true)
		return nil
	}))
	status, enabled, err := s.OwnedConversationLiveStatus(ctx, "chat")
	require.NoError(t, err)
	assert.True(t, enabled)
	assert.Nil(t, status)
	// A viewed completion has no live status, but still determines Home recency.
	nav, err = s.List(ctx, nil, nil)
	require.NoError(t, err)
	require.Len(t, nav.Conversations, 1)
	var endedAt string
	require.NoError(t, s.store.db.QueryRowContext(ctx, `SELECT at FROM conversation_events
 WHERE conversation_id='chat' AND kind='turnEnded' ORDER BY seq DESC LIMIT 1`).Scan(&endedAt))
	assert.Equal(t, endedAt, nav.Conversations[0].LastTurnEndedAt)
}

func TestOwnedProjectionReadDescendantsAndWaiting(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	for _, id := range []string{"parent", "child", "pending", "elsewhere"} {
		cwd := "/workspace"
		if id == "elsewhere" {
			cwd = "/other"
		}
		require.NoError(t, s.store.UpsertConversation(ctx, methods.ACPNavConversation{ID: id, Title: id, AgentServer: "devin", WorkspacePath: cwd, Cwd: cwd}))
		require.NoError(t, s.EnrollOwned(ctx, id, func(tx *OwnedTx) error {
			if id != "parent" {
				if err := tx.SetControlRecord("conversation/"+id, map[string]string{"parentId": "parent"}); err != nil {
					return err
				}
			}
			projectTestEvent(t, tx, "turnEnded", methods.ConversationTurnEnded{TurnID: "turn", Status: "completed"}, false)
			if id == "pending" {
				approval := methods.ConversationApprovalRequestedV2{
					Approval: methods.ACPApproval{AgentServer: "devin", SessionID: "s", Kind: "permission", ID: "call"}, Generation: "3",
				}
				seq, err := tx.Append("approvalRequested", approval)
				if err != nil {
					return err
				}
				_, err = tx.tx.ExecContext(ctx, `INSERT INTO owned_approvals VALUES(?,?,?)`, id, "call", seq)
				return err
			}
			return nil
		}))
	}
	head, _, err := s.OwnedV2Page(ctx, "parent", 0, 1)
	require.NoError(t, err)
	_, err = s.MarkOwnedRead(ctx, methods.ConversationMarkRead{ConversationCommand: methods.ConversationCommand{
		ConversationID: "parent", CommandID: uuid.NewString(),
	}, ThroughSeq: head})
	require.NoError(t, err)
	for _, id := range []string{"parent", "child", "pending", "elsewhere"} {
		status, enabled, err := s.OwnedConversationLiveStatus(ctx, id)
		require.NoError(t, err)
		require.True(t, enabled)
		switch id {
		case "parent", "child":
			assert.Nil(t, status)
		case "pending":
			require.NotNil(t, status)
			assert.True(t, status.WaitingForUser)
			assert.False(t, status.Unread)
		case "elsewhere":
			require.NotNil(t, status)
			assert.True(t, status.Unread)
		}
	}
	overview, err := s.OwnedOverview(ctx, nil, func(id, _ string) bool { return id == "pending" })
	require.NoError(t, err)
	require.Len(t, overview.Summaries, 1)
	require.Len(t, overview.Pending, 1)
	assert.Equal(t, "pending", overview.Pending[0].ConversationID)
	assert.Equal(t, "3", overview.Pending[0].Generation)
}

func TestOwnedProjectionInspectAndRevision(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	for range methods.ConversationPageSize + 1 {
		seedOwnedRow(t, s, uuid.NewString())
	}
	// A hidden row sorts onto the continuation page.
	require.NoError(t, s.store.UpsertConversation(ctx, methods.ACPNavConversation{ID: "zz-hidden", AgentServer: "local", WorkspacePath: "/repo"}))
	visible := func(_, agent string) bool { return agent == "fixture" }
	page, err := s.OwnedOverview(ctx, nil, visible)
	require.NoError(t, err)
	require.Len(t, page.Summaries, methods.ConversationPageSize)
	require.NotNil(t, page.NextCursor)
	second, err := s.OwnedOverview(ctx, page.NextCursor, visible)
	require.NoError(t, err)
	require.Len(t, second.Summaries, 1)
	assert.Equal(t, page.Revision, second.Revision)
	id := second.Summaries[0].ConversationID
	require.NoError(t, s.EnrollOwned(ctx, id, nil))
	require.NoError(t, s.OwnedWrite(ctx, id, func(tx *OwnedTx) error {
		_, err := tx.Append("sessionState", map[string]any{"readOnly": true})
		return err
	}))
	_, err = s.OwnedOverview(ctx, page.NextCursor, nil)
	require.ErrorIs(t, err, ErrOwnedImportStale)
	var oldAt, oldTitle string
	require.NoError(t, s.store.db.QueryRow("SELECT touched_at,title FROM conversations WHERE id=?", id).Scan(&oldAt, &oldTitle))
	require.NoError(t, s.OwnedWrite(ctx, id, func(tx *OwnedTx) error {
		projectTestEvent(t, tx, "turnStarted", methods.ConversationTurnStarted{TurnID: "readonly"}, false)
		projectTestEvent(t, tx, "acp", projectionTestFrame("s", `{"sessionUpdate":"session_info_update","title":"should be ignored"}`), false)
		projectTestEvent(t, tx, "turnEnded", methods.ConversationTurnEnded{TurnID: "readonly", Status: "completed"}, false)
		change, err := tx.ProjectOwnedImportTitle("also ignored")
		require.NoError(t, err)
		assert.Nil(t, change)
		return nil
	}))
	only, err := s.OwnedOverview(ctx, nil, func(candidate, _ string) bool { return candidate == id })
	require.NoError(t, err)
	require.Len(t, only.Summaries, 1)
	assert.Equal(t, oldTitle, only.Summaries[0].Title)
	assert.True(t, only.Summaries[0].ReadOnly)
	assert.Zero(t, only.Summaries[0].UnreadThrough)
	var at string
	require.NoError(t, s.store.db.QueryRow("SELECT touched_at FROM conversations WHERE id=?", id).Scan(&at))
	assert.Equal(t, oldAt, at)
}

func TestOwnedProjectionKilledBeforeNotify(t *testing.T) {
	const childPath = "CAMBER_TEST_4E_PROJECTION_CHILD"
	ctx := t.Context()
	if path := os.Getenv(childPath); path != "" {
		s := projectionFile(t, path)
		require.NoError(t, s.store.UpsertConversation(ctx, methods.ACPNavConversation{ID: "crash", AgentServer: "agent", Title: "New conversation", Cwd: "/tmp", WorkspacePath: "/tmp"}))
		require.NoError(t, s.EnrollOwned(ctx, "crash", nil))
		require.NoError(t, s.OwnedWrite(ctx, "crash", func(tx *OwnedTx) error {
			projectTestEvent(t, tx, "userMessage", methods.ConversationUserMessage{Text: "Durable title"}, false)
			projectTestEvent(t, tx, "turnEnded", methods.ConversationTurnEnded{TurnID: "turn", Status: "completed"}, false)
			return nil
		}))
		// Exit between the durable transaction and any transport publisher.
		os.Exit(27)
	}
	path := filepath.Join(t.TempDir(), "private", "nav.db")
	child := exec.Command(os.Args[0], "-test.run=^TestOwnedProjectionKilledBeforeNotify$")
	child.Env = append(os.Environ(), childPath+"="+path)
	output, err := child.CombinedOutput()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "%s", output)
	require.Equal(t, 27, exit.ExitCode(), "%s", output)
	s := projectionFile(t, path)
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	overview, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	require.Len(t, overview.Summaries, 1)
	assert.Positive(t, overview.Revision)
	assert.Equal(t, "Durable title", overview.Summaries[0].Title)
	assert.Positive(t, overview.Summaries[0].UnreadThrough)
}

func projectionServer(t *testing.T) *Server {
	t.Helper()
	s := newTestServer(t, t.Context())
	require.NoError(t, s.EnableOwnedSchema(t.Context()))
	require.NoError(t, s.EnableOwnedProjections(t.Context()))
	return s
}

func projectionFile(t *testing.T, path string) *Server {
	t.Helper()
	store, err := OpenOwned(t.Context(), path)
	require.NoError(t, err)
	s := NewServer()
	s.SetStore(store)
	require.NoError(t, s.EnableOwnedProjections(t.Context()))
	return s
}

// The fake append seam models the v2-only hooks without changing the shared
// stream implementation owned by integration.
func projectTestEvent(t *testing.T, tx *OwnedTx, kind string, body any, viewed bool) {
	t.Helper()
	raw, err := json.Marshal(body)
	require.NoError(t, err)
	seq, err := tx.Append(kind, json.RawMessage(raw))
	require.NoError(t, err)
	require.NoError(t, tx.ApplyOwnedAppend(kind, seq, raw, viewed))
}

func projectionTestFrame(session, update string) json.RawMessage {
	params, _ := json.Marshal(map[string]any{"sessionId": session, "update": json.RawMessage(update)})
	return json.RawMessage(`{"jsonrpc":"2.0","method":"session/update","params":` + string(params) + `}`)
}

func TestOwnedProjectionStorageRollback(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "full")
	require.NoError(t, s.EnrollOwned(ctx, "full", nil))
	before, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	s.store.db.SetMaxOpenConns(1)
	count := storageCount(t, s.store, "PRAGMA page_count")
	require.NoError(t, s.store.db.QueryRow("PRAGMA max_page_count="+strconv.Itoa(count)).Scan(new(int)))
	wake := s.OwnedAppendWake()
	err = s.OwnedWrite(ctx, "full", func(tx *OwnedTx) error {
		projectTestEvent(t, tx, "userMessage", methods.ConversationUserMessage{Text: "Must roll back"}, false)
		if err := tx.PutReceipt("failed", "digest", "pending", nil); err != nil {
			return err
		}
		if err := tx.checkPayloadSpace(2 << 20); err == nil {
			return errors.New("payload unexpectedly fits")
		} else {
			return err
		}
	})
	require.ErrorIs(t, err, ErrOwnedStorageFull)
	after, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Zero(t, storageCount(t, s.store, "SELECT count(*) FROM conversation_events"))
	assert.Zero(t, storageCount(t, s.store, "SELECT count(*) FROM conversation_receipts"))
	select {
	case <-wake:
		t.Fatal("rollback woke readers")
	default:
	}
	var ignored string
	require.ErrorIs(t, s.store.db.QueryRow("SELECT kind FROM conversation_events").Scan(&ignored), sql.ErrNoRows)
}

func TestOwnedProjectionImportMetadataKeepsRecency(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	const id = "adopt"
	const originalTime = "2025-03-07T12:00:00.000Z"
	require.NoError(t, s.store.UpsertConversation(ctx, methods.ACPNavConversation{
		ID: id, Title: "Original", AgentServer: "agent", SessionID: "s", WorkspacePath: "/workspace", Cwd: "/workspace", UpdatedAt: originalTime,
	}))
	var oldTouch string
	require.NoError(t, s.store.db.QueryRow("SELECT touched_at FROM conversations WHERE id=?", id).Scan(&oldTouch))
	attempt, err := s.BeginOwnedImport(ctx, id, methods.ConversationBindingIdentity{LegID: "leg", AgentServer: "agent", SessionID: "s"}, 0, false)
	require.NoError(t, err)
	frames := []json.RawMessage{
		projectionTestFrame("s", `{"sessionUpdate":"tool_call","toolCallId":"one","kind":"read","title":"Read replayed file","locations":[{"path":"/workspace/doc.md"}]}`),
		projectionTestFrame("s", `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"visible replay"}}`),
	}
	require.NoError(t, attempt.Stage(ctx, 0, frames))
	require.NoError(t, attempt.Promote(ctx, int64(len(frames)), "/workspace", nil, func(tx *OwnedTx, r *methods.ConversationSeqRange) error {
		require.NotNil(t, r)
		change, err := tx.ProjectOwnedImportRange(r.FirstSeq, r.LastSeq)
		require.NoError(t, err)
		require.NotNil(t, change)
		_, err = tx.Append(methods.ConversationKindSummaryChanged, change)
		require.NoError(t, err)
		change, err = tx.ProjectOwnedImportTitle("Sanitized replay title")
		require.NoError(t, err)
		require.NotNil(t, change)
		_, err = tx.Append(methods.ConversationKindSummaryChanged, change)
		return err
	}))
	state, err := s.OwnedOverview(ctx, nil, nil)
	require.NoError(t, err)
	require.Len(t, state.Summaries, 1)
	assert.Equal(t, "Sanitized replay title", state.Summaries[0].Title)
	require.NotNil(t, state.Summaries[0].Binding)
	assert.Equal(t, "leg", state.Summaries[0].Binding.LegID)
	assert.Zero(t, state.Summaries[0].UnreadThrough)
	var touch, updated, metadata string
	require.NoError(t, s.store.db.QueryRow("SELECT touched_at,updated_at,metadata_json FROM conversations WHERE id=?", id).Scan(&touch, &updated, &metadata))
	assert.Equal(t, oldTouch, touch)
	assert.Equal(t, originalTime, updated)
	assert.JSONEq(t, `{"processes":["Read replayed file"],"explored":["doc.md"],"edited":[]}`, metadata)
}

func TestOwnedCreateWhileStreaming(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	s := projectionFile(t, filepath.Join(dir, "nav.db"))
	defer s.store.Close()
	s.SetOwnedProjectionHooks(OwnedProjectionHooks{})
	create := func(id string) error {
		if err := s.store.UpsertConversation(ctx, methods.ACPNavConversation{
			ID: id, WorkspacePath: "/project", AgentServer: "agent", SessionID: id,
		}); err != nil {
			return err
		}
		if err := s.EnrollOwned(ctx, id, nil); err != nil {
			return err
		}
		return s.SetConversationConfig(ctx, id, "agent", id, json.RawMessage(`{}`), nil)
	}
	require.NoError(t, create("stream"))
	done := make(chan error, 1)
	go func() {
		for range 160 {
			err := s.OwnedWrite(ctx, "stream", func(tx *OwnedTx) error {
				_, err := tx.Append("userMessage", methods.ConversationUserMessage{Text: "chunk"})
				return err
			})
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := range 80 {
		if !assert.NoError(t, create("chat-"+strconv.Itoa(i))) {
			break
		}
	}
	require.NoError(t, <-done)
}

func TestIdleAppendInvalidatesOverview(t *testing.T) {
	s, add := newTurnPageTestServer(t)
	before, err := s.OwnedOverviewRevision(t.Context())
	require.NoError(t, err)
	add("acp", `{"method":"session/update","params":{"update":{"sessionUpdate":"usage_update"}}}`)
	after, err := s.OwnedOverviewRevision(t.Context())
	require.NoError(t, err)
	assert.Greater(t, after, before)
}
