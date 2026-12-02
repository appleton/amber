package acpnav

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"container/list"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Only state-bearing records enter this index. In particular, finding the
// boundary must not deserialize all the message chunks preceding the window.
const boundaryPredicate = `kind IN ('sessionBound','sessionState','configState','importCompleted','legacyLeg','historyRebased','handoffChanged','queueChanged','approvalRequested','approvalResolved')
 OR (kind='summaryChanged' AND (json_type(data_json,'$.title') IS NOT NULL OR json_type(data_json,'$.metadata') IS NOT NULL))
 OR (kind='acp' AND (json_extract(data_json,'$.method')!='session/update' OR
 json_type(data_json,'$.payloadRef') IS NOT NULL OR json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('plan','config_option_update','current_mode_update','available_commands_update','session_info_update','usage_update','compaction_update','compaction_summary_chunk')))`

// Group updates by the ACP object they mutate. An update in the suffix
// can require the creation of that object in an earlier turn.
const objectID = `coalesce(json_extract(data_json,'$.params.update.toolCallId'),json_extract(data_json,'$.params.update.compactionId'))`
const objectPredicate = `kind='acp' AND ` + objectID + ` IS NOT NULL`

// Qualify message IDs by chunk kind just as the materializer does. A child
// can omit its parent on subsequent chunks, so keep the full named span.
const messageKey = `CASE WHEN json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('agent_message_chunk','agent_thought_chunk','user_message_chunk') THEN
 json_extract(data_json,'$.params.update.sessionUpdate') || ':' || CASE
 WHEN json_type(data_json,'$.params.update.messageId')='text' THEN json_extract(data_json,'$.params.update.messageId')
 WHEN json_type(data_json,'$.params.update._meta."camber/step_id"')='text' THEN json_extract(data_json,'$.params.update._meta."camber/step_id"') END END`
const parentTool = `json_extract(data_json,'$.params.update._meta.claudeCode.parentToolUseId')`

const (
	maxBoundaryBytes = 192 << 10
	maxBoundaryRows  = 128
)

// Queue IDs on legacy rows are command IDs.
const queueID = `coalesce(json_extract(data_json,'$.itemId'),json_extract(data_json,'$.commandId'))`

const frozenHeader = `CASE kind WHEN 'legacyLeg' THEN json_set(data_json,'$.events',json('[]'),'$.turns',json('[]'))
 ELSE json_set(data_json,'$.legacyLegs',(SELECT json_group_array(json_set(value,'$.events',json('[]'),'$.turns',json('[]')))
 FROM json_each(data_json,'$.legacyLegs'))) END`

// Version the names when changing predicates used by INDEXED BY.
const turnPagingSchema = `
CREATE INDEX IF NOT EXISTS owned_turn_queue ON conversation_events(conversation_id,seq,` + queueID + `,
 json_extract(data_json,'$.action'),coalesce(json_extract(data_json,'$.beforeItemId'),''),
 coalesce(json_type(data_json,'$.content')='array',0),coalesce(json_type(data_json,'$.options')='object',0)) WHERE kind='queueChanged';
CREATE INDEX IF NOT EXISTS owned_turn_messages ON conversation_events(conversation_id,` + messageKey + `,seq)
 WHERE kind='acp' AND ` + messageKey + ` IS NOT NULL;
CREATE INDEX IF NOT EXISTS owned_turn_suffix_links ON conversation_events(conversation_id,seq,` + messageKey + `,` + parentTool + `)
 WHERE kind='acp' AND (` + messageKey + ` IS NOT NULL OR ` + parentTool + ` IS NOT NULL);
CREATE TABLE IF NOT EXISTS owned_turn_external_links (
 conversation_id TEXT NOT NULL, seq INTEGER NOT NULL, message_key TEXT, parent_tool TEXT,
 PRIMARY KEY(conversation_id,seq), FOREIGN KEY(conversation_id,seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS owned_turn_externalize_links BEFORE UPDATE OF data_json ON conversation_events
 WHEN OLD.kind='acp' AND json_type(NEW.data_json,'$.payloadRef') IS NOT NULL BEGIN
 INSERT OR REPLACE INTO owned_turn_external_links SELECT OLD.conversation_id,OLD.seq,` + messageKey + `,` + parentTool + ` FROM (SELECT OLD.data_json data_json);
END;
CREATE TABLE IF NOT EXISTS owned_turn_leg_headers (
 conversation_id TEXT NOT NULL, seq INTEGER NOT NULL, header BLOB NOT NULL,
 PRIMARY KEY(conversation_id,seq), FOREIGN KEY(conversation_id,seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS owned_turn_insert_header AFTER INSERT ON conversation_events
 WHEN NEW.kind IN ('legacyLeg','historyRebased') BEGIN
 INSERT INTO owned_turn_leg_headers SELECT NEW.conversation_id,NEW.seq,` + frozenHeader + ` FROM (SELECT NEW.kind kind,NEW.data_json data_json);
END;
CREATE INDEX IF NOT EXISTS owned_turn_objects_v1 ON conversation_events(conversation_id,` + objectID + `,seq) WHERE ` + objectPredicate + `;
CREATE INDEX IF NOT EXISTS owned_turn_boundary_state_v1 ON conversation_events(conversation_id,seq) WHERE ` + boundaryPredicate + `;`

