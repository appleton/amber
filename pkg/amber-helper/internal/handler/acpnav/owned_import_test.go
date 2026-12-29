package acpnav

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
)

const importFrame = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","unknown":12345678901234567890}}`

func TestPeerStreamPoll(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "nav.db")
	writer, reader := openImportServer(t, path), openImportServer(t, path)
	for _, id := range []string{"chat", "other"} {
		seedOwnedRow(t, writer, id)
		require.NoError(t, writer.EnrollOwned(ctx, id, nil))
	}
	wake, stop := reader.WatchOwnedAppends("chat")
	defer stop()
	other, stopOther := reader.WatchOwnedAppends("other")
	defer stopOther()
	previous := reader.pollOwnedStreamHeads(ctx, nil)
	require.Len(t, wake, 1)
	<-wake
	require.Len(t, other, 1)
	<-other
	require.NoError(t, writer.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		_, err := tx.Append("acp", json.RawMessage(importFrame))
		return err
	}))
	previous = reader.pollOwnedStreamHeads(ctx, previous)
	require.Len(t, wake, 1)
	<-wake
	require.Empty(t, other)
	_, err := writer.store.db.ExecContext(ctx, "DELETE FROM conversations WHERE id='chat'")
	require.NoError(t, err)
	reader.pollOwnedStreamHeads(ctx, previous)
	require.Len(t, wake, 1, "peer deletion must wake even without an appended event")
	require.Empty(t, other)
}

func TestOwnedImportTwoAdopters(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "nav.db")
	first, second := openImportServer(t, path), openImportServer(t, path)
	seedImportSource(t, first)
	type result struct {
		a   *OwnedImport
		err error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	for i, s := range []*Server{first, second} {
		go func(i int, s *Server) {
			<-start
			b := importBinding()
			b.LegID = fmt.Sprint("leg-", i)
			a, err := s.BeginOwnedImport(ctx, "chat", b, 0, false)
			results <- result{a, err}
		}(i, s)
	}
	close(start)
	var a *OwnedImport
	for range 2 {
		r := <-results
		if r.err != nil {
			require.ErrorIs(t, r.err, ErrOwnedImportBusy)
		} else {
			require.Nil(t, a)
			a = r.a
		}
	}
	require.NotNil(t, a)
	frames := []json.RawMessage{json.RawMessage(importFrame)}
	require.NoError(t, a.Stage(ctx, 0, frames))
	require.ErrorIs(t, a.Stage(ctx, 0, frames), ErrOwnedImportStale)
	require.ErrorIs(t, a.Promote(ctx, 0, "/repo", nil, nil), ErrOwnedImportStale)
	require.NoError(t, a.Abort(ctx))
	b := a.binding
	next, err := second.BeginOwnedImport(ctx, "chat", b, 0, false)
	require.NoError(t, err)
	require.NoError(t, a.Abort(ctx))
	require.ErrorIs(t, a.Stage(ctx, 0, frames), ErrOwnedImportStale)
	require.Error(t, next.Stage(ctx, 0, []json.RawMessage{frames[0], json.RawMessage(`{"jsonrpc":"2.0","method":"future","params":{"sessionId":"other"}}`)}))
	require.NoError(t, next.Stage(ctx, 0, frames))
	injected := errors.New("config projection failed")
	require.ErrorIs(t, next.Promote(ctx, 1, "/repo", nil, func(*OwnedTx, *methods.ConversationSeqRange) error { return injected }), injected)
	_, _, err = first.OwnedInspectPage(ctx, "chat", 0, 1)
	require.ErrorIs(t, err, ErrOwnedNotFound)
	wake := second.OwnedAppendWake()
	require.NoError(t, next.Promote(ctx, 1, "/repo", nil, func(tx *OwnedTx, r *methods.ConversationSeqRange) error {
		assert.Equal(t, &methods.ConversationSeqRange{FirstSeq: 2, LastSeq: 2}, r)
		return tx.SetControlRecord("conversation/chat", map[string]string{"id": "chat"})
	}))
	select {
	case <-wake:
	default:
		require.Fail(t, "reader did not wake after promotion")
	}
	_, err = first.BeginOwnedImport(ctx, "chat", b, 0, false)
	require.ErrorIs(t, err, ErrOwnedImportStale)
	got, revision, err := first.OwnedImportBinding(ctx, "chat")
	require.NoError(t, err)
	assert.Equal(t, &b, got)
	assert.EqualValues(t, 1, revision)
	head, page, err := first.OwnedHeadPage(ctx, "chat", 0, 128)
	require.NoError(t, err)
	require.Len(t, page, 3)
	assert.EqualValues(t, 3, head)
	assert.Equal(t, importFrame, string(page[1].Data))
	// A later revalidation loses its reservation if another writer advanced the log.
	rebase, err := first.BeginOwnedImport(ctx, "chat", b, 1, false)
	require.NoError(t, err)
	require.NoError(t, second.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		_, err := tx.Append("summaryChanged", map[string]any{"changedFields": []string{"title"}})
		return err
	}))
	require.ErrorIs(t, rebase.Promote(ctx, 0, "/repo", nil, nil), ErrOwnedImportStale)
	require.NoError(t, rebase.Abort(ctx))
}

