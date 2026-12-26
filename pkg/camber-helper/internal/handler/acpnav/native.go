package acpnav

import (
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// SetNativeDiscovery lets the desktop resolve local providers in the same
// environment used to launch them. Standalone helpers only read shared config.
func (s *AssistantConfigAgentServerStore) SetNativeDiscovery(available func(string, map[string]string) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nativeAvailable = available
}

// Reuse the exact key recorded in conversation bindings, event history and
// handoffs. Only the driver changes. Never run adapter arguments on the CLI.
func (s *AssistantConfigAgentServerStore) discoverProvidersLocked(cfg *assistantConfig, raw map[string]json.RawMessage) error {
	if s.nativeAvailable == nil || raw == nil || s.path == "" {
		return nil
	}
	if cfg.AgentServers == nil {
		cfg.AgentServers = methods.ACPAgentServers{}
	}
	changed := methods.ACPAgentServers{}
	for _, provider := range []string{"claude", "codex"} {
		oldID, newID := provider+"-acp", provider+"-native"
		old, exists := cfg.AgentServers[oldID]
		next, explicit := cfg.AgentServers[newID]
		switch {
		case exists && knownAdapter(provider, old):
			migrated := methods.ACPAgentServerConfig{Type: assistantConfigAgentServerTypeNative, Command: provider, Env: old.Env, DefaultConfigOptions: old.DefaultConfigOptions, PinnedConfigOptions: old.PinnedConfigOptions}
			// Early preview builds added a second entry. Retain its updated options
			// when it was selected, but never merge distinct profiles.
			if explicit && next.Type == "native" && next.Command == provider && maps.Equal(next.Env, old.Env) {
				if cfg.DefaultAgentServer == newID {
					cfg.DefaultAgentServer = oldID
					migrated, next = next, migrated
				}
				mergePreviewPreferences(&migrated, next)
				migrated.NativePreviewAlias = true
				delete(cfg.AgentServers, newID)
			}
			cfg.AgentServers[oldID] = migrated
			changed[oldID] = migrated
		case old.NativePreviewAlias && explicit:
			// A separately configured profile owns this ID, even when its
			// executable is missing and it is filtered from the runnable map.
			old.NativePreviewAlias = false
			cfg.AgentServers[oldID] = old
			changed[oldID] = old
		case explicit || hasNativeProfile(cfg.AgentServers, provider):
			continue
		case s.nativeAvailable(provider, nil):
			if cfg.DefaultAgentServer == "" && len(cfg.AgentServers) == 0 {
				cfg.DefaultAgentServer = newID
			}
			entry := methods.ACPAgentServerConfig{Type: assistantConfigAgentServerTypeNative, Command: provider}
			cfg.AgentServers[newID] = entry
			changed[newID] = entry
		}
	}
	if len(changed) > 0 {
		if err := s.saveDiscoveredLocked(*cfg, raw, changed); err != nil {
			return err
		}
	}
	for name, agent := range cfg.AgentServers {
		if agent.Type == assistantConfigAgentServerTypeNative && !s.nativeAvailable(agent.Command, agent.Env) {
			delete(cfg.AgentServers, name)
		}
	}
	return nil
}

// Keep the selected profile on ties, but prefer explicit stars to last-used
// values. Never import permission settings from the inactive profile.
func mergePreviewPreferences(dst *methods.ACPAgentServerConfig, other methods.ACPAgentServerConfig) {
	for _, id := range []string{"model", "effort", "reasoning_effort", "fast", "fast-mode", "ultracode"} {
		value := other.DefaultConfigOptions[id]
		pinned := slices.Contains(other.PinnedConfigOptions, id)
		alreadyPinned := slices.Contains(dst.PinnedConfigOptions, id)
		if value == "" || (dst.DefaultConfigOptions[id] != "" && (!pinned || alreadyPinned)) {
			continue
		}
		if dst.DefaultConfigOptions == nil {
			dst.DefaultConfigOptions = map[string]string{}
		}
		dst.DefaultConfigOptions[id] = value
		if pinned && !alreadyPinned {
			dst.PinnedConfigOptions = append(dst.PinnedConfigOptions, id)
		}
	}
}

func hasNativeProfile(agents methods.ACPAgentServers, provider string) bool {
	for _, agent := range agents {
		if agent.Type == assistantConfigAgentServerTypeNative && agent.Command == provider {
			return true
		}
	}
	return false
}

// Preserve fields this helper version does not understand in existing entries.
func (s *AssistantConfigAgentServerStore) saveDiscoveredLocked(cfg assistantConfig, raw map[string]json.RawMessage, additions methods.ACPAgentServers) error {
	agents := map[string]json.RawMessage{}
	if data := raw["agent_servers"]; data != nil {
		if err := json.Unmarshal(data, &agents); err != nil {
			return err
		}
		if agents == nil {
			agents = map[string]json.RawMessage{}
		}
	}
	for name := range agents {
		if _, exists := cfg.AgentServers[name]; !exists && (name == "claude-native" || name == "codex-native") {
			delete(agents, name)
		}
	}
	for name, agent := range additions {
		data, err := json.Marshal(agent)
		if err != nil {
			return err
		}
		if previous := agents[name]; previous != nil {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(previous, &fields); err != nil {
				return err
			}
			for _, key := range []string{"args", "binary", "env", "native_preview_alias", "default_config_options", "pinned_config_options"} {
				delete(fields, key)
			}
			if err := json.Unmarshal(data, &fields); err != nil {
				return err
			}
			data, err = json.Marshal(fields)
			if err != nil {
				return err
			}
		}
		agents[name] = data
	}
	return s.writeAgentsLocked(cfg, raw, agents)
}

// Leave arbitrary wrappers alone. Only inherit a profile from an identifiable
// provider. In particular, never reuse adapter flags as native CLI arguments.
func knownAdapter(provider string, cfg methods.ACPAgentServerConfig) bool {
	if cfg.Type == assistantConfigAgentServerTypeNative {
		return false
	}
	if cfg.Type == assistantConfigAgentServerTypeRegistry {
		return true
	}
	command := filepath.Base(cfg.Command)
	if len(cfg.Args) == 0 && (command == provider+"-acp" ||
		provider == "claude" && (command == "claude-agent-acp" || command == "claude-code-acp")) {
		return true
	}
	if command != "npx" {
		return false
	}
	args := cfg.Args
	if len(args) > 0 && (args[0] == "-y" || args[0] == "--yes") {
		args = args[1:]
	}
	if len(args) != 1 {
		return false
	}
	ref := args[0]
	if i := strings.LastIndexByte(ref, '@'); i > 0 {
		ref = ref[:i]
	}
	switch provider {
	case "codex":
		return ref == "@agentclientprotocol/codex-acp" || ref == "@zed-industries/codex-acp"
	case "claude":
		return ref == "@agentclientprotocol/claude-agent-acp" || ref == "@zed-industries/claude-code-acp"
	}
	return false
}

// NativeProfiles includes missing CLIs. Discovery normally hides these from the
// picker, but an installer must still respect a saved profile's explicit path.
func (s *Server) NativeProfiles() (methods.ACPAgentServers, error) {
	store, ok := s.agentServerStore.(*AssistantConfigAgentServerStore)
	if !ok {
		return nil, errors.New("native profiles unavailable")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if store.nativeAvailable == nil {
		return nil, errors.New("native discovery disabled")
	}
	cfg, raw, err := store.loadLocked()
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, errors.New("assistant settings unavailable")
	}
	return cfg.AgentServers, nil
}
