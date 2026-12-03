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
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Only state-bearing records enter this index. In particular, finding the
// boundary must not deserialize all the message chunks preceding the window.
const boundaryPredicate = `kind IN ('sessionBound','sessionState','configState','importCompleted','legacyLeg','historyRebased','handoffChanged','queueChanged','approvalRequested','approvalResolved')
 OR (kind='summaryChanged' AND (json_type(data_json,'$.title') IS NOT NULL OR json_type(data_json,'$.metadata') IS NOT NULL))
 OR (kind='acp' AND (json_type(data_json,'$.payloadRef') IS NOT NULL OR
 (json_extract(data_json,'$.method')='_claude/sdkMessage' AND json_extract(data_json,'$.params.message.type')='active_goal') OR
 (json_extract(data_json,'$.method') IN ('session/update','camber/acp/standard_compaction') AND json_extract(data_json,'$.params.update.sessionUpdate') IN
 ('plan','config_option_update','current_mode_update','available_commands_update','session_info_update','usage_update','compaction_update','compaction_summary_chunk'))))`

const structuralPredicate = `kind IN ('turnStarted','turnEnded','importCompleted','legacyLeg','sessionBound','historyRebased')`
const planPredicate = `kind='acp' AND json_extract(data_json,'$.method')='session/update' AND json_extract(data_json,'$.params.update.sessionUpdate')='plan'`
const statePredicate = `(` + boundaryPredicate + `) AND kind!='queueChanged' AND NOT coalesce((` + planPredicate + `),0)`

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

// Keep only the fields needed for dependency lookups after externalization.
// A state-bearing external row still needs its original payload in the suffix.
const externalLinkFields = messageKey + "," + parentTool + "," + objectID + ",(" + boundaryPredicate + ")"

const eventBytes = `coalesce(b.size,octet_length(e.data_json))+octet_length(e.conversation_id)+octet_length(e.kind)+octet_length(e.at)+64`
const eventSizesFrom = ` FROM conversation_events e LEFT JOIN owned_event_blobs r ON r.conversation_id=e.conversation_id AND r.seq=e.seq
 LEFT JOIN owned_blobs b ON b.digest=r.digest WHERE e.conversation_id=? AND e.seq BETWEEN ? AND ?`

// marker supplies the first importCompleted row for this conversation.
const importedCuts = `
 , messages(key,seq) AS (
 SELECT ` + messageKey + `,seq FROM conversation_events INDEXED BY owned_turn_messages, marker
 WHERE conversation_id=marker.id AND kind='acp' AND ` + messageKey + ` IS NOT NULL AND seq<marker.stop
 UNION ALL SELECT message_key,seq FROM owned_turn_external_links,marker WHERE conversation_id=marker.id AND seq<marker.stop AND message_key IS NOT NULL
 ), spans AS (SELECT key,min(seq) start,max(seq) end FROM messages GROUP BY key),
 cuts AS (SELECT key,start,max(end) OVER (ORDER BY start ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) priorEnd FROM spans)
 SELECT marker.id,start FROM cuts,marker WHERE key GLOB 'user_message_chunk:*' AND coalesce(priorEnd,0)<start`

// Version the names when changing predicates used by INDEXED BY.
var turnPagingIndexes = []string{
	`CREATE INDEX IF NOT EXISTS owned_turn_queue ON conversation_events(conversation_id,seq,` + queueID + `,
 json_extract(data_json,'$.action'),coalesce(json_extract(data_json,'$.beforeItemId'),''),
 coalesce(json_type(data_json,'$.content')='array',0),coalesce(json_type(data_json,'$.options')='object',0)) WHERE kind='queueChanged';`,
	`CREATE INDEX IF NOT EXISTS owned_turn_messages ON conversation_events(conversation_id,` + messageKey + `,seq)
 WHERE kind='acp' AND ` + messageKey + ` IS NOT NULL;`,
	`CREATE INDEX IF NOT EXISTS owned_turn_seq ON conversation_events(conversation_id,kind,seq) WHERE ` + structuralPredicate + `;`,
	`CREATE INDEX IF NOT EXISTS owned_turn_objects_v1 ON conversation_events(conversation_id,` + objectID + `,seq) WHERE ` + objectPredicate + `;`,
	`CREATE INDEX IF NOT EXISTS owned_turn_boundary_state_v2 ON conversation_events(conversation_id,seq) WHERE ` + statePredicate + `;`,
	`CREATE INDEX IF NOT EXISTS owned_turn_plans ON conversation_events(conversation_id,seq) WHERE ` + planPredicate + `;`,
}

