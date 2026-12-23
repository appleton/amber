package control

import (
	"context"
	"encoding/json"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/methods"
	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/tliron/glsp"
)

type ownedGoalState struct{ source, status, control string }

func (d *OwnedSettings) GoalAction(ctx context.Context, p methods.ConversationGoalAction) (methods.ConversationAck, error) {
	if err := d.validateAction(&p); err != nil {
		return methods.ConversationAck{}, err
	}
	return d.withSettingTarget(ctx, p.ConversationCommand, "goalAction", p.ExpectedLeg, p.ConversationID, p, func(r *ownedReceipt, t settingTarget) (methods.ConversationAck, error) {
		goal, err := d.currentGoal(ctx, t)
		if err != nil {
			return r.ack, err
		}
		if p.Action == "clear" && goal.source == "" {
			return d.settleSetting(ctx, r, "goalAction", func() (settingsProjection, error) { return nil, nil })
		}
		native := goal.source == "codex" && goal.control == methods.ACPCodexGoalControlExtensionMethod
		if native && (p.Action == "pause" || p.Action == "clear") {
			a, ok := d.s.agent.(interface {
				CodexGoalControl(context.Context, *methods.ACPCodexGoalControlParams, *glsp.Context) (*methods.ACPCodexGoalControlOutput, error)
			})
			if !ok {
				return d.s.rejectAction(ctx, r, "UNSUPPORTED", "Goal control unavailable")
			}
			return d.settleSetting(ctx, r, "goalAction", func() (settingsProjection, error) {
				_, err := a.CodexGoalControl(ctx, &methods.ACPCodexGoalControlParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: t.view.AgentServer}, ACPCodexGoalControlRequest: methods.ACPCodexGoalControlRequest{SessionID: acpsdk.SessionId(t.view.SessionID), Action: methods.ACPCodexGoalControlAction(p.Action)}}, d.s.owned.g)
				return nil, err
			})
		}
		resumeCodex := p.Action == "resume" && goal.source == "codex" && goal.status == "paused"
		clearClaude := p.Action == "clear" && goal.source == "claude"
		if !resumeCodex && !clearClaude {
			return d.s.rejectAction(ctx, r, "UNSUPPORTED", "Goal action unavailable")
		}
		if t.view.Error != "" {
			return d.s.rejectAction(ctx, r, "BUSY", "Resolve the current prompt error before changing the goal")
		}
		text := "/goal " + p.Action
		block, _ := json.Marshal(map[string]string{"type": "text", "text": text})
		req := methods.ConversationSendBlocks{ConversationCommand: p.ConversationCommand, Dispatch: "start", Text: text, Content: []methods.ConversationContentBlock{{RawMessage: block}}}
		if active, ok := d.s.owned.live.Load(t.view.ID); ok {
			req.Dispatch = "queue"
			if t.open.State.Capabilities.Steer {
				req.Dispatch = "steer"
				turn := active.(*ownedTurn).id
				req.TurnID = &turn
			}
		}
		basic := methods.ConversationSend{ConversationCommand: p.ConversationCommand, Dispatch: req.Dispatch, TurnID: req.TurnID, Text: req.Text}
		prompt := ownedPrompt{ConversationSend: basic, rich: &req, requestID: p.CommandID, messageID: p.CommandID, caller: t.view.ID, instance: acpproxy.ControlInstance(ctx)}
		if active, ok := d.s.owned.live.Load(t.view.ID); ok {
			turn := active.(*ownedTurn)
			if turn.detached {
				return d.s.rejectAction(ctx, r, "BUSY", "Detached turn is active")
			}
			if req.Dispatch == "steer" {
				if src, ok := d.s.agent.(ownedGenerationSource); ok {
					prompt.generation, err = src.OwnedGeneration(t.view.AgentServer)
					if err != nil {
						return r.ack, err
					}
				}
				t.releaseAgent()
				return d.s.steerOwnedLocked(ctx, r, turn, prompt, false)
			}
		}
		return d.s.admitOwnedLocked(ctx, r, t.view, prompt)
	})
}

func (d *OwnedSettings) currentGoal(ctx context.Context, t settingTarget) (ownedGoalState, error) {
	var state ownedGoalState
	var cursor, head, lastGoal int64
	for {
		h, page, err := d.s.nav.OwnedHeadPage(ctx, t.view.ID, cursor, 128)
		if err != nil {
			return state, err
		}
		if cursor == 0 {
			head = h
		}
		for _, e := range page {
			if e.Seq > head {
				break
			}
			switch e.Kind {
			case "sessionBound":
				state = ownedGoalState{}
			case "userMessage":
				if t.view.AgentServer == "claude-acp" || t.view.AgentServer == "claude-native" {
					var user methods.ConversationUserMessage
					if json.Unmarshal(e.Data, &user) == nil {
						fields := strings.Fields(user.Text)
						if len(fields) > 1 && fields[0] == "/goal" {
							lastGoal = e.Seq
							state = ownedGoalState{source: "claude", status: "active"}
							if len(fields) == 2 && fields[1] == "clear" {
								state = ownedGoalState{}
							}
						}
					}
				}
			case "acp":
				if state.observe(e.Data, t.view.SessionID) {
					lastGoal = e.Seq
				}
			case "historyRebased":
				var rebase methods.ConversationHistoryRebased
				if err := json.Unmarshal(e.Data, &rebase); err != nil {
					return state, err
				}
				if rebase.StagedReplayRange == nil || lastGoal < rebase.StagedReplayRange.FirstSeq {
					state = ownedGoalState{}
				}
			}
			cursor = e.Seq
		}
		if cursor >= head || len(page) == 0 {
			return state, nil
		}
	}
}
func (g *ownedGoalState) observe(frame json.RawMessage, session string) bool {
	var n struct {
		Method string
		Params struct {
			SessionID string
			Update    struct {
				SessionUpdate string
				Meta          struct {
					Codex struct{ Goal json.RawMessage }
				} `json:"_meta"`
			}
			Message struct {
				Type  string
				Value json.RawMessage
			}
		}
	}
	if json.Unmarshal(frame, &n) != nil || n.Params.SessionID != session {
		return false
	}
	if n.Method == "session/update" && n.Params.Update.SessionUpdate == "session_info_update" {
		raw := n.Params.Update.Meta.Codex.Goal
		if string(raw) == "null" {
			*g = ownedGoalState{}
			return true
		}
		var goal struct{ Objective, Status, ControlMethod string }
		if json.Unmarshal(raw, &goal) != nil || strings.TrimSpace(goal.Objective) == "" {
			return false
		}
		switch goal.Status {
		case "active", "paused", "blocked", "usageLimited", "budgetLimited", "complete":
			*g = ownedGoalState{"codex", goal.Status, goal.ControlMethod}
			return true
		}
	}
	if n.Method == "_claude/sdkMessage" && n.Params.Message.Type == "active_goal" {
		if string(n.Params.Message.Value) == "null" {
			*g = ownedGoalState{}
			return true
		}
		var goal struct {
			Condition  string
			Iterations *int
			SetAt      *float64 `json:"set_at"`
			Tokens     *float64 `json:"tokens_at_start"`
		}
		if json.Unmarshal(n.Params.Message.Value, &goal) == nil && strings.TrimSpace(goal.Condition) != "" && goal.Iterations != nil && *goal.Iterations >= 0 && goal.SetAt != nil && *goal.SetAt >= 0 && goal.Tokens != nil && *goal.Tokens >= 0 {
			*g = ownedGoalState{"claude", "active", ""}
			return true
		}
	}
	return false
}
