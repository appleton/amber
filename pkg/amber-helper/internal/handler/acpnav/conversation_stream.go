package acpnav

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/methods"
)

var (
	ErrOwnedNotFound        = errors.New("owned conversation not found")
	ErrOwnedCursorAhead     = errors.New("conversation cursor exceeds log head")
	ErrOwnedReceiptConflict = errors.New("conversation command receipt conflicts with existing receipt")
	ErrOwnedBindingConflict = errors.New("agent session binding already in use")
)

// OwnedTx is valid only during its callback. Return an error to roll back all
// events, receipts and control records. Use only tx methods inside a callback.
type OwnedTx struct {
	ctx              context.Context
	tx               *sql.Tx
	id               string
	hydrate          bool
	hooks            *OwnedProjectionHooks
	changedAgent     string
	appended         bool
	keepRecency      bool
	foldFrom         int64
	legacyTurnPaging bool
}

// KeepRecency leaves the conversation's sidebar position unchanged for the
// next turnStarted in this transaction. The legacy desktop moves a row up only
// when a UI surface starts the turn, never for a control CLI prompt.
func (t *OwnedTx) KeepRecency() { t.keepRecency = true }

// EnableOwnedSchema adds standalone session storage to the dedicated navigation
// database without changing the shared navigation migration version.
func (s *Server) EnableOwnedSchema(ctx context.Context) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	return s.store.migrateOwned(ctx)
}

// EnrollOwned enrolls an existing navigation row. The optional initializer
// runs once, in the same transaction as enrollment. SeedOwned owns creation.
func (s *Server) EnrollOwned(ctx context.Context, id string, init func(*OwnedTx) error) error {
	return s.withOwnedTx(ctx, id, func(t *OwnedTx) error {
		result, err := t.tx.ExecContext(ctx, `INSERT INTO owned_conversations(conversation_id)
			SELECT id FROM conversations WHERE id=? AND archived=0
			ON CONFLICT(conversation_id) DO NOTHING`, id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return t.requireMember(false)
		}
		if init != nil {
			return init(t)
		}
		return nil
	})
}

func (s *Server) OwnedList(ctx context.Context) ([]methods.ConversationSummary, error) {
	if s.store == nil {
		return nil, sql.ErrConnDone
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT c.id,c.title,c.agent_server FROM owned_conversations o
		JOIN conversations c ON c.id=o.conversation_id WHERE c.archived=0 ORDER BY c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []methods.ConversationSummary{}
	for rows.Next() {
		var item methods.ConversationSummary
		if err := rows.Scan(&item.ConversationID, &item.Title, &item.AgentServer); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// WatchOwnedAppends coalesces local commits for one conversation. Register
// before reading the head so a concurrent append cannot be missed.
func (s *Server) WatchOwnedAppends(id string) (<-chan struct{}, func()) {
	s.ownedWakeMu.Lock()
	defer s.ownedWakeMu.Unlock()
	if s.ownedWatchers == nil {
		s.ownedWatchers = make(map[string]map[chan struct{}]struct{})
	}
	if s.ownedWatchers[id] == nil {
		s.ownedWatchers[id] = make(map[chan struct{}]struct{})
	}
	ch := make(chan struct{}, 1)
	s.ownedWatchers[id][ch] = struct{}{}
	return ch, func() {
		s.ownedWakeMu.Lock()
		defer s.ownedWakeMu.Unlock()
		delete(s.ownedWatchers[id], ch)
		if len(s.ownedWatchers[id]) == 0 {
			delete(s.ownedWatchers, id)
		}
	}
}

// RunOwnedStreamPoll observes peer commits and membership loss with one
// indexed head lookup per watched ID in a shared snapshot. Local appends
// signal immediately, independently of this fallback and of writer election.
func (s *Server) RunOwnedStreamPoll(ctx context.Context) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	var previous map[string]int64
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			previous = s.pollOwnedStreamHeads(ctx, previous)
		}
	}
}

func (s *Server) pollOwnedStreamHeads(ctx context.Context, previous map[string]int64) map[string]int64 {
	s.ownedWakeMu.Lock()
	ids := slices.Collect(maps.Keys(s.ownedWatchers))
	s.ownedWakeMu.Unlock()
	if len(ids) == 0 {
		return nil
	}
	heads, err := s.ownedStreamHeads(ctx, ids)
	s.ownedWakeMu.Lock()
	defer s.ownedWakeMu.Unlock()
	for _, id := range ids {
		old, seen := previous[id]
		// On storage failure let each reader surface its normal page error.
		if err != nil || !seen || old != heads[id] {
			s.wakeConversationLocked(id)
		}
	}
	return heads
}

