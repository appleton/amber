package acpnav

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const ownedToolSummarySchema = `
CREATE TABLE IF NOT EXISTS owned_summary_tools (
 conversation_id TEXT NOT NULL REFERENCES conversations ON DELETE CASCADE,
 leg_id TEXT NOT NULL, tool_id TEXT NOT NULL, first_seq INTEGER NOT NULL,
 detail BLOB NOT NULL, PRIMARY KEY(conversation_id,leg_id,tool_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS owned_summary_tools_sequence ON owned_summary_tools(conversation_id,first_seq DESC);
`

// MarkOwnedRead acknowledges an ordered prefix and clears the completed
// same-group descendants seen in this snapshot. A duplicate command returns
// the original ack without clearing attention raised since that command.
func (s *Server) MarkOwnedRead(ctx context.Context, p methods.ConversationMarkRead) (methods.ConversationAck, error) {
	ack := methods.ConversationAck{CommandID: p.CommandID}
	sum := sha256.Sum256([]byte("markRead:" + strconv.FormatInt(p.ThroughSeq, 10)))
	digest := hex.EncodeToString(sum[:])
	err := s.OwnedWrite(ctx, p.ConversationID, func(t *OwnedTx) error {
		old, state, raw, err := t.Receipt(p.CommandID)
		if err != nil {
			return err
		}
		if state != "" {
			if old != digest || state != "ok" {
				return ErrOwnedReceiptConflict
			}
			return json.Unmarshal(raw, &ack)
		}
		head, err := t.ownedHead()
		if err != nil {
			return err
		}
		if p.ThroughSeq < 0 || p.ThroughSeq > head {
			return ErrOwnedCursorAhead
		}
		unread, err := t.AcknowledgeOwnedCompletion(p.ThroughSeq)
		if err != nil {
			return err
		}
		change := methods.ConversationSummaryChanged{ChangedFields: []string{"unreadThrough"}, UnreadThrough: &unread}
		ack.Seq, err = t.Append(methods.ConversationKindSummaryChanged, change)
		if err != nil {
			return err
		}
		if p.ThroughSeq == head {
			if err := t.markOwnedDescendantsRead(); err != nil {
				return err
			}
		}
		raw, err = json.Marshal(ack)
		if err != nil {
			return err
		}
		return t.PutReceipt(p.CommandID, digest, "ok", raw)
	})
	if err != nil {
		ack.Seq = 0
	}
	return ack, OwnedStorageError(err)
}

// ApplyOwnedAppend is the post-insert hook for the v2 transaction writer.
// Queue and status rows stay queryable by existing SQL recovery projections.
func (t *OwnedTx) ApplyOwnedAppend(kind string, seq int64, raw json.RawMessage, viewed bool) error {
	change, err := t.ProjectOwnedEvent(kind, seq, raw, viewed)
	if err != nil {
		return err
	}
	if change != nil {
		if _, err := t.Append(methods.ConversationKindSummaryChanged, change); err != nil {
			return err
		}
	}
	switch kind {
	case methods.ConversationKindACP, "userMessage", methods.ConversationKindLegacyLeg,
		methods.ConversationKindHistoryRebased, methods.ConversationKindSummaryChanged:
		return t.ExternalizeOwnedPayload(seq, raw)
	}
	return nil
}

