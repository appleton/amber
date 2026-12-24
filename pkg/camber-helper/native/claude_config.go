package native

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"
)

type claudeInit struct {
	Models        []claudeModel
	Agents        []struct{ Name string }
	Commands      []struct{ Name, Description, ArgumentHint string }
	FastModeState string `json:"fast_mode_state"`
}

type claudeModel struct {
	Value, DisplayName, Description, ResolvedModel string
	SupportedEffortLevels                          []string
	SupportsEffort                                 *bool
	SupportsFastMode, SupportsAutoMode             bool
}

type claudeConfig struct {
	models []claudeModel
	agents []string
	values map[string]string
}

func newClaudeConfig() claudeConfig {
	// Older CLI versions may omit model capabilities in initialize.
	c := claudeConfig{values: map[string]string{"model": "default", "mode": "default", "effort": "default", "fast": "off", "ultracode": "off", "agent": "default"}}
	for _, id := range []string{"default", "sonnet", "opus", "haiku"} {
		c.models = append(c.models, claudeModel{Value: id, DisplayName: strings.ToUpper(id[:1]) + id[1:], SupportedEffortLevels: []string{"low", "medium", "high", "xhigh", "max"}})
	}
	return c
}

func (c *claudeConfig) discover(info claudeInit) {
	if len(info.Models) > 0 {
		c.models = info.Models
		for i, m := range c.models {
			c.models[i].DisplayName = m.pickerName()
		}
		if !slices.ContainsFunc(c.models, func(m claudeModel) bool { return m.Value == "default" }) {
			def := c.models[0]
			def.Value, def.DisplayName = "default", "Default"
			def.Description, def.ResolvedModel = "", ""
			c.models = append([]claudeModel{def}, c.models...)
		}
	}
	if info.FastModeState == "on" || info.FastModeState == "cooldown" {
		c.values["fast"] = "on"
	}
	for _, a := range info.Agents {
		switch a.Name {
		case "", "default", "claude", "claude-code-guide", "general-purpose", "Explore", "Plan", "statusline-setup", "web-fetch":
		default:
			c.agents = append(c.agents, a.Name)
		}
	}
}

var (
	claudeShortName     = regexp.MustCompile(`(?i)^(?:Claude )?([a-z]+)( \(\d+[mk] context\))?$`)
	claudeFamilyVersion = regexp.MustCompile(`(?i)\b([a-z]+)[ -](\d{1,2})(?:[.-](\d{1,2}))?\b`)
)

// Claude returns short labels such as "Opus" even when the resolved model
// is versioned. Only expand the matching family, keeping custom labels intact.
func (m claudeModel) pickerName() string {
	name := strings.TrimSpace(m.DisplayName)
	if name == "" {
		return m.Value
	}
	short := claudeShortName.FindStringSubmatch(name)
	if short == nil || m.Value == "default" {
		return name
	}
	for _, source := range []string{m.ResolvedModel, m.Description, m.Value} {
		match := claudeFamilyVersion.FindStringSubmatch(source)
		if match == nil || !strings.EqualFold(short[1], match[1]) {
			continue
		}
		version := match[2]
		if match[3] != "" {
			version += "." + match[3]
		}
		return strings.TrimSuffix(name, short[2]) + " " + version + short[2]
	}
	return name
}

type claudeChoice struct {
	Meta        map[string]any `json:"_meta,omitempty"`
	Description string         `json:"description,omitempty"`
	Value       string         `json:"value"`
	Name        string         `json:"name"`
}
type claudeOption struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Category     string         `json:"category,omitempty"`
	Type         string         `json:"type"`
	CurrentValue string         `json:"currentValue"`
	Options      []claudeChoice `json:"options"`
}

func claudeSelect(id, name, category, current string, values ...string) claudeOption {
	o := claudeOption{ID: id, Name: name, Category: category, Type: "select", CurrentValue: current}
	for _, v := range values {
		if v == "" {
			continue
		}
		label := strings.ToUpper(v[:1]) + v[1:]
		switch v {
		case "acceptEdits":
			label = "Accept edits"
		case "bypassPermissions":
			label = "Bypass permissions"
		}
		o.Options = append(o.Options, claudeChoice{Value: v, Name: label})
	}
	return o
}

func (m claudeModel) effortOption(current string) *claudeOption {
	if m.SupportsEffort != nil && !*m.SupportsEffort {
		return nil
	}
	levels := m.SupportedEffortLevels
	if len(levels) == 0 {
		levels = []string{"low", "medium", "high"}
	}
	o := claudeSelect("effort", "Effort", "thought_level", current, append([]string{"default"}, levels...)...)
	return &o
}

func (c *claudeConfig) options() []claudeOption {
	var options []claudeOption
	add := func(id, name, category string, values ...string) {
		options = append(options, claudeSelect(id, name, category, c.values[id], values...))
	}
	add("model", "Model", "model")
	var current claudeModel
	for _, m := range c.models {
		options[0].Options = append(options[0].Options, claudeChoice{Value: m.Value, Name: m.DisplayName, Description: m.Description, Meta: map[string]any{modelEffortKey: m.effortOption("default")}})
		if m.Value == c.values["model"] {
			current = m
		}
	}
	if effort := current.effortOption(c.values["effort"]); effort != nil {
		options = append(options, *effort)
	}
	if current.SupportsFastMode {
		add("fast", "Fast mode", "", "off", "on")
	}
	if slices.Contains(current.SupportedEffortLevels, "xhigh") {
		add("ultracode", "Ultracode", "", "off", "on")
	}
	modes := []string{"default", "acceptEdits", "plan"}
	if current.SupportsAutoMode {
		modes = append(modes, "auto")
	}
	add("mode", "Mode", "mode", append(modes, "bypassPermissions")...)
	if len(c.agents) > 0 {
		add("agent", "Agent", "", append([]string{"default"}, c.agents...)...)
	}
	return options
}

