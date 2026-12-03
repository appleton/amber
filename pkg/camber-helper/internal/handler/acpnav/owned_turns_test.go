package acpnav

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOwnedTurnPages(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	appendRow := func(kind, data string) int64 {
		var seq int64
		require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error { var err error; seq, err = tx.Append(kind, json.RawMessage(data)); return err }))
		return seq
	}
	p := methods.ConversationReadTurns{StoreID: "store", ConversationID: "chat", Turns: 1}
	page := func(cursor string) methods.ConversationTurnPage {
		p.Cursor = cursor
		r, err := s.ReadOwnedTurns(ctx, p)
		require.NoError(t, err)
		return r
	}
	assert.Empty(t, page("").Events)
	appendRow("sessionBound", `{"legId":"a"}`)
	appendRow("configState", `{"options":[]}`)
	appendRow("turnStarted", `{"turnId":"1"}`)
	open := appendRow("approvalRequested", `{"approval":{"kind":"elicitation"}}`)
	closed := appendRow("approvalRequested", `{"approval":{"kind":"permission"}}`)
	appendRow("approvalResolved", fmt.Sprintf(`{"requestSeq":%d}`, closed))
	appendRow("queueChanged", `{"itemId":"q","action":"added","revision":1}`)
	appendRow("turnEnded", `{"turnId":"1"}`)
	short := page("")
	assert.Empty(t, short.PreviousCursor)
	assert.EqualValues(t, 1, short.FirstSeq)
	appendRow("handoffChanged", `{"phase":"staged"}`)
	start := appendRow("turnStarted", `{"turnId":"2"}`)
	tail := page("")
	require.Len(t, tail.Events, 1)
	assert.Equal(t, start, tail.Events[0].Seq)
	assert.Equal(t, start, tail.ThroughSeq)
	var kinds []string
	for _, e := range tail.Boundary {
		kinds = append(kinds, e.Kind)
		if e.Kind == "approvalRequested" {
			assert.Equal(t, open, e.Seq)
		}
	}
	assert.Equal(t, []string{"sessionBound", "configState", "approvalRequested", "queueChanged", "handoffChanged"}, kinds)
	require.NotEmpty(t, tail.PreviousCursor)
	for range 12 {
		appendRow("acp", fmt.Sprintf(`{"method":"session/update","padding":"%s"}`, strings.Repeat("a", 100000)))
	}
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		first, _, err := tx.fitTurnBytes([]int64{start, 3}, 1, start+12, 100000)
		require.NoError(t, err)
		assert.Equal(t, start, first, "keep the oversized head turn intact")
		return nil
	}))
	long := page("")
	require.NotEmpty(t, long.NextCursor)
	assert.Less(t, len(long.Events), 12)
	appendRow("turnEnded", `{"turnId":"2"}`)
	next := page(long.NextCursor)
	assert.Equal(t, long.ThroughSeq, next.ThroughSeq)
	assert.Equal(t, long.Events[len(long.Events)-1].Seq+1, next.FirstSeq)
	older := page(long.PreviousCursor)
	assert.Equal(t, start-1, older.ThroughSeq)
	assert.Empty(t, older.PreviousCursor)
	p.StoreID = "different"
	p.Cursor = long.PreviousCursor
	_, err := s.ReadOwnedTurns(ctx, p)
	assert.ErrorIs(t, err, ErrOwnedCursorAhead)
	p.Cursor = "!"
	_, err = s.ReadOwnedTurns(ctx, p)
	assert.ErrorIs(t, err, ErrOwnedCursorAhead)
	p.ConversationID = "absent"
	_, err = s.ReadOwnedTurns(ctx, p)
	assert.ErrorIs(t, err, ErrOwnedNotFound)
}

