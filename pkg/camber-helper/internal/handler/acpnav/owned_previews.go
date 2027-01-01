package acpnav

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// ReadConversationPreviews reads the committed log without creating a session,
// subscribing to a stream, changing presence, or acknowledging unread messages.
func (s *Server) ReadConversationPreviews(ctx context.Context, ids []string) (map[string]string, error) {
	tx, err := s.store.snapshots.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		if _, seen := out[id]; seen {
			continue
		}
		t := OwnedTx{ctx: ctx, tx: tx, id: id}
		text, err := t.conversationPreview()
		if err != nil {
			return nil, err
		}
		out[id] = text
	}
	return out, nil
}

func (t *OwnedTx) conversationPreview() (string, error) {
	var active bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(s.status,'idle') IN ('running','cancelling')
 FROM conversations c LEFT JOIN owned_summary s ON s.conversation_id=c.id
 WHERE c.id=? AND c.archived=0`, t.id).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	// Scan backwards only as far as the start of the last reply or action.
	// Limit work even on imported logs containing long runs of tiny updates.
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq,kind,CASE WHEN kind='acp' THEN data_json END FROM conversation_events
 WHERE conversation_id=? ORDER BY seq DESC LIMIT 512`, t.id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	const previewBytes = 1536
	budget := 1 << 20
	var key, text string
	for rows.Next() {
		var e methods.ConversationEvent
		var raw []byte
		if err := rows.Scan(&e.Seq, &e.Kind, &raw); err != nil {
			return "", err
		}
		if e.Kind == "historyRebased" || e.Kind == "legacyLeg" || e.Kind == "turnStarted" && (active || key != "") {
			break
		}
		if e.Kind != "acp" {
			continue
		}
		size := len(raw)
		if ref, ok := parsePayloadReference(raw); ok {
			size = int(ref.Size)
		}
		if size > budget {
			continue
		}
		budget -= size
		e.Data = raw
		if err := t.HydrateOwnedEvent(&e); err != nil {
			return "", err
		}
		var frame ownedProjectionFrame
		if json.Unmarshal(e.Data, &frame) != nil || frame.Method != "session/update" {
			continue
		}
		var u previewUpdate
		if json.Unmarshal(frame.Params.Update, &u) != nil {
			continue
		}
		if u.Meta.ClaudeCode.ParentToolUseID != "" {
			continue
		}
		if u.SessionUpdate == "user_message_chunk" && key != "" {
			break
		}
		// Providers without message IDs can send separate replies on either
		// side of a tool call in a single turn.
		if key == "message:" && (u.SessionUpdate == "tool_call" || u.SessionUpdate == "tool_call_update" || u.SessionUpdate == "plan") {
			break
		}
		next, part := u.preview(active)
		if next == "" {
			continue
		}
		if key != "" && next != key {
			break
		}
		key = next
		text = part + text
		if len(text) > previewBytes {
			if active {
				text = text[len(text)-previewBytes:]
				break
			}
			text = text[:previewBytes]
		}
		if active && (key == "plan" || strings.HasPrefix(key, "title:")) {
			break
		}
	}
	return strings.TrimSpace(strings.ToValidUTF8(text, "")), rows.Err()
}

type previewUpdate struct {
	SessionUpdate, MessageID, ToolCallID, Title string
	Content                                     json.RawMessage
	Entries                                     []struct{ Status, Content string }
	Meta                                        struct {
		ClaudeCode struct{ ParentToolUseID string }
		StepID     string `json:"camber/step_id"`
	} `json:"_meta"`
}

func (u previewUpdate) preview(active bool) (string, string) {
	if u.SessionUpdate == "agent_message_chunk" {
		var block struct{ Type, Text string }
		if json.Unmarshal(u.Content, &block) == nil && block.Type == "text" && block.Text != "" {
			id := u.MessageID
			if id == "" {
				id = u.Meta.StepID
			}
			return "message:" + id, block.Text
		}
	}
	if !active {
		return "", ""
	}
	switch u.SessionUpdate {
	case "tool_call", "tool_call_update":
		var blocks []struct {
			Type, Path string
			Content    struct{ Type, Text string }
		}
		var text strings.Builder
		if json.Unmarshal(u.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Type == "content" && b.Content.Type == "text" {
					text.WriteString(b.Content.Text)
				}
				if b.Type == "diff" && b.Path != "" {
					text.WriteString(b.Path + "\n")
				}
			}
		}
		if text.Len() > 0 {
			return "tool:" + u.ToolCallID, text.String()
		}
		if u.Title != "" {
			return "title:" + u.ToolCallID, u.Title
		}
	case "plan":
		for _, entry := range u.Entries {
			if entry.Status == "in_progress" {
				return "plan", entry.Content
			}
		}
	}
	return "", ""
}
