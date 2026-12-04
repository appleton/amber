package control

import (
	"context"
	"encoding/json"
	"regexp"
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
	return servers.AgentServers[name].DefaultConfigOptions, err
}

func (d *OwnedSessions) optionsWithLocalModels(ctx context.Context, name string, options []acpsdk.SessionConfigOption) ([]acpsdk.SessionConfigOption, error) {
	local := d.s.currentTools().LocalInference
	if name != "local" || local == nil {
		return options, nil
	}
	state, err := local.GetState(ctx, &methods.LocalInferenceGetStateParams{}, d.s.owned.g)
	if err != nil {
		return nil, err
	}
	return ownedLocalOptions(options, state), nil
}

func ownedDraftOptions(options []acpsdk.SessionConfigOption, defaults map[string]string, explicit map[string]any) []methods.ConversationConfigOption {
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

func ownedLocalOptions(options []acpsdk.SessionConfigOption, state methods.LocalInferenceState) []acpsdk.SessionConfigOption {
	if state.Runtime.Status == methods.LocalInferenceRuntimeExternal {
		return options
	}
	choices := acpsdk.SessionConfigSelectOptionsUngrouped{}
	available := map[string]bool{}
	fallback := ""
	for _, m := range state.Catalog {
		if !m.Downloaded || m.Disabled || available[m.ID] {
			continue
		}
		available[m.ID] = true
		choices = append(choices, acpsdk.SessionConfigSelectOption{Value: acpsdk.SessionConfigValueId(m.ID), Name: m.ID, Description: &m.ID})
		if m.Default && fallback == "" {
			fallback = m.ID
		}
	}
	if len(choices) > 0 && fallback == "" {
		fallback = string(choices[0].Value)
	}
	if available[state.Runtime.DefaultModelID] {
		fallback = state.Runtime.DefaultModelID
	}
	out := append([]acpsdk.SessionConfigOption{}, options...)
	index := len(out)
	for i, opt := range options {
		if s := opt.Select; s != nil && (s.Id == "model" || s.Category != nil && *s.Category == "model") {
			index = i
			if available[string(s.CurrentValue)] {
				fallback = string(s.CurrentValue)
			}
			break
		}
	}
	if len(choices) == 0 {
		return append(out[:index], out[min(index+1, len(out)):]...)
	}
	category := acpsdk.SessionConfigOptionCategory("model")
	model := acpsdk.SessionConfigOption{Select: &acpsdk.SessionConfigOptionSelect{Id: "model", Type: "select", Name: "Model", Category: &category, CurrentValue: acpsdk.SessionConfigValueId(fallback), Options: acpsdk.SessionConfigSelectOptions{Ungrouped: &choices}}}
	if index == len(out) {
		return append(out, model)
	}
	out[index] = model
	return out
}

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

// prepareDraftConfig computes the desired selections against the installed catalog,
// keeping the actual reported current value for the subsequent ACP setter.
func (d *OwnedSessions) prepareDraftConfig(ctx context.Context, target *View, resp *methods.ACPNewSessionOutput, defaults map[string]string, selections Args) error {
	options, err := d.optionsWithLocalModels(ctx, target.AgentServer, resp.ConfigOptions)
	if err != nil {
		return err
	}
	draft := ownedDraftOptions(options, defaults, selections.Config)
	modes := ownedDraftModes(resp.Modes, draft, selections.Mode)
	desired := *target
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
	if target.AgentServer == "local" {
		// Widen the live schema to the catalog while keeping the provider's
		// actual current value for restoreOwnedConfig's skip-unchanged check.
		for i, opt := range options {
			if opt.Select == nil || opt.Select.Id != "model" {
				continue
			}
			for _, reported := range resp.ConfigOptions {
				if reported.Select != nil && (reported.Select.Id == "model" || reported.Select.Category != nil && *reported.Select.Category == "model") {
					model := *opt.Select
					model.CurrentValue = reported.Select.CurrentValue
					options[i].Select = &model
					break
				}
			}
		}
		target.ConfigOptions, err = json.Marshal(options)
		if err != nil {
			return err
		}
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