func (c *claudeConfig) response(id string) claudeJSON {
	options := c.options()
	resp := claudeJSON{"sessionId": id, "configOptions": options}
	for _, o := range options {
		switch o.ID {
		case "mode":
			var modes []claudeJSON
			for _, m := range o.Options {
				modes = append(modes, claudeJSON{"id": m.Value, "name": m.Name})
			}
			resp["modes"] = claudeJSON{"currentModeId": o.CurrentValue, "availableModes": modes}
		case "model":
			var models []claudeJSON
			for _, m := range o.Options {
				model := claudeJSON{"modelId": m.Value, "name": m.Name}
				if m.Description != "" {
					model["description"] = m.Description
				}
				models = append(models, model)
			}
			resp["models"] = claudeJSON{"currentModelId": o.CurrentValue, "availableModels": models}
		}
	}
	return resp
}

func (c *claudeConfig) valid(id, value string) bool {
	for _, o := range c.options() {
		if id == o.ID {
			return slices.ContainsFunc(o.Options, func(opt claudeChoice) bool { return opt.Value == value })
		}
	}
	return false
}

func (s *claudeSession) configResponse() claudeJSON {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	return s.config.response(s.id)
}

// Claude can change mode itself, e.g. after an approved ExitPlanMode.
// Reflect its status without sending a second set_permission_mode request.
func (s *claudeSession) observeMode(mode string) error {
	if mode == "manual" {
		mode = "default"
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if s.config.values["mode"] == mode || !s.config.valid("mode", mode) {
		return nil
	}
	s.config.values["mode"] = mode
	if err := s.update(claudeJSON{"sessionUpdate": "config_option_update", "configOptions": s.config.options()}); err != nil {
		return err
	}
	return s.update(claudeJSON{
		"sessionUpdate": "current_mode_update", "currentModeId": mode,
		"_meta": claudeJSON{"claudeCode": claudeJSON{"permissionModeChanged": true}},
	})
}

func (s *claudeSession) configure(ctx context.Context, id string, raw any) (any, error) {
	s.configureMu.Lock()
	defer s.configureMu.Unlock()
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	value, _ := raw.(string)
	if on, ok := raw.(bool); ok && (id == "fast" || id == "ultracode") {
		value = "off"
		if on {
			value = "on"
		}
	}
	c := &s.config
	if !c.valid(id, value) {
		return nil, acpsdk.NewInvalidParams(fmt.Sprintf("unsupported Claude %s value %v", id, raw))
	}
	previous := c.values[id]
	if err := s.applyLocked(ctx, id, value); err != nil {
		return nil, err
	}
	if id == "mode" && previous != value && c.values[id] == value {
		// The status arrived before the control reply and already published it.
		return claudeJSON{"configOptions": c.options()}, nil
	}
	c.values[id] = value
	if id == "model" {
		for _, other := range []string{"mode", "effort", "fast", "ultracode"} {
			current := c.values[other]
			if current == "off" || current == "default" || c.valid(other, current) {
				continue
			}
			reset := "default"
			if current == "on" {
				reset = "off"
			}
			if err := s.applyLocked(ctx, other, reset); err != nil {
				if other == "mode" {
					s.stop()
				} else {
					s.retireAfterTurn()
				}
				return nil, err
			}
			c.values[other] = reset
		}
	}
	opts := c.options()
	if err := s.update(claudeJSON{"sessionUpdate": "config_option_update", "configOptions": opts}); err != nil {
		return nil, err
	}
	if id == "mode" {
		if err := s.update(claudeJSON{"sessionUpdate": "current_mode_update", "currentModeId": value}); err != nil {
			return nil, err
		}
	}
	return claudeJSON{"configOptions": opts}, nil
}

func (s *claudeSession) applyLocked(ctx context.Context, id, value string) error {
	// The stream reader may get a status notification before the control
	// response. Never block it on the lock held by the waiting caller.
	control := func(request claudeJSON, result any) error {
		s.cfgMu.Unlock()
		defer s.cfgMu.Lock()
		return s.control(ctx, request, result)
	}
	var pin any = value
	if value == "default" {
		pin = nil
	}
	settings := claudeJSON{}
	switch id {
	case "mode":
		var result struct{ Mode string }
		if err := control(claudeJSON{"subtype": "set_permission_mode", "mode": value}, &result); err != nil {
			return err
		}
		if result.Mode == "manual" {
			result.Mode = "default"
		}
		if result.Mode != "" && result.Mode != value {
			s.stop()
			return fmt.Errorf("native Claude applied mode %q instead of %q", result.Mode, value)
		}
		return nil
	case "model":
		return control(claudeJSON{"subtype": "set_model", "model": pin}, nil)
	case "effort":
		settings["effortLevel"] = pin
		if s.config.values["ultracode"] == "on" {
			settings["ultracode"] = true
		}
	case "agent":
		settings["agent"] = pin
	case "fast":
		settings["fastMode"] = value == "on"
	case "ultracode":
		settings["ultracode"] = value == "on"
	}
	return control(claudeJSON{"subtype": "apply_flag_settings", "settings": settings}, nil)
}