func TestOwnedTurnDependencies(t *testing.T) {
	for _, kind := range []string{"tool", "nearby tool", "compaction", "handoff"} {
		t.Run(kind, func(t *testing.T) {
			s := projectionServer(t)
			ctx := t.Context()
			seedOwnedRow(t, s, "chat")
			require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
			require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
				add := func(k, data string) { _, err := tx.Append(k, json.RawMessage(data)); require.NoError(t, err) }
				add("turnStarted", `{"turnId":"1"}`)
				add("turnEnded", `{"turnId":"1"}`)
				add("turnStarted", `{"turnId":"2"}`)
				switch kind {
				case "tool", "nearby tool":
					add("acp", `{"method":"session/update","params":{"update":{"sessionUpdate":"tool_call","toolCallId":"a"}}}`)
					if kind == "tool" {
						for range 520 {
							add("acp", `{"method":"session/update","params":{"update":{"sessionUpdate":"tool_call_update","toolCallId":"a"}}}`)
						}
					}
				case "compaction":
					add("acp", `{"method":"session/update","params":{"update":{"sessionUpdate":"compaction_update","compactionId":"a"}}}`)
				case "handoff":
					add("legacyLeg", `{"handoffId":"h","events":[{"eventKind":"user_message"}],"turns":[],"schemaVersion":1}`)
				}
				add("turnEnded", `{"turnId":"2"}`)
				add("turnStarted", `{"turnId":"3"}`)
				if kind == "tool" || kind == "nearby tool" {
					add("acp", `{"method":"session/update","params":{"update":{"sessionUpdate":"tool_call_update","toolCallId":"a"}}}`)
				}
				return nil
			}))
			p := methods.ConversationReadTurns{ConversationID: "chat", StoreID: "store", Turns: 1}
			page, err := s.ReadOwnedTurns(ctx, p)
			require.NoError(t, err)
			if kind == "handoff" {
				assert.EqualValues(t, 6, page.FirstSeq)
				require.Len(t, page.Boundary, 1)
				assert.Contains(t, string(page.Boundary[0].Data), `"events":[]`)
				p.Cursor = page.PreviousCursor
				older, err := s.ReadOwnedTurns(ctx, p)
				require.NoError(t, err)
				require.Len(t, older.Events, 5)
				assert.Contains(t, string(older.Events[3].Data), "user_message")
				p.PagedHistory = true
				paged, err := s.ReadOwnedTurns(ctx, p)
				require.NoError(t, err)
				assert.EqualValues(t, 3, paged.FirstSeq)
			} else if kind == "compaction" {
				assert.EqualValues(t, 6, page.FirstSeq)
				require.Len(t, page.Boundary, 1)
				assert.Contains(t, string(page.Boundary[0].Data), "compaction_update")
			} else {
				assert.EqualValues(t, 3, page.FirstSeq)
				// Once the newest turn ends, its late update to a tool in
				// a settled turn can be kept with the paged projection.
				require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
					_, err := tx.Append("turnEnded", json.RawMessage(`{"turnId":"3"}`))
					return err
				}))
				packed, err := s.ReadInitialTurns(ctx, p, true, true)
				require.NoError(t, err)
				if kind == "nearby tool" {
					assert.EqualValues(t, 3, packed.FirstSeq, "keep inexpensive related context")
				} else {
					assert.EqualValues(t, 526, packed.FirstSeq, "defer costly cross-turn patches")
				}
				assert.NotEmpty(t, packed.PreviousCursor)
				p.DeferSettledTools = true
				plain, err := s.ReadInitialTurns(ctx, p, true, false)
				require.NoError(t, err)
				assert.Equal(t, packed.FirstSeq, plain.FirstSeq)
			}
		})
	}
}

func TestBoundedInitialTurns(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	var starts []int64
	add := func(kind string, data any) int64 {
		var seq int64
		require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
			var err error
			seq, err = tx.Append(kind, data)
			return err
		}))
		return seq
	}
	add("sessionBound", map[string]string{"legId": "initial"})
	for i := range 5 {
		turn := map[string]string{"turnId": fmt.Sprint(i)}
		starts = append(starts, add("turnStarted", turn))
		add("userMessage", map[string]string{"text": strings.Repeat("a", 170000)})
		add("turnEnded", turn)
	}
	p := methods.ConversationReadTurns{ConversationID: "chat", StoreID: "s", Turns: 20}
	page, err := s.ReadInitialTurns(ctx, p, true, false)
	require.NoError(t, err)
	assert.Equal(t, starts[3], page.FirstSeq)
	require.Len(t, page.Boundary, 1)
	assert.Empty(t, page.Preview)
	turn := map[string]string{"turnId": "large"}
	add("turnStarted", turn)
	last := add("userMessage", map[string]string{"text": strings.Repeat("b", 500000) + "ending"})
	page, err = s.ReadInitialTurns(ctx, p, true, false)
	require.NoError(t, err)
	assert.Equal(t, starts[4], page.FirstSeq, "running turn includes preceding complete turn")
	require.NotEmpty(t, page.Preview)
	tail := page.Preview[len(page.Preview)-1]
	assert.Equal(t, last, tail.Seq)
	assert.Contains(t, string(tail.Data), "ending")
	assert.Less(t, len(tail.Data), 8192)
}