const turnPagingSchema = `
CREATE INDEX IF NOT EXISTS owned_turn_suffix_links ON conversation_events(conversation_id,seq)
 WHERE kind='acp' AND (` + messageKey + ` IS NOT NULL OR ` + parentTool + ` IS NOT NULL);
CREATE TABLE IF NOT EXISTS owned_turn_external_links (
 conversation_id TEXT NOT NULL, seq INTEGER NOT NULL, message_key TEXT, parent_tool TEXT, object_id TEXT, boundary_state INTEGER,
 PRIMARY KEY(conversation_id,seq), FOREIGN KEY(conversation_id,seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS owned_turn_external_messages ON owned_turn_external_links(conversation_id,message_key,seq) WHERE message_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS owned_turn_external_objects ON owned_turn_external_links(conversation_id,object_id,seq) WHERE object_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS owned_turn_backfill (
 conversation_id TEXT NOT NULL, seq INTEGER NOT NULL, corrupt INTEGER NOT NULL DEFAULT 0,
 PRIMARY KEY(conversation_id,seq), FOREIGN KEY(conversation_id,seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS owned_import_prompt_starts(
 conversation_id TEXT NOT NULL,seq INTEGER NOT NULL,PRIMARY KEY(conversation_id,seq),
 FOREIGN KEY(conversation_id,seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS owned_turn_import_cuts AFTER INSERT ON conversation_events
 WHEN NEW.kind='importCompleted' AND NOT EXISTS(SELECT 1 FROM conversation_events WHERE conversation_id=NEW.conversation_id AND kind='importCompleted' AND seq<NEW.seq) BEGIN
 INSERT INTO owned_import_prompt_starts WITH marker(id,stop) AS (VALUES(NEW.conversation_id,NEW.seq)) ` + importedCuts + `;
END;
CREATE TRIGGER IF NOT EXISTS owned_turn_externalize_links BEFORE UPDATE OF data_json ON conversation_events
 WHEN OLD.kind='acp' AND json_type(NEW.data_json,'$.payloadRef') IS NOT NULL BEGIN
 INSERT OR REPLACE INTO owned_turn_external_links SELECT OLD.conversation_id,OLD.seq,` + externalLinkFields + ` FROM (SELECT OLD.data_json data_json,'acp' kind);
END;
CREATE TABLE IF NOT EXISTS owned_turn_leg_headers (
 conversation_id TEXT NOT NULL, seq INTEGER NOT NULL, header BLOB NOT NULL,
 PRIMARY KEY(conversation_id,seq), FOREIGN KEY(conversation_id,seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS owned_turn_insert_header AFTER INSERT ON conversation_events
 WHEN NEW.kind IN ('legacyLeg','historyRebased') BEGIN
 INSERT INTO owned_turn_leg_headers SELECT NEW.conversation_id,NEW.seq,` + frozenHeader + ` FROM (SELECT NEW.kind kind,NEW.data_json data_json);
END;
CREATE TABLE IF NOT EXISTS owned_turn_checkpoints(
 conversation_id TEXT NOT NULL,kind TEXT NOT NULL,seq INTEGER NOT NULL,seed BLOB,
 PRIMARY KEY(conversation_id,kind,seq), FOREIGN KEY(conversation_id,seq) REFERENCES conversation_events ON DELETE CASCADE
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS owned_turn_checkpoints_pending ON owned_turn_checkpoints(conversation_id,kind,seq) WHERE seed IS NULL;
CREATE TRIGGER IF NOT EXISTS owned_turn_checkpoint AFTER INSERT ON conversation_events
 WHEN NEW.kind='queueChanged' OR (NEW.kind='acp' AND json_extract(NEW.data_json,'$.method')='session/update' AND json_extract(NEW.data_json,'$.params.update.sessionUpdate')='plan')
 BEGIN
 INSERT INTO owned_turn_checkpoints(conversation_id,kind,seq)
 SELECT NEW.conversation_id,NEW.kind,NEW.seq WHERE NEW.seq/256>coalesce((SELECT max(seq)/256 FROM owned_turn_checkpoints
 WHERE conversation_id=NEW.conversation_id AND kind=NEW.kind),0);
END;`