// Backfill derived data for rows written before the paging projections were
// installed. New rows (including bulk imports) are covered by SQLite triggers.
func backfillTurnPaging(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `SELECT conversation_id,seq,kind,data_json FROM conversation_events e
 WHERE kind IN ('legacyLeg','historyRebased') AND NOT EXISTS (SELECT 1 FROM owned_turn_leg_headers h
 WHERE h.conversation_id=e.conversation_id AND h.seq=e.seq)
 UNION ALL SELECT e.conversation_id,e.seq,e.kind,e.data_json FROM owned_event_blobs b
 JOIN conversation_events e USING(conversation_id,seq) WHERE e.kind='acp' AND NOT EXISTS (
 SELECT 1 FROM owned_turn_external_links l WHERE l.conversation_id=e.conversation_id AND l.seq=e.seq)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e methods.ConversationEvent
		var raw []byte
		if err := rows.Scan(&e.ConversationID, &e.Seq, &e.Kind, &raw); err != nil {
			return err
		}
		e.Data = raw
		t := OwnedTx{ctx: ctx, tx: tx, id: e.ConversationID}
		if err := t.HydrateOwnedEvent(&e); err != nil {
			return err
		}
		if e.Kind == "acp" {
			_, err = tx.ExecContext(ctx, `INSERT INTO owned_turn_external_links SELECT ?,?,`+messageKey+`,`+parentTool+` FROM (SELECT ? data_json)`, t.id, e.Seq, []byte(e.Data))
		} else {
			_, err = tx.ExecContext(ctx, `INSERT INTO owned_turn_leg_headers SELECT ?,?,`+frozenHeader+` FROM (SELECT ? kind,? data_json)`, t.id, e.Seq, e.Kind, []byte(e.Data))
		}
		if err != nil {
			return err
		}
	}
	return rows.Err()
}

type turnCursor struct {
	Store, Conversation string
	End, Next           int64
}

func (c turnCursor) encode() string {
	raw, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func (s *Server) ReadOwnedTurns(ctx context.Context, p methods.ConversationReadTurns) (methods.ConversationTurnPage, error) {
	page, err := s.ReadInitialTurns(ctx, p, false, false)
	return page.ConversationTurnPage, err
}

type InitialTurnPage struct {
	methods.ConversationTurnPage
	PackedEvents []byte
	Preview      []methods.ConversationEventV2
}

func (s *Server) ReadInitialTurns(ctx context.Context, p methods.ConversationReadTurns, bounded, pack bool) (InitialTurnPage, error) {
	out := InitialTurnPage{ConversationTurnPage: methods.ConversationTurnPage{Events: []methods.ConversationEventV2{}}}
	if p.Turns < 1 || p.Turns > 100 {
		return out, ErrOwnedCursorAhead
	}
	tx, err := s.store.snapshots.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	t := OwnedTx{ctx: ctx, tx: tx, id: p.ConversationID}
	if err := t.requireMember(true); err != nil {
		return out, err
	}
	head, err := t.ownedHead()
	if err != nil {
		return out, err
	}
	c := turnCursor{Store: p.StoreID, Conversation: p.ConversationID, End: head}
	if p.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(p.Cursor)
		if err != nil || json.Unmarshal(raw, &c) != nil || c.encode() != p.Cursor || c.Store != p.StoreID || c.Conversation != p.ConversationID || c.End < 1 || c.End > head || c.Next < 0 || c.Next > c.End {
			return out, ErrOwnedCursorAhead
		}
	}
	out.ThroughSeq = c.End
	var excerptFrom int64
	if c.Next == 0 {
		first, boundary, err := t.turnBoundary(c.End, p.Turns, bounded, bounded && pack, &excerptFrom)
		if err != nil {
			return out, err
		}
		c.Next = first
		out.Boundary = boundary
		if first > 1 {
			prev := c
			prev.Next = 0
			prev.End = first - 1
			out.PreviousCursor = prev.encode()
		}
	}
	out.FirstSeq = c.Next
	if c.End == 0 {
		return out, nil
	}
	if bounded && pack && p.Cursor == "" {
		// If only a few setup records precede the first turn, packing them
		// directly also avoids a separate uncompressed seed and a background read.
		candidate := c.Next
		seed := out.Boundary
		if candidate <= methods.ConversationPageSize {
			candidate = 1
			seed = nil
		}
		out.PackedEvents, err = t.packTurnWindow(candidate, c.End, seed)
		if err != nil {
			return out, err
		}
		if len(out.PackedEvents) > 0 {
			if candidate == 1 {
				out.FirstSeq = 1
				out.Boundary = nil
				out.PreviousCursor = ""
			}
			return out, nil
		}
	}
	if excerptFrom != 0 {
		out.Preview, err = t.turnExcerpt(excerptFrom, c.End)
		if err != nil {
			return out, err
		}
	}
	_, events, err := t.readPage(c.Next-1, int(min(c.End-c.Next+1, methods.ConversationPageSize)), true)
	if err != nil {
		return out, err
	}
	for _, row := range boundedReferences(events) {
		out.Events = append(out.Events, methods.ConversationEventV2{ConversationEvent: row})
		c.Next = row.Seq + 1
	}
	if c.Next <= c.End {
		out.NextCursor = c.encode()
	}
	return out, nil
}

// A large tool call or a dependency can make a complete turn exceed the
// foreground budget. Try its lossless wire representation before streaming
// the usual slices. Bound both the helper's work and the client's inflate.
func (t *OwnedTx) packTurnWindow(first, end int64, boundary []methods.ConversationEventV2) ([]byte, error) {
	const maxDecoded = 4 << 20
	count := end - first + 1
	if count > 8192 {
		return nil, nil
	}
	var estimate int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(sum(coalesce(b.size,octet_length(e.data_json))+128+length(e.conversation_id)),0)
 FROM conversation_events e LEFT JOIN owned_event_blobs r ON r.conversation_id=e.conversation_id AND r.seq=e.seq
 LEFT JOIN owned_blobs b ON b.digest=r.digest WHERE e.conversation_id=? AND e.seq BETWEEN ? AND ?`, t.id, first, end).Scan(&estimate)
	if err != nil || estimate > maxDecoded || estimate < 64<<10 {
		return nil, err
	}
	_, events, err := t.readPage(first-1, int(count), false)
	if err != nil {
		return nil, err
	}
	for i := range events {
		if err := t.HydrateOwnedEvent(&events[i]); err != nil {
			return nil, err
		}
	}
	raw, err := json.Marshal(events)
	if err != nil || len(raw) > maxDecoded {
		return nil, err
	}
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err = w.Write(raw); err != nil {
		return nil, err
	}
	if err = w.Close(); err != nil {
		return nil, err
	}
	seed, err := json.Marshal(boundary)
	if err != nil {
		return nil, err
	}
	if base64.StdEncoding.EncodedLen(buf.Len())+len(seed)+1024 > methods.ConversationFirstTailBytes {
		return nil, nil
	}
	return buf.Bytes(), nil
}