func TestImportedPromptWindow(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	var last int64
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		add := func(kind string, data any) int64 {
			seq, err := tx.Append(kind, data)
			require.NoError(t, err)
			return seq
		}
		add("sessionBound", map[string]string{"legId": "one"})
		add("configState", map[string]any{"options": []any{}, "availableCommands": []any{map[string]string{"name": "command", "description": strings.Repeat("c", 70<<10)}}})
		for turn := range 8 {
			for chunk := range 150 {
				kind := "agent_message_chunk"
				if chunk == 0 {
					kind = "user_message_chunk"
				}
				event := map[string]any{"method": "session/update", "params": map[string]any{"update": map[string]any{"sessionUpdate": kind, "messageId": fmt.Sprint(turn), "content": map[string]string{"type": "text", "text": strings.Repeat("x", 1600)}}}}
				seq := add("acp", event)
				if chunk == 0 {
					last = seq
				}
			}
		}
		add("importCompleted", map[string]any{"legId": "one", "replayCount": 1200})
		return nil
	}))
	p := methods.ConversationReadTurns{ConversationID: "chat", StoreID: "s", Turns: 20}
	page, err := s.ReadInitialTurns(ctx, p, true, true)
	require.NoError(t, err)
	require.Equal(t, last, page.FirstSeq)
	require.Len(t, page.Boundary, 2)
	again, err := s.ReadInitialTurns(ctx, p, true, true)
	require.NoError(t, err)
	assert.Equal(t, page, again)
	require.NotEmpty(t, page.PackedEvents)
	assert.Less(t, len(page.PackedEvents), methods.ConversationFirstTailBytes)
	r, err := gzip.NewReader(bytes.NewReader(page.PackedEvents))
	require.NoError(t, err)
	defer r.Close()
	var events []methods.ConversationEvent
	require.NoError(t, json.NewDecoder(r).Decode(&events))
	require.Len(t, events, 151)
	assert.Equal(t, last, events[0].Seq)
	assert.Equal(t, page.ThroughSeq, events[150].Seq)
	p.Cursor = page.PreviousCursor
	older, err := s.ReadOwnedTurns(ctx, p)
	require.NoError(t, err)
	assert.Equal(t, last-1, older.ThroughSeq)
	assert.EqualValues(t, 1, older.FirstSeq)
}

func TestImportedPromptBoundaryKeepsSpanningMessage(t *testing.T) {
	s := projectionServer(t)
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(t.Context(), "chat", nil))
	require.NoError(t, s.OwnedWrite(t.Context(), "chat", func(tx *OwnedTx) error {
		chunk := func(kind, id string) int64 {
			seq, err := tx.Append("acp", map[string]any{"method": "session/update", "params": map[string]any{"update": map[string]any{
				"sessionUpdate": kind, "_meta": map[string]string{"camber/step_id": id}, "content": map[string]string{"type": "text", "text": "chunk"},
			}}})
			require.NoError(t, err)
			return seq
		}
		first := chunk("user_message_chunk", "first")
		chunk("agent_message_chunk", "continued")
		chunk("user_message_chunk", "interleaved")
		chunk("agent_message_chunk", "continued")
		last := chunk("user_message_chunk", "last")
		end, err := tx.Append("importCompleted", map[string]any{"replayCount": 5})
		require.NoError(t, err)
		starts, err := tx.importedPromptStarts(end, 20)
		require.NoError(t, err)
		assert.Equal(t, []int64{last, first}, starts)
		return nil
	}))
}

