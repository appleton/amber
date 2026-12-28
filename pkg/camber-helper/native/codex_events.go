package native

import (
	"encoding/json"
	"fmt"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"
)

type codexTokens struct {
	TotalTokens, InputTokens, OutputTokens, CachedInputTokens, CacheWriteInputTokens, ReasoningOutputTokens int
}

type codexEvent struct {
	ThreadID, TurnID, ItemID, Delta, Message, ThreadName string
	Turn                                                 codexCompletion
	Item                                                 json.RawMessage
	Goal                                                 codexObject
	Plan                                                 []struct{ Step, Status string }
	TokenUsage                                           struct {
		Last, Total        codexTokens
		ModelContextWindow int
	}
	Error     json.RawMessage
	RequestID json.RawMessage
	WillRetry bool
}

func (s *codexSession) notify(update codexObject) error {
	return s.host.Notify("session/update", codexObject{"sessionId": s.id, "update": update})
}

func (s *codexSession) chunk(kind, id, value string) error {
	if value == "" {
		return nil
	}
	update := codexObject{"sessionUpdate": kind, "content": codexObject{"type": "text", "text": value}}
	if id != "" {
		update["messageId"] = id
	}
	return s.notify(update)
}

// Dispatch notifications inline so turn/completed is also a delivery barrier.
func (s *codexSession) event(f codexFrame) error {
	// Unrelated notifications, including legacy codex/event/* frames, can
	// have the same field names with completely different payload types.
	switch f.Method {
	case "thread/name/updated", "thread/goal/updated", "thread/goal/cleared",
		"item/agentMessage/delta", "item/plan/delta", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta",
		"item/started", "item/completed", "item/commandExecution/outputDelta", "item/fileChange/outputDelta",
		"item/mcpToolCall/progress", "turn/plan/updated", "thread/tokenUsage/updated", "error", "turn/completed", "serverRequest/resolved":
	default:
		return nil
	}
	var e codexEvent
	if err := json.Unmarshal(f.Params, &e); err != nil {
		return fmt.Errorf("native Codex %s: %w", f.Method, err)
	}
	s.mu.Lock()
	t := s.active
	match := s.id != "" && s.id == e.ThreadID
	if t != nil && t.id != "" && (e.TurnID != "" && e.TurnID != t.id || e.Turn.ID != "" && e.Turn.ID != t.id) {
		t = nil
	}
	s.mu.Unlock()
	if !match {
		return nil
	}
	switch f.Method {
	case "serverRequest/resolved":
		s.mu.Lock()
		if cancel := s.requests[string(e.RequestID)]; cancel != nil {
			cancel()
		}
		s.mu.Unlock()
		return nil
	case "thread/name/updated":
		return s.notify(codexObject{"sessionUpdate": "session_info_update", "title": e.ThreadName})
	case "thread/goal/updated", "thread/goal/cleared":
		if e.Goal != nil {
			e.Goal["controlMethod"] = codexGoalControl
		}
		return s.notify(codexObject{"sessionUpdate": "session_info_update", "_meta": codexObject{"codex": codexObject{"goal": e.Goal}}})
	}
	if t == nil || t.finished {
		return nil
	}
	switch f.Method {
	case "item/agentMessage/delta", "item/plan/delta", "item/reasoning/summaryTextDelta", "item/reasoning/textDelta":
		kind := "agent_message_chunk"
		if strings.HasPrefix(f.Method, "item/reasoning/") {
			kind = "agent_thought_chunk"
		} else if strings.TrimSpace(e.Delta) != "" {
			t.activity = nil
		}
		if e.Delta != "" {
			t.streamed[e.ItemID] = true
		}
		return s.chunk(kind, e.ItemID, e.Delta)
	case "item/started", "item/completed":
		return s.item(t, e.Item, f.Method == "item/completed")
	case "item/commandExecution/outputDelta", "item/fileChange/outputDelta", "item/mcpToolCall/progress":
		return s.notify(codexObject{"sessionUpdate": "tool_call_update", "toolCallId": e.ItemID, "content": codexToolText(e.Delta + e.Message)})
	case "turn/plan/updated":
		entries := make([]codexObject, 0, len(e.Plan))
		for _, step := range e.Plan {
			status := step.Status
			if status == "inProgress" {
				status = "in_progress"
			}
			entries = append(entries, codexObject{"content": step.Step, "status": status, "priority": "medium"})
		}
		return s.notify(codexObject{"sessionUpdate": "plan", "entries": entries})
	case "thread/tokenUsage/updated":
		usage := e.TokenUsage
		u := usage.Last
		if u.TotalTokens == 0 {
			u = usage.Total
		}
		t.usage = &acpsdk.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, TotalTokens: u.TotalTokens, CachedReadTokens: &u.CachedInputTokens, CachedWriteTokens: &u.CacheWriteInputTokens, ThoughtTokens: &u.ReasoningOutputTokens}
		if usage.ModelContextWindow > 0 {
			return s.notify(codexObject{"sessionUpdate": "usage_update", "used": u.TotalTokens, "size": usage.ModelContextWindow})
		}
	case "error":
		// The turn remains active while Codex reconnects. Only surface terminal errors.
		if e.WillRetry {
			return nil
		}
		var info struct{ Message string }
		if err := json.Unmarshal(e.Error, &info); err != nil {
			return err
		}
		t.failure = info.Message
	case "turn/completed":
		t.finished = true
		t.cancel()
		t.done <- e.Turn
	}
	return nil
}

