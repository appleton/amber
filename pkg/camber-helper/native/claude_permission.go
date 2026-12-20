package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type claudeRequest struct {
	Subtype, Mode, Message string
	Suggestions            []claudeJSON `json:"permission_suggestions"`
	SuppressAlwaysAllow    bool         `json:"suppress_always_allow_rule"`
	ToolName               string       `json:"tool_name"`
	ToolID                 string       `json:"tool_use_id"`
	Input                  json.RawMessage
	Schema                 json.RawMessage `json:"requested_schema"`
}

func (s *claudeSession) interactive(t *claudeTurn, m claudeMessage) error {
	id, r := m.RequestID, m.Request
	if id == "" {
		return errors.New("native Claude control request missing ID")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.mu.Lock()
	if s.calls[id] != nil {
		s.mu.Unlock()
		cancel()
		return errors.New("duplicate Claude control request")
	}
	s.calls[id] = cancel
	s.mu.Unlock()
	s.driver.work.Go(func() {
		defer cancel()
		defer func() { s.mu.Lock(); delete(s.calls, id); s.mu.Unlock() }()
		if t != nil {
			defer context.AfterFunc(t.ctx, cancel)()
		}
		reply := claudeJSON{"request_id": id, "subtype": "success"}
		switch r.Subtype {
		case "can_use_tool":
			deny := claudeJSON{"behavior": "deny", "message": "Permission was not granted.", "toolUseID": r.ToolID}
			reply["response"] = deny
			if t != nil && t.ctx.Err() == nil && r.ToolID != "" && r.ToolName != "" {
				if response := s.permission(ctx, r); response != nil && ctx.Err() == nil && t.ctx.Err() == nil {
					reply["response"] = response
				}
			}
		case "elicitation":
			if t == nil {
				reply["response"] = claudeJSON{"action": "cancel"}
			} else if r.Mode != "" && r.Mode != "form" {
				reply["subtype"], reply["error"] = "error", "unsupported Claude elicitation mode "+r.Mode
			} else {
				reply["response"] = s.form(ctx, r.Message, r.Schema, "")
			}
		default:
			reply["subtype"], reply["error"] = "error", "unsupported Claude control request "+r.Subtype
		}
		if err := s.send(claudeJSON{"type": "control_response", "response": reply}); err != nil {
			s.stop()
		}
	})
	return nil
}

func (s *claudeSession) permission(ctx context.Context, r claudeRequest) claudeJSON {
	var input map[string]json.RawMessage
	if json.Unmarshal(r.Input, &input) != nil || input == nil {
		return nil
	}
	result := claudeJSON{"behavior": "allow", "updatedInput": r.Input, "toolUseID": r.ToolID}
	if r.ToolName == "AskUserQuestion" {
		updated, ok := s.questions(ctx, r.ToolID, input)
		if !ok {
			return nil
		}
		result["updatedInput"] = updated
		return result
	}
	selected := selectPermission(ctx, s.driver.host, s.id, claudeTool(r.ToolID, r.ToolName, r.Input), claudeChoices(r))
	if selected == nil {
		return nil
	}
	if update, ok := selected.(claudeJSON); ok {
		result["updatedPermissions"] = []claudeJSON{update}
	}
	return result
}

func claudeChoices(r claudeRequest) []permissionChoice {
	choices := []permissionChoice{{"allow-once", "Allow once", "allow_once", true}}
	for i, suggestion := range r.Suggestions {
		if r.SuppressAlwaysAllow {
			break
		}
		var scope string
		switch suggestion["destination"] {
		case "session":
			scope = "for this session"
		case "localSettings":
			scope = "in local project settings"
		case "projectSettings":
			scope = "in shared project settings"
		case "userSettings":
			scope = "in user settings"
		default:
			continue
		}
		switch suggestion["type"] {
		case "addRules":
			if suggestion["behavior"] != "allow" || suggestion["rules"] == nil {
				continue
			}
		case "addDirectories":
			if suggestion["directories"] == nil {
				continue
			}
		default:
			continue
		}
		choices = append(choices, policyChoice("Allow and apply "+scope, suggestion, i, suggestion))
	}
	return append(choices, permissionChoice{"reject", "Deny", "reject_once", nil})
}

func (s *claudeSession) form(ctx context.Context, message string, schema any, toolID string) claudeJSON {
	params := claudeJSON{"sessionId": s.id, "mode": "form", "message": message, "requestedSchema": schema}
	if toolID != "" {
		params["toolCallId"] = toolID
	}
	var result claudeJSON
	if err := s.driver.host.Call(ctx, "elicitation/create", params, &result); err == nil && ctx.Err() == nil {
		switch result["action"] {
		case "accept", "decline", "cancel":
			return result
		}
	}
	return claudeJSON{"action": "cancel"}
}

func (s *claudeSession) questions(ctx context.Context, id string, input map[string]json.RawMessage) (any, bool) {
	var questions []struct {
		Question, Header string
		MultiSelect      bool
		Options          []questionOption
	}
	if json.Unmarshal(input["questions"], &questions) != nil || len(questions) == 0 {
		return nil, false
	}
	props := claudeJSON{}
	var keys []string
	for i, q := range questions {
		key := fmt.Sprintf("q%d", i)
		keys = append(keys, key)
		choices := questionChoices(q.Options)
		field := claudeJSON{"title": q.Header, "description": q.Question, "type": "string"}
		if q.MultiSelect {
			if len(choices) == 0 {
				// A required multi-select without choices cannot be submitted.
				return nil, false
			}
			field["type"] = "array"
			field["items"] = claudeJSON{"type": "string", "anyOf": choices}
		} else if len(choices) > 0 {
			field["oneOf"] = choices
		}
		props[key] = field
	}
	response := s.form(ctx, "Please answer the following questions.", claudeJSON{"type": "object", "properties": props, "required": keys}, id)
	content, ok := response["content"].(map[string]any)
	if !ok || response["action"] != "accept" {
		return nil, false
	}
	answers := map[string]string{}
	for i, key := range keys {
		answer, _ := content[key].(string)
		if selections, ok := content[key].([]any); ok {
			var labels []string
			for _, v := range selections {
				if label, ok := v.(string); ok {
					labels = append(labels, label)
				}
			}
			answer = strings.Join(labels, ", ")
		}
		if answer == "" {
			return nil, false
		}
		answers[questions[i].Question] = answer
	}
	input["answers"], _ = json.Marshal(answers)
	return input, true
}
