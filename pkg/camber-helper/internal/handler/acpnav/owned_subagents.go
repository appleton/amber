package acpnav

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// Fold just the indexed subagent tools in transcript order. An in-place
// collaboration update can change the interpretation of later activities.
// Unrelated tool updates reuse the prior snapshot.
func (t *OwnedTx) ownedSubagents(parent string) ([]ownedSubagent, error) {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT i.first_seq,t.detail FROM owned_tool_items i
 JOIN owned_summary_tools t USING(conversation_id,leg_id,tool_id)
 WHERE i.conversation_id=? AND i.category IN ('subagent','collaboration') ORDER BY i.first_seq`, t.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byKey := map[string]*indexedSubagent{}
	var ordered []*indexedSubagent
	merge := func(seq int64, agent ownedSubagent, reported, activity bool) {
		if agent.Key == "codex:"+parent {
			return
		}
		item := byKey[agent.Key]
		if item == nil {
			item = &indexedSubagent{ownedSubagent: agent}
			byKey[agent.Key] = item
			ordered = append(ordered, item)
		}
		item.latest = seq
		if agent.Title != "Subagent" {
			item.Title = agent.Title
		}
		if agent.Status == "" {
			return
		}
		// Match mergedStatus in subagents.ts. Only a reported terminal state
		// suppresses subsequent activities. An inferred completion can be resumed.
		if activity && item.reported {
			if !codexRunning(item.Status) {
				return
			}
			if codexRunning(agent.Status) {
				reported = true
			}
		}
		item.Status, item.reported, item.statusSeq = agent.Status, reported, seq
	}
	for rows.Next() {
		var seq int64
		var raw []byte
		var tool ownedToolSummary
		if err := rows.Scan(&seq, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &tool); err != nil {
			return nil, err
		}
		if collab := tool.Collaboration; collab != nil {
			for id, status := range collab.Receivers {
				reported := status != ""
				if !reported {
					switch {
					case collab.Status == "failed" || collab.Status == "cancelled":
						status = collab.Status
					case collab.Action == "resumeAgent":
						status = "running"
					case collab.Action == "closeAgent":
						status = "shutdown"
					}
				}
				merge(seq, ownedSubagent{Key: "codex:" + id, Title: "Subagent", Status: status}, reported, false)
			}
		} else if agent := tool.Subagent; agent != nil {
			merge(seq, *agent, false, true)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	slices.SortFunc(ordered, func(a, b *indexedSubagent) int {
		return cmp.Or(cmp.Compare(b.latest, a.latest), strings.Compare(a.Key, b.Key))
	})
	ordered = ordered[:min(len(ordered), 128)]
	out := make([]ownedSubagent, 0, len(ordered))
	for _, item := range ordered {
		if strings.HasPrefix(item.Key, "codex:") && !item.reported && codexRunning(item.Status) {
			// Only the first turn end after this activity can settle it. A later
			// interrupted turn must not rewrite an earlier completion.
			var status string
			err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(json_extract(data_json,'$.status'),'') FROM conversation_events
     WHERE conversation_id=? AND `+structuralPredicate+` AND kind='turnEnded' AND seq>? ORDER BY seq LIMIT 1`, t.id, item.statusSeq).Scan(&status)
			if err == nil {
				// SessionProjection cancels open tools on every non-successful turn.
				item.Status = "completed"
				if status != "completed" {
					item.Status = "interrupted"
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		out = append(out, item.ownedSubagent)
	}
	return out, nil
}

type indexedSubagent struct {
	ownedSubagent
	latest, statusSeq int64
	reported          bool
}

func codexRunning(status string) bool {
	return status == "running" || status == "in_progress" || status == "pendingInit"
}