func TestTurnBoundaryReplay(t *testing.T) {
	for _, tc := range []string{"message", "external message", "external origin", "step", "child message", "child tool", "queue", "settled placements", "plan", "excerpt", "leg", "rebase"} {
		t.Run(tc, func(t *testing.T) {
			s := projectionServer(t)
			seedOwnedRow(t, s, "chat")
			require.NoError(t, s.EnrollOwned(t.Context(), "chat", nil))
			require.NoError(t, s.OwnedWrite(t.Context(), "chat", func(tx *OwnedTx) error {
				add := func(kind string, data string) int64 {
					seq, err := tx.Append(kind, json.RawMessage(data))
					require.NoError(t, err)
					return seq
				}
				acp := func(update string) int64 {
					return add("acp", `{"method":"session/update","params":{"update":`+update+`}}`)
				}
				add("turnStarted", `{"turnId":"0"}`)
				add("turnEnded", `{"turnId":"0"}`)
				prior := add("turnStarted", `{"turnId":"1"}`)
				msg := `{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"a"}}`
				if tc == "step" {
					msg = strings.Replace(msg, `"messageId":"m"`, `"_meta":{"camber/step_id":"m"}`, 1)
				}
				var revision int64
				switch tc {
				case "message", "step", "external message":
					acp(msg)
				case "external origin":
					raw := `{"method":"session/update","params":{"update":{"sessionUpdate":"tool_call","toolCallId":"a","rawOutput":"` + strings.Repeat("x", 300000) + `"}}}`
					seq := add("acp", raw)
					require.NoError(t, tx.ExternalizeOwnedPayload(seq, json.RawMessage(raw)))
				case "child message", "child tool":
					acp(`{"sessionUpdate":"tool_call","toolCallId":"a","_meta":{"claudeCode":{"subagent":true}}}`)
				case "queue":
					for i := range 200 {
						for _, action := range []string{"added", "started"} {
							revision = add("queueChanged", fmt.Sprintf(`{"commandId":"q%d","text":"queued","action":"%s"}`, i, action))
						}
					}
				case "settled placements":
					add("queueChanged", `{"itemId":"q0","commandId":"q0","text":"0","action":"added","revision":1}`)
					for i := 1; i <= 200; i++ {
						add("queueChanged", fmt.Sprintf(`{"itemId":"q%d","commandId":"q%d","text":"queued","action":"added","beforeItemId":"q%d","revision":%d}`, i, i, i-1, 2*i))
						add("queueChanged", fmt.Sprintf(`{"itemId":"q%d","commandId":"q%d","text":"queued","action":"started","revision":%d}`, i-1, i-1, 2*i+1))
					}
					revision = add("queueChanged", `{"itemId":"q200","commandId":"q200","text":"queued","action":"started","revision":402}`)
				case "plan":
					for _, entries := range []string{`[{"content":"A"},{"content":"B"}]`, `[{"content":"B"},{"content":"A"}]`} {
						acp(`{"sessionUpdate":"plan","entries":` + entries + `}`)
					}
				case "leg", "rebase":
					raw := `{"handoffId":"leg","events":[{"text":"` + strings.Repeat("X", 2<<20) + `"}],"turns":[]}`
					kind := "legacyLeg"
					if tc == "rebase" {
						kind = "historyRebased"
						raw = `{"revision":1,"legacyLegs":[` + raw + `]}`
					}
					seq := add(kind, raw)
					require.NoError(t, tx.ExternalizeOwnedPayload(seq, json.RawMessage(raw)))
				}
				add("turnEnded", `{"turnId":"1"}`)
				cut := add("turnStarted", `{"turnId":"2"}`)
				switch tc {
				case "external origin":
					acp(`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed"}`)
				case "message", "step":
					acp(msg)
				case "external message":
					raw := `{"method":"session/update","params":{"update":` + strings.Replace(msg, `"text":"a"`, `"text":"`+strings.Repeat("a", 300000)+`"`, 1) + `}}`
					seq := add("acp", raw)
					require.NoError(t, tx.ExternalizeOwnedPayload(seq, json.RawMessage(raw)))
				case "child message":
					acp(`{"sessionUpdate":"agent_message_chunk","_meta":{"claudeCode":{"parentToolUseId":"a"}},"content":{"type":"text","text":"child"}}`)
				case "child tool":
					acp(`{"sessionUpdate":"tool_call","toolCallId":"child","_meta":{"claudeCode":{"parentToolUseId":"a"}}}`)
				case "excerpt":
					add("userMessage", `{"text":"readable"}`)
					for i := range 3 {
						raw := fmt.Sprintf(`{"method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"image","data":"%s%d"}}}}`, strings.Repeat("X", 2<<20), i)
						seq := add("acp", raw)
						require.NoError(t, tx.ExternalizeOwnedPayload(seq, json.RawMessage(raw)))
					}
				}
				end := add("turnEnded", `{"turnId":"2"}`)
				// Withhold the chunks to detect any foreground attempt to hydrate.
				if tc == "excerpt" || tc == "leg" || tc == "rebase" {
					_, err := tx.tx.Exec("DELETE FROM owned_blob_chunks")
					require.NoError(t, err)
				}
				if tc == "excerpt" {
					preview, err := tx.turnExcerpt(cut, end)
					require.NoError(t, err)
					require.Len(t, preview, 1)
					assert.Contains(t, string(preview[0].Data), "readable")
					return nil
				}
				var excerpt int64
				first, seed, err := tx.turnBoundary(end, 1, true, true, false, &excerpt)
				require.NoError(t, err)
				switch tc {
				case "message", "step", "external message", "external origin", "child message", "child tool":
					assert.Equal(t, prior, first)
				case "leg", "rebase":
					require.Equal(t, cut, first)
					require.Len(t, seed, 1)
					assert.Contains(t, string(seed[0].Data), `"events":[]`)
					assert.Contains(t, string(seed[0].Data), `"handoffId":"leg"`)
				case "queue", "settled placements":
					require.Equal(t, cut, first)
					require.Len(t, seed, 2)
					assert.Equal(t, revision, seed[1].Seq)
					assert.Contains(t, string(seed[0].Data), `"added"`)
					assert.Contains(t, string(seed[1].Data), `"started"`)
				case "plan":
					require.Equal(t, cut, first)
					require.Len(t, seed, 1)
					// Full replay establishes A's position with the first plan.
					assert.Contains(t, string(seed[0].Data), `"entries":[{"content":"A"},{"content":"B"}]`)
				}
				return nil
			}))
		})
	}
}