// A writer opening an existing database publishes paging indexes after
// election. Older readers continue to use their original WAL snapshot.
func upgradeTurnPaging(ctx context.Context, db *sql.DB, installed bool) {
	if !installed {
		start := time.Now()
		for _, index := range turnPagingIndexes {
			if _, err := db.ExecContext(ctx, index); err != nil {
				slog.Warn("Turn paging index build interrupted", "error", err)
				return
			}
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return
		}
		defer tx.Rollback()
		if err = installTurnPaging(ctx, tx); err == nil {
			err = tx.Commit()
		}
		if err != nil {
			slog.Warn("Turn paging index installation interrupted", "error", err)
			return
		}
		slog.Info("Installed turn paging indexes", "elapsed", time.Since(start))
	}
	backfillTurnPaging(ctx, db)
}

func installTurnPaging(ctx context.Context, tx *sql.Tx) error {
	// The indexes already exist on background upgrades. Empty stores install
	// them here so the first append can immediately use turn paging.
	for _, index := range turnPagingIndexes {
		if _, err := tx.ExecContext(ctx, index); err != nil {
			return err
		}
	}
	// Replace only derived definitions changed since the first paging schema.
	_, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS owned_turn_externalize_links;
 DROP TABLE IF EXISTS owned_turn_external_links; DROP INDEX IF EXISTS owned_turn_suffix_links;`+turnPagingSchema+`
 INSERT OR IGNORE INTO owned_turn_checkpoints(conversation_id,kind,seq)
 SELECT conversation_id,kind,min(seq) FROM conversation_events WHERE seq>=256 AND (kind='queueChanged' OR (`+planPredicate+`))
 GROUP BY conversation_id,kind,seq/256;
 INSERT OR IGNORE INTO owned_turn_backfill(conversation_id,seq)
 SELECT conversation_id,seq FROM conversation_events e WHERE kind IN ('legacyLeg','historyRebased') AND NOT EXISTS
 (SELECT 1 FROM owned_turn_leg_headers h WHERE h.conversation_id=e.conversation_id AND h.seq=e.seq)
 UNION ALL SELECT e.conversation_id,e.seq FROM owned_event_blobs b JOIN conversation_events e USING(conversation_id,seq) WHERE e.kind='acp'
 UNION ALL SELECT conversation_id,min(seq) FROM conversation_events WHERE kind='importCompleted' GROUP BY conversation_id`)
	return err
}

// The persistent worklist survives writer replacement. One bad payload affects
// only cuts in its own conversation. Readers replay while a link is unknown.
func backfillTurnPaging(ctx context.Context, db *sql.DB) {
	started := time.Now()
	var count int
	for ctx.Err() == nil {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return
		}
		err = backfillTurnRecord(ctx, tx)
		if errors.Is(err, sql.ErrNoRows) {
			var id string
			err = tx.QueryRowContext(ctx, "SELECT conversation_id FROM owned_turn_checkpoints WHERE seed IS NULL LIMIT 1").Scan(&id)
			if err == nil {
				t := OwnedTx{ctx: ctx, tx: tx, id: id}
				err = t.fillTurnCheckpoint()
			}
		}
		if err != nil {
			tx.Rollback()
			if errors.Is(err, sql.ErrNoRows) {
				slog.Info("Finished turn paging upgrade", "rows", count, "elapsed", time.Since(started))
			} else if ctx.Err() == nil {
				slog.Warn("Turn paging upgrade interrupted", "error", err)
			}
			return
		}
		if err = tx.Commit(); err != nil {
			slog.Warn("Commit turn paging upgrade", "error", err)
			return
		}
		count++
	}
}

func backfillTurnRecord(ctx context.Context, tx *sql.Tx) error {
	var e methods.ConversationEvent
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT e.conversation_id,e.seq,e.kind,e.data_json FROM owned_turn_backfill q
 JOIN conversation_events e USING(conversation_id,seq) WHERE q.corrupt=0 ORDER BY q.conversation_id,q.seq LIMIT 1`).Scan(&e.ConversationID, &e.Seq, &e.Kind, &raw)
	if err != nil {
		return err
	}
	e.Data = raw
	t := OwnedTx{ctx: ctx, tx: tx, id: e.ConversationID}
	if err = t.HydrateOwnedEvent(&e); err != nil {
		if !errors.Is(err, ErrOwnedCorruptPayload) {
			return err
		}
		slog.Warn("Corrupt historical paging payload", "conversation", t.id, "seq", e.Seq)
		_, err = tx.ExecContext(ctx, "UPDATE owned_turn_backfill SET corrupt=1 WHERE conversation_id=? AND seq=?", t.id, e.Seq)
		return err
	}
	if e.Kind == "importCompleted" {
		_, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO owned_import_prompt_starts WITH marker(id,stop) AS (VALUES(?,?))`+importedCuts, t.id, e.Seq)
	} else if e.Kind == "acp" {
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO owned_turn_external_links SELECT ?,?,`+externalLinkFields+` FROM (SELECT ? data_json,'acp' kind)`, t.id, e.Seq, []byte(e.Data))
	} else {
		_, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO owned_turn_leg_headers SELECT ?,?,`+frozenHeader+` FROM (SELECT ? kind,? data_json)`, t.id, e.Seq, e.Kind, []byte(e.Data))
	}
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM owned_turn_backfill WHERE conversation_id=? AND seq=?", t.id, e.Seq)
	return err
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
		return out, jsonrpc2.ErrInvalidParams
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
	if p.StartSeq != 0 {
		if p.Cursor != "" || p.StartSeq < 1 {
			return out, jsonrpc2.ErrInvalidParams
		}
		if p.StartSeq > head {
			return out, ErrOwnedCursorAhead
		}
		c.Next = p.StartSeq
	}
	if p.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(p.Cursor)
		if err != nil || json.Unmarshal(raw, &c) != nil || c.encode() != p.Cursor || c.Store != p.StoreID || c.Conversation != p.ConversationID || c.End < 1 || c.End > head || c.Next < 0 || c.Next > c.End {
			return out, ErrOwnedCursorAhead
		}
	}
	out.ThroughSeq = c.End
	var excerptFrom int64
	if c.Next == 0 {
		first, boundary, err := t.turnBoundary(c.End, p.Turns, bounded, p.DeferSettledTools || (!p.PagedHistory && bounded && pack), p.PagedHistory, &excerptFrom)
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
			var setupOnly bool
			err = t.tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM conversation_events WHERE conversation_id=? AND seq<? AND kind NOT IN ('sessionBound','sessionState','configState','summaryChanged'))`, t.id, candidate).Scan(&setupOnly)
			if err != nil {
				return out, err
			}
			if setupOnly {
				candidate = 1
				seed = nil
			}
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
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(sum(`+eventBytes+`),0)`+eventSizesFrom, t.id, first, end).Scan(&estimate)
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
func (t *OwnedTx) turnBoundary(end int64, turns int, bounded, deferPastTools, pagedHistory bool, excerptFrom *int64) (int64, []methods.ConversationEventV2, error) {
	// A peer may still be running the previous writer.
	var installed bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='owned_turn_backfill')`).Scan(&installed)
	if err != nil || !installed {
		return 1, nil, err
	}
	var incomplete bool
	err = t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM owned_turn_backfill WHERE conversation_id=? AND seq<=?)`, t.id, end).Scan(&incomplete)
	if err != nil || incomplete {
		return 1, nil, err
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq FROM conversation_events INDEXED BY owned_turn_seq
 WHERE conversation_id=? AND `+structuralPredicate+` AND kind='turnStarted' AND seq<=?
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
	// A repeated bind for the same leg stages a replacement projection. Replay
	// that replacement atomically when the window reaches it.
	rebind, err := t.lastRebind(end)
	if err != nil {
		return 0, nil, err
	}

	// An unfinished replacement still needs the prior projection for display.
	// Once promoted, modern clients can cross the bind but must replay the
	// staging interval as a unit. Legacy clients can only start after promotion.
	var promotion int64
	if rebind > 0 {
		err = t.tx.QueryRowContext(t.ctx, `SELECT coalesce(min(seq),0) FROM conversation_events INDEXED BY owned_turn_seq
 WHERE conversation_id=? AND seq>? AND seq<=? AND `+structuralPredicate+` AND kind IN ('importCompleted','historyRebased')`, t.id, rebind, end).Scan(&promotion)
		if err != nil || promotion == 0 {
			return 1, nil, err
		}
	}
	// Resolve transitive dependencies. Widening for one tool can expose
	// another tool update whose creation is still outside the window.
	for first > 1 {
		// A deferring reader keeps updates for tools on older pages.
		// Prepend applies those patches to the original tool. Continue to
		// include compactions and subagent roots needed to group child rows.
		var settled int64
		if deferPastTools {
			err = t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq),0) FROM conversation_events INDEXED BY owned_turn_seq
 WHERE conversation_id=? AND `+structuralPredicate+` AND kind='turnEnded' AND seq<?`, t.id, first).Scan(&settled)
			if err != nil {
				return 0, nil, err
			}
		}
		// Prefer an immediately preceding related turn if it adds little
		// history. A large turn can consist mostly of tool patches and
		// yield too few visible rows to fill a desktop viewport on its own.
		if deferPastTools && len(starts) > 1 && first == starts[0] && first-starts[1] <= 512 {
			var priorBytes int64
			err = t.tx.QueryRowContext(t.ctx, `SELECT coalesce(sum(`+eventBytes+`),0)`+eventSizesFrom, t.id, starts[1], first-1).Scan(&priorBytes)
			if err != nil {
				return 0, nil, err
			}
			if priorBytes <= methods.ConversationFirstTailBytes/3 {
				settled = min(settled, starts[1]-1)
			}
		}
		var crossing sql.NullInt64
		err = t.tx.QueryRowContext(t.ctx, `WITH suffix_objects(id) AS MATERIALIZED (
 SELECT `+objectID+` FROM conversation_events WHERE conversation_id=?1 AND seq BETWEEN ?3 AND ?2 AND `+objectPredicate+`
 UNION SELECT object_id FROM owned_turn_external_links WHERE conversation_id=?1 AND seq BETWEEN ?3 AND ?2 AND object_id IS NOT NULL),
 crossed AS MATERIALIZED (
 SELECT `+objectID+` id,min(seq) begin FROM conversation_events INDEXED BY owned_turn_objects_v1
 WHERE conversation_id=?1 AND seq<?3 AND `+objectPredicate+` AND `+objectID+` IN (SELECT id FROM suffix_objects) GROUP BY `+objectID+`),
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
 UNION ALL SELECT min(seq) FROM owned_turn_external_links WHERE conversation_id=?1 AND seq<?3 AND message_key IN (SELECT message FROM suffix)
 UNION ALL SELECT min(seq) FROM owned_turn_external_links WHERE conversation_id=?1 AND seq<?3 AND object_id IN
 (SELECT parent FROM suffix UNION SELECT id FROM suffix_objects)
 UNION ALL SELECT begin FROM crossed WHERE begin>?4 OR id IN (SELECT object_id FROM owned_turn_external_links WHERE conversation_id=?1 AND seq BETWEEN ?3 AND ?2) OR (
 SELECT max(json_type(data_json,'$.params.update.compactionId') IS NOT NULL)
 OR max(json_extract(data_json,'$.params.update._meta.claudeCode.subagent') IS 1)
 OR sum(json_extract(data_json,'$.params.update.sessionUpdate')='tool_call')!=1
 FROM conversation_events INDEXED BY owned_turn_objects_v1 WHERE conversation_id=?1 AND seq<=?2
 AND `+objectPredicate+` AND `+objectID+`=crossed.id))`, t.id, end, first, settled).Scan(&crossing)
		if err != nil {
			return 0, nil, err
		}
		if !crossing.Valid {
			seedFrom := rebind
			if !pagedHistory {
				var frozen bool
				err = t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM conversation_events INDEXED BY owned_turn_seq
 WHERE conversation_id=? AND seq BETWEEN ? AND ? AND `+structuralPredicate+` AND kind IN ('legacyLeg','historyRebased'))`, t.id, first, end).Scan(&frozen)
				if err != nil || frozen || promotion >= first {
					return 1, nil, err
				}
			} else if rebind > 0 && first <= promotion {
				if first > rebind {
					first = rebind
					continue
				}
				seedFrom, err = t.lastRebind(first - 1)
				if err != nil {
					return 0, nil, err
				}
			}
			cut, boundary, err := t.turnBoundaryState(first, seedFrom)
			if err != nil || cut == first || cut <= 1 {
				return cut, boundary, err
			}
			// A required state row overflows the seed. Include its turn in the
			// streamed suffix and check dependencies again at the earlier cut.
			crossing.Int64 = cut
		}
		err = t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq),1) FROM conversation_events INDEXED BY owned_turn_seq WHERE conversation_id=? AND `+structuralPredicate+` AND kind='turnStarted' AND seq<=?`, t.id, crossing.Int64).Scan(&first)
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
	return 1, nil, nil
}

