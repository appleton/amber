package native

import (
	"context"
	"encoding/json"
	"fmt"
)

// Bind each rendered choice to its original provider payload. Never accept
// policy text supplied by a client or reinterpret an unknown option ID.
type permissionChoice struct {
	ID    string `json:"optionId"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	value any
}

func selectPermission(ctx context.Context, host Host, session string, tool any, choices []permissionChoice) any {
	if len(choices) == 0 || ctx.Err() != nil {
		return nil
	}
	var reply struct {
		Outcome struct{ Outcome, OptionID string }
	}
	params := map[string]any{"sessionId": session, "toolCall": tool, "options": choices}
	if err := host.Call(ctx, "session/request_permission", params, &reply); err != nil || ctx.Err() != nil || reply.Outcome.Outcome != "selected" {
		return nil
	}
	for _, c := range choices {
		if c.ID == reply.Outcome.OptionID {
			return c.value
		}
	}
	return nil
}

func policyChoice(label string, detail any, index int, value any) permissionChoice {
	data, _ := json.Marshal(detail)
	return permissionChoice{fmt.Sprintf("policy-%d", index), label + " " + string(data), "allow_always", value}
}
