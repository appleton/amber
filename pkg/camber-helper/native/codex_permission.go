package native

import (
	"context"
	"encoding/json"

	acpsdk "github.com/coder/acp-go-sdk"
)

type codexRequest struct {
	CallID, Namespace, Tool                              string
	Arguments                                            json.RawMessage
	ThreadID, TurnID, ItemID, Reason, Command, GrantRoot string
	AvailableDecisions                                   []any
	ProposedExecpolicyAmendment                          []string
	ProposedNetworkPolicyAmendments                      []codexObject
	Permissions                                          codexObject
	Mode, Message, URL, ElicitationID                    string
	RequestedSchema                                      json.RawMessage
	Questions                                            []struct {
		ID, Header, Question string
		IsOther, IsSecret    bool
		Options              []questionOption
	}
}

func (s *codexSession) request(f codexFrame) {
	// Bind the request to the turn that received it, even if a new prompt
	// arrives before the approval goroutine gets scheduled.
	s.mu.Lock()
	t := s.active
	parent := context.Background()
	if t != nil {
		parent = t.ctx
	}
	ctx, cancel := context.WithCancel(parent)
	s.requests[string(f.ID)] = cancel
	s.mu.Unlock()
	go func() {
		defer cancel()
		result, err := s.answer(ctx, t, f)
		s.mu.Lock()
		delete(s.requests, string(f.ID))
		s.mu.Unlock()
		reply := codexObject{"id": f.ID}
		if err != nil {
			reply["error"] = err
		} else {
			reply["result"] = result
		}
		if s.rpc.send(reply) != nil {
			_ = s.rpc.cmd.Process.Kill()
		}
	}()
}

