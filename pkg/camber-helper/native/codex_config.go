package native

import (
	"context"
	"errors"
	"regexp"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"
)

type codexModel struct {
	ID, Model, DisplayName, Description, DefaultReasoningEffort string
	IsDefault, Hidden                                           bool
	SupportedReasoningEfforts                                   []struct{ ReasoningEffort, Description string }
	AdditionalSpeedTiers                                        []string
	ServiceTiers                                                []struct{ ID string }
}

type codexThread struct {
	Thread                                                 struct{ ID, Name string }
	Model, ReasoningEffort, ServiceTier, ApprovalsReviewer string
	Sandbox                                                struct{ Type string }
	CollaborationMode                                      struct{ Mode string }
	ActivePermissionProfile                                struct{ ID string }
}

type codexConfig struct {
	models                                          []codexModel
	model, effort, speed, mode, collaboration       string
	modeChanged, speedChanged, collaborationChanged bool
}

func (c *codexConfig) loadModels(ctx context.Context, r *codexRPC) error {
	params := codexObject{}
	for {
		var page struct {
			Data       []codexModel
			NextCursor string
		}
		if err := r.call(ctx, "model/list", params, &page); err != nil {
			return err
		}
		for _, m := range page.Data {
			if m.ID == "" {
				m.ID = m.Model
			}
			if m.Model == "" {
				m.Model = m.ID
			}
			if m.DisplayName == "" {
				m.DisplayName = m.ID
			}
			if !m.Hidden && m.ID != "" {
				c.models = append(c.models, m)
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		if params["cursor"] == page.NextCursor {
			return errors.New("native Codex model/list repeated its cursor")
		}
		params["cursor"] = page.NextCursor
	}
}

func (c *codexConfig) readProfile(ctx context.Context, r *codexRPC, params codexObject) error {
	var profile struct {
		Config struct {
			Model       string
			Effort      string `json:"model_reasoning_effort"`
			Tier        string `json:"service_tier"`
			Sandbox     string `json:"sandbox_mode"`
			Reviewer    string `json:"approvals_reviewer"`
			Permissions string `json:"default_permissions"`
		}
	}
	if err := r.call(ctx, "config/read", params, &profile); err != nil {
		return err
	}
	v := profile.Config
	t := codexThread{Model: v.Model, ReasoningEffort: v.Effort, ServiceTier: v.Tier, ApprovalsReviewer: v.Reviewer}
	t.Sandbox.Type = v.Sandbox
	t.ActivePermissionProfile.ID = v.Permissions
	c.restore(t)
	return nil
}

func (c *codexConfig) restore(t codexThread) {
	c.model, c.effort, c.speed = t.Model, t.ReasoningEffort, t.ServiceTier
	c.collaboration = t.CollaborationMode.Mode
	if c.collaboration == "" {
		c.collaboration = "default"
	}
	if c.speed == "priority" || c.speed == "fast" {
		c.speed = "on"
	}
	c.mode = "read-only"
	switch t.Sandbox.Type {
	case "dangerFullAccess", "danger-full-access":
		c.mode = "agent-full-access"
	case "workspaceWrite", "workspace-write":
		c.mode = "workspace-write"
		if t.ApprovalsReviewer == "auto_review" || t.ApprovalsReviewer == "guardian_subagent" {
			c.mode = "agent"
		}
	}
	if id := t.ActivePermissionProfile.ID; id != "" && !strings.HasPrefix(id, ":") {
		c.mode = "permission-profile:" + id
	}
	if c.model == "" && len(c.models) > 0 {
		c.model = c.models[0].ID
		for _, m := range c.models {
			if m.IsDefault {
				c.model = m.ID
				break
			}
		}
	}
	for _, m := range c.models {
		if m.ID == c.model || m.Model == c.model {
			c.model = m.ID
			return
		}
	}
	// Custom providers can use a configured model absent from model/list.
	if c.model != "" {
		c.models = append(c.models, codexModel{ID: c.model, Model: c.model, DisplayName: c.model})
	}
}

func (c codexConfig) selected() codexModel {
	for _, m := range c.models {
		if m.ID == c.model {
			return m
		}
	}
	return codexModel{}
}

func (m codexModel) efforts() []codexObject {
	var opts []codexObject
	for _, e := range m.SupportedReasoningEfforts {
		opts = append(opts, codexObject{"value": e.ReasoningEffort, "name": e.ReasoningEffort, "description": e.Description})
	}
	return opts
}

func (m codexModel) speeds() []codexObject {
	tiers := map[string]bool{}
	for _, v := range m.AdditionalSpeedTiers {
		tiers[v] = true
	}
	for _, v := range m.ServiceTiers {
		tiers[v.ID] = true
	}
	opts := []codexObject{codexChoice("off", "Standard")}
	if tiers["priority"] || tiers["fast"] {
		opts = append(opts, codexChoice("on", "Fast"))
	}
	if tiers["ultrafast"] {
		opts = append(opts, codexChoice("ultrafast", "Ultrafast"))
	}
	return opts
}

func codexChoice(value, name string) codexObject { return codexObject{"value": value, "name": name} }
func codexContains(opts []codexObject, value string) bool {
	for _, o := range opts {
		if o["value"] == value {
			return true
		}
	}
	return false
}

func (m codexModel) defaultEffort(choices []codexObject) string {
	if codexContains(choices, m.DefaultReasoningEffort) {
		return m.DefaultReasoningEffort
	}
	return choices[0]["value"].(string)
}

func (c *codexConfig) normalize() {
	m := c.selected()
	if efforts := m.efforts(); len(efforts) > 0 && !codexContains(efforts, c.effort) {
		c.effort = m.defaultEffort(efforts)
	}
	if !codexContains(m.speeds(), c.speed) {
		c.speed = "off"
	}
}

// Codex mixes "GPT-6.3-Astra" and "GPT-6.1 Terra" in the same catalog.
// Change only the separator between the version and the family in picker labels.
var codexModelFamily = regexp.MustCompile(`^(GPT-[0-9]+(?:\.[0-9]+)*)-([A-Za-z])`)

// Drafts can select a different model before a session exists. Advertise the
// selectors for each model, with null meaning no corresponding control.
const modelEffortKey = "camber/modelEffort"
const modelSpeedKey = "camber/modelSpeed"

func codexSpeedOption(m codexModel, current string) codexObject {
	choices := m.speeds()
	if len(choices) <= 1 {
		return nil
	}
	if !codexContains(choices, current) {
		current = "off"
	}
	return codexObject{"type": "select", "id": "fast-mode", "category": "speed", "name": "Speed", "currentValue": current, "options": choices}
}

func codexEffortOption(m codexModel, current string) codexObject {
	choices := m.efforts()
	if len(choices) == 0 {
		return nil
	}
	if !codexContains(choices, current) {
		current = m.defaultEffort(choices)
	}
	return codexObject{"type": "select", "id": "reasoning_effort", "category": "thought_level", "name": "Reasoning effort", "currentValue": current, "options": choices}
}

func (c codexConfig) snapshot() codexObject {
	var options, models, modes, modeOptions []codexObject
	add := func(id, name, category, current string, choices []codexObject) {
		if len(choices) > 0 {
			options = append(options, codexObject{"type": "select", "id": id, "name": name, "category": category, "currentValue": current, "options": choices})
		}
	}
	for _, m := range c.models {
		name := codexModelFamily.ReplaceAllString(m.DisplayName, "$1 $2")
		choice := codexChoice(m.ID, name)
		choice["_meta"] = codexObject{modelEffortKey: codexEffortOption(m, ""), modelSpeedKey: codexSpeedOption(m, c.speed)}
		if m.Description != "" {
			choice["description"] = m.Description
		}
		models = append(models, choice)
	}
	add("model", "Model", "model", c.model, models)
	if effort := codexEffortOption(c.selected(), c.effort); effort != nil {
		options = append(options, effort)
	}
	if speed := codexSpeedOption(c.selected(), c.speed); speed != nil {
		options = append(options, speed)
	}
	add("collaboration_mode", "Collaboration mode", "collaboration_mode", c.collaboration, []codexObject{codexChoice("default", "Default"), codexChoice("plan", "Plan")})
	mode := func(id, name, description string) {
		entry := codexObject{"id": id, "name": name}
		choice := codexChoice(id, name)
		if description != "" {
			entry["description"] = description
			choice["description"] = description
		}
		modes = append(modes, entry)
		modeOptions = append(modeOptions, choice)
	}
	mode("read-only", "Read-only", "Requires approval to edit files and access the internet.")
	mode("workspace-write", "Workspace access", "Edit workspace files; ask before writing outside the workspace or accessing the network.")
	mode("agent", "Auto review", "Only ask for actions detected as potentially unsafe")
	mode("agent-full-access", "Full access", "Unrestricted access to the internet and any file on your computer")
	if strings.HasPrefix(c.mode, "permission-profile:") {
		mode(c.mode, strings.TrimPrefix(c.mode, "permission-profile:"), "")
	}
	add("mode", "Mode", "mode", c.mode, modeOptions)
	return codexObject{"configOptions": options, "modes": codexObject{"currentModeId": c.mode, "availableModes": modes}}
}

func (c *codexConfig) set(key string, value any) error {
	v, _ := value.(string)
	if key == "fast-mode" {
		if v == "fast" {
			v = "on"
		}
		if b, ok := value.(bool); ok {
			v = "off"
			if b {
				v = "on"
			}
		}
	}
	if key == "mode" && v == "full-access" {
		v = "agent-full-access"
	}
	valid := false
	for _, o := range c.snapshot()["configOptions"].([]codexObject) {
		if o["id"] == key {
			valid = codexContains(o["options"].([]codexObject), v)
		}
	}
	if !valid {
		return acpsdk.NewInvalidParams("unsupported Codex setting or value: " + key)
	}
	switch key {
	case "mode":
		if c.mode != v {
			c.mode, c.modeChanged = v, true
		}
	case "model":
		if c.model != v {
			c.model = v
			if len(c.selected().efforts()) == 0 {
				c.effort = ""
			}
			prev := c.speed
			c.normalize()
			c.speedChanged = c.speedChanged || prev != c.speed
		}
	case "reasoning_effort":
		c.effort = v
	case "fast-mode":
		c.speed, c.speedChanged = v, true
	case "collaboration_mode":
		c.collaboration, c.collaborationChanged = v, true
	}
	return nil
}

func (s *codexSession) configure(key string, value any) (any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// turn/steer continues the original sandbox. Publishing a new mode
	// before that turn finishes would mislead both the UI and caller checks.
	if key == "mode" && s.active != nil {
		return nil, acpsdk.NewInvalidRequest("Wait for this Codex turn to finish before changing permissions.")
	}
	if err := s.config.set(key, value); err != nil {
		return nil, err
	}
	snapshot := s.config.snapshot()
	if err := s.notify(codexObject{"sessionUpdate": "config_option_update", "configOptions": snapshot["configOptions"]}); err != nil {
		return nil, err
	}
	if key == "mode" {
		if err := s.notify(codexObject{"sessionUpdate": "current_mode_update", "currentModeId": s.config.mode}); err != nil {
			return nil, err
		}
	}
	return snapshot, nil
}

// Only explicit mode changes replace Codex's resolved permission profile.
func (c codexConfig) apply(p codexObject) {
	if c.model != "" {
		p["model"] = c.selected().Model
	}
	if c.effort != "" {
		p["effort"] = c.effort
	}
	if c.speedChanged {
		p["serviceTier"] = nil
		if c.speed == "on" {
			p["serviceTier"] = "fast"
		} else if c.speed != "off" {
			p["serviceTier"] = c.speed
		}
	}
	if c.collaborationChanged {
		p["collaborationMode"] = codexObject{"mode": c.collaboration, "settings": codexObject{"model": p["model"], "reasoning_effort": p["effort"], "developer_instructions": nil}}
	}
	if !c.modeChanged {
		return
	}
	p["approvalPolicy"] = "on-request"
	p["approvalsReviewer"] = "user"
	switch c.mode {
	case "read-only":
		p["sandboxPolicy"] = codexObject{"type": "readOnly", "networkAccess": false}
	case "agent", "workspace-write":
		if c.mode == "agent" {
			p["approvalsReviewer"] = "auto_review"
		}
		p["sandboxPolicy"] = codexObject{"type": "workspaceWrite", "writableRoots": []string{}, "networkAccess": false, "excludeTmpdirEnvVar": false, "excludeSlashTmp": false}
	case "agent-full-access":
		p["approvalPolicy"] = "never"
		p["sandboxPolicy"] = codexObject{"type": "dangerFullAccess"}
	}
}
