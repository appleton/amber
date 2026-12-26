package control

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/methods"
	acpsdk "github.com/coder/acp-go-sdk"
)

var ownedCamelBoundary = regexp.MustCompile(`([a-z0-9])([A-Z])`)
var ownedWordBoundary = regexp.MustCompile(`[^a-z0-9]+`)
var ownedFastName = regexp.MustCompile(`(^|[\s_-])fast([\s_-]|$)`)

type ownedNamedOption struct {
	option
	Name string
}

func rememberOwnedOption(o ownedNamedOption) bool {
	name := o.ID + " " + o.Name
	if ownedFastName.MatchString(strings.ToLower(name)) {
		if o.Type == "boolean" {
			return true
		}
		entries := ownedSelectEntries(o.Options)
		off, on := false, false
		for _, e := range entries {
			if ownedOffValue(e.Value) || ownedOffValue(e.Name) {
				off = true
			} else {
				on = true
			}
		}
		if o.Type == "select" && off && on {
			return true
		}
	}
	if o.Type == "select" {
		switch o.Category {
		case "mode", "collaboration_mode":
			return false
		case "model", "thought_level":
			return true
		}
		words := " " + ownedWordBoundary.ReplaceAllString(strings.ToLower(ownedCamelBoundary.ReplaceAllString(name, "$1 $2")), " ") + " "
		if strings.Contains(words, " model ") {
			return true
		}
		if strings.Contains(words, " mode ") {
			return false
		}
		for _, w := range []string{" effort ", " thought ", " reasoning ", " thinking "} {
			if strings.Contains(words, w) {
				return true
			}
		}
	}
	return o.Category == "model_config" || o.Category == "thought_level" || o.Category == "model"
}

func ownedOffValue(s string) bool {
	switch strings.ToLower(s) {
	case "off", "disable", "disabled", "none", "false", "no":
		return true
	}
	return false
}

func (d *OwnedSessions) agentDefaults(ctx context.Context, name string) (map[string]string, error) {
	list := d.s.currentTools().AgentServers.List
	if list == nil {
		return nil, nil
	}
	servers, err := list(ctx, &methods.ACPNavListAgentServersParams{}, d.s.owned.g)
	return servers.AgentServers[servers.AgentServers.ConfigKey(name)].DefaultConfigOptions, err
}

// Resolve dependent options against the draft model before checking defaults.
func draftModelOptions(options []acpsdk.SessionConfigOption, defaults map[string]string, explicit map[string]any) []acpsdk.SessionConfigOption {
	for _, opt := range options {
		model := opt.Select
		if model == nil || model.Id != "model" || model.Options.Ungrouped == nil {
			continue
		}
		choices := *model.Options.Ungrouped
		pick, _ := explicit["model"].(string)
		for _, id := range []string{pick, defaults["model"]} {
			if id == "" {
				continue
			}
			index := slices.IndexFunc(choices, func(c acpsdk.SessionConfigSelectOption) bool { return string(c.Value) == id })
			if index < 0 {
				continue
			}
			if string(model.CurrentValue) == id {
				return options
			}
			meta := choices[index].Meta
			if raw, ok := meta["camber/modelEffort"]; ok {
				options = replaceDraftOption(options, raw, isDraftEffort)
			}
			if raw, ok := meta["camber/modelSpeed"]; ok {
				options = replaceDraftOption(options, raw, isDraftSpeed)
			}
			return options
		}
	}
	return options
}

// An explicit null removes a selector. Ignore malformed or unrelated options.
func replaceDraftOption(options []acpsdk.SessionConfigOption, raw any, matches func(acpsdk.SessionConfigOption) bool) []acpsdk.SessionConfigOption {
	var next acpsdk.SessionConfigOption
	if raw != nil {
		data, err := json.Marshal(raw)
		if err != nil || json.Unmarshal(data, &next) != nil || !matches(next) {
			return options
		}
	}
	out := slices.DeleteFunc(slices.Clone(options), matches)
	if raw != nil {
		out = append(out, next)
	}
	return out
}

func isDraftSpeed(opt acpsdk.SessionConfigOption) bool {
	s := opt.Select
	return s != nil && s.Id == "fast-mode" && s.Category != nil && *s.Category == "speed"
}

func isDraftEffort(opt acpsdk.SessionConfigOption) bool {
	s := opt.Select
	return s != nil && (s.Id == "effort" || s.Id == "reasoning_effort") && s.Category != nil && *s.Category == "thought_level"
}