// A queued item's original placement can depend on an item since removed.
// Keep the transitions needed for the surviving order and the next edit.
func TestTurnBoundaryQueueOrderAndRevision(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	var cut, edit int64
	var want []int64
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		add := func(kind string, data any) int64 {
			seq, err := tx.Append(kind, data)
			require.NoError(t, err)
			return seq
		}
		add("turnStarted", map[string]string{"turnId": "old"})
		_, err := tx.tx.Exec(`WITH RECURSIVE n(seq) AS (VALUES(2) UNION ALL SELECT seq+1 FROM n WHERE seq<8200)
 INSERT INTO conversation_events SELECT 'chat',seq,'now','userMessage','{"text":"old"}' FROM n`)
		require.NoError(t, err)
		var revision int64
		queue := func(id, action, before string) int64 {
			revision++
			data := map[string]any{"itemId": id, "commandId": id, "action": action, "text": id, "revision": revision}
			if id == "two" && action == "added" {
				data["content"] = []any{map[string]any{"type": "text", "text": "original content"}}
				data["options"] = map[string]any{"sandboxDefinitionId": "sandbox"}
			}
			if before != "" {
				data["beforeItemId"] = before
			}
			return add("queueChanged", data)
		}
		for i := range 200 {
			id := fmt.Sprint(i)
			queue(id, "added", "")
			queue(id, "started", "")
		}
		want = append(want, queue("anchor", "added", ""))
		want = append(want, queue("one", "added", ""))
		queue("two", "added", "")
		for range 151 {
			queue("two", "moved", "anchor")
		}
		want = append(want, queue("two", "moved", "anchor"))
		want = append(want, queue("anchor", "dropped", ""))
		add("turnEnded", map[string]string{"turnId": "old"})
		cut = add("turnStarted", map[string]string{"turnId": "new"})
		edit = queue("two", "edited", "")
		add("turnEnded", map[string]string{"turnId": "new"})
		return nil
	}))
	page, err := s.ReadInitialTurns(ctx, methods.ConversationReadTurns{ConversationID: "chat", StoreID: "store", Turns: 1}, true, true)
	require.NoError(t, err)
	require.Equal(t, cut, page.FirstSeq)
	require.Len(t, page.Boundary, len(want))
	for i, row := range page.Boundary {
		assert.Equal(t, want[i], row.Seq)
	}
	assert.Contains(t, string(page.Boundary[2].Data), `"action":"added"`)
	assert.Contains(t, string(page.Boundary[2].Data), `"content":[{"text":"original content","type":"text"}]`)
	assert.Contains(t, string(page.Boundary[2].Data), `"options":{"sandboxDefinitionId":"sandbox"}`)
	assert.Contains(t, string(page.Boundary[2].Data), `"beforeItemId":"anchor"`)
	require.Len(t, page.Events, 3)
	assert.Equal(t, edit, page.Events[1].Seq)
	assert.Contains(t, string(page.Boundary[3].Data), `"revision":556`)
	assert.Contains(t, string(page.Events[1].Data), `"revision":557`)
}

func TestTurnPagingProjectionUpgrade(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	_, err := s.store.db.Exec(`DROP TRIGGER owned_turn_import_cuts; DROP TABLE owned_turn_backfill; DROP TRIGGER owned_turn_insert_header; DROP TRIGGER owned_turn_externalize_links;
 DROP TABLE owned_turn_leg_headers; DROP TABLE owned_turn_external_links;`)
	require.NoError(t, err)
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		for _, row := range []struct{ kind, raw string }{
			{"legacyLeg", `{"handoffId":"frozen","events":[{"text":"` + strings.Repeat("x", 300000) + `"}],"turns":[]}`},
			{"acp", `{"method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"` + strings.Repeat("x", 300000) + `"}}}}`},
		} {
			seq, err := tx.Append(row.kind, json.RawMessage(row.raw))
			require.NoError(t, err)
			require.NoError(t, tx.ExternalizeOwnedPayload(seq, json.RawMessage(row.raw)))
		}
		return nil
	}))
	s.ownedUploadCipher = nil // writer re-opens the pre-upgrade store
	require.NoError(t, s.EnableOwnedProjections(ctx))
	var ready bool
	require.NoError(t, s.store.db.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='owned_turn_backfill')").Scan(&ready))
	require.True(t, ready, "writer readiness includes paging index installation")
	// Commands can arrive immediately while the background backfill is running.
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		_, err := tx.Append("userMessage", map[string]string{"text": "during upgrade"})
		return err
	}))
	require.Eventually(t, func() bool {
		var n int
		return s.store.db.QueryRow("SELECT count(*) FROM owned_turn_backfill").Scan(&n) == nil && n == 0
	}, 5*time.Second, time.Millisecond)
	var header, key string
	require.NoError(t, s.store.db.QueryRow("SELECT header FROM owned_turn_leg_headers").Scan(&header))
	assert.JSONEq(t, `{"handoffId":"frozen","events":[],"turns":[]}`, header)
	require.NoError(t, s.store.db.QueryRow("SELECT message_key FROM owned_turn_external_links").Scan(&key))
	assert.Equal(t, "agent_message_chunk:m", key)
}

