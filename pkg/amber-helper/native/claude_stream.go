package native

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"
)

type claudeMessage struct {
	Summary                      json.RawMessage
	PrecedingToolIDs             []string `json:"preceding_tool_use_ids"`
	Type, Subtype, Result, Error string
	UUID, State                  string
	PermissionMode               string `json:"permissionMode"`
	CommandUUID                  string `json:"command_uuid"`
	StartupFailure               string `json:"startup_failure_reason"`
	Errors                       []string
	RequestID                    string `json:"request_id"`
	Request                      claudeRequest
	Response                     claudeReply
	Parent                       string `json:"parent_tool_use_id"`
	IsError                      bool   `json:"is_error"`
	StopReason                   string `json:"stop_reason"`
	Usage                        *claudeUsage
	TotalCost                    *float64 `json:"total_cost_usd"`
	ModelUsage                   map[string]struct{ ContextWindow int }
	Message                      claudeChatMessage
	// System notifications such as ui_invalidate use a string here.
	// Only stream_event carries a content delta.
	Event json.RawMessage
}

type claudeStreamEvent struct {
	Type    string
	Index   int
	Message struct {
		Model string
		Usage *claudeUsage
	}
	Block claudePart `json:"content_block"`
	Delta claudePart
	Usage *claudeUsage
}

type claudeChatMessage struct {
	Model      string
	Content    json.RawMessage
	Usage      *claudeUsage
	StopReason string `json:"stop_reason"`
}

// System events (for example permission_denied) carry a string in the
// same field that assistant and user events use for the message object.
func (m *claudeChatMessage) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		m.Content = append(m.Content[:0], data...)
		return nil
	}
	type msg claudeChatMessage
	return json.Unmarshal(data, (*msg)(m))
}

type claudeUsage struct {
	In    int `json:"input_tokens"`
	Out   int `json:"output_tokens"`
	Read  int `json:"cache_read_input_tokens"`
	Write int `json:"cache_creation_input_tokens"`
}

func (u claudeUsage) total() int { return u.In + u.Out + u.Read + u.Write }

type claudePart struct {
	Type, Text, Thinking, ID, Name string
	Input, Content                 json.RawMessage
	Partial                        string `json:"partial_json"`
	ToolID                         string `json:"tool_use_id"`
	Failed                         bool   `json:"is_error"`
	StopReason                     string `json:"stop_reason"`
}

type claudeStream struct {
	session               *claudeSession
	parent                string
	children              map[string]*claudeStream
	text, thought         strings.Builder
	printed               bool
	model, stop, apiError string
	last                  *claudeUsage
	tools                 map[string]bool
	partial               map[int]*claudePartialTool
}

type claudePartialTool struct {
	part  claudePart
	input strings.Builder
}

func (st *claudeStream) handle(m claudeMessage) error {
	// Each child has independent content indices and snapshot prefixes.
	// Interleaved child events must never reset or consume the main reply.
	if m.Parent != "" {
		if st.children == nil {
			st.children = map[string]*claudeStream{}
		}
		child := st.children[m.Parent]
		if child == nil {
			child = &claudeStream{session: st.session, parent: m.Parent}
			st.children[m.Parent] = child
		}
		st = child
	}
	return st.handleMessage(m)
}