func codexToolText(value string) []codexObject {
	return []codexObject{{"type": "content", "content": codexObject{"type": "text", "text": value}}}
}

func (s *codexSession) item(t *codexTurn, raw json.RawMessage, complete bool) error {
	var i struct {
		ID, Type, Status, Text                 string
		Command, AggregatedOutput, Path        string
		Server, Tool, Query, Review, Namespace string
		Arguments                              json.RawMessage
		AgentThreadID, AgentPath, Kind         string
		Summary                                []string
		Content                                json.RawMessage
		Questions                              []json.RawMessage
		Changes                                []struct{ Path, Diff string }
		ExitCode                               *int
		Result, Error                          json.RawMessage
	}
	if err := json.Unmarshal(raw, &i); err != nil {
		return err
	}
	kind, title, output := "other", i.Type, ""
	var locations []codexObject
	meta := codexObject{}
	switch i.Type {
	case "userMessage", "steeringUserMessage":
		t.activity = nil
		return nil
	case "hookPrompt":
		return nil
	case "agentMessage", "plan":
		if strings.TrimSpace(i.Text) != "" || len(i.Questions) > 0 {
			t.activity = nil
		}
		if !complete {
			return nil
		}
		// request_user_input_async is a message, not a server request.
		// Keep its text for history and clients without a question form.
		// If deltas already supplied it, only append the metadata.
		if i.Type == "agentMessage" && i.ID != "" && len(i.Questions) > 0 {
			if t.streamed[i.ID] {
				i.Text = ""
			}
			return s.notify(codexObject{
				"sessionUpdate": "agent_message_chunk", "messageId": i.ID,
				"content": codexObject{"type": "text", "text": i.Text},
				"_meta":   codexObject{"codex": codexObject{"questions": i.Questions}},
			})
		}
		if t.streamed[i.ID] {
			return nil
		}
		return s.chunk("agent_message_chunk", i.ID, i.Text)
	case "reasoning":
		if !complete || t.streamed[i.ID] {
			return nil
		}
		if len(i.Summary) == 0 && len(i.Content) > 0 {
			if err := json.Unmarshal(i.Content, &i.Summary); err != nil {
				return err
			}
		}
		return s.chunk("agent_thought_chunk", i.ID, strings.Join(i.Summary, "\n"))
	case "commandExecution":
		kind, title, output = "execute", i.Command, i.AggregatedOutput
	case "fileChange":
		kind, title = "edit", "Edit files"
		for _, change := range i.Changes {
			locations = append(locations, codexObject{"path": change.Path})
			output += change.Path + "\n" + change.Diff + "\n"
		}
		if len(i.Changes) == 1 {
			title = "Edit " + i.Changes[0].Path
		}
	case "mcpToolCall":
		title = "mcp." + i.Server + "." + i.Tool
		if len(i.Result) > 0 && string(i.Result) != "null" {
			output = string(i.Result)
		}
		if len(i.Error) > 0 && string(i.Error) != "null" {
			output = string(i.Error)
		}
	case "dynamicToolCall":
		if i.Tool == codexActivityTool && i.Namespace == "" {
			// The RPC reply runs concurrently. Use item order for both live
			// turns and replay so parallel calls get the same heading.
			if !complete {
				t.activity = codexActivity(i.ID, i.Arguments)
			}
			return nil
		}
		title = i.Tool
	case "webSearch":
		kind, title = "search", "Search "+i.Query
	case "imageView":
		kind, title = "read", "View "+i.Path
	case "collabAgentToolCall":
		title = i.Tool
		meta["collaboration"] = raw
	case "subAgentActivity":
		title = i.Kind + " " + i.AgentPath
		meta["subagent"] = codexObject{"threadId": i.AgentThreadID, "path": i.AgentPath, "activity": i.Kind}
	case "enteredReviewMode", "exitedReviewMode":
		kind, title = "switch_mode", i.Review
	case "contextCompaction":
		title = "Compact context"
	}
	update := codexObject{"sessionUpdate": "tool_call", "toolCallId": i.ID, "kind": kind, "title": title, "status": "in_progress"}
	fields := codexObject{}
	if len(meta) > 0 {
		fields["codex"] = meta
	}
	if !complete && t.activity != nil {
		fields[toolActivityKey] = t.activity
	}
	if len(fields) > 0 {
		update["_meta"] = fields
	}
	if len(locations) > 0 {
		update["locations"] = locations
	}
	if !complete || i.Type == "collabAgentToolCall" {
		update["rawInput"] = raw
	}
	if complete {
		update["sessionUpdate"] = "tool_call_update"
		update["status"] = "completed"
		if i.Status == "failed" || i.Status == "declined" || i.Status == "cancelled" || i.ExitCode != nil && *i.ExitCode != 0 {
			update["status"] = "failed"
		}
		update["rawOutput"] = raw
	}
	if output != "" {
		update["content"] = codexToolText(output)
	}
	return s.notify(update)
}