func newTurnPageTestServer(t *testing.T) (*Server, func(kind, data string) int64) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	return s, func(kind, data string) int64 {
		var seq int64
		require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error { var err error; seq, err = tx.Append(kind, json.RawMessage(data)); return err }))
		return seq
	}
}

// One prompt_suggestion per turn, as claude-acp emits.
func TestClaudeSuggestionsKeepTailPage(t *testing.T) {
	for _, turns := range []int{140, 160} {
		s, add := newTurnPageTestServer(t)
		add("sessionBound", `{"legId":"a"}`)
		add("acp", `{"method":"_claude/sdkMessage","params":{"sessionId":"s","message":{"type":"active_goal","value":null}}}`)
		for i := range turns {
			add("turnStarted", fmt.Sprintf(`{"turnId":"%d"}`, i))
			add("userMessage", `{"text":"hi","commandId":"c","dispatch":"start"}`)
			add("acp", `{"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}`)
			add("acp", `{"method":"_claude/sdkMessage","params":{"sessionId":"s","message":{"type":"prompt_suggestion","suggestion":"next"}}}`)
			add("turnEnded", fmt.Sprintf(`{"turnId":"%d","status":"completed"}`, i))
		}
		page, err := s.ReadInitialTurns(t.Context(), methods.ConversationReadTurns{ConversationID: "chat", StoreID: "store", Turns: 20}, true, true)
		require.NoError(t, err)
		require.Greater(t, page.FirstSeq, int64(1))
		require.NotEmpty(t, page.PreviousCursor)
		require.Len(t, page.Boundary, 2)
		assert.Contains(t, string(page.Boundary[1].Data), "active_goal")

	}
}

func TestExternalToolKeepsTailPage(t *testing.T) {
	s, add := newTurnPageTestServer(t)
	add("sessionBound", `{"legId":"a"}`)
	for i := range 40 {
		add("turnStarted", fmt.Sprintf(`{"turnId":"%d"}`, i))
		if i == 2 {
			raw := `{"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"tool_call","toolCallId":"big","status":"completed","rawOutput":"` + strings.Repeat("x", 300<<10) + `"}}}`
			var seq int64
			require.NoError(t, s.OwnedWrite(t.Context(), "chat", func(tx *OwnedTx) error {
				var err error
				seq, err = tx.Append("acp", json.RawMessage(raw))
				require.NoError(t, err)
				return tx.ExternalizeOwnedPayload(seq, json.RawMessage(raw))
			}))
		}
		add("acp", `{"method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"ok"}}}}`)
		add("turnEnded", fmt.Sprintf(`{"turnId":"%d","status":"completed"}`, i))
	}
	page, err := s.ReadInitialTurns(t.Context(), methods.ConversationReadTurns{ConversationID: "chat", StoreID: "store", Turns: 20}, true, true)
	require.NoError(t, err)
	require.Greater(t, page.FirstSeq, int64(1))
	require.NotEmpty(t, page.PreviousCursor)
}

func TestWriterStartupWithCorruptHistoricalPayload(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(ctx, "chat", nil))
	_, err := s.store.db.Exec(`DROP TRIGGER owned_turn_import_cuts; DROP TABLE owned_turn_backfill; DROP TRIGGER owned_turn_insert_header; DROP TRIGGER owned_turn_externalize_links;
 DROP TABLE owned_turn_leg_headers; DROP TABLE owned_turn_external_links;`)
	require.NoError(t, err)
	raw := `{"method":"session/update","params":{"update":{"sessionUpdate":"agent_message_chunk","messageId":"m","content":{"type":"text","text":"` + strings.Repeat("x", 600000) + `"}}}}`
	require.NoError(t, s.OwnedWrite(ctx, "chat", func(tx *OwnedTx) error {
		seq, err := tx.Append("acp", json.RawMessage(raw))
		require.NoError(t, err)
		return tx.ExternalizeOwnedPayload(seq, json.RawMessage(raw))
	}))
	_, err = s.store.db.Exec(`DELETE FROM owned_blob_chunks WHERE ordinal=1`)
	require.NoError(t, err)
	s.ownedUploadCipher = nil
	require.NoError(t, s.EnableOwnedProjections(ctx))
	require.Eventually(t, func() bool {
		var corrupt int
		return s.store.db.QueryRow("SELECT corrupt FROM owned_turn_backfill WHERE conversation_id='chat'").Scan(&corrupt) == nil && corrupt == 1
	}, 5*time.Second, time.Millisecond)
	seedOwnedRow(t, s, "healthy")
	require.NoError(t, s.EnrollOwned(ctx, "healthy", nil))
	require.NoError(t, s.OwnedWrite(ctx, "healthy", func(tx *OwnedTx) error {
		_, err := tx.Append("turnStarted", map[string]string{"turnId": "1"})
		return err
	}))

}