// A legacy session/load replay has no turnStarted records. Its identified
// user messages delimit pageable groups unless a named message continues
// across the cut. Tool and compaction dependencies are checked separately.
func (t *OwnedTx) importedPromptStarts(before int64, limit int) ([]int64, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq FROM owned_import_prompt_starts WHERE conversation_id=? AND seq<? ORDER BY seq DESC LIMIT ?`, t.id, before, limit)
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
 SELECT e.seq,sum(`+eventBytes+`) OVER (ORDER BY e.seq DESC ROWS UNBOUNDED PRECEDING) AS total`+eventSizesFrom+`) WHERE total>? ORDER BY seq DESC LIMIT 1`, t.id, first, end, budget).Scan(&crossing)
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

func (t *OwnedTx) lastRebind(end int64) (int64, error) {
	var rebind int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq),0) FROM (
 SELECT seq,json_extract(data_json,'$.legId') leg,lag(json_extract(data_json,'$.legId')) OVER (ORDER BY seq) prior
 FROM conversation_events INDEXED BY owned_cli_leg_bounds WHERE kind='sessionBound' AND conversation_id=? AND seq<=?) WHERE leg=prior`, t.id, end).Scan(&rebind)
	return rebind, err
}

func (t *OwnedTx) turnBoundaryState(first, rebind int64) (int64, []methods.ConversationEventV2, error) {
	boundary, size, retry, err := t.turnQueueBoundary(first, rebind)
	if err != nil || retry != 0 {
		return retry, nil, err
	}
	planStart, planOrder, err := t.boundaryPlanOrder(first, rebind)
	if err != nil {
		return 0, nil, err
	}
	rows, err := t.tx.QueryContext(t.ctx, `WITH sources AS (
 SELECT conversation_id,seq,kind,at,data_json FROM conversation_events INDEXED BY owned_turn_boundary_state_v2
 WHERE conversation_id=?1 AND seq<?2 AND seq>=?3 AND `+statePredicate+`
 UNION ALL SELECT conversation_id,seq,kind,at,data_json FROM conversation_events INDEXED BY owned_turn_plans
 WHERE conversation_id=?1 AND seq<?2 AND seq>=?5 AND `+planPredicate+`
 ), state AS (
 SELECT seq,kind,at,CASE WHEN kind IN ('legacyLeg','historyRebased') THEN
 (SELECT header FROM owned_turn_leg_headers h WHERE h.conversation_id=e.conversation_id AND h.seq=e.seq AND octet_length(header)<=?4)
 ELSE data_json END data_json,CASE WHEN kind='acp' THEN json_extract(data_json,'$.params.update.compactionId') END compact, CASE
 WHEN kind IN ('approvalRequested','approvalResolved','legacyLeg','historyRebased','sessionBound') THEN cast(seq AS text)
 WHEN kind='acp' AND json_extract(data_json,'$.method')='_claude/sdkMessage' THEN 'active_goal'
 WHEN kind='acp' THEN CASE json_extract(data_json,'$.params.update.sessionUpdate')
 WHEN 'plan' THEN cast(seq AS text) WHEN 'compaction_update' THEN cast(seq AS text) WHEN 'compaction_summary_chunk' THEN cast(seq AS text) ELSE coalesce(json_extract(data_json,'$.params.update.sessionUpdate'),cast(seq AS text)) END
 ELSE kind END slot
 FROM sources e WHERE NOT (kind='acp' AND json_type(data_json,'$.payloadRef') IS NOT NULL AND EXISTS(
 SELECT 1 FROM owned_turn_external_links l WHERE l.conversation_id=e.conversation_id AND l.seq=e.seq AND coalesce(l.boundary_state,0)=0))
),
 retained AS (SELECT *,row_number() OVER (PARTITION BY slot ORDER BY seq DESC) n FROM state WHERE kind!='approvalResolved' AND
 (kind!='approvalRequested' OR seq NOT IN (SELECT json_extract(data_json,'$.requestSeq') FROM state WHERE kind='approvalResolved' AND json_extract(data_json,'$.requestSeq') IS NOT NULL)))
 SELECT seq,kind,at,data_json,coalesce(kind='acp' AND json_extract(data_json,'$.method')='session/update' AND
 json_extract(data_json,'$.params.update.sessionUpdate')='plan',0) FROM retained WHERE (n=1 OR seq IN (
 SELECT max(seq) FROM state WHERE slot='session_info_update' AND json_type(data_json,'$.params.update.title') IS NOT NULL UNION
 SELECT max(seq) FROM state WHERE slot='session_info_update' AND json_type(data_json,'$.params.update.updatedAt') IS NOT NULL UNION
 SELECT max(seq) FROM state,json_each(data_json,'$.params.update._meta') m WHERE slot='session_info_update' GROUP BY m.key,m.type UNION
 SELECT max(seq) FROM state WHERE slot='session_info_update' AND json_type(data_json,'$.params.update._meta.codex.goal') IS NOT NULL UNION
 SELECT max(seq) FROM state WHERE kind='summaryChanged' AND json_type(data_json,'$.title') IS NOT NULL UNION
 SELECT max(seq) FROM state WHERE kind='summaryChanged' AND json_type(data_json,'$.metadata') IS NOT NULL))
 AND (compact IS NULL OR compact=(SELECT compact FROM state WHERE compact IS NOT NULL ORDER BY seq DESC LIMIT 1))
 ORDER BY seq`, t.id, first, rebind, maxBoundaryBytes, planStart)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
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
			return e.Seq, nil, nil
		}
		if isPlan {
			planOrder, err = reconcileBoundaryPlan(&e, planOrder)
			if err != nil {
				return e.Seq, nil, nil
			}
			plan = &methods.ConversationEventV2{ConversationEvent: e}
			continue
		}
		if e.Kind == "legacyLeg" && e.Seq >= planStart {
			plan = nil
			planOrder = nil
		}
		size += len(e.Data) + 128
		// Required external state is delivered through the sliced suffix.
		if _, ok := parsePayloadReference(e.Data); ok || size > maxBoundaryBytes || len(boundary) >= maxBoundaryRows {
			return e.Seq, nil, nil
		}
		boundary = append(boundary, methods.ConversationEventV2{ConversationEvent: e})
	}
	if err := rows.Err(); err != nil {
		return 0, nil, fmt.Errorf("read turn boundary: %w", err)
	}
	if plan != nil {
		if size+len(plan.Data)+128 > maxBoundaryBytes || len(boundary) >= maxBoundaryRows {
			return plan.Seq, nil, nil
		}
		boundary = append(boundary, *plan)
	}
	slices.SortFunc(boundary, func(a, b methods.ConversationEventV2) int { return cmp.Compare(a.Seq, b.Seq) })
	return first, boundary, nil
}

// Fold only the queue's small indexed fields. Read prompt bodies only for
// items still present immediately before the final transition, then replay
// that transition to retain the exact revision (including an empty queue).
func (t *OwnedTx) turnQueueBoundary(first, rebind int64) ([]methods.ConversationEventV2, int, int64, error) {
	order, last, terminalID, err := t.foldQueue(first, rebind)
	if err != nil || order == nil {
		return nil, 0, max(1, last), err
	}
	if last == 0 {
		return nil, 0, 0, nil
	}
	if order.Len()+1 > maxBoundaryRows {
		var starts []int64
		for elem := order.Front(); elem != nil; elem = elem.Next() {
			starts = append(starts, elem.Value.(*boundaryQueueItem).Added)
		}
		slices.Sort(starts)
		return nil, 0, starts[maxBoundaryRows-1], nil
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
			if other.Placed < q.Placed {
				before = other.ID
				break
			}
		}
		e, err := t.queueAddition(q, before, q.ID == terminalID, maxBoundaryBytes-size)
		if err != nil || e.Data == nil {
			return nil, 0, q.Added, err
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
		return nil, 0, last, err
	}
	e.Data = raw
	size += len(raw) + 128
	if size > maxBoundaryBytes {
		return nil, 0, last, nil
	}
	return append(boundary, methods.ConversationEventV2{ConversationEvent: e}), size, 0, nil
}

func (t *OwnedTx) foldQueue(first, rebind int64) (*list.List, int64, string, error) {
	var checkpoint []boundaryQueueItem
	start, err := t.turnCheckpoint("queueChanged", first, rebind, &checkpoint)
	if err != nil {
		return nil, 0, "", err
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq,coalesce(`+queueID+`,''),coalesce(json_extract(data_json,'$.action'),''),
 coalesce(json_extract(data_json,'$.beforeItemId'),''),coalesce(json_type(data_json,'$.content')='array',0),
 coalesce(json_type(data_json,'$.options')='object',0),seq=(SELECT max(seq) FROM conversation_events
 INDEXED BY owned_turn_queue WHERE conversation_id=?1 AND seq<?2 AND seq>=?3 AND kind='queueChanged')
 FROM conversation_events INDEXED BY owned_turn_queue WHERE conversation_id=?1 AND seq<?2 AND seq>=?3 AND kind='queueChanged' ORDER BY seq`, t.id, first, start)
	if err != nil {
		return nil, 0, "", err
	}
	defer rows.Close()
	order := new(list.List)
	items := make(map[string]*list.Element)
	for i := range checkpoint {
		q := &checkpoint[i]
		items[q.ID] = order.PushBack(q)
	}
	var last int64
	var terminalID string
	for rows.Next() {
		var seq int64
		var id, action, before string
		var content, options, final bool
		if err := rows.Scan(&seq, &id, &action, &before, &content, &options, &final); err != nil {
			return nil, 0, "", err
		}
		if id == "" {
			return nil, seq, "", nil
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
			elem = order.PushBack(&boundaryQueueItem{ID: id, Added: seq})
			items[id] = elem
		}
		if elem == nil {
			return nil, seq, "", nil
		}
		q := elem.Value.(*boundaryQueueItem)
		switch action {
		case "added", "moved":
			q.Placed = seq
			if before == "" {
				order.MoveToBack(elem)
			} else if target := items[before]; target != nil && target != elem {
				order.MoveBefore(elem, target)
			} else {
				return nil, seq, "", nil
			}
		case "edited":
		case "started", "dropped":
			order.Remove(elem)
			delete(items, id)
			continue
		default:
			return nil, seq, "", nil
		}
		q.Latest = seq
		if content || action != "moved" {
			q.Content = seq
		}
		if options {
			q.Options = seq
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, "", err
	}
	return order, last, terminalID, nil
}

// Sequence numbers identify the source of each field in a synthetic addition.
type boundaryQueueItem struct {
	ID                                      string
	Added, Placed, Latest, Content, Options int64
}

func (t *OwnedTx) queueAddition(q *boundaryQueueItem, before string, terminal bool, budget int) (methods.ConversationEvent, error) {
	e := methods.ConversationEvent{ConversationID: t.id, Kind: "queueChanged", Seq: q.Placed}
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
 WHERE p.conversation_id=?1 AND p.seq=?2`, t.id, q.Placed, q.Latest, q.Content, q.Options, q.Added, terminal).Scan(&e.At, &base, &content, &options)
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