func TestOwnedImportBindingChanged(t *testing.T) {
	ctx := t.Context()
	s := openImportServer(t, filepath.Join(t.TempDir(), "nav.db"))
	seedImportSource(t, s)
	b := importBinding()
	first, err := s.BeginOwnedImport(ctx, "chat", b, 0, false)
	require.NoError(t, err)
	require.NoError(t, first.Promote(ctx, 0, "/repo", nil, nil))
	stale, err := s.BeginOwnedImport(ctx, "chat", b, 1, false)
	require.NoError(t, err)
	_, err = s.store.db.Exec("UPDATE conversations SET session_id='new' WHERE id='chat'")
	require.NoError(t, err)
	require.ErrorIs(t, stale.Promote(ctx, 0, "/repo", nil, nil), ErrOwnedImportStale)
	require.NoError(t, stale.Abort(ctx))
	got, revision, err := s.OwnedImportBinding(ctx, "chat")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.EqualValues(t, 1, revision)
	b.LegID, b.SessionID = "new-leg", "new"
	_, err = s.BeginOwnedImport(ctx, "chat", b, 0, false)
	require.ErrorIs(t, err, ErrOwnedImportStale)
	next, err := s.BeginOwnedImport(ctx, "chat", b, 1, false)
	require.NoError(t, err)
	require.NoError(t, next.Promote(ctx, 0, "/repo", nil, nil))
	got, revision, err = s.OwnedImportBinding(ctx, "chat")
	require.NoError(t, err)
	assert.Equal(t, &b, got)
	assert.EqualValues(t, 2, revision)
}