// ProjectOwnedEvent applies nav/sidebar effects after the originating row is
// inserted and before its transaction commits. The returned summary event can
// be appended in the same transaction. Do not invoke on staged replay rows.
func (t *OwnedTx) ProjectOwnedEvent(kind string, seq int64, raw json.RawMessage, viewed bool) (*methods.ConversationSummaryChanged, error) {
	switch kind {
	case "userMessage", "turnStarted", "turnEnded", methods.ConversationKindACP:
	default:
		return nil, nil
	}
	c, err := t.projectionConversation()
	if err != nil {
		return nil, err
	}
	if c.archived || c.readOnly {
		// The status trigger still records internal state. Inspection is
		// side-effect-free for nav, recency, and attention.
		if kind == "turnEnded" {
			_, err = t.AcknowledgeOwnedCompletion(seq)
		}
		return nil, err
	}
	var result methods.ConversationSummaryChanged
	switch kind {
	case "turnStarted":
		status := "running"
		result.LiveStatus = &status
		result.ChangedFields = append(result.ChangedFields, "liveStatus")
		if t.keepRecency {
			t.keepRecency = false
			break
		}
		result.ChangedFields = append(result.ChangedFields, "touchedAt")
		now := nowString()
		_, err = t.tx.ExecContext(t.ctx, `UPDATE conversations SET updated_at=?,touched_at=? WHERE id=?`, now, now, t.id)
	case "userMessage":
		var message methods.ConversationUserMessage
		if err = json.Unmarshal(raw, &message); err == nil {
			if c.workspace == chatWorkspacePath || c.title == "" || c.title == "New conversation" || c.title == "Untitled Conversation" {
				var prior bool
				if c.workspace != chatWorkspacePath {
					err = t.tx.QueryRowContext(t.ctx, `SELECT EXISTS(SELECT 1 FROM conversation_events WHERE conversation_id=? AND kind='userMessage' AND seq<?)`, t.id, seq).Scan(&prior)
				}
				if err == nil && !prior {
					err = t.projectOwnedTitle(c, ownedPromptTitle(message.Text, c.workspace), &result)
				}
			}
		}
	case "turnEnded":
		status := "idle"
		var ended methods.ConversationTurnEnded
		if err = json.Unmarshal(raw, &ended); err != nil {
			return nil, err
		}
		if ended.Status == "interrupted" {
			status = "interrupted"
		}
		unread := seq
		if viewed {
			unread, err = t.AcknowledgeOwnedCompletion(seq)
			if err != nil {
				return nil, err
			}
		}
		result.LiveStatus = &status
		result.UnreadThrough = &unread
		result.ChangedFields = append(result.ChangedFields, "liveStatus", "unreadThrough")
		err = t.projectInlineTitle(c, nil, true, &result)
		if err == nil && strings.Contains(c.metadata, `"codex:`) {
			err = t.writeOwnedToolMetadata(c, &result, true)
		}
	case methods.ConversationKindACP:
		err = t.projectOwnedFrame(c, seq, raw, &result)
	}
	if err != nil || len(result.ChangedFields) == 0 {
		return nil, err
	}
	return &result, nil
}