// Approval requests may arrive before the turn/start response. Only the
// request goroutine waits here, so the reader can still deliver that response.
func (s *codexSession) approvalTarget(ctx context.Context, t *codexTurn, p codexRequest) bool {
	if t == nil || p.ItemID == "" || p.ThreadID == "" || p.TurnID == "" {
		return false
	}
	select {
	case <-t.ready:
	case <-ctx.Done():
		return false
	case <-t.ctx.Done():
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active == t && s.id == p.ThreadID && t.id == p.TurnID && t.ctx.Err() == nil && ctx.Err() == nil
}

func (s *codexSession) answer(ctx context.Context, t *codexTurn, f codexFrame) (any, *acpsdk.RequestError) {
	var p codexRequest
	if err := json.Unmarshal(f.Params, &p); err != nil {
		return nil, acpsdk.NewInvalidParams(err.Error())
	}
	s.mu.Lock()
	live := t != nil && s.active == t && s.id != "" && s.id == p.ThreadID && (p.TurnID == "" || t.id == "" || p.TurnID == t.id) && ctx.Err() == nil
	s.mu.Unlock()
	switch f.Method {
	case "item/commandExecution/requestApproval", "item/fileChange/requestApproval", "item/permissions/requestApproval":
		var decision any
		if live && s.approvalTarget(ctx, t, p) {
			decision = s.approve(ctx, f, p)
			if !s.approvalTarget(ctx, t, p) {
				decision = nil
			}
		}
		if f.Method == "item/permissions/requestApproval" {
			scope, ok := decision.(string)
			if ok && (scope == "turn" || scope == "session") {
				return codexObject{"permissions": p.Permissions, "scope": scope}, nil
			}
			return codexObject{"permissions": codexObject{}, "scope": "turn"}, nil
		}
		if decision == nil {
			decision = "decline"
		}
		return codexObject{"decision": decision}, nil
	case "item/tool/call":
		if p.Tool != codexActivityTool || p.Namespace != "" {
			return nil, acpsdk.NewMethodNotFound(f.Method)
		}
		ok := live && p.TurnID != "" && codexActivity(p.CallID, p.Arguments) != nil
		message := "Activity heading updated."
		if !ok {
			message = "Provide short single-line summary and past headings for the current turn."
		}
		return codexObject{"success": ok, "contentItems": []codexObject{{"type": "inputText", "text": message}}}, nil
	case "item/tool/requestUserInput":
		if !live {
			return codexObject{"answers": codexObject{}}, nil
		}
		return s.questions(ctx, p)
	case "mcpServer/elicitation/request":
		if !live {
			return codexObject{"action": "cancel"}, nil
		}
		params := codexObject{"sessionId": s.id, "mode": p.Mode, "message": p.Message}
		switch p.Mode {
		case "form":
			params["requestedSchema"] = p.RequestedSchema
		case "url":
			params["url"], params["elicitationId"] = p.URL, p.ElicitationID
		default:
			return nil, acpsdk.NewInvalidParams("unsupported Codex elicitation mode")
		}
		return s.elicit(ctx, params), nil
	default:
		return nil, acpsdk.NewMethodNotFound(f.Method)
	}
}

func (s *codexSession) approve(ctx context.Context, f codexFrame, p codexRequest) any {
	kind, title := "execute", p.Command
	switch f.Method {
	case "item/fileChange/requestApproval":
		kind, title = "edit", "Edit files"
		if p.GrantRoot != "" {
			title += " under " + p.GrantRoot
		}
	case "item/permissions/requestApproval":
		kind, title = "other", "Grant requested permissions"
		if p.Permissions == nil {
			return nil
		}
	default:
		if title == "" {
			title = "Run command"
		}
	}
	if p.Reason != "" {
		title += " — " + p.Reason
	}
	tool := codexObject{"toolCallId": p.ItemID, "kind": kind, "title": title, "status": "pending", "rawInput": f.Params}
	return selectPermission(ctx, s.host, s.id, tool, codexChoices(f.Method, p))
}

func codexChoices(method string, p codexRequest) []permissionChoice {
	if method == "item/permissions/requestApproval" {
		return []permissionChoice{{"allow-once", "Allow for this turn", "allow_once", "turn"}, {"allow-session", "Allow for this session", "allow_always", "session"}, {"reject", "Deny", "reject_once", nil}}
	}
	available := p.AvailableDecisions
	command := method == "item/commandExecution/requestApproval"
	if available == nil {
		available = []any{"accept", "acceptForSession"}
		if command && len(p.ProposedExecpolicyAmendment) > 0 {
			available = append(available, codexObject{"acceptWithExecpolicyAmendment": codexObject{"execpolicy_amendment": p.ProposedExecpolicyAmendment}})
		}
		if command {
			for _, amendment := range p.ProposedNetworkPolicyAmendments {
				available = append(available, codexObject{"applyNetworkPolicyAmendment": codexObject{"network_policy_amendment": amendment}})
			}
		}
		available = append(available, "decline", "cancel")
	}
	var choices []permissionChoice
	for i, v := range available {
		switch v {
		case "accept":
			choices = append(choices, permissionChoice{"allow-once", "Allow once", "allow_once", v})
		case "acceptForSession":
			choices = append(choices, permissionChoice{"allow-session", "Allow for this session", "allow_always", v})
		case "decline":
			choices = append(choices, permissionChoice{"reject", "Deny", "reject_once", v})
		case "cancel":
			choices = append(choices, permissionChoice{"cancel-turn", "Cancel turn", "reject_once", v})
		default:
			data, ok := v.(codexObject)
			if !ok || len(data) != 1 || !command {
				continue
			}
			if obj, ok := data["acceptWithExecpolicyAmendment"].(codexObject); ok {
				var prefix []string
				raw, _ := json.Marshal(obj["execpolicy_amendment"])
				if json.Unmarshal(raw, &prefix) == nil && len(prefix) > 0 && prefix[0] != "" {
					choices = append(choices, policyChoice("Always allow commands starting with", prefix, i, v))
				}
			}
			if obj, ok := data["applyNetworkPolicyAmendment"].(codexObject); ok {
				rule, _ := obj["network_policy_amendment"].(codexObject)
				host, _ := rule["host"].(string)
				if host == "" {
					continue
				}
				switch rule["action"] {
				case "allow":
					choices = append(choices, policyChoice("Always allow network access to", host, i, v))
				case "deny":
					option := policyChoice("Always deny network access to", host, i, v)
					option.Kind = "reject_always"
					choices = append(choices, option)
				}
			}
		}
	}
	return choices
}

func (s *codexSession) elicit(ctx context.Context, params codexObject) codexObject {
	var reply codexObject
	if err := s.host.Call(ctx, "elicitation/create", params, &reply); err == nil && ctx.Err() == nil {
		switch reply["action"] {
		case "accept", "decline", "cancel":
			return reply
		}
	}
	return codexObject{"action": "cancel"}
}

func (s *codexSession) questions(ctx context.Context, p codexRequest) (any, *acpsdk.RequestError) {
	props := codexObject{}
	var required []string
	for _, q := range p.Questions {
		if q.IsSecret || q.ID == "" || props[q.ID] != nil {
			return nil, acpsdk.NewInvalidParams("unsupported secret or invalid Codex question")
		}
		field := codexObject{"type": "string", "title": q.Header, "description": q.Question}
		if choices := questionChoices(q.Options); len(choices) > 0 {
			if q.IsOther {
				delete(field, "type")
				field["anyOf"] = []codexObject{{"oneOf": choices}, {"type": "string"}}
			} else {
				field["oneOf"] = choices
			}
		}
		props[q.ID] = field
		required = append(required, q.ID)
	}
	schema := codexObject{"type": "object", "properties": props, "required": required}
	reply := s.elicit(ctx, codexObject{
		"sessionId": s.id, "mode": "form", "message": "Codex needs your input",
		"requestedSchema": schema, "toolCallId": p.ItemID,
		// JSON maps sort question IDs independently of the provider's order.
		"_meta": codexObject{"camber/field_order": required},
	})
	answers := codexObject{}
	if reply["action"] == "accept" {
		content, _ := reply["content"].(codexObject)
		for _, id := range required {
			if answer, ok := content[id].(string); ok {
				answers[id] = codexObject{"answers": []string{answer}}
			}
		}
	}
	return codexObject{"answers": answers}, nil
}
