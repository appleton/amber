package acpnav

import (
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Checkpoints are optional accelerators. Each seed describes the state just
// before its event, so the first row of the indexed range is replayed normally.
func (t *OwnedTx) turnCheckpoint(kind string, first, lower int64, dest any) (int64, error) {
	var seq int64
	var seed []byte
	err := t.tx.QueryRowContext(t.ctx, `SELECT seq,seed FROM owned_turn_checkpoints
 WHERE conversation_id=? AND kind=? AND seq>=? AND seq<? AND length(seed)>0 ORDER BY seq DESC LIMIT 1`, t.id, kind, lower, first).Scan(&seq, &seed)
	if errors.Is(err, sql.ErrNoRows) {
		return lower, nil
	}
	if err != nil {
		return 0, err
	}
	return seq, json.Unmarshal(seed, dest)
}

func (t *OwnedTx) boundaryPlanOrder(first, rebind int64) (int64, map[string]int, error) {
	var order map[string]int
	var lower int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq),?) FROM conversation_events INDEXED BY owned_turn_seq
 WHERE conversation_id=? AND seq>=? AND seq<? AND `+structuralPredicate+` AND kind='legacyLeg'`, rebind, t.id, rebind, first).Scan(&lower)
	if err != nil {
		return 0, nil, err
	}
	start, err := t.turnCheckpoint("acp", first, lower, &order)
	return start, order, err
}

func (t *OwnedTx) completeTurnCheckpoints() error {
	// During rolling upgrades the previous writer may still own this schema.
	var installed bool
	if err := t.tx.QueryRowContext(t.ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='owned_turn_checkpoints')").Scan(&installed); err != nil || !installed {
		return err
	}
	for {
		err := t.fillTurnCheckpoint()
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (t *OwnedTx) fillTurnCheckpoint() error {
	var kind string
	var seq int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT kind,seq FROM owned_turn_checkpoints WHERE conversation_id=? AND seed IS NULL AND seq>=? ORDER BY kind,seq LIMIT 1`, t.id, t.foldFrom).Scan(&kind, &seq)
	if err != nil {
		return err
	}
	rebind, err := t.lastRebind(seq)
	if err != nil {
		return err
	}
	var seed []byte
	if kind == "queueChanged" {
		// foldQueue leaves the final transition (the checkpoint row) unapplied.
		order, _, _, err := t.foldQueue(seq+1, rebind)
		if err != nil {
			return err
		}
		if order != nil && order.Len() <= maxBoundaryRows {
			var items []boundaryQueueItem
			for elem := order.Front(); elem != nil; elem = elem.Next() {
				items = append(items, *elem.Value.(*boundaryQueueItem))
			}
			seed, err = json.Marshal(items)
			if err != nil {
				return err
			}
		}
	} else {
		seed, err = t.planCheckpoint(seq, rebind)
		if err != nil {
			return err
		}
	}
	// An empty blob records a processed point that cannot supply a small seed.
	if len(seed) > maxBoundaryBytes || seed == nil {
		seed = []byte{}
	}
	_, err = t.tx.ExecContext(t.ctx, "UPDATE owned_turn_checkpoints SET seed=? WHERE conversation_id=? AND kind=? AND seq=?", seed, t.id, kind, seq)
	return err
}

func (t *OwnedTx) planCheckpoint(seq, rebind int64) ([]byte, error) {
	start, order, err := t.boundaryPlanOrder(seq, rebind)
	if err != nil {
		return nil, err
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT data_json FROM conversation_events INDEXED BY owned_turn_plans
 WHERE conversation_id=? AND seq>=? AND seq<? AND `+planPredicate+` ORDER BY seq`, t.id, start, seq)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		e := methods.ConversationEvent{Data: raw}
		order, err = reconcileBoundaryPlan(&e, order)
		if err != nil {
			return nil, nil
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(order)
}