// The child dies after committing private frames, with no Go cleanup.
func TestOwnedImportKilledMidLoad(t *testing.T) {
	ctx := t.Context()
	const env = "AMBER_TEST_IMPORT_CHILD_PATH"
	if path := identity.Getenv(env); path != "" {
		s := openImportServer(t, path)
		a, err := s.BeginOwnedImport(ctx, "chat", importBinding(), 0, false)
		require.NoError(t, err)
		require.NoError(t, a.Stage(ctx, 0, []json.RawMessage{json.RawMessage(importFrame)}))
		fmt.Println("staged")
		_, _ = bufio.NewReader(os.Stdin).ReadByte()
		return
	}
	path := filepath.Join(t.TempDir(), "nav.db")
	parent := openImportServer(t, path)
	seedImportSource(t, parent)
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOwnedImportKilledMidLoad$")
	cmd.Env = append(os.Environ(), env+"="+path)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	input, err := cmd.StdinPipe()
	require.NoError(t, err)
	defer input.Close()
	require.NoError(t, cmd.Start())
	defer cmd.Process.Kill()
	line, err := bufio.NewReader(out).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "staged\n", line)
	require.NoError(t, cmd.Process.Kill())
	require.Error(t, cmd.Wait())
	s := openImportServer(t, path)
	_, _, err = s.OwnedInspectPage(ctx, "chat", 0, 1)
	require.ErrorIs(t, err, ErrOwnedNotFound)
	_, err = s.BeginOwnedImport(ctx, "chat", importBinding(), 0, false)
	require.ErrorIs(t, err, ErrOwnedImportBusy)
	for range 2 {
		require.NoError(t, s.DiscardOwnedImports(ctx))
	}
	var n int
	require.NoError(t, s.store.db.QueryRow("SELECT count(*) FROM owned_import_frames").Scan(&n))
	assert.Zero(t, n)
	retry, err := s.BeginOwnedImport(ctx, "chat", importBinding(), 0, false)
	require.NoError(t, err)
	require.NoError(t, retry.Promote(ctx, 0, "/repo", nil, nil))
	head, page, err := s.OwnedHeadPage(ctx, "chat", 0, 128)
	require.NoError(t, err)
	require.Len(t, page, 2)
	assert.EqualValues(t, 2, head)
	assert.Contains(t, string(page[1].Data), `"historyState":"empty"`)
}

func TestOwnedImportArchivedInspect(t *testing.T) {
	ctx := t.Context()
	s := openImportServer(t, filepath.Join(t.TempDir(), "nav.db"))
	seedImportSource(t, s)
	require.NoError(t, s.store.archiveForTest(ctx, "/repo", "chat", "fixture", "s"))
	var before, after string
	readTouched := func(out *string) {
		require.NoError(t, s.store.db.QueryRow("SELECT touched_at FROM conversations WHERE archived=1 AND id='chat'").Scan(out))
	}
	readTouched(&before)
	_, err := s.BeginOwnedImport(ctx, "chat", importBinding(), 0, false)
	require.ErrorIs(t, err, ErrOwnedNotFound)
	a, err := s.BeginOwnedImport(ctx, "chat", importBinding(), 0, true)
	require.NoError(t, err)
	require.NoError(t, a.Stage(ctx, 0, []json.RawMessage{json.RawMessage(importFrame)}))
	require.NoError(t, a.Promote(ctx, 1, "/repo", nil, nil))
	readTouched(&after)
	assert.Equal(t, before, after)
	head, page, err := s.OwnedInspectPage(ctx, "chat", 1, 1)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.EqualValues(t, 3, head)
	assert.Equal(t, importFrame, string(page[0].Data))
	_, _, err = s.OwnedHeadPage(ctx, "chat", 0, 1)
	require.ErrorIs(t, err, ErrOwnedNotFound)
	require.ErrorIs(t, s.OwnedWrite(ctx, "chat", nil), ErrOwnedNotFound)
}

func TestOwnedImportFrozenRanges(t *testing.T) {
	ctx := t.Context()
	s := openImportServer(t, filepath.Join(t.TempDir(), "nav.db"))
	seedImportSource(t, s)
	const good = `{"startedAt":"a","endedAt":"b","startIndex":0,"endIndex":0,"extra":9}`
	const bad = `{"startedAt":"a","endedAt":"b","startIndex":0,"endIndex":1}`
	for _, leg := range []struct {
		id, events         string
		version, committed int
	}{
		{"first", `[{"eventKind":"agent_message","extra":1}]`, 1, 1},
		{"bad", `[{"eventKind":"invalid"}]`, 1, 1},
		{"newer", `[]`, 2, 1}, {"pending", `[]`, 1, 0},
	} {
		_, err := s.store.db.Exec(`INSERT INTO conversation_legs VALUES(?,'chat',0,'source',?,'fixture','s',?,?,?,?,'2026-01-01T00:00:00Z',?)`, leg.id, leg.id, leg.version, leg.events, "["+bad+","+good+",null]", `{"entries":[],"unknown":1}`, leg.committed)
		require.NoError(t, err)
	}
	a, err := s.BeginOwnedImport(ctx, "chat", importBinding(), 0, false)
	require.NoError(t, err)
	require.NoError(t, a.Promote(ctx, 0, "/repo", nil, nil))
	_, page, err := s.OwnedHeadPage(ctx, "chat", 0, 128)
	require.NoError(t, err)
	require.Len(t, page, 3)
	assert.Equal(t, methods.ConversationKindLegacyLeg, page[0].Kind)
	var leg methods.ConversationLegacyLeg
	require.NoError(t, json.Unmarshal(page[0].Data, &leg))
	assert.Equal(t, "first", leg.HandoffID)
	assert.Equal(t, importBinding(), leg.Target)
	require.Len(t, leg.Turns, 1)
	assert.JSONEq(t, good, string(leg.Turns[0]))
	require.Len(t, leg.Events, 1)
	assert.JSONEq(t, `{"eventKind":"agent_message","extra":1}`, string(leg.Events[0]))
	assert.Contains(t, string(page[0].Data), `"plan":{"entries":[],"unknown":1}`)
	history, err := s.store.ConversationHistory(ctx, "chat")
	require.NoError(t, err)
	assert.Len(t, history.Legs, 3)
}