// Reuse original sequence numbers so approval resolutions and payload reads
// are identical to forward replay. When a prefix cannot be represented in a
// small snapshot, serve it through the normal byte-bounded slices.
func (t *OwnedTx) turnBoundary(end int64, turns int, bounded, deferPastTools bool, excerptFrom *int64) (int64, []methods.ConversationEventV2, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq FROM conversation_events INDEXED BY owned_cli_turn_bounds
 WHERE conversation_id=? AND kind IN ('turnStarted','turnEnded') AND kind='turnStarted' AND seq<=?
 ORDER BY seq DESC LIMIT ?`, t.id, end, turns+1)
	if err != nil {
		return 0, nil, err
	}
	starts := make([]int64, 0, turns+1)
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			rows.Close()
			return 0, nil, err
		}
		starts = append(starts, seq)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	nativeStarts := len(starts)
	if nativeStarts <= turns {
		before := end + 1
		if nativeStarts > 0 {
			before = starts[nativeStarts-1]
		}
		imported, err := t.importedPromptStarts(before, turns+1-nativeStarts)
		if err != nil {
			return 0, nil, err
		}
		starts = append(starts, imported...)
	}
	first := int64(1)
	if len(starts) > turns {
		first = starts[turns-1]
	}
	budget := int64(12 << 20)
	if bounded {
		budget = methods.ConversationFirstTailBytes
	}
	first, crossing, err := t.fitTurnBytes(starts, first, end, budget)
	if err != nil {
		return 0, nil, err
	}
	if bounded && nativeStarts > 0 && len(starts) > 1 && first == starts[0] {
		var ended bool
		err = t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM conversation_events WHERE conversation_id=? AND seq BETWEEN ? AND ? AND kind='turnEnded')`, t.id, first, end).Scan(&ended)
		if err != nil {
			return 0, nil, err
		}
		if !ended {
			first = starts[1]
		}
	}
	// Replay the complete minimum window for authoritative state, but send a
	// small display-only excerpt immediately when even that window is too large.
	if bounded && crossing >= first {
		*excerptFrom = first
	}
	if err != nil || first == 1 {
		return first, nil, err
	}
	// A new UI may open while an older elected helper still owns schema setup.
	// Its reader can safely replay until the writer installs these indexes.
	var indexed bool
	err = t.tx.QueryRowContext(t.ctx, `SELECT count(*)=3 FROM sqlite_master WHERE type='index' AND name IN ('owned_turn_objects_v1','owned_turn_boundary_state_v1','owned_turn_suffix_links')`).Scan(&indexed)
	if err != nil || !indexed {
		return 1, nil, err
	}
	// Resolve transitive dependencies. Widening for one tool can expose
	// another tool update whose creation is still outside the window.
	for first > 1 {
		// The packed-tail reader keeps updates for tools on older pages.
		// Prepend applies those patches to the original tool. Continue to
		// include compactions and subagent roots needed to group child rows.
		var settled int64
		if deferPastTools {
			err = t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq),0) FROM conversation_events INDEXED BY owned_cli_turn_bounds
 WHERE conversation_id=? AND kind IN ('turnStarted','turnEnded') AND kind='turnEnded' AND seq<?`, t.id, first).Scan(&settled)
			if err != nil {
				return 0, nil, err
			}
		}
		// Prefer an immediately preceding related turn if it adds little
		// history. A large turn can consist mostly of tool patches and
		// yield too few visible rows to fill a desktop viewport on its own.
		if deferPastTools && len(starts) > 1 && first == starts[0] && first-starts[1] <= 512 {
			var priorBytes int64
			err = t.tx.QueryRowContext(t.ctx, `SELECT coalesce(sum(coalesce(b.size,octet_length(e.data_json))+128),0)
 FROM conversation_events e LEFT JOIN owned_event_blobs r ON r.conversation_id=e.conversation_id AND r.seq=e.seq
 LEFT JOIN owned_blobs b ON b.digest=r.digest WHERE e.conversation_id=? AND e.seq>=? AND e.seq<?`, t.id, starts[1], first).Scan(&priorBytes)
			if err != nil {
				return 0, nil, err
			}
			if priorBytes <= methods.ConversationFirstTailBytes/3 {
				settled = min(settled, starts[1]-1)
			}
		}
		var crossing sql.NullInt64
		err = t.tx.QueryRowContext(t.ctx, `WITH crossed AS MATERIALIZED (
 SELECT `+objectID+` id,min(seq) begin FROM conversation_events INDEXED BY owned_turn_objects_v1
 WHERE conversation_id=?1 AND seq<=?2 AND `+objectPredicate+` GROUP BY `+objectID+` HAVING min(seq)<?3 AND max(seq)>=?3),
 suffix(message,parent) AS MATERIALIZED (
 SELECT `+messageKey+`,`+parentTool+` FROM conversation_events INDEXED BY owned_turn_suffix_links
 WHERE conversation_id=?1 AND seq BETWEEN ?3 AND ?2 AND kind='acp' AND (`+messageKey+` IS NOT NULL OR `+parentTool+` IS NOT NULL)
 UNION ALL SELECT message_key,parent_tool FROM owned_turn_external_links WHERE conversation_id=?1 AND seq BETWEEN ?3 AND ?2
 )
 SELECT min(begin) FROM (
 SELECT min(seq) begin FROM conversation_events INDEXED BY owned_turn_messages
 WHERE conversation_id=?1 AND kind='acp' AND `+messageKey+` IS NOT NULL AND `+messageKey+` IN (SELECT message FROM suffix) AND seq<?3
 UNION ALL SELECT min(seq) FROM conversation_events INDEXED BY owned_turn_objects_v1 WHERE conversation_id=?1
 AND `+objectPredicate+` AND `+objectID+` IN (SELECT parent FROM suffix) AND seq<?3
 UNION ALL SELECT begin FROM crossed WHERE begin>?4 OR (
 SELECT max(json_type(data_json,'$.params.update.compactionId') IS NOT NULL)
 OR max(json_extract(data_json,'$.params.update._meta.claudeCode.subagent') IS 1)
 OR sum(json_extract(data_json,'$.params.update.sessionUpdate')='tool_call')!=1
 FROM conversation_events INDEXED BY owned_turn_objects_v1 WHERE conversation_id=?1 AND seq<=?2
 AND `+objectPredicate+` AND `+objectID+`=crossed.id))`, t.id, end, first, settled).Scan(&crossing)
		if err != nil {
			return 0, nil, err
		}
		if !crossing.Valid {
			break
		}
		err = t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq),1) FROM conversation_events INDEXED BY owned_cli_turn_bounds WHERE conversation_id=? AND kind IN ('turnStarted','turnEnded') AND kind='turnStarted' AND seq<=?`, t.id, crossing.Int64).Scan(&first)
		if err != nil {
			return 0, nil, err
		}
		if first == 1 {
			starts, err := t.importedPromptStarts(crossing.Int64+1, 1)
			if err != nil {
				return 0, nil, err
			}
			if len(starts) > 0 {
				first = starts[0]
			}
		}
	}
	// A repeated bind for the same leg stages a replacement projection. Replay
	// that replacement atomically when the window reaches it.
	var rebind int64
	var needsReplay bool
	err = t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq),0) FROM (
 SELECT seq,json_extract(data_json,'$.legId') leg,lag(json_extract(data_json,'$.legId')) OVER (ORDER BY seq) prior
 FROM conversation_events INDEXED BY owned_cli_leg_bounds WHERE kind='sessionBound' AND conversation_id=? AND seq<=?) WHERE leg=prior`, t.id, end).Scan(&rebind)
	if err != nil {
		return 0, nil, err
	}
	err = t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM conversation_events INDEXED BY owned_turn_boundary_state_v1
 WHERE conversation_id=?1 AND seq BETWEEN ?2 AND ?3 AND (`+boundaryPredicate+`) AND kind IN ('legacyLeg','historyRebased','sessionBound'))
 OR (?4>0 AND NOT EXISTS(SELECT 1 FROM conversation_events INDEXED BY owned_turn_boundary_state_v1 WHERE conversation_id=?1 AND seq>?4 AND seq<?2
 AND (`+boundaryPredicate+`) AND kind IN ('importCompleted','historyRebased')))`, t.id, first, end, rebind).Scan(&needsReplay)
	if err != nil || needsReplay {
		return 1, nil, err
	}
	return t.turnBoundaryState(first, rebind)
}