// Fold pending request identity and content the same way for the full log
// and the actual cut returned by the helper. Both budget limits must preserve
// every outstanding approval, including requests preceding the oldest page.
func TestPendingApprovalBoundaryEquivalence(t *testing.T) {
	for _, size := range []int{1, 20 << 10} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s := projectionServer(t)
			seedOwnedRow(t, s, "chat")
			require.NoError(t, s.EnrollOwned(t.Context(), "chat", nil))
			require.NoError(t, s.OwnedWrite(t.Context(), "chat", func(tx *OwnedTx) error {
				var full []methods.ConversationEventV2
				add := func(kind, data string) {
					seq, err := tx.Append(kind, json.RawMessage(data))
					require.NoError(t, err)
					full = append(full, methods.ConversationEventV2{ConversationEvent: methods.ConversationEvent{Seq: seq, Kind: kind, Data: json.RawMessage(data)}})
				}
				for i := range 145 {
					add("turnStarted", fmt.Sprintf(`{"turnId":"%d"}`, i))
					add("approvalRequested", fmt.Sprintf(`{"label":"%s"}`, strings.Repeat("x", size)))
					add("turnEnded", `{}`)
				}
				add("approvalResolved", `{"requestSeq":2}`)
				var excerpt int64
				first, boundary, err := tx.turnBoundary(int64(len(full)), 1, false, false, false, &excerpt)
				require.NoError(t, err)
				require.Greater(t, first, int64(1))
				require.LessOrEqual(t, len(boundary), maxBoundaryRows)
				reduce := func(rows []methods.ConversationEventV2) map[int64]string {
					pending := map[int64]string{}
					for _, e := range rows {
						switch e.Kind {
						case "approvalRequested":
							pending[e.Seq] = string(e.Data)
						case "approvalResolved":
							var r struct{ RequestSeq int64 }
							require.NoError(t, json.Unmarshal(e.Data, &r))
							delete(pending, r.RequestSeq)
						}
					}
					return pending
				}
				assert.Equal(t, reduce(full), reduce(append(boundary, full[first-1:]...)))
				return nil
			}))
		})
	}
}

func TestSessionInfoBoundaryEquivalence(t *testing.T) {
	s := projectionServer(t)
	seedOwnedRow(t, s, "chat")
	require.NoError(t, s.EnrollOwned(t.Context(), "chat", nil))
	require.NoError(t, s.OwnedWrite(t.Context(), "chat", func(tx *OwnedTx) error {
		var full []methods.ConversationEventV2
		for i := range 180 {
			_, err := tx.Append("turnStarted", map[string]string{"turnId": fmt.Sprint(i)})
			require.NoError(t, err)
			update := map[string]any{"sessionUpdate": "session_info_update", "updatedAt": fmt.Sprint(i)}
			if i == 0 {
				update["title"] = "first"
				update["_meta"] = map[string]string{"agent": "a"}
			}
			if i == 60 {
				update["title"] = nil
			}
			if i == 100 {
				update["_meta"] = map[string]string{"branch": "main"}
			}
			raw, err := json.Marshal(map[string]any{"method": "session/update", "params": map[string]any{"sessionId": "s", "update": update}})
			require.NoError(t, err)
			seq, err := tx.Append("acp", json.RawMessage(raw))
			require.NoError(t, err)
			full = append(full, methods.ConversationEventV2{ConversationEvent: methods.ConversationEvent{Seq: seq, Kind: "acp", Data: raw}})
		}
		var excerpt int64
		first, seed, err := tx.turnBoundary(full[len(full)-1].Seq, 1, false, false, false, &excerpt)
		require.NoError(t, err)
		require.Greater(t, first, int64(1))
		require.Less(t, len(seed), 6)
		reduce := func(rows []methods.ConversationEventV2) map[string]any {
			state := map[string]any{}
			for _, row := range rows {
				var f struct {
					Params struct{ Update map[string]any }
				}
				require.NoError(t, json.Unmarshal(row.Data, &f))
				for k, v := range f.Params.Update {
					if k == "_meta" {
						for mk, mv := range v.(map[string]any) {
							state["meta."+mk] = mv
						}
					} else {
						state[k] = v
					}
				}
			}
			return state
		}
		got := append([]methods.ConversationEventV2{}, seed...)
		for _, row := range full {
			if row.Seq >= first {
				got = append(got, row)
			}
		}
		assert.Equal(t, reduce(full), reduce(got))
		return nil
	}))
}