// ProjectOwnedImportTitle applies an authoritative, already sanitized title
// from a completed writable import. Inspection preserves the original row.
func (t *OwnedTx) ProjectOwnedImportTitle(title string) (*methods.ConversationSummaryChanged, error) {
	var old, nickname string
	var blocked bool
	if err := t.tx.QueryRowContext(t.ctx, `SELECT c.title,c.nickname,c.archived OR coalesce(s.read_only,0)
 FROM conversations c LEFT JOIN owned_summary s ON s.conversation_id=c.id WHERE c.id=?`, t.id).Scan(&old, &nickname, &blocked); err != nil {
		return nil, err
	}
	if blocked {
		return nil, nil
	}
	title = strings.TrimSpace(title)
	if title == "" || title == old {
		return nil, nil
	}
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE conversations SET title=? WHERE id=?`, title, t.id); err != nil {
		return nil, err
	}
	if nickname != "" {
		return nil, nil
	}
	return &methods.ConversationSummaryChanged{ChangedFields: []string{"title"}, Title: &title}, nil
}

func (t *OwnedTx) projectionConversation() (ownedProjectionConversation, error) {
	var c ownedProjectionConversation
	err := t.tx.QueryRowContext(t.ctx, `SELECT c.title,c.nickname,c.cwd,c.workspace_path,coalesce(c.session_id,''),c.agent_server,c.archived,
 c.metadata_json,coalesce(s.read_only,0),coalesce(l.leg_id,'')
 FROM conversations c LEFT JOIN owned_summary s ON s.conversation_id=c.id
 LEFT JOIN owned_legs l ON l.conversation_id=c.id AND l.session_id=c.session_id
 AND l.agent_server=CASE WHEN trim(c.agent_server) IN ('','default') THEN ? ELSE trim(c.agent_server) END
 WHERE c.id=?`, defaultAgentServerName, t.id).Scan(&c.title, &c.nickname, &c.cwd, &c.workspace, &c.session, &c.agent, &c.archived, &c.metadata, &c.readOnly, &c.leg)
	if err != nil {
		return c, err
	}
	return c, nil
}

// ProjectOwnedImportRange indexes sanitized tools in a newly published
// writable leg without creating attention or changing its timestamps.
// Invoke before externalizing the newly inserted frame payloads.
func (t *OwnedTx) ProjectOwnedImportRange(first, last int64) (*methods.ConversationSummaryChanged, error) {
	c, err := t.projectionConversation()
	if err != nil || c.archived || c.readOnly {
		return nil, err
	}
	if _, err := t.tx.ExecContext(t.ctx, `DELETE FROM owned_summary_tools WHERE conversation_id=? AND leg_id=?`, t.id, c.leg); err != nil {
		return nil, err
	}
	for after := first - 1; after < last; {
		var seq int64
		var data []byte
		err := t.tx.QueryRowContext(t.ctx, `SELECT seq,data_json FROM conversation_events
 WHERE conversation_id=? AND seq>? AND seq<=? AND kind='acp'
 AND json_extract(data_json,'$.params.update.sessionUpdate') IN ('tool_call','tool_call_update')
 ORDER BY seq LIMIT 1`, t.id, after, last).Scan(&seq, &data)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return nil, err
		}
		if err := t.projectOwnedFrame(c, seq, data, nil); err != nil {
			return nil, err
		}
		after = seq
	}
	var result methods.ConversationSummaryChanged
	err = t.writeOwnedToolMetadata(c, &result, true)
	if err != nil || len(result.ChangedFields) == 0 {
		return nil, err
	}
	return &result, nil
}

type ownedProjectionConversation struct {
	title, nickname, cwd, workspace, session, agent, metadata, leg string
	archived, readOnly                                             bool
}

type ownedProjectionFrame struct {
	Params struct {
		SessionID string
		Update    json.RawMessage
	}
	Method string
}

type ownedProjectionUpdate struct {
	SessionUpdate, ToolCallID, MessageID, Status string
	CurrentModeID                                string
	Title, Kind                                  *string
	RawInput                                     json.RawMessage
	Meta                                         json.RawMessage `json:"_meta"`
	Locations                                    *[]struct{ Path string }
	Content                                      json.RawMessage
}

func (t *OwnedTx) projectOwnedFrame(c ownedProjectionConversation, seq int64, raw json.RawMessage, result *methods.ConversationSummaryChanged) error {
	var frame ownedProjectionFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		return err
	}
	if frame.Method != "session/update" || frame.Params.SessionID != c.session || c.session == "" || len(frame.Params.Update) == 0 {
		return nil
	}
	var update ownedProjectionUpdate
	if json.Unmarshal(frame.Params.Update, &update) != nil {
		// Unknown provider variants still belong to the stream.
		return nil
	}
	switch update.SessionUpdate {
	case "current_mode_update":
		return t.projectClaudeMode(update, result)
	case "session_info_update":
		if update.Title != nil {
			return t.projectOwnedTitle(c, strings.TrimSpace(*update.Title), result)
		}
	case "agent_message_chunk":
		return t.projectInlineTitle(c, &update, false, result)
	case "tool_call", "tool_call_update":
		if update.ToolCallID != "" {
			return t.projectOwnedTool(c, seq, update, result)
		}
	}
	return nil
}

// Keep the saved selection in step with Claude entering or leaving Plan
// mode. Never authorize an elevated mode for future restores from a frame.
func (t *OwnedTx) projectClaudeMode(update ownedProjectionUpdate, result *methods.ConversationSummaryChanged) error {
	mode := update.CurrentModeID
	if mode != "default" && mode != "plan" {
		return nil
	}
	var meta struct {
		ClaudeCode struct{ PermissionModeChanged bool }
	}
	if json.Unmarshal(update.Meta, &meta) != nil || !meta.ClaudeCode.PermissionModeChanged {
		return nil
	}
	var config string
	err := t.tx.QueryRowContext(t.ctx, `UPDATE conversations SET metadata_json=json_set(
 coalesce(nullif(metadata_json,''),'{}'),'$.sessionConfig.modeId',?,'$.sessionConfig.selections.mode',?)
 WHERE id=? RETURNING json_extract(metadata_json,'$.sessionConfig')`, mode, mode, t.id).Scan(&config)
	if err != nil {
		return err
	}
	result.Metadata = map[string]any{"sessionConfig": json.RawMessage(config)}
	result.ChangedFields = append(result.ChangedFields, "metadata")
	return nil
}

func (t *OwnedTx) projectOwnedTitle(c ownedProjectionConversation, title string, result *methods.ConversationSummaryChanged) error {
	if title == "" || title == c.title {
		return nil
	}
	// nickname is the explicit rename. Keep the latest agent title underneath.
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE conversations SET title=?,touched_at=? WHERE id=?`, title, nowString(), t.id); err != nil {
		return err
	}
	if c.nickname == "" {
		result.Title = &title
		result.ChangedFields = append(result.ChangedFields, "title")
	}
	return nil
}