func (s *Server) ownedStreamHeads(ctx context.Context, ids []string) (map[string]int64, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.snapshots.QueryContext(ctx, `SELECT w.value,
 CASE WHEN m.conversation_id IS NULL THEN -1 ELSE
 (SELECT coalesce(max(seq),0) FROM conversation_events WHERE conversation_id=w.value) END
 FROM json_each(?) w LEFT JOIN owned_conversations m ON m.conversation_id=w.value`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	heads := make(map[string]int64, len(ids))
	for rows.Next() {
		var id string
		var head int64
		if err := rows.Scan(&id, &head); err != nil {
			return nil, err
		}
		heads[id] = head
	}
	return heads, rows.Err()
}

func (s *Server) wakeConversationLocked(id string) {
	for ch := range s.ownedWatchers[id] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// OwnedAppendWake closes after the next local append commits. Subscribe to
// the signal before reading the snapshot to cover commits racing that read.
// Other processes observe the same WAL via their fallback poll.
func (s *Server) OwnedAppendWake() <-chan struct{} {
	s.ownedWakeMu.Lock()
	defer s.ownedWakeMu.Unlock()
	if s.ownedWake == nil {
		s.ownedWake = make(chan struct{})
	}
	return s.ownedWake
}

// LastOwnedEventTime reads only the timestamp, even for a large ACP payload.
func (s *Server) LastOwnedEventTime(ctx context.Context, id string) (time.Time, error) {
	var stamp string
	err := s.store.snapshots.QueryRowContext(ctx, `SELECT at FROM conversation_events WHERE conversation_id=? ORDER BY seq DESC LIMIT 1`, id).Scan(&stamp)
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339Nano, stamp)
}

// OwnedHeadPage reads membership, head and rows in a single WAL snapshot.
func (s *Server) OwnedHeadPage(ctx context.Context, id string, after int64, limit int) (int64, []methods.ConversationEvent, error) {
	return s.ownedHeadPage(ctx, id, after, limit, false, false)
}

// OwnedInspectPage reads an enrolled conversation even when the nav row is archived.
func (s *Server) OwnedInspectPage(ctx context.Context, id string, after int64, limit int) (int64, []methods.ConversationEvent, error) {
	return s.ownedHeadPage(ctx, id, after, limit, true, false)
}

func (s *Server) ownedHeadPage(ctx context.Context, id string, after int64, limit int, includeArchived, bounded bool) (int64, []methods.ConversationEvent, error) {
	if s.store == nil {
		return 0, nil, sql.ErrConnDone
	}
	tx, err := s.store.snapshots.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	t := OwnedTx{ctx: ctx, tx: tx, id: id, hydrate: s.ownedProjections.Load()}
	if err := t.requireMember(includeArchived); err != nil {
		return 0, nil, err
	}
	if bounded {
		return t.readPage(after, limit, true)
	}
	return t.HeadPage(after, limit)
}

func (s *Server) OwnedWrite(ctx context.Context, id string, fn func(*OwnedTx) error) error {
	return s.withOwnedTx(ctx, id, func(t *OwnedTx) error {
		if err := t.requireMember(false); err != nil {
			return err
		}
		return fn(t)
	})
}

// WalkOwnedForRecovery includes archived conversations. Each visit is a
// separate write transaction. Call before exposing the standalone listener.
func (s *Server) WalkOwnedForRecovery(ctx context.Context, fn func(id string, tx *OwnedTx) error) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT conversation_id FROM owned_conversations ORDER BY conversation_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range ids {
		if err := s.withOwnedTx(ctx, id, func(t *OwnedTx) error {
			if err := t.requireMember(true); err != nil {
				return err
			}
			return fn(id, t)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (t *OwnedTx) HeadPage(after int64, limit int) (int64, []methods.ConversationEvent, error) {
	if after < 0 || after > methods.ConversationMaxSeq || limit < 1 || limit > methods.ConversationPageSize {
		return 0, nil, fmt.Errorf("invalid conversation page after %d limit %d", after, limit)
	}
	return t.readPage(after, limit, false)
}

func (t *OwnedTx) readPage(after int64, limit int, bounded bool) (int64, []methods.ConversationEvent, error) {
	head, err := t.ownedHead()
	if err != nil {
		return 0, nil, err
	}
	if after > head {
		return head, nil, ErrOwnedCursorAhead
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq,at,kind,CASE WHEN NOT ? OR octet_length(data_json)<=? THEN data_json END
 FROM conversation_events WHERE conversation_id=? AND seq>? ORDER BY seq LIMIT ?`, bounded, ownedInlineBytes, t.id, after, limit)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	events := make([]methods.ConversationEvent, 0, limit)
	used := 2
	for rows.Next() {
		event := methods.ConversationEvent{ConversationID: t.id}
		var raw []byte
		if err := rows.Scan(&event.Seq, &event.At, &event.Kind, &raw); err != nil {
			return 0, nil, err
		}
		event.Data = raw
		if bounded && raw == nil {
			digest, total, err := t.inlineDigest(event.Seq)
			if err != nil {
				return 0, nil, err
			}
			event.Data, err = payloadReference(digest, total)
			if err != nil {
				return 0, nil, err
			}
		}
		if bounded {
			encoded, err := json.Marshal(event)
			if err != nil {
				return 0, nil, err
			}
			if used+len(encoded)+1 > ownedPageBytes {
				if len(events) == 0 {
					return 0, nil, ErrOwnedPayloadTooLarge
				}
				break
			}
			used += len(encoded) + 1
		} else if t.hydrate {
			if err := t.HydrateOwnedEvent(&event); err != nil {
				return head, nil, err
			}
		}
		events = append(events, event)
	}
	return head, events, rows.Err()
}

func (t *OwnedTx) Append(kind string, data any) (int64, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return 0, err
	}
	var seq int64
	err = t.tx.QueryRowContext(t.ctx, `INSERT INTO conversation_events(conversation_id,seq,at,kind,data_json)
		SELECT ?, COALESCE(MAX(seq),0)+1, ?, ?, ? FROM conversation_events WHERE conversation_id=?
		RETURNING seq`, t.id, time.Now().UTC().Format(time.RFC3339Nano), kind, raw, t.id).Scan(&seq)
	if err == nil {
		t.appended = true
		if t.hydrate && (kind == "queueChanged" || (kind == "acp" && bytes.Contains(raw, []byte(`"plan"`)))) && t.foldFrom == 0 {
			t.foldFrom = seq
		}
		if t.hooks != nil {
			if kind == "acp" && bytes.Contains(raw, []byte("available_commands_update")) {
				var agent string
				err = t.tx.QueryRowContext(t.ctx, "SELECT agent_server FROM conversations WHERE id=?", t.id).Scan(&agent)
				if err != nil {
					return seq, err
				}
				changed, err := t.hooks.SessionCommands(t, t.id, normalizeAgentServerName(agent), raw)
				if err != nil {
					return seq, err
				}
				if changed {
					t.changedAgent = normalizeAgentServerName(agent)
				}
			}
			err = t.ApplyOwnedAppend(kind, seq, raw, kind == "turnEnded" && t.hooks.CompletionViewed(t.id))
		} else if len(raw) > ownedInlineBytes {
			digest := sha256.Sum256(raw)
			err = t.putInlineDigest(seq, digest[:], int64(len(raw)))
		}
	}
	return seq, err
}

// Receipt returns empty state and nil error on a miss.
func (t *OwnedTx) Receipt(commandID string) (digest, state string, result json.RawMessage, err error) {
	var raw []byte
	err = t.tx.QueryRowContext(t.ctx, `SELECT digest,state,result_json FROM conversation_receipts WHERE conversation_id=? AND command_id=?`, t.id, commandID).Scan(&digest, &state, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil, nil
	}
	return digest, state, raw, err
}

// PutReceipt allows a new receipt or the settlement of a matching reservation.
// The terminal result is immutable. A duplicate caller reads it with Receipt.
func (t *OwnedTx) PutReceipt(commandID, digest, state string, result json.RawMessage) error {
	if (state == "pending" && result != nil) || (state != "pending" && !json.Valid(result)) {
		return errors.New("invalid result for conversation receipt state")
	}
	res, err := t.tx.ExecContext(t.ctx, `INSERT INTO conversation_receipts(conversation_id,command_id,digest,state,result_json)
		VALUES(?,?,?,?,?) ON CONFLICT(conversation_id,command_id) DO UPDATE SET state=excluded.state,result_json=excluded.result_json
		WHERE conversation_receipts.digest=excluded.digest AND conversation_receipts.state='pending' AND excluded.state!='pending'`, t.id, commandID, digest, state, []byte(result))
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err == nil && count == 0 {
		return ErrOwnedReceiptConflict
	}
	return err
}

func (t *OwnedTx) FailPending() error {
	const unknown = `{"code":-32040,"message":"Command delivery is unknown after helper restart","data":{"reason":"DELIVERY_UNKNOWN"}}`
	_, err := t.tx.ExecContext(t.ctx, `UPDATE conversation_receipts SET state='error',result_json=? WHERE conversation_id=? AND state='pending'`, []byte(unknown), t.id)
	return err
}

// SetControlRecord takes the same unprefixed key as Server.WriteControlState.
func (t *OwnedTx) SetControlRecord(key string, record any) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO metadata(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, "control/"+key, string(raw))
	return err
}

func (s *Server) withOwnedTx(ctx context.Context, id string, fn func(*OwnedTx) error) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	tx, err := s.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t := OwnedTx{ctx: ctx, tx: tx, id: id, hooks: s.projectionHooks.Load(), hydrate: s.ownedProjections.Load()}
	if err := fn(&t); err != nil {
		return err
	}
	if t.foldFrom != 0 {
		if err := t.completeTurnCheckpoints(); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if t.changedAgent != "" {
		t.hooks.CommandsCommitted(t.changedAgent)
	}
	if t.appended {
		s.ownedWakeMu.Lock()
		s.wakeConversationLocked(id)
		if s.ownedWake != nil {
			close(s.ownedWake)
			s.ownedWake = nil
		}
		s.ownedWakeMu.Unlock()
	}
	return nil
}

func (t *OwnedTx) requireMember(includeArchived bool) error {
	var exists bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM owned_conversations o JOIN conversations c
		ON c.id=o.conversation_id WHERE o.conversation_id=? AND (? OR c.archived=0))`, t.id, includeArchived).Scan(&exists)
	if err != nil {
		return err
	}
	if !exists {
		return ErrOwnedNotFound
	}
	return nil
}

// CreateOwnedSeed commits a new navigation row, its first binding, and any
// staged events/control record together. The caller handles same-seed retries
// before contacting the agent. Never close an ambiguous session on conflict.
func (s *Server) CreateOwnedSeed(ctx context.Context, c methods.ACPNavConversation, legID string, init func(*OwnedTx) error) error {
	if c.ID == "" || legID == "" || c.AgentServer == "" || c.SessionID == "" || c.WorkspacePath == "" {
		return errors.New("incomplete owned seed")
	}
	c.AgentServer = normalizeAgentServerName(c.AgentServer)
	return s.withOwnedTx(ctx, c.ID, func(t *OwnedTx) error {
		// The default provider was also stored under these legacy aliases.
		names := []string{c.AgentServer, c.AgentServer, c.AgentServer}
		if c.AgentServer == defaultAgentServerName {
			names[1], names[2] = "default", ""
		}
		var used bool
		err := t.tx.QueryRowContext(ctx, `SELECT
			EXISTS(SELECT 1 FROM conversations WHERE id=?1 OR
				(agent_server IN (?2,?3,?4) AND session_id=?5))
			OR EXISTS(SELECT 1 FROM conversation_legs WHERE committed=1 AND
				((agent_server IN (?2,?3,?4) AND session_id=?5) OR
				(target_agent_server IN (?2,?3,?4) AND target_session_id=?5)))
			OR EXISTS(SELECT 1 FROM owned_legs WHERE agent_server=?2 AND session_id=?5)
			OR EXISTS(SELECT 1 FROM metadata WHERE key='control/ownedDelete/'||?1)`,
			c.ID, names[0], names[1], names[2], c.SessionID).Scan(&used)
		if err != nil {
			return err
		}
		if used {
			return ErrOwnedBindingConflict
		}
		archived, err := s.store.upsertConversationTx(ctx, t.tx, c, nowString())
		if err != nil {
			return err
		}
		if archived {
			return ErrOwnedNotFound
		}
		if _, err = t.tx.ExecContext(ctx, "INSERT INTO owned_conversations VALUES(?)", c.ID); err != nil {
			return err
		}
		if _, err = t.tx.ExecContext(ctx, `INSERT INTO owned_legs(conversation_id,leg_id,agent_server,session_id,import_revision)
			VALUES(?,?,?,?,0)`, c.ID, legID, c.AgentServer, c.SessionID); err != nil {
			return err
		}
		if init != nil {
			return init(t)
		}
		return nil
	})
}
