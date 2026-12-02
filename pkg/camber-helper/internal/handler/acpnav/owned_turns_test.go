package acpnav

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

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