func (t *OwnedTx) projectInlineTitle(c ownedProjectionConversation, update *ownedProjectionUpdate, final bool, result *methods.ConversationSummaryChanged) error {
	if c.agent != "cursor" && c.agent != "devin" {
		return nil
	}
	var text, messageID string
	var done bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT inline_title,inline_done,inline_message_id FROM owned_summary WHERE conversation_id=?`, t.id).Scan(&text, &done, &messageID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if done {
		return nil
	}
	if update != nil {
		var content struct{ Type, Text string }
		if json.Unmarshal(update.Content, &content) != nil {
			return nil
		}
		if update.MessageID == "" && len(update.Meta) != 0 {
			var meta map[string]json.RawMessage
			_ = json.Unmarshal(update.Meta, &meta)
			_ = json.Unmarshal(meta["camber/step_id"], &update.MessageID)
		}
		if text != "" && messageID != update.MessageID {
			final = true
		} else if content.Type == "text" {
			text += content.Text
			messageID = update.MessageID
		} else {
			final = true
		}
	}
	line, _, newline := strings.Cut(text, "\n")
	if len(text) > 4096 && !newline {
		final = true
		line = ""
	}
	done = final || newline
	if done {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**") && len(line) >= 4 {
			line = strings.TrimSpace(line[2 : len(line)-2])
		}
		if strings.HasPrefix(strings.ToLower(line), "title:") {
			if err := t.projectOwnedTitle(c, strings.TrimSpace(line[len("title:"):]), result); err != nil {
				return err
			}
		}
		text = ""
	}
	_, err = t.tx.ExecContext(t.ctx, `INSERT INTO owned_summary(conversation_id,inline_title,inline_done,inline_message_id) VALUES(?,?,?,?)
 ON CONFLICT(conversation_id) DO UPDATE SET inline_title=excluded.inline_title,inline_done=excluded.inline_done,
 inline_message_id=excluded.inline_message_id`, t.id, text, done, messageID)
	return err
}

type ownedToolSummary struct {
	Kind, Title, LocationPath, DiffPath, InputPath, Command, ToolName string
	Subagent                                                          *ownedSubagent      `json:",omitempty"`
	Collaboration                                                     *ownedCollaboration `json:",omitempty"`
}

// Keep task prompts, tool output and transcripts out of navigation snapshots.
type ownedSubagent struct {
	Key       string `json:"key"`
	ParentKey string `json:"parentKey,omitempty"`
	Title     string `json:"title"`
	Status    string `json:"status,omitempty"`
}

// A collaboration can report multiple children and can be patched in place.
// Store only the receiver IDs and state, never the prompt or result message.
type ownedCollaboration struct {
	Action, Status string
	Receivers      map[string]string
}

type ownedEditedFile struct {
	FileName string `json:"fileName"`
	FilePath string `json:"filePath"`
}

func (t *OwnedTx) projectOwnedTool(c ownedProjectionConversation, seq int64, update ownedProjectionUpdate, result *methods.ConversationSummaryChanged) error {
	var tool ownedToolSummary
	var detail []byte
	err := t.tx.QueryRowContext(t.ctx, `SELECT detail,first_seq FROM owned_summary_tools WHERE conversation_id=? AND leg_id=? AND tool_id=?`,
		t.id, c.leg, update.ToolCallID).Scan(&detail, &seq)
	if err == nil {
		if err := json.Unmarshal(detail, &tool); err != nil {
			return err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	before := tool
	tool.merge(update)
	if tool == before {
		return nil
	}
	detail, err = json.Marshal(tool)
	if err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(t.ctx, `INSERT INTO owned_summary_tools VALUES(?,?,?,?,?)
 ON CONFLICT(conversation_id,leg_id,tool_id) DO UPDATE SET detail=excluded.detail`, t.id, c.leg, update.ToolCallID, seq, detail); err != nil {
		return err
	}
	if err := t.replaceToolItems(c.leg, update.ToolCallID, seq, tool); err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	return t.writeOwnedToolMetadata(c, result, tool.Subagent != nil || tool.Collaboration != nil)
}

func (tool *ownedToolSummary) merge(update ownedProjectionUpdate) {
	if update.Kind != nil {
		tool.Kind = *update.Kind
	}
	if update.Title != nil {
		tool.Title = limitOwnedText(*update.Title, 72)
	}
	if update.Locations != nil {
		tool.LocationPath = ""
		for _, location := range *update.Locations {
			if location.Path != "" {
				tool.LocationPath = location.Path
				break
			}
		}
	}
	if update.Content != nil {
		var content []struct{ Type, Path string }
		if json.Unmarshal(update.Content, &content) == nil {
			tool.DiffPath = ""
			for _, block := range content {
				if block.Type == "diff" {
					tool.DiffPath = block.Path
					break
				}
			}
		}
	}
	var input map[string]any
	if update.RawInput != nil {
		_ = json.Unmarshal(update.RawInput, &input)
		tool.InputPath = ownedInputPath(input)
		tool.Command = limitOwnedText(ownedInputCommand(update.RawInput, input), 72)
	}
	var meta map[string]any
	if update.Meta != nil {
		if json.Unmarshal(update.Meta, &meta) == nil {
			claude, _ := meta["claudeCode"].(map[string]any)
			if name := firstOwnedString(meta["tool_name"], claude["toolName"]); name != "" {
				tool.ToolName = strings.ToLower(name)
			}
		}
	}
	if meta != nil || tool.Subagent != nil || tool.Collaboration != nil {
		tool.mergeSubagent(update, meta, input)
	}
}

func (tool *ownedToolSummary) mergeSubagent(update ownedProjectionUpdate, meta, input map[string]any) {
	claude, _ := meta["claudeCode"].(map[string]any)
	codex, _ := meta["codex"].(map[string]any)
	activity, _ := codex["subagent"].(map[string]any)
	collab, _ := codex["collaboration"].(map[string]any)
	var agent ownedSubagent
	if tool.Subagent != nil {
		agent = *tool.Subagent
	}
	switch {
	case claude["subagent"] == true || strings.HasPrefix(agent.Key, "claude:"):
		// Claude can deliver description, parent link and completion in separate patches.
		agent.Key = "claude:" + update.ToolCallID
		if parent := firstOwnedString(claude["parentToolUseId"]); parent != "" {
			agent.ParentKey = "claude:" + parent
		}
		agent.Title = firstOwnedString(input["description"], agent.Title, input["subagent_type"], tool.Title)
		agent.Status = firstOwnedString(update.Status, agent.Status)
	case firstOwnedString(activity["threadId"]) != "":
		// Codex emits a distinct tool for each activity on the same child thread.
		agent.Key = "codex:" + firstOwnedString(activity["threadId"])
		if name := firstOwnedString(activity["path"]); name != "" {
			agent.Title = path.Base(name)
		} else if parts, ok := activity["path"].([]any); ok && len(parts) > 0 {
			agent.Title = firstOwnedString(parts[len(parts)-1])
		}
		switch activity["activity"] {
		case "started", "interacted":
			agent.Status = "running"
		case "completed", "interrupted":
			agent.Status = firstOwnedString(activity["activity"])
		}
	case tool.Collaboration != nil || collab != nil || (codex != nil && input["agentsStates"] != nil) || strings.HasPrefix(agent.Key, "codex:") && input["agentsStates"] != nil:
		state := ownedCollaboration{Receivers: map[string]string{}}
		if tool.Collaboration != nil {
			state = *tool.Collaboration
		}
		state.Action = firstOwnedString(collab["tool"], input["tool"], state.Action)
		state.Status = firstOwnedString(update.Status, state.Status)
		if agent.Key != "" {
			state.Receivers[strings.TrimPrefix(agent.Key, "codex:")] = ""
		}
		for _, source := range []any{collab["receiverThreadIds"], input["receiverThreadIds"]} {
			ids, _ := source.([]any)
			for _, id := range ids {
				if key := firstOwnedString(id); key != "" {
					if _, ok := state.Receivers[key]; !ok {
						state.Receivers[key] = ""
					}
				}
			}
		}
		states, _ := input["agentsStates"].(map[string]any)
		for id, item := range states {
			reported, _ := item.(map[string]any)
			state.Receivers[id] = firstOwnedString(reported["status"])
		}
		tool.Collaboration = &state
		return
	default:
		return
	}
	agent.Title = limitOwnedText(firstOwnedString(agent.Title, "Subagent"), 120)
	if tool.Subagent == nil || *tool.Subagent != agent {
		tool.Subagent = &agent
	}
}

func ownedInputPath(input map[string]any) string {
	if direct := firstOwnedString(input["path"], input["file_path"], input["filePath"], input["cwd"], input["toPath"], input["to_path"],
		input["destination"], input["destinationPath"], input["target"], input["targetPath"]); direct != "" {
		return direct
	}
	for _, key := range []string{"paths", "files", "uris"} {
		if values, ok := input[key].([]any); ok {
			if value := firstOwnedString(values...); value != "" {
				return value
			}
		}
	}
	for _, key := range []string{"file", "location", "resource"} {
		if nested, ok := input[key].(map[string]any); ok {
			if value := firstOwnedString(nested["path"], nested["uri"]); value != "" {
				return value
			}
		}
	}
	return ""
}

func ownedInputCommand(raw json.RawMessage, input map[string]any) string {
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		return text
	}
	command := input["cmd"]
	if command == nil {
		command = input["command"]
	}
	if s, ok := command.(string); ok && s != "" {
		return s
	}
	if parsed, ok := input["parsed_cmd"].([]any); ok {
		for _, part := range parsed {
			if obj, ok := part.(map[string]any); ok {
				if s := firstOwnedString(obj["cmd"]); s != "" {
					return s
				}
			}
		}
	}
	if parts, ok := command.([]any); ok {
		args := make([]string, 0, len(parts))
		for _, part := range parts {
			arg, ok := part.(string)
			if !ok {
				return ""
			}
			args = append(args, arg)
		}
		for i, arg := range args {
			if (arg == "-c" || arg == "-lc") && i+1 < len(args) {
				return args[i+1]
			}
		}
		return strings.Join(args, " ")
	}
	return ""
}

var ownedToolLabels = map[string]string{
	"read": "Read", "edit": "Edit", "delete": "Delete", "move": "Move", "search": "Search", "execute": "Run",
	"think": "Think", "fetch": "Fetch", "switch_mode": "Switch mode",
}

func (tool ownedToolSummary) processLabel() string {
	if !strings.HasPrefix(tool.ToolName, "mcp__") && tool.ToolName != "skill" &&
		(strings.EqualFold(tool.Title, "exec_command") || tool.Kind == "execute" || tool.Kind == "other") && tool.Command != "" {
		return tool.Command
	}
	if tool.Title != "" && !strings.EqualFold(tool.Title, "exec_command") {
		return tool.Title
	}
	return ownedToolLabels[tool.Kind]
}

var ownedFileExtension = regexp.MustCompile(`\.[^./\s]+$`)

func (tool ownedToolSummary) fileItem() (category, file string) {
	file = strings.ReplaceAll(firstOwnedString(tool.LocationPath, tool.DiffPath, tool.InputPath), "\\", "/")
	if file == "" {
		return "", ""
	}
	switch tool.Kind {
	case "read", "search", "fetch":
		if ownedFileExtension.MatchString(path.Base(file)) {
			return "explored", file
		}
	case "edit", "delete", "move":
		return "edited", file
	}
	return "", ""
}

func (t *OwnedTx) replaceToolItems(leg, id string, seq int64, tool ownedToolSummary) error {
	if _, err := t.tx.ExecContext(t.ctx, "DELETE FROM owned_tool_items WHERE conversation_id=? AND leg_id=? AND tool_id=?", t.id, leg, id); err != nil {
		return err
	}
	insert := func(category, key string) error {
		_, err := t.tx.ExecContext(t.ctx, `INSERT INTO owned_tool_items(conversation_id,leg_id,tool_id,category,display_key,first_seq) VALUES (?,?,?,?,?,?)`, t.id, leg, id, category, strings.ToLower(key), seq)
		return err
	}
	if tool.Collaboration != nil {
		if err := insert("collaboration", id); err != nil {
			return err
		}
	} else if tool.Subagent != nil {
		if err := insert("subagent", tool.Subagent.Key); err != nil {
			return err
		}
	}
	if label := tool.processLabel(); label != "" {
		if err := insert("process", label); err != nil {
			return err
		}
	}
	if category, file := tool.fileItem(); category != "" {
		return insert(category, file)
	}
	return nil
}

func (t *OwnedTx) writeOwnedToolMetadata(c ownedProjectionConversation, result *methods.ConversationSummaryChanged, refreshAgents bool) error {
	rows, err := t.tx.QueryContext(t.ctx, `WITH visible AS (
 SELECT * FROM (SELECT * FROM owned_tool_items WHERE conversation_id=?1 AND category='process' AND latest=1 ORDER BY first_seq DESC LIMIT 3)
 UNION ALL SELECT * FROM (SELECT * FROM owned_tool_items WHERE conversation_id=?1 AND category='explored' AND latest=1 ORDER BY first_seq DESC LIMIT 4)
 UNION ALL SELECT * FROM (SELECT * FROM owned_tool_items WHERE conversation_id=?1 AND category='edited' AND latest=1 ORDER BY first_seq DESC LIMIT 4)
 )
 SELECT v.category,t.detail FROM visible v JOIN owned_summary_tools t USING(conversation_id,leg_id,tool_id)
 ORDER BY v.first_seq DESC`, t.id)
	if err != nil {
		return err
	}
	defer rows.Close()
	processes, explored := []string{}, []string{}
	edited := []ownedEditedFile{}
	for rows.Next() {
		var category string
		var raw []byte
		var tool ownedToolSummary
		if err := rows.Scan(&category, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &tool); err != nil {
			return err
		}
		if category == "process" {
			processes = append(processes, tool.processLabel())
			continue
		}
		_, file := tool.fileItem()
		name := path.Base(file)
		if category == "explored" {
			explored = append(explored, limitOwnedPath(name))
		} else {
			relative := strings.TrimPrefix(file, strings.TrimSuffix(c.cwd, "/")+"/")
			edited = append(edited, ownedEditedFile{FileName: name, FilePath: limitOwnedPath(relative)})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	metadata := map[string]json.RawMessage{}
	if c.metadata != "" {
		if err := json.Unmarshal([]byte(c.metadata), &metadata); err != nil {
			return err
		}
	}
	if metadata == nil {
		metadata = map[string]json.RawMessage{}
	}
	patch := map[string]any{"processes": processes, "explored": explored, "edited": edited}
	if refreshAgents {
		agents, err := t.ownedSubagents(c.session)
		if err != nil {
			return err
		}
		if len(agents) > 0 || metadata["subagents"] != nil {
			patch["subagents"] = agents
		}
	} else if agents := metadata["subagents"]; agents != nil {
		patch["subagents"] = agents
	}
	changed := false
	for key, value := range patch {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		changed = changed || string(metadata[key]) != string(raw)
		metadata[key] = raw
	}
	if !changed {
		return nil
	}
	raw, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	if _, err := t.tx.ExecContext(t.ctx, `UPDATE conversations SET metadata_json=? WHERE id=?`, string(raw), t.id); err != nil {
		return err
	}
	result.Metadata = patch
	if config, ok := metadata["sessionConfig"]; ok {
		result.Metadata["sessionConfig"] = config
	}
	result.ChangedFields = append(result.ChangedFields, "metadata")
	return nil
}

func ownedPromptTitle(text, workspace string) string {
	if strings.TrimSpace(text) == "" {
		return "Untitled Conversation"
	}
	if workspace == chatWorkspacePath {
		return limitOwnedText(text, 80)
	}
	// Leave room for the widest Home row while bounding navigation payloads.
	return limitOwnedText(text, 512)
}

func limitOwnedText(text string, maxUnits int) string {
	text = strings.Join(strings.Fields(text), " ")
	units := utf16.Encode([]rune(text))
	if len(units) > maxUnits {
		text = string(utf16.Decode(units[:maxUnits-3])) + "..."
	}
	return text
}

func limitOwnedPath(text string) string {
	const maxUnits = 84
	text = strings.TrimSpace(text)
	units := utf16.Encode([]rune(text))
	if len(units) > maxUnits {
		return "..." + string(utf16.Decode(units[len(units)-maxUnits+3:]))
	}
	return text
}

func firstOwnedString(values ...any) string {
	for _, value := range values {
		if text, ok := value.(string); ok && text != "" {
			return text
		}
	}
	return ""
}

// ApplyOwnedDraftTitleReset commits the cleared composer's delayed preview on the
// next turn, provided the original session and title still own the sidebar row.
func (t *OwnedTx) ApplyOwnedDraftTitleReset(reset methods.ConversationDraftTitleReset) error {
	if t.hooks == nil {
		return nil
	}
	c, err := t.projectionConversation()
	if err != nil || c.archived || c.readOnly || c.workspace == chatWorkspacePath || c.nickname != "" ||
		c.session != reset.SessionID || c.title != reset.ExpectedTitle {
		return err
	}
	return t.ApplyOwnedImportTitle("New conversation")
}

func (t *OwnedTx) ApplyOwnedImportTitle(title string) error {
	if t.hooks == nil {
		return nil
	}
	change, err := t.ProjectOwnedImportTitle(title)
	if err == nil && change != nil {
		_, err = t.Append(methods.ConversationKindSummaryChanged, change)
	}
	return err
}