// A legacy session/load replay has no turnStarted records. Its identified
// user messages delimit pageable groups unless a named message continues
// across the cut. Tool and compaction dependencies are checked separately.
func (t *OwnedTx) importedPromptStarts(before int64, limit int) ([]int64, error) {
	rows, err := t.tx.QueryContext(t.ctx, `WITH messages AS (
 SELECT seq,json_extract(data_json,'$.params.update.sessionUpdate') kind,
 coalesce(json_extract(data_json,'$.params.update.messageId'),json_extract(data_json,'$.params.update._meta."camber/step_id"')) id
 FROM conversation_events WHERE conversation_id=?1 AND kind='acp' AND seq<(SELECT min(seq) FROM conversation_events WHERE conversation_id=?1 AND kind='importCompleted')
 AND json_extract(data_json,'$.method')='session/update'
 ), spans AS (SELECT kind,id,min(seq) start,max(seq) end FROM messages WHERE typeof(id)='text'
 AND kind IN ('user_message_chunk','agent_message_chunk','agent_thought_chunk') GROUP BY kind,id),
 cuts AS (SELECT kind,start,max(end) OVER (ORDER BY start ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) priorEnd FROM spans)
 SELECT start FROM cuts WHERE kind='user_message_chunk' AND start<?2 AND coalesce(priorEnd,0)<start
 ORDER BY start DESC LIMIT ?3`, t.id, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var starts []int64
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			return nil, err
		}
		starts = append(starts, seq)
	}
	return starts, rows.Err()
}

