package acpnav

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

var (
	ErrOwnedImportBusy  = errors.New("another import owns this conversation")
	ErrOwnedImportStale = errors.New("import attempt, binding, cursor or revision changed")
)

// OwnedImport is an exclusive reservation for one already-bound nav conversation.
// Only the elected writer may create reservations or purge abandoned attempts.
type OwnedImport struct {
	server         *Server
	attemptID, id  string
	binding        methods.ConversationBindingIdentity
	revision, head int64
	inspect        bool
}

// BeginOwnedImport verifies the expected committed revision (zero for initial adoption).
func (s *Server) BeginOwnedImport(ctx context.Context, id string, binding methods.ConversationBindingIdentity, expectedRevision int64, inspect bool) (*OwnedImport, error) {
	if id == "" || binding.LegID == "" || binding.AgentServer == "" || binding.SessionID == "" || expectedRevision < 0 || expectedRevision >= methods.ConversationMaxSeq {
		return nil, errors.New("invalid import identity or revision")
	}
	binding.AgentServer = normalizeAgentServerName(binding.AgentServer)
	attemptID, err := uuid.NewRandom()
	if err != nil {
		return nil, err
	}
	a := &OwnedImport{server: s, attemptID: attemptID.String(), id: id, binding: binding, revision: expectedRevision + 1, inspect: inspect}
	err = s.withOwnedTx(ctx, id, func(t *OwnedTx) error {
		if err := a.checkSource(t); err != nil {
			return err
		}
		head, err := t.ownedHead()
		if err != nil {
			return err
		}
		a.head = head
		res, err := t.tx.ExecContext(ctx, `INSERT INTO owned_imports(attempt_id,conversation_id,leg_id,revision)
			SELECT ?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM owned_imports WHERE conversation_id=?)`, a.attemptID, id, binding.LegID, a.revision, id)
		if err != nil {
			return err
		}
		return requireOneImportRow(res, ErrOwnedImportBusy)
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// Stage appends a batch of already-sanitized replay notifications at the expected
// zero-based ordinal. Call from the ordered raw tap, before acknowledging the batch.
func (a *OwnedImport) Stage(ctx context.Context, first int64, frames []json.RawMessage) error {
	return a.server.withOwnedTx(ctx, a.id, func(t *OwnedTx) error {
		next, err := a.nextOrdinal(t)
		if err != nil {
			return err
		}
		if first != next {
			return ErrOwnedImportStale
		}
		stmt, err := t.tx.PrepareContext(ctx, "INSERT INTO owned_import_frames(attempt_id,ordinal,frame) VALUES(?,?,?)")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for i, raw := range frames {
			var frame struct {
				JSONRPC, Method string
				ID              json.RawMessage
				Params          *struct{ SessionID string }
			}
			if json.Unmarshal(raw, &frame) != nil || frame.JSONRPC != "2.0" || frame.Method == "" || frame.ID != nil || frame.Params == nil || (frame.Params.SessionID != "" && frame.Params.SessionID != a.binding.SessionID) {
				return fmt.Errorf("invalid replay notification at ordinal %d", first+int64(i))
			}
			if _, err := stmt.ExecContext(ctx, a.attemptID, first+int64(i), []byte(raw)); err != nil {
				return err
			}
		}
		return nil
	})
}

// Promote publishes the committed legacy prefix, the active binding, the complete
// replay, and its marker. finish may append configuration, rebase and control
// projections atomically. Its range describes just the ACP rows (nil if empty).
// On error the reservation stays private and can be aborted.
func (a *OwnedImport) Promote(ctx context.Context, count int64, cwd string, dirs []string, finish func(*OwnedTx, *methods.ConversationSeqRange) error) error {
	if cwd == "" {
		return errors.New("missing import working directory")
	}
	return a.server.withOwnedTx(ctx, a.id, func(t *OwnedTx) error {
		n, err := a.nextOrdinal(t)
		if err != nil {
			return err
		}
		if n != count {
			return ErrOwnedImportStale
		}
		if err := a.checkSource(t); err != nil {
			return err
		}
		head, err := t.ownedHead()
		if err != nil {
			return err
		}
		if head != a.head {
			return ErrOwnedImportStale
		}
		if _, err := t.tx.ExecContext(ctx, "INSERT INTO owned_conversations VALUES(?) ON CONFLICT DO NOTHING", a.id); err != nil {
			return err
		}
		if _, err := t.tx.ExecContext(ctx, `INSERT INTO owned_legs(conversation_id,leg_id,agent_server,session_id,import_revision)
			VALUES(?,?,?,?,?) ON CONFLICT(conversation_id,leg_id) DO UPDATE SET import_revision=excluded.import_revision`, a.id, a.binding.LegID, a.binding.AgentServer, a.binding.SessionID, a.revision); err != nil {
			return err
		}
		if a.revision == 1 {
			if err := t.appendFrozenLegs(a.binding); err != nil {
				return err
			}
		}
		if dirs == nil {
			dirs = []string{}
		}
		base, err := t.Append(methods.ConversationKindSessionBound, methods.ConversationBinding{ConversationBindingIdentity: a.binding, Cwd: cwd, WorkingDirectories: dirs})
		if err != nil {
			return err
		}
		replay, err := a.publishFrames(t, base, count)
		if err != nil {
			return err
		}
		if finish != nil {
			if err := finish(t, replay); err != nil {
				return err
			}
		}
		if replay != nil && t.hooks != nil {
			change, err := t.ProjectOwnedImportRange(replay.FirstSeq, replay.LastSeq)
			if err != nil {
				return err
			}
			if change != nil {
				if _, err = t.Append(methods.ConversationKindSummaryChanged, change); err != nil {
					return err
				}
			}
			if err = t.ExternalizeOwnedRange(replay.FirstSeq, replay.LastSeq); err != nil {
				return err
			}
		}
		if replay != nil && t.hooks == nil {
			if err := indexLegacyPayloads(t.ctx, t.tx, "AND conversation_id=? AND seq BETWEEN ? AND ?", t.id, replay.FirstSeq, replay.LastSeq); err != nil {
				return err
			}
		}
		historyState := "empty"
		if count > 0 {
			historyState = "ready"
		}
		completed := methods.ConversationImportCompleted{
			LegID: a.binding.LegID, SourceBinding: a.binding,
			HistoryState: historyState, ReplayCount: count,
		}
		if _, err := t.Append(methods.ConversationKindImportCompleted, completed); err != nil {
			return err
		}
		_, err = t.tx.ExecContext(ctx, "DELETE FROM owned_imports WHERE attempt_id=?", a.attemptID)
		return err
	})
}

func (a *OwnedImport) Abort(ctx context.Context) error {
	_, err := a.server.store.db.ExecContext(ctx, "DELETE FROM owned_imports WHERE attempt_id=?", a.attemptID)
	return err
}

// DiscardOwnedImports must run under the exclusive writer fence before admitting opens.
func (s *Server) DiscardOwnedImports(ctx context.Context) error {
	if s.store == nil {
		return sql.ErrConnDone
	}
	_, err := s.store.db.ExecContext(ctx, "DELETE FROM owned_imports")
	return err
}

func (a *OwnedImport) nextOrdinal(t *OwnedTx) (int64, error) {
	var n int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT (SELECT COALESCE(MAX(ordinal)+1,0) FROM owned_import_frames WHERE attempt_id=i.attempt_id)
		FROM owned_imports i WHERE attempt_id=? AND conversation_id=? AND leg_id=? AND revision=?`, a.attemptID, a.id, a.binding.LegID, a.revision).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrOwnedImportStale
	}
	return n, err
}

// Bound each SQL statement as well as Go memory. In particular, SQLite can
// spool an INSERT ... SELECT with AFTER INSERT triggers through a temp table.
func (a *OwnedImport) publishFrames(t *OwnedTx, base, count int64) (*methods.ConversationSeqRange, error) {
	if count == 0 {
		return nil, nil
	}
	if t.hydrate && t.foldFrom == 0 {
		t.foldFrom = base + 1
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	for first := int64(0); first < count; {
		end := min(first+methods.ConversationPageSize, count)
		res, err := t.tx.ExecContext(t.ctx, `INSERT INTO conversation_events(conversation_id,seq,at,kind,data_json)
			SELECT ?,?+ordinal+1,?,?,frame FROM owned_import_frames
			WHERE attempt_id=? AND ordinal>=? AND ordinal<? ORDER BY ordinal`,
			a.id, base, at, methods.ConversationKindACP, a.attemptID, first, end)
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n != end-first {
			return nil, ErrOwnedImportStale
		}
		if _, err := t.tx.ExecContext(t.ctx, "DELETE FROM owned_import_frames WHERE attempt_id=? AND ordinal>=? AND ordinal<?", a.attemptID, first, end); err != nil {
			return nil, err
		}
		first = end
	}
	return &methods.ConversationSeqRange{FirstSeq: base + 1, LastSeq: base + count}, nil
}

func requireOneImportRow(res sql.Result, missing error) error {
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return missing
	}
	return err
}
