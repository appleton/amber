package native

import (
	"context"
	"fmt"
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
	Value, DisplayName                 string
	SupportedEffortLevels              []string
	SupportsEffort                     *bool
	SupportsFastMode, SupportsAutoMode bool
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
		c.models = append(c.models, claudeModel{Value: id, SupportedEffortLevels: []string{"low", "medium", "high", "xhigh", "max"}})
	}
	return c
}

func (c *claudeConfig) discover(info claudeInit) {
	if len(info.Models) > 0 {
		c.models = info.Models
		if !slices.ContainsFunc(c.models, func(m claudeModel) bool { return m.Value == "default" }) {
			def := c.models[0]
			def.Value, def.DisplayName = "default", "Default"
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

type claudeChoice struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}
type claudeOption struct {
	ID           string         `json:"id"`
	Name         string         `json:"name"`
	Category     string         `json:"category,omitempty"`
	Type         string         `json:"type"`
	CurrentValue string         `json:"currentValue"`
	Options      []claudeChoice `json:"options"`
}

func (c *claudeConfig) options() []claudeOption {
	var options []claudeOption
	add := func(id, name, category string, values ...string) {
		o := claudeOption{ID: id, Name: name, Category: category, Type: "select", CurrentValue: c.values[id]}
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
			o.Options = append(o.Options, claudeChoice{v, label})
		}
		options = append(options, o)
	}
	add("model", "Model", "model")
	var current claudeModel
	for _, m := range c.models {
		name := m.DisplayName
		if name == "" {
			name = m.Value
		}
		options[0].Options = append(options[0].Options, claudeChoice{m.Value, name})
		if m.Value == c.values["model"] {
			current = m
		}
	}
	levels := current.SupportedEffortLevels
	if current.SupportsEffort == nil || *current.SupportsEffort {
		if len(levels) == 0 {
			levels = []string{"low", "medium", "high"}
		}
		add("effort", "Effort", "thought_level", append([]string{"default"}, levels...)...)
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
				models = append(models, claudeJSON{"modelId": m.Value, "name": m.Name})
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

func (s *claudeSession) configure(ctx context.Context, id string, raw any) (any, error) {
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
	if err := s.apply(ctx, id, value); err != nil {
		return nil, err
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
			if err := s.apply(ctx, other, reset); err != nil {
				s.stop()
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

func (s *claudeSession) apply(ctx context.Context, id, value string) error {
	var pin any = value
	if value == "default" {
		pin = nil
	}
	settings := claudeJSON{}
	switch id {
	case "mode":
		var result struct{ Mode string }
		if err := s.control(ctx, claudeJSON{"subtype": "set_permission_mode", "mode": value}, &result); err != nil {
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
		return s.control(ctx, claudeJSON{"subtype": "set_model", "model": pin}, nil)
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
	return s.control(ctx, claudeJSON{"subtype": "apply_flag_settings", "settings": settings}, nil)
}
