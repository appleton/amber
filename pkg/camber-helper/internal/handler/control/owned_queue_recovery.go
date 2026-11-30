package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// turnRecoveryProjections replaces the Phase 2 queue triggers during
// installRecoveryIndex. Only a byte-exact known old definition is upgraded.
// The caller still verifies every installed definition before recovery.
func turnRecoveryProjections(ctx context.Context, tx *sql.Tx, installed bool) ([]projection, error) {
	result := make([]projection, 0, len(recoveryProjections)+1)
	field := func(name string) string { return "json_extract(CAST(NEW.data_json AS TEXT),'$." + name + "')" }
	action, command, before := field("action"), field("commandId"), field("beforeItemId")
	// Move a row using a reserved temporary position, shifting only the tail
	// after the insertion point. Negative positions avoid transient collisions
	// with the unique index while SQLite visits that tail in arbitrary order.
	move := `UPDATE owned_queue SET position=-9223372036854775807 WHERE conversation_id=NEW.conversation_id AND item_id=` + command + ` AND (` + action + `='moved' OR ` + before + ` IS NOT NULL);
 UPDATE owned_queue SET position=-position-1 WHERE conversation_id=NEW.conversation_id AND position>=
 (SELECT position FROM owned_queue WHERE conversation_id=NEW.conversation_id AND json_extract(CAST(data_json AS TEXT),'$.itemId')=` + before + `);
 UPDATE owned_queue SET position=coalesce(
 (SELECT min(-position-1) FROM owned_queue WHERE conversation_id=NEW.conversation_id AND position BETWEEN -9223372036854775806 AND -1),
 (SELECT max(position)+1 FROM owned_queue WHERE conversation_id=NEW.conversation_id AND position>=0),0)
 WHERE conversation_id=NEW.conversation_id AND position=-9223372036854775807;
 UPDATE owned_queue SET position=-position WHERE conversation_id=NEW.conversation_id AND position<0;`
	edit := projection{"edit_queue", "NEW.kind='queueChanged' AND " + action + " IN ('edited','moved')", `UPDATE owned_queue SET data_json=NEW.data_json WHERE conversation_id=NEW.conversation_id AND item_id=` + command + `;
 SELECT CASE WHEN changes()!=1 THEN RAISE(ABORT,'unmatched owned queue mutation') END; ` + move}
	definition := func(p projection) string {
		return "CREATE TRIGGER owned_recovery_" + p.name + " AFTER INSERT ON conversation_events WHEN " + p.when + " BEGIN " + p.body + " END"
	}
	upgrading := false
	for _, old := range recoveryProjections {
		p := old
		switch p.name {
		case "invalid_queue":
			p.when = "NEW.kind='queueChanged' AND coalesce(" + action + ",'') NOT IN ('added','edited','moved','started','dropped')"
		case "add_queue":
			p.body += " " + move
		}
		if installed && p != old {
			var actual string
			if err := tx.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE type='trigger' AND name=?", "owned_recovery_"+p.name).Scan(&actual); err != nil {
				return nil, err
			}
			if actual == definition(old) {
				if _, err := tx.ExecContext(ctx, "DROP TRIGGER owned_recovery_"+p.name); err != nil {
					return nil, err
				}
				if _, err := tx.ExecContext(ctx, definition(p)); err != nil {
					return nil, err
				}
				upgrading = true
			}
		}
		result = append(result, p)
	}
	if upgrading {
		if _, err := tx.ExecContext(ctx, definition(edit)); err != nil {
			return nil, err
		}
	}
	return append(result, edit), nil
}

// recoverTurnQueueItem preserves the v1 shape for standalone items. A v2
// drop advances the same revision used by normal queue edits.
func recoverTurnQueueItem(ctx context.Context, tx *sql.Tx, id string, raw []byte) error {
	var q methods.ConversationQueueChangedV2
	if err := json.Unmarshal(raw, &q); err != nil {
		return err
	}
	if q.ItemID == "" {
		return appendRecovery(ctx, tx, id, "queueChanged", methods.ConversationQueueChanged{CommandID: q.CommandID, Text: q.Text, Action: "dropped"})
	}
	q.Action = "dropped"
	q.BeforeItemID = nil
	if err := tx.QueryRowContext(ctx, "SELECT coalesce(max(seq),0)+1 FROM conversation_events WHERE conversation_id=?", id).Scan(&q.Revision); err != nil {
		return err
	}
	if err := appendRecovery(ctx, tx, id, "queueChanged", q); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO metadata(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", "control/ownedQueueRevision/"+id, fmt.Sprint(q.Revision))
	return err
}
