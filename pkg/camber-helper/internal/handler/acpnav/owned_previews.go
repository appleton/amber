package acpnav

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// ReadConversationPreviews reads the committed log without creating a session,
// subscribing to a stream, changing presence, or acknowledging unread messages.
func (s *Server) ReadConversationPreviews(ctx context.Context, ids []string) (methods.ConversationPreviews, error) {
	tx, err := s.store.snapshots.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return methods.ConversationPreviews{}, err
	}
	defer tx.Rollback()
	out := methods.ConversationPreviews{
		Previews: make(map[string]string, len(ids)),
		Tools:    make(map[string][]methods.ConversationPreviewTool),
	}
	for _, id := range ids {
		if _, seen := out.Previews[id]; seen {
			continue
		}
		t := OwnedTx{ctx: ctx, tx: tx, id: id}
		text, tools, err := t.conversationPreview()
		if err != nil {
			return methods.ConversationPreviews{}, err
		}
		out.Previews[id] = text
		if len(tools) > 0 {
			out.Tools[id] = tools
		}
	}
	return out, nil
}

func (t *OwnedTx) conversationPreview() (string, []methods.ConversationPreviewTool, error) {
	var active bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(s.status,'idle') IN ('running','cancelling')
 FROM conversations c LEFT JOIN owned_summary s ON s.conversation_id=c.id
 WHERE c.id=? AND c.archived=0`, t.id).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}

	// Scan backwards only as far as the start of the last reply or action.
	// Limit work even on imported logs containing long runs of tiny updates.
	rows, err := t.tx.QueryContext(t.ctx, `SELECT seq,kind,CASE WHEN kind='acp' THEN data_json END FROM conversation_events
 WHERE conversation_id=? ORDER BY seq DESC LIMIT 512`, t.id)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	const previewBytes = 1536
	budget := 1 << 20
	var key, text string
	var tools []methods.ConversationPreviewTool
	// Past a steer, only look up missing labels for calls already in progress.
	backfill := false
	for rows.Next() {
		var e methods.ConversationEvent
		var raw []byte
		if err := rows.Scan(&e.Seq, &e.Kind, &raw); err != nil {
			return "", nil, err
		}
		if e.Kind == "historyRebased" || e.Kind == "legacyLeg" || e.Kind == "turnStarted" && (active || key != "") {
			break
		}
		if e.Kind != "acp" && e.Kind != "userMessage" {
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
			return "", nil, err
		}
		var u previewUpdate
		if e.Kind == "userMessage" {
			u.SessionUpdate = "user_message_chunk"
		} else {
			var frame ownedProjectionFrame
			if json.Unmarshal(e.Data, &frame) != nil || frame.Method != "session/update" {
				continue
			}
			if json.Unmarshal(frame.Params.Update, &u) != nil {
				continue
			}
			if u.Meta.ClaudeCode.ParentToolUseID != "" {
				continue
			}
		}
		if u.SessionUpdate == "user_message_chunk" {
			// Providers may continue streaming the same message ID across
			// a steer. Only ID-less replies need this extra boundary.
			if key == "message:" {
				break
			}
			backfill = key == "tools"
			continue
		}
		if key == "tools" && (u.SessionUpdate == "agent_message_chunk" || u.SessionUpdate == "plan") {
			backfill = true
		}
		if backfill {
			if u.SessionUpdate == "tool_call" || u.SessionUpdate == "tool_call_update" {
				for i := range tools {
					if tools[i].ToolCallID == u.ToolCallID {
						u.fillTool(&tools[i])
						break
					}
				}
			}
			if !slices.ContainsFunc(tools, func(tool methods.ConversationPreviewTool) bool { return tool.Title == "" }) {
				break
			}
			continue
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
		if key == "tools" {
			tools = u.mergeTool(tools)
			if len(tools) == maxPreviewTools && !slices.ContainsFunc(tools, func(tool methods.ConversationPreviewTool) bool {
				return tool.Title == ""
			}) {
				break
			}
			continue
		}
		text = part + text
		if len(text) > previewBytes {
			if active {
				text = text[len(text)-previewBytes:]
				break
			}
			text = text[:previewBytes]
		}
		if key == "plan" {
			break
		}
	}
	if len(tools) > 0 {
		// Keep a plain title for clients that only render text previews.
		text = tools[0].Title
	}
	return strings.TrimSpace(strings.ToValidUTF8(text, "")), tools, rows.Err()
}

type previewUpdate struct {
	SessionUpdate, MessageID, ToolCallID, Title, Kind, Status string
	Content                                                   json.RawMessage
	Entries                                                   []struct{ Status, Content string }
	Meta                                                      struct {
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
		if u.ToolCallID != "" {
			return "tools", ""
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

// Two visible calls and one more to animate off the top of the list.
const maxPreviewTools = 3

// Events arrive newest first. A status-only update can precede the original
// call in this scan, so only backfill fields we haven't seen yet. Never put
// tool inputs, output blocks or diffs in the list.
func (u previewUpdate) mergeTool(tools []methods.ConversationPreviewTool) []methods.ConversationPreviewTool {
	i := 0
	for i < len(tools) && tools[i].ToolCallID != u.ToolCallID {
		i++
	}
	if i == maxPreviewTools {
		return tools
	}
	if i == len(tools) {
		tools = append(tools, methods.ConversationPreviewTool{ToolCallID: u.ToolCallID})
	}
	u.fillTool(&tools[i])
	return tools
}

func (u previewUpdate) fillTool(tool *methods.ConversationPreviewTool) {
	if tool.Title == "" {
		title := strings.TrimSpace(u.Title)
		tool.Title = strings.ToValidUTF8(title[:min(256, len(title))], "")
	}
	if tool.Kind == "" {
		tool.Kind = u.Kind
	}
	if tool.Status == "" {
		tool.Status = u.Status
	}
}
