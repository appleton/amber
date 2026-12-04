package acpnav

import (
	"encoding/json"
	"math"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Match handoffHistory.ts: unsupported legs are skipped as a unit, while
// invalid display ranges and plans cannot discard otherwise valid events.
func (t *OwnedTx) appendFrozenLegs(active methods.ConversationBindingIdentity) error {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT l.handoff_id,l.ordinal,l.agent_server,l.session_id,l.target_agent_server,COALESCE(l.target_session_id,''),
		l.events_json,l.turns_json,l.plan_json,l.created_at,
		COALESCE((SELECT 'legacy:' || n.handoff_id FROM conversation_legs n WHERE n.conversation_id=l.conversation_id AND n.committed=1
			AND n.ordinal>l.ordinal AND n.agent_server=l.target_agent_server AND n.session_id=l.target_session_id ORDER BY n.ordinal LIMIT 1),?)
		FROM conversation_legs l WHERE l.conversation_id=? AND l.committed=1 AND l.schema_version=1 ORDER BY l.ordinal`, active.LegID, t.id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		// Keep original plan and event JSON, including unknown provider metadata.
		var leg struct {
			methods.ConversationLegacyLeg
			Plan json.RawMessage `json:"plan"`
		}
		var events, turns, plan []byte
		var createdAt string
		if err := rows.Scan(&leg.HandoffID, &leg.Ordinal, &leg.Source.AgentServer, &leg.Source.SessionID, &leg.Target.AgentServer, &leg.Target.SessionID, &events, &turns, &plan, &createdAt, &leg.Target.LegID); err != nil {
			return err
		}
		if json.Unmarshal(events, &leg.Events) != nil || leg.Events == nil || !validFrozenEvents(leg.Events) {
			continue
		}
		leg.SchemaVersion = 1
		leg.CreatedAt = &createdAt
		leg.Source.LegID = "legacy:" + leg.HandoffID
		leg.Turns = validFrozenTurns(turns, len(leg.Events))
		var p map[string]json.RawMessage
		if json.Unmarshal(plan, &p) == nil && len(p["entries"]) > 0 && p["entries"][0] == '[' {
			leg.Plan = plan
		}
		if _, err := t.Append(methods.ConversationKindLegacyLeg, leg); err != nil {
			return err
		}
	}
	return rows.Err()
}

func validFrozenEvents(events []json.RawMessage) bool {
	for _, raw := range events {
		var e map[string]json.RawMessage
		var kind string
		if json.Unmarshal(raw, &e) != nil || json.Unmarshal(e["eventKind"], &kind) != nil {
			return false
		}
		switch kind {
		case "user_message", "agent_message", "agent_thought", "tool_call", "mode_change", "handoff", "compaction":
		default:
			return false
		}
	}
	return true
}

func validFrozenTurns(raw []byte, count int) []json.RawMessage {
	valid := []json.RawMessage{}
	var turns []json.RawMessage
	if json.Unmarshal(raw, &turns) != nil {
		return valid
	}
	for _, turn := range turns {
		var fields map[string]json.RawMessage
		if json.Unmarshal(turn, &fields) != nil || !jsonStringField(fields["startedAt"]) || !jsonStringField(fields["endedAt"]) {
			continue
		}
		var start, end *float64
		if json.Unmarshal(fields["startIndex"], &start) != nil || json.Unmarshal(fields["endIndex"], &end) != nil || start == nil || end == nil {
			continue
		}
		if *start < 0 || *end < *start || *end >= float64(count) || math.Trunc(*start) != *start || math.Trunc(*end) != *end {
			continue
		}
		if v := fields["interrupted"]; v != nil && string(v) != "true" && string(v) != "false" {
			continue
		}
		valid = append(valid, turn)
	}
	return valid
}

// RawMessage fields from a successful object decode already contain valid JSON.
func jsonStringField(raw json.RawMessage) bool { return len(raw) > 0 && raw[0] == '"' }