func TestBoundaryCheckpointsMatchOriginalFold(t *testing.T) {
	s, _ := newTurnPageTestServer(t)
	require.NoError(t, s.OwnedWrite(t.Context(), "chat", func(tx *OwnedTx) error {
		add := func(kind, raw string) { _, err := tx.Append(kind, json.RawMessage(raw)); require.NoError(t, err) }
		add("queueChanged", `{"itemId":"keep","commandId":"k","action":"added","text":"keep"}`)
		add("acp", `{"method":"session/update","params":{"update":{"sessionUpdate":"plan","entries":[{"content":"first"},{"content":"second"}]}}}`)
		for i := range 180 {
			add("turnStarted", fmt.Sprintf(`{"turnId":"%d"}`, i))
			add("queueChanged", `{"itemId":"transient","commandId":"c","action":"added","text":"message"}`)
			add("acp", `{"method":"session/update","params":{"update":{"sessionUpdate":"plan","entries":[{"content":"second"},{"content":"first"}]}}}`)
			add("queueChanged", `{"itemId":"transient","commandId":"c","action":"started"}`)
			add("turnEnded", `{}`)
		}
		return nil
	}))
	require.NoError(t, s.OwnedWrite(t.Context(), "chat", func(tx *OwnedTx) error {
		head, err := tx.ownedHead()
		require.NoError(t, err)
		var excerpt int64
		cut, seed, err := tx.turnBoundary(head, 1, false, false, false, &excerpt)
		require.NoError(t, err)
		res, err := tx.tx.Exec("DELETE FROM owned_turn_checkpoints WHERE length(seed)>0")
		require.NoError(t, err)
		n, err := res.RowsAffected()
		require.NoError(t, err)
		require.GreaterOrEqual(t, n, int64(6))
		wantCut, wantSeed, err := tx.turnBoundary(head, 1, false, false, false, &excerpt)
		require.NoError(t, err)
		assert.Equal(t, wantCut, cut)
		assert.Equal(t, wantSeed, seed)
		return nil
	}))
}

func TestNewSessionBindingWithinTurnPage(t *testing.T) {
	s, add := newTurnPageTestServer(t)
	add("sessionBound", `{"legId":"a"}`)
	for i := range 12 {
		add("turnStarted", fmt.Sprintf(`{"turnId":"%d"}`, i))
		if i == 11 {
			add("sessionBound", `{"legId":"b"}`)
		}
		add("turnEnded", fmt.Sprintf(`{"turnId":"%d"}`, i))
	}
	p, err := s.ReadOwnedTurns(t.Context(), methods.ConversationReadTurns{ConversationID: "chat", Turns: 1})
	require.NoError(t, err)
	require.Greater(t, p.FirstSeq, int64(1))
	require.NotEmpty(t, p.PreviousCursor)
}

func TestInvalidTurnCount(t *testing.T) {
	s, _ := newTurnPageTestServer(t)
	for _, turns := range []int{0, 101} {
		_, err := s.ReadOwnedTurns(t.Context(), methods.ConversationReadTurns{ConversationID: "chat", Turns: turns})
		assert.ErrorIs(t, err, jsonrpc2.ErrInvalidParams)
	}
}

func TestAbsoluteSourcePage(t *testing.T) {
	s, add := newTurnPageTestServer(t)
	for range 150 {
		add("turnStarted", `{"turnId":"t"}`)
	}
	p := methods.ConversationReadTurns{ConversationID: "chat", Turns: 1}
	p.StartSeq = 5
	page, err := s.ReadOwnedTurns(t.Context(), p)
	require.NoError(t, err)
	require.Len(t, page.Events, 128)
	assert.EqualValues(t, 5, page.Events[0].Seq)
	assert.Empty(t, page.Boundary)
}

func TestTurnPageKeepsPromotedReplacementTogether(t *testing.T) {
	s, add := newTurnPageTestServer(t)
	add("sessionBound", `{"legId":"a"}`)
	for range 5 {
		add("turnStarted", `{"turnId":"t"}`)
	}
	bind := add("sessionBound", `{"legId":"a"}`)
	add("turnStarted", `{"turnId":"imported"}`)
	p := methods.ConversationReadTurns{ConversationID: "chat", Turns: 1, PagedHistory: true}
	before, err := s.ReadOwnedTurns(t.Context(), p)
	require.NoError(t, err)
	assert.EqualValues(t, 1, before.FirstSeq)
	add("importCompleted", `{"legId":"a","replayCount":1}`)
	after, err := s.ReadOwnedTurns(t.Context(), p)
	require.NoError(t, err)
	assert.Equal(t, bind, after.FirstSeq)
	require.Len(t, after.Boundary, 1)
	assert.Equal(t, "sessionBound", after.Boundary[0].Kind)
	assert.NotEmpty(t, after.PreviousCursor)
}