func (st *claudeStream) handleMessage(m claudeMessage) error {
	switch m.Type {
	case "tool_use_summary":
		var text string
		if json.Unmarshal(m.Summary, &text) != nil {
			return nil
		}
		activity := toolActivity{Past: activityLabel(text, 200)}
		if activity.Past == "" {
			return nil
		}
		for _, id := range m.PrecedingToolIDs {
			if !st.tools[id] {
				continue
			}
			if activity.ID == "" {
				activity.ID = id
			}
			if err := st.update(claudeJSON{"sessionUpdate": "tool_call_update", "toolCallId": id, "_meta": claudeJSON{toolActivityKey: activity}}, ""); err != nil {
				return err
			}
		}
	case "stream_event":
		var e claudeStreamEvent
		if err := json.Unmarshal(m.Event, &e); err != nil {
			return fmt.Errorf("decode Claude stream event: %w", err)
		}
		switch e.Type {
		case "message_start":
			st.text.Reset()
			st.thought.Reset()
			if m.Parent == "" {
				st.model, st.last = e.Message.Model, e.Message.Usage
			}
		case "content_block_start":
			b := e.Block
			switch b.Type {
			case "tool_use", "server_tool_use":
				if st.partial == nil {
					st.partial = map[int]*claudePartialTool{}
				}
				st.partial[e.Index] = &claudePartialTool{part: b}
				return st.tool(b)
			case "text", "thinking":
				return st.chunk(b, false)
			}
		case "content_block_delta":
			if e.Delta.Type == "input_json_delta" {
				if t := st.partial[e.Index]; t != nil {
					t.input.WriteString(e.Delta.Partial)
				}
				return nil
			}
			return st.chunk(e.Delta, false)
		case "content_block_stop":
			if t := st.partial[e.Index]; t != nil {
				delete(st.partial, e.Index)
				if t.input.Len() > 0 {
					t.part.Input = json.RawMessage(t.input.String())
					if json.Valid(t.part.Input) {
						return st.tool(t.part)
					}
				}
			}
		case "message_delta":
			if m.Parent == "" {
				st.stop = e.Delta.StopReason
				if st.last != nil && e.Usage != nil {
					st.last.Out = e.Usage.Out
					return st.usageUpdate(st.last.total(), 0, nil)
				}
			}
		}
	case "assistant", "user":
		if m.Type == "assistant" && m.Parent == "" {
			if m.Error != "" {
				st.apiError = m.Error
			}
			if m.Message.Usage != nil {
				st.last = m.Message.Usage
			}
			if m.Message.Model != "" {
				st.model = m.Message.Model
			}
			if m.Message.StopReason != "" {
				st.stop = m.Message.StopReason
			}
		}
		var parts []claudePart
		if len(m.Message.Content) == 0 {
			return nil
		}
		if m.Message.Content[0] == '"' {
			if m.Type == "user" {
				return nil
			}
			var text string
			if err := json.Unmarshal(m.Message.Content, &text); err != nil {
				return err
			}
			parts = []claudePart{{Type: "text", Text: text}}
		} else if err := json.Unmarshal(m.Message.Content, &parts); err != nil {
			return err
		}
		for _, b := range parts {
			var err error
			switch b.Type {
			case "text", "thinking":
				if m.Type == "assistant" {
					err = st.chunk(b, true)
				}
			case "tool_use", "server_tool_use":
				err = st.tool(b)
			default:
				if b.ToolID != "" {
					err = st.toolResult(b)
				}
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// Claude sends full assistant blocks alongside partial events. Consume
// the already delivered prefix and preserve any non-streamed suffix.
func (st *claudeStream) chunk(b claudePart, snapshot bool) error {
	var buf *strings.Builder
	var kind, text string
	switch b.Type {
	case "thinking", "thinking_delta":
		buf, kind, text = &st.thought, "agent_thought_chunk", b.Thinking
	case "text", "text_delta":
		buf, kind, text = &st.text, "agent_message_chunk", b.Text
	default:
		return nil
	}
	if snapshot {
		text = strings.TrimPrefix(text, buf.String())
		buf.Reset()
	} else {
		buf.WriteString(text)
	}
	if text == "" {
		return nil
	}
	if kind == "agent_message_chunk" {
		st.printed = true
	}
	return st.update(claudeJSON{"sessionUpdate": kind, "content": claudeText(text)}, "")
}

func (st *claudeStream) update(update claudeJSON, toolName string) error {
	if st.parent != "" || toolName != "" {
		meta := claudeJSON{}
		if st.parent != "" {
			meta["parentToolUseId"] = st.parent
		}
		if toolName != "" {
			meta["toolName"] = toolName
		}
		if toolName == "Agent" || toolName == "Task" {
			meta["subagent"] = true
		}
		fields, _ := update["_meta"].(claudeJSON)
		if fields == nil {
			fields = claudeJSON{}
		}
		fields["claudeCode"] = meta
		update["_meta"] = fields
	}
	return st.session.update(update)
}

func claudeTool(id, name string, input json.RawMessage) claudeJSON {
	kind := "other"
	switch name {
	case "Read", "NotebookRead":
		kind = "read"
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		kind = "edit"
	case "Bash", "PowerShell":
		kind = "execute"
	case "Glob", "Grep", "WebSearch":
		kind = "search"
	case "WebFetch":
		kind = "fetch"
	case "ExitPlanMode", "EnterPlanMode":
		kind = "switch_mode"
	}
	tool := claudeJSON{"toolCallId": id, "title": name, "kind": kind, "rawInput": input, "status": "in_progress"}
	var args struct {
		Path    string `json:"file_path"`
		Command string
	}
	if json.Unmarshal(input, &args) == nil {
		if args.Path != "" {
			tool["locations"] = []claudeJSON{{"path": args.Path}}
			tool["title"] = name + " " + args.Path
		} else if args.Command != "" && kind == "execute" {
			tool["title"] = args.Command
		}
	}
	return tool
}

func (st *claudeStream) tool(b claudePart) error {
	if b.ID == "" {
		return errors.New("native Claude tool use missing ID")
	}
	if st.tools == nil {
		st.tools = map[string]bool{}
	}
	tool := claudeTool(b.ID, b.Name, b.Input)
	if st.tools[b.ID] {
		tool["sessionUpdate"] = "tool_call_update"
	} else {
		tool["sessionUpdate"] = "tool_call"
		st.tools[b.ID] = true
	}
	return st.update(tool, b.Name)
}

func (st *claudeStream) toolResult(b claudePart) error {
	status := "completed"
	if b.Failed {
		status = "failed"
	}
	update := claudeJSON{"sessionUpdate": "tool_call_update", "toolCallId": b.ToolID, "rawOutput": b.Content, "status": status}
	var text string
	if json.Unmarshal(b.Content, &text) != nil {
		var parts []claudePart
		if json.Unmarshal(b.Content, &parts) == nil {
			for _, p := range parts {
				if p.Text != "" {
					text += p.Text + "\n"
				}
			}
		}
	}
	if text != "" {
		update["content"] = []claudeJSON{{"type": "content", "content": claudeText(text)}}
	}
	return st.update(update, "")
}

func (st *claudeStream) finish(m claudeMessage) (any, error) {
	if m.StopReason != "" {
		st.stop = m.StopReason
	}
	reason := "end_turn"
	switch {
	case st.apiError == "authentication_failed" || m.Error == "authentication_failed":
		return nil, claudeAuthRequired()
	case m.Subtype == "error_max_turns":
		reason = "max_turn_requests"
	case st.stop == "max_tokens" || st.stop == "model_context_window_exceeded":
		reason = "max_tokens"
	case st.stop == "refusal":
		reason = "refusal"
	case m.IsError || m.Subtype != "success" || st.apiError != "":
		detail := strings.Join(m.Errors, "\n")
		if detail == "" {
			detail = m.Result
		}
		if detail == "" {
			detail = m.Error
		}
		return nil, fmt.Errorf("native Claude Code %s %s: %s", m.Subtype, st.apiError, detail)
	}
	if !st.printed && m.Result != "" {
		if err := st.chunk(claudePart{Type: "text", Text: m.Result}, true); err != nil {
			return nil, err
		}
	}
	response := claudeJSON{"stopReason": reason}
	u := m.Usage
	if u == nil {
		u = st.last
	}
	if u != nil {
		response["usage"] = acpsdk.Usage{InputTokens: u.In, OutputTokens: u.Out, CachedReadTokens: &u.Read, CachedWriteTokens: &u.Write, TotalTokens: u.total()}
		used := u.total()
		if st.last != nil {
			used = st.last.total()
		}
		size := m.ModelUsage[st.model].ContextWindow
		if size == 0 && len(m.ModelUsage) == 1 {
			for _, v := range m.ModelUsage {
				size = v.ContextWindow
			}
		}
		if err := st.usageUpdate(used, size, m.TotalCost); err != nil {
			return nil, err
		}
	}
	return response, nil
}

func (st *claudeStream) usageUpdate(used, size int, cost *float64) error {
	// Claude only reports contextWindow with modelUsage at the final
	// result. Retain its window for partial usage in subsequent turns.
	if size > 0 {
		st.session.windowModel, st.session.windowSize = st.model, size
	} else if st.session.windowModel == st.model {
		size = st.session.windowSize
	}
	if size == 0 {
		// A fabricated limit would give the composer an incorrect remaining budget.
		return nil
	}
	update := claudeJSON{"sessionUpdate": "usage_update", "used": used, "size": size}
	if cost != nil {
		update["cost"] = claudeJSON{"amount": *cost, "currency": "USD"}
	}
	return st.session.update(update)
}