// Count logical JSON bytes including external payloads. SQLite needs only
// the row and blob lengths. Keep the newest turn even when it alone exceeds
// the budget; its transport slices are still bounded.
func (t *OwnedTx) fitTurnBytes(starts []int64, first, end, budget int64) (int64, int64, error) {
	if len(starts) == 0 {
		return first, 0, nil
	}
	var crossing int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT seq FROM (
 SELECT e.seq,sum(coalesce(b.size,octet_length(e.data_json))+octet_length(e.conversation_id)+octet_length(e.kind)+octet_length(e.at)+64) OVER (ORDER BY e.seq DESC ROWS UNBOUNDED PRECEDING) AS total
 FROM conversation_events e LEFT JOIN owned_event_blobs r ON r.conversation_id=e.conversation_id AND r.seq=e.seq
 LEFT JOIN owned_blobs b ON b.digest=r.digest
 WHERE e.conversation_id=? AND e.seq BETWEEN ? AND ?) WHERE total>? LIMIT 1`, t.id, first, end, budget).Scan(&crossing)
	if err == sql.ErrNoRows {
		return first, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	keep := starts[0]
	for _, seq := range starts {
		if seq <= crossing {
			break
		}
		keep = seq
	}
	return keep, crossing, nil
}

// Read newest first so the excerpt still includes the end of a large reply.
func (t *OwnedTx) turnExcerpt(first, end int64) ([]methods.ConversationEventV2, error) {
	// Charge attempted input, including frames discarded by excerptText.
	const readBudget = 1 << 20
	rows, err := t.tx.QueryContext(t.ctx, `WITH candidates AS MATERIALIZED (
 SELECT seq,at,kind FROM conversation_events WHERE conversation_id=?1 AND seq BETWEEN ?2 AND ?3
 AND kind IN ('acp','userMessage') ORDER BY seq DESC LIMIT 32
 ), sizes AS (
 SELECT c.*,coalesce(b.size,octet_length(e.data_json)) bytes FROM candidates c
 JOIN conversation_events e ON e.conversation_id=?1 AND e.seq=c.seq
 LEFT JOIN owned_event_blobs r ON r.conversation_id=?1 AND r.seq=c.seq LEFT JOIN owned_blobs b ON b.digest=r.digest
 ), eligible AS (SELECT *,sum(bytes) OVER (ORDER BY seq DESC) total FROM sizes WHERE bytes<=?4)
 SELECT c.seq,c.at,c.kind,e.data_json FROM eligible c JOIN conversation_events e ON e.conversation_id=?1 AND e.seq=c.seq
 WHERE total<=?4 ORDER BY c.seq DESC`, t.id, first, end, readBudget)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []methods.ConversationEventV2
	used := 0
	for rows.Next() {
		e := methods.ConversationEvent{ConversationID: t.id}
		var data []byte
		if err := rows.Scan(&e.Seq, &e.At, &e.Kind, &data); err != nil {
			return nil, err
		}
		e.Data = data
		if err := t.HydrateOwnedEvent(&e); err != nil {
			return nil, err
		}
		if len(e.Data) > 16<<10 {
			e.Data = excerptText(e.Kind, e.Data)
			if len(e.Data) == 0 {
				continue
			}
		}
		used += len(e.Data) + 128
		if used > 64<<10 {
			break
		}
		out = append(out, methods.ConversationEventV2{ConversationEvent: e})
	}
	slices.Reverse(out)
	return out, rows.Err()
}

// Avoid sending a multi-megabyte text block to paint its last few lines.
func excerptText(kind string, data json.RawMessage) json.RawMessage {
	var obj map[string]any
	if json.Unmarshal(data, &obj) != nil {
		return nil
	}
	var raw any
	var text map[string]any
	if kind == "acp" {
		params, _ := obj["params"].(map[string]any)
		update, _ := params["update"].(map[string]any)
		text, _ = update["content"].(map[string]any)
		raw = text["text"]
	} else {
		text = obj
		raw = obj["text"]
		delete(obj, "content")
	}
	value, ok := raw.(string)
	if !ok {
		return nil
	}
	if len(value) > 4096 {
		value = strings.ToValidUTF8(value[len(value)-4096:], "")
	}
	text["text"] = value
	out, _ := json.Marshal(obj)
	if len(out) > 32<<10 {
		return nil
	}
	return out
}

func (t *OwnedTx) turnBoundaryState(first, rebind int64) (int64, []methods.ConversationEventV2, error) {
	boundary, size, ok, err := t.turnQueueBoundary(first, rebind)
	if err != nil || !ok {
		return 1, nil, err
	}
	rows, err := t.tx.QueryContext(t.ctx, `WITH state AS (
 SELECT seq,kind,at,CASE WHEN kind IN ('legacyLeg','historyRebased') THEN
 (SELECT header FROM owned_turn_leg_headers h WHERE h.conversation_id=e.conversation_id AND h.seq=e.seq AND octet_length(header)<=?4)
 ELSE data_json END data_json,CASE WHEN kind='acp' THEN json_extract(data_json,'$.params.update.compactionId') END compact, CASE
 WHEN kind IN ('approvalRequested','approvalResolved','legacyLeg','historyRebased','sessionBound') THEN cast(seq AS text)
 WHEN kind='acp' THEN CASE json_extract(data_json,'$.params.update.sessionUpdate')
 WHEN 'plan' THEN cast(seq AS text) WHEN 'session_info_update' THEN cast(seq AS text) WHEN 'compaction_update' THEN cast(seq AS text) WHEN 'compaction_summary_chunk' THEN cast(seq AS text) ELSE coalesce(json_extract(data_json,'$.params.update.sessionUpdate'),cast(seq AS text)) END
 ELSE kind END slot
 FROM conversation_events e INDEXED BY owned_turn_boundary_state_v1 WHERE conversation_id=?1 AND seq<?2 AND seq>=?3 AND (`+boundaryPredicate+`)
 AND kind!='queueChanged'),
 retained AS (SELECT *,row_number() OVER (PARTITION BY slot ORDER BY seq DESC) n FROM state WHERE kind!='approvalResolved' AND
 (kind!='approvalRequested' OR seq NOT IN (SELECT json_extract(data_json,'$.requestSeq') FROM state WHERE kind='approvalResolved' AND json_extract(data_json,'$.requestSeq') IS NOT NULL)))
 SELECT seq,kind,at,data_json,coalesce(kind='acp' AND json_extract(data_json,'$.method')='session/update' AND
 json_extract(data_json,'$.params.update.sessionUpdate')='plan',0) FROM retained WHERE (n=1 OR seq IN (
 SELECT max(seq) FROM state WHERE kind='summaryChanged' AND json_type(data_json,'$.title') IS NOT NULL UNION
 SELECT max(seq) FROM state WHERE kind='summaryChanged' AND json_type(data_json,'$.metadata') IS NOT NULL))
 AND (compact IS NULL OR compact=(SELECT compact FROM state WHERE compact IS NOT NULL ORDER BY seq DESC LIMIT 1))
 ORDER BY seq`, t.id, first, rebind, maxBoundaryBytes)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	var planOrder map[string]int
	var plan *methods.ConversationEventV2
	for rows.Next() {
		e := methods.ConversationEvent{ConversationID: t.id}
		var data []byte
		var isPlan bool
		if err := rows.Scan(&e.Seq, &e.Kind, &e.At, &data, &isPlan); err != nil {
			return 0, nil, err
		}
		e.Data = data
		// Stream a frozen leg whose header alone exceeds the boundary budget.
		if len(e.Data) == 0 {
			return 1, nil, nil
		}
		if isPlan {
			planOrder, err = reconcileBoundaryPlan(&e, planOrder)
			if err != nil {
				return 1, nil, nil
			}
			plan = &methods.ConversationEventV2{ConversationEvent: e}
			continue
		}
		if e.Kind == "legacyLeg" {
			plan = nil
			planOrder = nil
		}
		size += len(e.Data) + 128
		// An external ACP frame's subtype is unavailable in the row. Preserve
		// original ordering instead of guessing whether it contained transcript.
		if _, ok := parsePayloadReference(e.Data); ok || size > maxBoundaryBytes || len(boundary) >= maxBoundaryRows {
			return 1, nil, nil
		}
		boundary = append(boundary, methods.ConversationEventV2{ConversationEvent: e})
	}
	if err := rows.Err(); err != nil {
		return 0, nil, fmt.Errorf("read turn boundary: %w", err)
	}
	if plan != nil {
		if size+len(plan.Data)+128 > maxBoundaryBytes || len(boundary) >= maxBoundaryRows {
			return 1, nil, nil
		}
		boundary = append(boundary, *plan)
	}
	slices.SortFunc(boundary, func(a, b methods.ConversationEventV2) int { return cmp.Compare(a.Seq, b.Seq) })
	return first, boundary, nil
}

// Fold only the queue's small indexed fields. Read prompt bodies only for
// items still present immediately before the final transition, then replay
// that transition to retain the exact revision (including an empty queue).
func (t *OwnedTx) turnQueueBoundary(first, rebind int64) ([]methods.ConversationEventV2, int, bool, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq,coalesce(`+queueID+`,''),json_extract(data_json,'$.action'),
 coalesce(json_extract(data_json,'$.beforeItemId'),''),coalesce(json_type(data_json,'$.content')='array',0),
 coalesce(json_type(data_json,'$.options')='object',0),seq=(SELECT max(seq) FROM conversation_events
 INDEXED BY owned_turn_queue WHERE conversation_id=?1 AND seq<?2 AND seq>=?3 AND kind='queueChanged')
 FROM conversation_events INDEXED BY owned_turn_queue WHERE conversation_id=?1 AND seq<?2 AND seq>=?3 AND kind='queueChanged' ORDER BY seq`, t.id, first, rebind)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	var order list.List
	items := make(map[string]*list.Element)
	var last int64
	var terminalID string
	for rows.Next() {
		var seq int64
		var id, action, before string
		var content, options, final bool
		if err := rows.Scan(&seq, &id, &action, &before, &content, &options, &final); err != nil {
			return nil, 0, false, err
		}
		if id == "" {
			return nil, 0, false, nil
		}
		if final {
			last = seq
			if action == "started" || action == "dropped" {
				terminalID = id
			}
			break
		}
		elem := items[id]
		if action == "added" && elem == nil {
			elem = order.PushBack(&boundaryQueueItem{id: id, added: seq})
			items[id] = elem
		}
		if elem == nil {
			return nil, 0, false, nil
		}
		q := elem.Value.(*boundaryQueueItem)
		switch action {
		case "added", "moved":
			q.placed = seq
			if before == "" {
				order.MoveToBack(elem)
			} else if target := items[before]; target != nil && target != elem {
				order.MoveBefore(elem, target)
			} else {
				return nil, 0, false, nil
			}
		case "edited":
		case "started", "dropped":
			order.Remove(elem)
			delete(items, id)
			continue
		default:
			return nil, 0, false, nil
		}
		q.latest = seq
		if content || action != "moved" {
			q.content = seq
		}
		if options {
			q.options = seq
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	if last == 0 {
		return nil, 0, true, nil
	}
	if order.Len()+1 > maxBoundaryRows {
		return nil, 0, false, nil
	}
	var boundary []methods.ConversationEventV2
	size := 0
	for elem := order.Front(); elem != nil; elem = elem.Next() {
		q := elem.Value.(*boundaryQueueItem)
		// Replay the last placement of each survivor. Its target is the next
		// survivor already placed at that sequence, even if the original target
		// has since departed. A legacy FIFO addition never needs a target.
		var before string
		for next := elem.Next(); next != nil; next = next.Next() {
			other := next.Value.(*boundaryQueueItem)
			if other.placed < q.placed {
				before = other.id
				break
			}
		}
		e, err := t.queueAddition(q, before, q.id == terminalID, maxBoundaryBytes-size)
		if err != nil || e.Data == nil {
			return nil, 0, false, err
		}

		size += len(e.Data) + 128
		boundary = append(boundary, methods.ConversationEventV2{ConversationEvent: e})
	}
	e := methods.ConversationEvent{ConversationID: t.id, Kind: "queueChanged", Seq: last}
	var raw []byte
	err = t.tx.QueryRowContext(t.ctx, `SELECT at,CASE WHEN ?3 THEN
 json_set(json_remove(data_json,'$.content','$.options','$.beforeItemId'),'$.text','') ELSE data_json END
 FROM conversation_events WHERE conversation_id=?1 AND seq=?2`, t.id, last, terminalID != "").Scan(&e.At, &raw)
	if err != nil {
		return nil, 0, false, err
	}
	e.Data = raw
	size += len(raw) + 128
	return append(boundary, methods.ConversationEventV2{ConversationEvent: e}), size, size <= maxBoundaryBytes, nil
}

// Sequence numbers identify the source of each field in a synthetic addition.
type boundaryQueueItem struct {
	id                                      string
	added, placed, latest, content, options int64
}

func (t *OwnedTx) queueAddition(q *boundaryQueueItem, before string, terminal bool, budget int) (methods.ConversationEvent, error) {
	e := methods.ConversationEvent{ConversationID: t.id, Kind: "queueChanged", Seq: q.placed}
	var base, content, options []byte
	// The reducer captures cwd on addition. If a later binding intervened
	// before this item's move, retain authoritative replay for that cut.
	err := t.tx.QueryRowContext(t.ctx, `SELECT p.at,CASE WHEN NOT EXISTS(SELECT 1 FROM conversation_events INDEXED BY owned_cli_leg_bounds
 WHERE kind='sessionBound' AND conversation_id=?1 AND seq BETWEEN ?6 AND ?2)
 THEN json_set(json_remove(p.data_json,'$.beforeItemId','$.content','$.options'),'$.action','added','$.text',
 CASE WHEN ?7 THEN '' ELSE json_extract(v.data_json,'$.text') END) END,
 CASE WHEN NOT ?7 THEN coalesce(json_extract(c.data_json,'$.content'),
 CASE WHEN json_extract(c.data_json,'$.text') != json_extract(v.data_json,'$.text')
 THEN json_array(json_object('type','text','text',json_extract(c.data_json,'$.text'))) END) END,CASE WHEN NOT ?7 THEN json_extract(o.data_json,'$.options') END
 FROM conversation_events p JOIN conversation_events v ON v.conversation_id=?1 AND v.seq=?3
 LEFT JOIN conversation_events c ON c.conversation_id=?1 AND c.seq=?4 LEFT JOIN conversation_events o ON o.conversation_id=?1 AND o.seq=?5
 WHERE p.conversation_id=?1 AND p.seq=?2`, t.id, q.placed, q.latest, q.content, q.options, q.added, terminal).Scan(&e.At, &base, &content, &options)
	if err != nil {
		return e, err
	}
	if len(base) == 0 || len(base)+len(content)+len(options) > budget {
		return e, nil
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(base, &body); err != nil {
		return e, err
	}
	if before != "" {
		body["beforeItemId"], _ = json.Marshal(before)
	}
	if len(content) > 0 {
		body["content"] = content
	}
	if len(options) > 0 {
		body["options"] = options
	}
	e.Data, err = json.Marshal(body)
	if err != nil {
		return e, err
	}
	return e, nil
}

// Match TurnMaterializer's stable sort. Existing entries keep their relative
// order and new entries follow in the order supplied by the latest update.
func reconcileBoundaryPlan(e *methods.ConversationEvent, previous map[string]int) (map[string]int, error) {
	var frame, params, update map[string]json.RawMessage
	var entries []map[string]json.RawMessage
	if err := json.Unmarshal(e.Data, &frame); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(frame["params"], &params); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(params["update"], &update); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(update["entries"], &entries); err != nil {
		return nil, err
	}
	type entry struct {
		content string
		value   map[string]json.RawMessage
		rank    int
	}
	ordered := make([]entry, 0, len(entries))
	for _, v := range entries {
		var content string
		if err := json.Unmarshal(v["content"], &content); err != nil {
			return nil, err
		}
		rank, ok := previous[content]
		if !ok {
			rank = math.MaxInt
		}
		ordered = append(ordered, entry{content, v, rank})
	}
	slices.SortStableFunc(ordered, func(a, b entry) int { return cmp.Compare(a.rank, b.rank) })
	order := make(map[string]int, len(entries))
	for i, v := range ordered {
		entries[i] = v.value
		order[v.content] = i
	}
	update["entries"], _ = json.Marshal(entries)
	params["update"], _ = json.Marshal(update)
	frame["params"], _ = json.Marshal(params)
	e.Data, _ = json.Marshal(frame)
	return order, nil
}