func TestOwnedImport100k(t *testing.T) {
	ctx := t.Context()
	s := openImportServer(t, filepath.Join(t.TempDir(), "nav.db"))
	seedImportSource(t, s)
	a, err := s.BeginOwnedImport(ctx, "chat", importBinding(), 0, false)
	require.NoError(t, err)
	// Exercise SQLite's trigger path as on an elected writer. An unbounded
	// INSERT ... SELECT can spool the entire replay into a temp table here.
	s.store.db.SetMaxOpenConns(1)
	_, err = s.store.db.Exec(`PRAGMA temp_store=MEMORY;
		CREATE TRIGGER observe_import AFTER INSERT ON conversation_events WHEN NEW.kind='acp' BEGIN SELECT NEW.seq; END`)
	require.NoError(t, err)
	const total = 100000
	frames := make([]json.RawMessage, 200)
	for i := range frames {
		frames[i] = json.RawMessage(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","index":%d,"text":"%s"}}`, i, strings.Repeat("x", 512)))
	}
	var initial runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&initial)
	for i := 0; i < total; i += len(frames) {
		require.NoError(t, a.Stage(ctx, int64(i), frames))
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	assert.Less(t, before.HeapAlloc, initial.HeapAlloc+8<<20)
	require.NoError(t, a.Promote(ctx, total, "/repo", nil, nil))
	runtime.ReadMemStats(&after)
	// Even one Go copy of the frame column would be over 55 MiB.
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(8<<20))
	t.Logf("100k frames promoted with %d bytes of Go allocation", after.TotalAlloc-before.TotalAlloc)
	head, page, err := s.OwnedHeadPage(ctx, "chat", total-1, 3)
	require.NoError(t, err)
	require.Len(t, page, 3)
	assert.EqualValues(t, total+2, head)
	assert.Equal(t, frames[len(frames)-2], page[0].Data)
	assert.Equal(t, frames[len(frames)-1], page[1].Data)
	assert.Contains(t, string(page[2].Data), `"replayCount":100000`)
}

func openImportServer(t *testing.T, path string) *Server {
	t.Helper()
	store, err := Open(t.Context(), path)
	require.NoError(t, err)
	s := NewServer()
	s.SetStore(store)
	require.NoError(t, s.EnableOwnedSchema(t.Context()))
	t.Cleanup(func() { require.NoError(t, s.Close()) })
	return s
}

func seedImportSource(t *testing.T, s *Server) {
	t.Helper()
	require.NoError(t, s.store.UpsertConversation(t.Context(), methods.ACPNavConversation{ID: "chat", AgentServer: "fixture", SessionID: "s", WorkspacePath: "/repo"}))
}

func importBinding() methods.ConversationBindingIdentity {
	return methods.ConversationBindingIdentity{LegID: "leg", AgentServer: "fixture", SessionID: "s"}
}