func ownedDraftOptions(options []acpsdk.SessionConfigOption, defaults map[string]string, explicit map[string]any) []methods.ConversationConfigOption {
	options = draftModelOptions(options, defaults, explicit)
	target := draftPlanTarget(options)
	out := make([]methods.ConversationConfigOption, 0, len(options))
	for _, opt := range options {
		if opt.Select != nil {
			o := *opt.Select
			var choices []acpsdk.SessionConfigSelectOption
			if o.Options.Ungrouped != nil {
				choices = []acpsdk.SessionConfigSelectOption(*o.Options.Ungrouped)
			}
			if o.Options.Grouped != nil {
				for _, g := range *o.Options.Grouped {
					choices = append(choices, g.Options...)
				}
			}
			id := string(o.Id)
			valid := map[string]bool{}
			var plan, other string
			for _, v := range choices {
				val := string(v.Value)
				valid[val] = true
				if plan == "" && isPlanName(v.Name) {
					plan = val
				}
			}
			if plan == "" {
				for _, v := range choices {
					if isPlanName(string(v.Value)) {
						plan = string(v.Value)
						break
					}
				}
			}
			for _, v := range choices {
				val := string(v.Value)
				if val != plan && (other == "" || val == "default") {
					other = val
				}
			}
			selected := string(o.CurrentValue)
			if v := defaults[id]; v != "" && valid[v] {
				selected = v
			}
			if id == target && selected == plan && other != "" {
				selected = other
			}
			if v, ok := explicit[id].(string); ok && valid[v] {
				selected = v
			}
			o.CurrentValue = acpsdk.SessionConfigValueId(selected)
			opt.Select = &o
		}
		if opt.Boolean != nil {
			o := *opt.Boolean
			switch defaults[string(o.Id)] {
			case "true":
				o.CurrentValue = true
			case "false":
				o.CurrentValue = false
			}
			if v, ok := explicit[string(o.Id)].(bool); ok {
				o.CurrentValue = v
			}
			opt.Boolean = &o
		}
		out = append(out, methods.ConversationConfigOption(opt))
	}
	return out
}

func normalizedIdentity(s string) string {
	return ownedWordBoundary.ReplaceAllString(strings.ToLower(s), "")
}
func isPlanName(s string) bool { s = normalizedIdentity(s); return s == "plan" || s == "planmode" }

type ownedChoice struct {
	Name, Value string
	Options     []json.RawMessage
}

func ownedSelectEntries(raw []json.RawMessage) []ownedChoice {
	var out []ownedChoice
	for _, r := range raw {
		var e ownedChoice
		if json.Unmarshal(r, &e) == nil {
			if e.Options != nil {
				out = append(out, ownedSelectEntries(e.Options)...)
			} else {
				out = append(out, e)
			}
		}
	}
	return out
}

// prepareDraftConfig computes the desired selections from the agent's reported options.
func (d *OwnedSessions) prepareDraftConfig(target *View, resp *methods.ACPNewSessionOutput, defaults map[string]string, selections Args) error {
	draft := ownedDraftOptions(resp.ConfigOptions, defaults, selections.Config)
	modes := ownedDraftModes(resp.Modes, draft, selections.Mode)
	desired := *target
	var err error
	desired.ConfigOptions, err = json.Marshal(draft)
	if err != nil {
		return err
	}
	if len(draft) == 0 && len(target.ConfigOptions) == 0 {
		desired.ConfigOptions = nil
	}
	desired.Modes, err = json.Marshal(modes)
	if err != nil {
		return err
	}
	if modes == nil {
		desired.Modes = nil
	}
	desired.Metadata = nil
	if err = setOwnedSeedConfig(&desired); err != nil {
		return err
	}
	target.Metadata = desired.Metadata
	return nil
}

func ownedDraftModes(reported *acpsdk.SessionModeState, options []methods.ConversationConfigOption, explicit string) *acpsdk.SessionModeState {
	if reported == nil {
		return nil
	}
	modes := *reported
	for _, opt := range options {
		if s := opt.Select; s != nil && (s.Category != nil && *s.Category == "mode" || s.Id == "mode") {
			modes.CurrentModeId = acpsdk.SessionModeId(s.CurrentValue)
			return &modes
		}
	}
	var exit acpsdk.SessionModeId
	for _, m := range modes.AvailableModes {
		if string(m.Id) == explicit {
			modes.CurrentModeId = m.Id
			return &modes
		}
		if m.Id != "plan" && (exit == "" || m.Id == "default") {
			exit = m.Id
		}
	}
	if modes.CurrentModeId == "plan" && exit != "" {
		modes.CurrentModeId = exit
	}
	return &modes
}

func draftPlanTarget(options []acpsdk.SessionConfigOption) string {
	mode := ""
	for _, opt := range options {
		s := opt.Select
		if s == nil {
			continue
		}
		collaboration := s.Category != nil && *s.Category == "collaboration_mode" || s.Category == nil && (normalizedIdentity(string(s.Id)) == "collaborationmode" || normalizedIdentity(s.Name) == "collaborationmode")
		if !collaboration && s.Id != "mode" && (s.Category == nil || *s.Category != "mode") {
			continue
		}
		hasPlan := func(values []acpsdk.SessionConfigSelectOption) bool {
			for _, v := range values {
				if isPlanName(v.Name) || isPlanName(string(v.Value)) {
					return true
				}
			}
			return false
		}
		plan := s.Options.Ungrouped != nil && hasPlan(*s.Options.Ungrouped)
		if s.Options.Grouped != nil {
			for _, g := range *s.Options.Grouped {
				if hasPlan(g.Options) {
					plan = true
					break
				}
			}
		}
		if plan && collaboration {
			return string(s.Id)
		}
		if plan && mode == "" {
			mode = string(s.Id)
		}
	}
	return mode
}
