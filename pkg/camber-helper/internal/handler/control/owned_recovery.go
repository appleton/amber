package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// RecoverOwnedWriter must run inside the elected writer's Start, after
// OpenOwned and before installing any mutating handlers. storeID comes from
// that Store's OwnedStoreID. A failed recovery prevents readiness.
func RecoverOwnedWriter(ctx context.Context, path, storeID string) error {
	if !filepath.IsAbs(path) || storeID == "" {
		return errors.New("missing canonical database path or store ID")
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id string
	if err = tx.QueryRowContext(ctx, "SELECT store_id FROM owned_schema WHERE singleton=1").Scan(&id); err != nil {
		return err
	}
	if id != storeID {
		return errors.New("owned writer store identity changed")
	}
	if err = installRecoveryIndex(ctx, tx); err != nil {
		return err
	}
	if err = RecoverOwnedDraftSetups(ctx, tx); err != nil {
		return err
	}
	if err = RecoverOwnedSteerFrames(ctx, tx); err != nil {
		return err
	}
	if err = recoverApprovals(ctx, tx); err != nil {
		return err
	}
	if err = recoverTurns(ctx, tx); err != nil {
		return err
	}
	if err = recoverQueue(ctx, tx); err != nil {
		return err
	}
	// A surviving nav row proves DeleteConversation did not reach provider
	// deletion. The ordinary receipt below still fences the original command.
	if _, err = tx.ExecContext(ctx, `DELETE FROM metadata WHERE key GLOB 'control/ownedDelete/*'
 AND json_extract(value,'$.Outcome')='pending' AND EXISTS (
 SELECT 1 FROM conversations WHERE id=substr(metadata.key,length('control/ownedDelete/')+1))`); err != nil {
		return err
	}
	const unknown = `{"code":-32040,"message":"Command delivery is unknown after helper restart","data":{"reason":"DELIVERY_UNKNOWN"}}`
	if _, err = tx.ExecContext(ctx, `UPDATE conversation_receipts SET state='error',result_json=? WHERE state='pending'`, []byte(unknown)); err != nil {
		return err
	}
	return tx.Commit()
}

// Triggers keep the outstanding-work tables in the append transaction,
// including appends made by approval callbacks outside the command dispatcher.
type projection struct{ name, when, body string }

var recoveryProjections = []projection{
	{"start", "NEW.kind='turnStarted'", `INSERT INTO owned_turns VALUES(NEW.conversation_id,json_extract(CAST(NEW.data_json AS TEXT),'$.turnId'),NEW.seq);`},
	{"end", "NEW.kind='turnEnded'", `DELETE FROM owned_turns WHERE conversation_id=NEW.conversation_id AND turn_id=json_extract(CAST(NEW.data_json AS TEXT),'$.turnId');
 SELECT CASE WHEN changes()!=1 THEN RAISE(ABORT,'unmatched owned turn end') END;`},
	{"invalid_queue", "NEW.kind='queueChanged' AND coalesce(json_extract(CAST(NEW.data_json AS TEXT),'$.action'),'') NOT IN ('added','started','dropped')", `SELECT RAISE(ABORT,'unrecognized owned queue action');`},
	{"add_queue", "NEW.kind='queueChanged' AND json_extract(CAST(NEW.data_json AS TEXT),'$.action')='added'", `INSERT INTO owned_queue VALUES(NEW.conversation_id,json_extract(CAST(NEW.data_json AS TEXT),'$.commandId'),NEW.seq,NEW.data_json);`},
	{"remove_queue", "NEW.kind='queueChanged' AND json_extract(CAST(NEW.data_json AS TEXT),'$.action') IN ('started','dropped')", `DELETE FROM owned_queue WHERE conversation_id=NEW.conversation_id AND item_id=json_extract(CAST(NEW.data_json AS TEXT),'$.commandId');
 SELECT CASE WHEN changes()!=1 THEN RAISE(ABORT,'unmatched owned queue item') END;`},
	{"request", "NEW.kind='approvalRequested'", `INSERT INTO owned_approvals VALUES(NEW.conversation_id,
 json_extract(CAST(NEW.data_json AS TEXT),'$.approval.agentServer','$.approval.sessionId','$.approval.kind','$.approval.id'),NEW.seq);`},
	{"resolve", "NEW.kind='approvalResolved'", `DELETE FROM owned_approvals WHERE conversation_id=NEW.conversation_id AND request_seq=json_extract(CAST(NEW.data_json AS TEXT),'$.requestSeq');
 SELECT CASE WHEN changes()!=1 THEN RAISE(ABORT,'unmatched owned approval') END;`},
}

func installRecoveryIndex(ctx context.Context, tx *sql.Tx) error {
	var installed bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='owned_recovery_v1')`).Scan(&installed); err != nil {
		return err
	}
	if !installed {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE owned_recovery_v1(version INTEGER PRIMARY KEY CHECK(version=1));
 CREATE UNIQUE INDEX owned_recovery_request_seq ON owned_approvals(conversation_id,request_seq);
 CREATE TEMP TABLE recovery_backfill(conversation_id TEXT,seq INTEGER,kind TEXT,data_json BLOB);`); err != nil {
			return err
		}
	}
	projections, setupErr := turnRecoveryProjections(ctx, tx, installed)
	if setupErr != nil {
		return setupErr
	}
	for _, p := range projections {
		name := "owned_recovery_" + p.name
		definition := "CREATE TRIGGER " + name + " AFTER INSERT ON conversation_events WHEN " + p.when + " BEGIN " + p.body + " END"
		if installed {
			var actual string
			if err := tx.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='trigger' AND name=?", name).Scan(&actual); err != nil {
				return fmt.Errorf("verify %s: %w", name, err)
			}
			if actual != definition {
				return fmt.Errorf("unexpected recovery trigger %s", name)
			}
			continue
		}
		if _, err := tx.ExecContext(ctx, definition); err != nil {
			return err
		}
		// A single ordered pass upgrades existing spike stores. The temporary
		// table discards each input row immediately after projecting it.
		if _, err := tx.ExecContext(ctx, "CREATE TEMP TRIGGER backfill_"+p.name+" AFTER INSERT ON recovery_backfill WHEN "+p.when+" BEGIN "+p.body+" DELETE FROM recovery_backfill WHERE rowid=NEW.rowid; END"); err != nil {
			return err
		}
	}
	if installed {
		var version int
		return tx.QueryRowContext(ctx, "SELECT version FROM owned_recovery_v1 WHERE version=1").Scan(&version)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO recovery_backfill SELECT conversation_id,seq,kind,data_json FROM conversation_events
 WHERE kind IN ('turnStarted','turnEnded','approvalRequested','approvalResolved','queueChanged') ORDER BY conversation_id,seq;
 DROP TABLE recovery_backfill; INSERT INTO owned_recovery_v1 VALUES(1)`)
	return err
}

func recoverApprovals(ctx context.Context, tx *sql.Tx) error {
	for {
		var id string
		var seq int64
		err := tx.QueryRowContext(ctx, "SELECT conversation_id,request_seq FROM owned_approvals ORDER BY conversation_id,request_seq LIMIT 1").Scan(&id, &seq)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = appendRecovery(ctx, tx, id, "approvalResolved", methods.ConversationApprovalResolvedV2{ConversationApprovalResolved: methods.ConversationApprovalResolved{RequestSeq: seq, Reason: "abandoned"}, Generation: fmt.Sprint(seq)}); err != nil {
			return err
		}
	}
}

func recoverTurns(ctx context.Context, tx *sql.Tx) error {
	const detail = "The helper stopped during this turn. Delivery or workspace changes may have occurred."
	for {
		var id, turn string
		err := tx.QueryRowContext(ctx, "SELECT conversation_id,turn_id FROM owned_turns LIMIT 1").Scan(&id, &turn)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		msg := detail
		if err = appendRecovery(ctx, tx, id, "turnEnded", methods.ConversationTurnEnded{TurnID: turn, Status: "interrupted", Detail: &msg}); err != nil {
			return err
		}
		for _, key := range []string{"control/turn/" + turn, "control/conversation/" + id} {
			_, err = tx.ExecContext(ctx, `INSERT INTO metadata(key,value) VALUES(?,json_object('turnId',?,'status','interrupted','error',?))
 ON CONFLICT(key) DO UPDATE SET value=json_set(metadata.value,'$.turnId',?,'$.status','interrupted','$.error',?,'$.result',NULL,'$.endCursor','')`, key, turn, detail, turn, detail)
			if err != nil {
				return err
			}
		}
	}
}

func recoverQueue(ctx context.Context, tx *sql.Tx) error {
	for {
		var id string
		var raw []byte
		err := tx.QueryRowContext(ctx, "SELECT conversation_id,data_json FROM owned_queue ORDER BY conversation_id,position LIMIT 1").Scan(&id, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err = recoverTurnQueueItem(ctx, tx, id, raw); err != nil {
			return err
		}
	}
}

func appendRecovery(ctx context.Context, tx *sql.Tx, id, kind string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO conversation_events(conversation_id,seq,at,kind,data_json)
 SELECT ?,COALESCE(MAX(seq),0)+1,?,?,? FROM conversation_events WHERE conversation_id=?`, id, time.Now().UTC().Format(time.RFC3339Nano), kind, raw, id)
	return err
}
