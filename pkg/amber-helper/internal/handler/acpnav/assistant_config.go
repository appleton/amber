package acpnav

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpregistry"
	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/appleton/amber/pkg/common/userconfig"
)

const assistantConfigFilename = "assistant.json"
const previousAssistantConfigSchemaURL = "https://raw.githubusercontent.com/appleton/amber/main/schemas/assistant/v1.json"
const assistantConfigSchemaURL = "https://raw.githubusercontent.com/appleton/amber/main/schemas/assistant/v2.json"
const assistantRegistryInstallsFilename = "assistant-registry-installs.json"
const assistantConfigAgentServerTypeRegistry = "registry"
const assistantConfigAgentServerTypeCustom = "custom"
const assistantConfigAgentServerTypeNative = "native"

// retiredLocalAgentServerName and Type identify the removed built-in local
// inference agent. Stale configs may still carry it; it is dropped on read.
const retiredLocalAgentServerName = "local"
const retiredLocalAgentServerType = "local"

type AgentServerStore interface {
	ListAgentServers(context.Context) (methods.ACPAgentServers, error)
	GetDefaultAgentServer(ctx context.Context) (string, error)
	GetDefaultAgentServerPinned(ctx context.Context) (bool, error)
	SetAgentServers(ctx context.Context, agentServers methods.ACPAgentServers, defaultAgentServer *string, defaultAgentServerPinned *bool) error
	SeedAgentServersIfNeeded(ctx context.Context, agentServers methods.ACPAgentServers) error
}

type AssistantConfigAgentServerStore struct {
	path            string
	mu              sync.Mutex
	previousPath    string
	nativeAvailable func(string, map[string]string) bool
}

type AssistantRegistryAgentServerResolver func(context.Context, string) (methods.ACPAgentServerConfig, error)

type assistantConfig struct {
	AgentServers             methods.ACPAgentServers `json:"agent_servers,omitempty"`
	DefaultAgentServer       string                  `json:"default_agent_server,omitempty"`
	DefaultAgentServerPinned bool                    `json:"default_agent_server_pinned,omitempty"`
}

type assistantConfigParseError struct {
	path string
	err  error
}

func (e *assistantConfigParseError) Error() string {
	return fmt.Sprintf("assistant config: parsing %s: %v", e.path, e.err)
}

func (e *assistantConfigParseError) Unwrap() error {
	return e.err
}

func IsAssistantConfigParseError(err error) bool {
	var parseError *assistantConfigParseError
	return stderrors.As(err, &parseError)
}

type assistantRegistryInstallState struct {
	AgentServers methods.ACPAgentServers `json:"agent_servers,omitempty"`
}

func AssistantConfigPath() string {
	if path := identity.Getenv("AMBER_ASSISTANT_CONFIG_PATH"); path != "" {
		return path
	}
	return userconfig.AmberConfigFile(assistantConfigFilename)
}

func NewAssistantConfigAgentServerStore(path string) *AssistantConfigAgentServerStore {
	return &AssistantConfigAgentServerStore{path: path}
}

func (s *AssistantConfigAgentServerStore) ListAgentServers(context.Context) (methods.ACPAgentServers, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, raw, err := s.loadLocked()
	if err != nil {
		return nil, err
	}
	if err := s.discoverProvidersLocked(&cfg, raw); err != nil {
		return nil, err
	}
	if cfg.AgentServers == nil {
		return methods.ACPAgentServers{}, nil
	}
	installs, err := loadAssistantRegistryInstallState(assistantRegistryInstallsPath(s.path))
	if err != nil {
		return nil, err
	}
	return resolveAssistantConfigAgentServers(cfg.AgentServers, installs.AgentServers), nil
}

func (s *AssistantConfigAgentServerStore) GetDefaultAgentServer(_ context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, _, err := s.loadLocked()
	if err != nil {
		return "", err
	}
	return normalizeAgentServerName(cfg.DefaultAgentServer), nil
}

func (s *AssistantConfigAgentServerStore) GetDefaultAgentServerPinned(_ context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, _, err := s.loadLocked()
	if err != nil {
		return false, err
	}
	return cfg.DefaultAgentServerPinned, nil
}

func (s *AssistantConfigAgentServerStore) SetAgentServers(_ context.Context, agentServers methods.ACPAgentServers, defaultAgentServer *string, defaultAgentServerPinned *bool) error {
	normalized, err := normalizeAssistantConfigAgentServers(agentServers)
	if err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, raw, err := s.loadLocked()
	if err != nil {
		return err
	}
	// Agent mutations round-trip the runnable map. Keep preferences from the legacy
	// Poolside placeholder while the agent is unavailable.
	for name, previous := range cfg.AgentServers {
		name = normalizeAgentServerName(name)
		// A missing CLI can disappear from the runnable map between reads.
		// Do not lose its profile when saving changes to another agent.
		if _, kept := normalized[name]; !kept && previous.Type == assistantConfigAgentServerTypeNative && s.nativeAvailable != nil {
			// ListAgentServers presents an unpinned temporary fallback when
			// a CLI disappears. Last-used writes must respect the stored pin.
			if cfg.DefaultAgentServerPinned && defaultAgentServerPinned == nil && name == cfg.DefaultAgentServer {
				defaultAgentServer = nil
			}
			normalized[name] = previous
			continue
		}
		isImplicitPoolside := name == defaultAgentServerName && implicitPoolsideConfig(previous)
		if !isImplicitPoolside {
			continue
		}
		if next, ok := normalized[name]; ok {
			if name == defaultAgentServerName && !implicitPoolsideConfig(next) {
				if next.DefaultConfigOptions == nil {
					next.DefaultConfigOptions = previous.DefaultConfigOptions
				}
				if next.PinnedConfigOptions == nil {
					next.PinnedConfigOptions = previous.PinnedConfigOptions
				}
				normalized[name] = next
			}
		} else {
			normalized[name] = previous
		}
	}
	cfg.AgentServers = normalized
	if defaultAgentServer != nil {
		cfg.DefaultAgentServer = normalizeAgentServerName(*defaultAgentServer)
	}
	if defaultAgentServerPinned != nil {
		cfg.DefaultAgentServerPinned = *defaultAgentServerPinned
	}
	return s.saveLocked(cfg, raw)
}

func (s *AssistantConfigAgentServerStore) SeedAgentServersIfNeeded(_ context.Context, agentServers methods.ACPAgentServers) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, raw, err := s.loadLocked()
	if err != nil {
		return err
	}
	if len(cfg.AgentServers) > 0 {
		return nil
	}
	normalized, err := normalizeAssistantConfigAgentServers(agentServers)
	if err != nil {
		return err
	}
	cfg.AgentServers = normalized
	return s.saveLocked(cfg, raw)
}

func (s *AssistantConfigAgentServerStore) MigrateFromDB(ctx context.Context, dbStore *Store) error {
	if dbStore == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, raw, err := s.loadLocked()
	if err != nil {
		return err
	}

	agentServers, err := dbStore.ListAgentServers(ctx)
	if err != nil {
		return err
	}
	if len(agentServers) == 0 {
		return nil
	}

	merged := normalizeMigratedAgentServers(agentServers)
	for name, entry := range cfg.AgentServers {
		merged[name] = cloneAgentServerConfig(entry)
	}
	cfg.AgentServers = merged
	defaultAgentServer, err := dbStore.GetDefaultAgentServer(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(cfg.DefaultAgentServer) == "" {
		cfg.DefaultAgentServer = defaultAgentServer
	}
	if err := s.saveLocked(cfg, raw); err != nil {
		return err
	}

	emptyDefaultAgentServer := ""
	return dbStore.SetAgentServers(ctx, methods.ACPAgentServers{}, &emptyDefaultAgentServer, nil)
}

func (s *AssistantConfigAgentServerStore) RepairInstalledRegistryAgentServers(ctx context.Context, resolve AssistantRegistryAgentServerResolver) error {
	if resolve == nil {
		return nil
	}

	candidates, err := s.installedRegistryAgentServerRepairCandidates()
	if err != nil {
		return err
	}

	repairs := methods.ACPAgentServers{}
	for _, name := range candidates {
		resolved, err := resolve(ctx, name)
		if err != nil {
			continue
		}
		if !installedAssistantRegistryConfigAvailable(name, resolved) {
			continue
		}
		repairs[name] = cloneAgentServerConfig(resolved)
	}
	if len(repairs) == 0 {
		return nil
	}
	return s.recordInstalledRegistryAgentServerRepairs(repairs)
}

func (s *AssistantConfigAgentServerStore) installedRegistryAgentServerRepairCandidates() ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, _, err := s.loadLocked()
	if err != nil {
		return nil, err
	}

	installsPath := assistantRegistryInstallsPath(s.path)
	state, err := loadAssistantRegistryInstallState(installsPath)
	if err != nil {
		return nil, err
	}

	candidates := []string{}
	for name, configured := range cfg.AgentServers {
		name = normalizeAgentServerName(name)
		if configured.Type != assistantConfigAgentServerTypeRegistry {
			continue
		}
		if installed, ok := state.AgentServers[name]; ok && installedAssistantRegistryConfigAvailable(name, installed) {
			continue
		}
		candidates = append(candidates, name)
	}
	return candidates, nil
}

func (s *AssistantConfigAgentServerStore) recordInstalledRegistryAgentServerRepairs(repairs methods.ACPAgentServers) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg, _, err := s.loadLocked()
	if err != nil {
		return err
	}
	installsPath := assistantRegistryInstallsPath(s.path)
	state, err := loadAssistantRegistryInstallState(installsPath)
	if err != nil {
		return err
	}

	changed := false
	for name, resolved := range repairs {
		configured, ok := cfg.AgentServers[name]
		if !ok || configured.Type != assistantConfigAgentServerTypeRegistry {
			continue
		}
		if installed, ok := state.AgentServers[name]; ok && installedAssistantRegistryConfigAvailable(name, installed) {
			continue
		}
		resolved.Type = assistantConfigAgentServerTypeRegistry
		resolved.DefaultConfigOptions = cloneStringMap(configured.DefaultConfigOptions)
		resolved.PinnedConfigOptions = cloneStringSlice(configured.PinnedConfigOptions)
		state.AgentServers[name] = resolved
		changed = true
	}

	if !changed {
		return nil
	}
	return saveAssistantRegistryInstallState(installsPath, state)
}

func (s *AssistantConfigAgentServerStore) RecordInstalledRegistryAgentServer(_ context.Context, name string, cfg methods.ACPAgentServerConfig) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	name = normalizeAgentServerName(name)
	cfg = cloneAgentServerConfig(cfg)
	cfg.Type = assistantConfigAgentServerTypeRegistry

	path := assistantRegistryInstallsPath(s.path)
	state, err := loadAssistantRegistryInstallState(path)
	if err != nil {
		return err
	}
	state.AgentServers[name] = cfg
	return saveAssistantRegistryInstallState(path, state)
}

func (s *AssistantConfigAgentServerStore) loadLocked() (assistantConfig, map[string]json.RawMessage, error) {
	if s.path == "" {
		return assistantConfig{}, map[string]json.RawMessage{}, nil
	}
	if err := s.importPreviousLocked(); err != nil {
		return assistantConfig{}, nil, err
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if stderrors.Is(err, os.ErrNotExist) {
			return assistantConfig{}, map[string]json.RawMessage{}, nil
		}
		return assistantConfig{}, nil, fmt.Errorf("assistant config: reading %s: %w", s.path, err)
	}

	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return assistantConfig{}, nil, &assistantConfigParseError{path: s.path, err: err}
	}
	var cfg assistantConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return assistantConfig{}, nil, &assistantConfigParseError{path: s.path, err: err}
	}
	if cfg.AgentServers == nil {
		cfg.AgentServers = methods.ACPAgentServers{}
	}
	dropRetiredLocalAgentServer(&cfg)
	return cfg, raw, nil
}

// dropRetiredLocalAgentServer removes the stale built-in "local" agent from a
// loaded config. The old helper supplied that agent itself, so a config may
// name it as the (possibly pinned) default without any entry for it; such a
// default is cleared together with its pin so it falls back to Poolside.
func dropRetiredLocalAgentServer(cfg *assistantConfig) {
	localConfigured := false
	for name, entry := range cfg.AgentServers {
		normalized := normalizeAgentServerName(name)
		if isRetiredLocalAgentServer(normalized, entry) {
			delete(cfg.AgentServers, name)
		} else if normalized == retiredLocalAgentServerName {
			localConfigured = true
		}
	}
	if !localConfigured && normalizeAgentServerName(cfg.DefaultAgentServer) == retiredLocalAgentServerName {
		cfg.DefaultAgentServer = ""
		cfg.DefaultAgentServerPinned = false
	}
}

// isRetiredLocalAgentServer reports whether an entry is the stale built-in
// "local" agent: named "local", typed "local" or untyped, and without an
// explicit command or binary of its own.
func isRetiredLocalAgentServer(name string, cfg methods.ACPAgentServerConfig) bool {
	entryType := strings.TrimSpace(cfg.Type)
	command := strings.TrimSpace(cfg.Command)
	return name == retiredLocalAgentServerName &&
		(entryType == retiredLocalAgentServerType || entryType == "") &&
		(command == "" || command == "{{SELF}}" || command == "{{$SELF}}") &&
		len(cfg.Binary) == 0
}

func (s *AssistantConfigAgentServerStore) saveLocked(cfg assistantConfig, raw map[string]json.RawMessage) error {
	if s.path == "" {
		return nil
	}
	if raw == nil {
		raw = map[string]json.RawMessage{}
	}
	return s.writeAgentsLocked(cfg, raw, compactAssistantConfigAgentServers(cfg.AgentServers))
}

func (s *AssistantConfigAgentServerStore) writeAgentsLocked(cfg assistantConfig, raw map[string]json.RawMessage, agents any) error {
	delete(raw, "native_providers_seen") // Obsolete manual disable state.
	if _, ok := raw["$schema"]; !ok {
		schema := assistantConfigSchemaURL
		if identity.Getenv("AMBER_NATIVE_PROVIDERS") == "0" {
			schema = previousAssistantConfigSchemaURL
		}
		schemaJSON, err := json.Marshal(schema)
		if err != nil {
			return fmt.Errorf("assistant config: encoding $schema: %w", err)
		}
		raw["$schema"] = schemaJSON
	}

	agentServersJSON, err := json.Marshal(agents)
	if err != nil {
		return fmt.Errorf("assistant config: encoding agent_servers: %w", err)
	}
	raw["agent_servers"] = agentServersJSON

	defaultAgentServer := strings.TrimSpace(cfg.DefaultAgentServer)
	if defaultAgentServer == "" {
		delete(raw, "default_agent_server")
	} else {
		defaultAgentServer = normalizeAgentServerName(defaultAgentServer)
		defaultJSON, err := json.Marshal(defaultAgentServer)
		if err != nil {
			return fmt.Errorf("assistant config: encoding default_agent_server: %w", err)
		}
		raw["default_agent_server"] = defaultJSON
	}

	if cfg.DefaultAgentServerPinned {
		raw["default_agent_server_pinned"] = json.RawMessage("true")
	} else {
		delete(raw, "default_agent_server_pinned")
	}

	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return fmt.Errorf("assistant config: encoding %s: %w", s.path, err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("assistant config: creating directory: %w", err)
	}
	if err := s.writeConfigLocked(data); err != nil {
		return fmt.Errorf("assistant config: writing %s: %w", s.path, err)
	}
	return nil
}

// Tighten legacy files before writing credentials. Open the configured path
// directly so an operator-managed symlink keeps pointing to the same file.
func writePrivateConfig(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0600)
	if err != nil {
		return err
	}
	err = f.Chmod(0600)
	if err == nil {
		err = f.Truncate(0)
	}
	if err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	return stderrors.Join(err, f.Close())
}

func assistantRegistryInstallsPath(configPath string) string {
	if configPath == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(configPath), assistantRegistryInstallsFilename)
}

func loadAssistantRegistryInstallState(path string) (assistantRegistryInstallState, error) {
	if path == "" {
		return assistantRegistryInstallState{AgentServers: methods.ACPAgentServers{}}, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if stderrors.Is(err, os.ErrNotExist) {
			return assistantRegistryInstallState{AgentServers: methods.ACPAgentServers{}}, nil
		}
		return assistantRegistryInstallState{}, fmt.Errorf("assistant config: reading registry installs %s: %w", path, err)
	}
	var state assistantRegistryInstallState
	if err := json.Unmarshal(data, &state); err != nil {
		return assistantRegistryInstallState{}, fmt.Errorf("assistant config: parsing registry installs %s: %w", path, err)
	}
	if state.AgentServers == nil {
		state.AgentServers = methods.ACPAgentServers{}
	}
	return state, nil
}

func saveAssistantRegistryInstallState(path string, state assistantRegistryInstallState) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return fmt.Errorf("assistant config: encoding registry installs %s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("assistant config: creating registry installs directory: %w", err)
	}
	if err := writePrivateConfig(path, data); err != nil {
		return fmt.Errorf("assistant config: writing registry installs %s: %w", path, err)
	}
	return nil
}

func cloneAgentServerConfig(cfg methods.ACPAgentServerConfig) methods.ACPAgentServerConfig {
	cloned := cfg
	if cfg.Args != nil {
		cloned.Args = append([]string{}, cfg.Args...)
	}
	if cfg.Env != nil {
		cloned.Env = cloneStringMap(cfg.Env)
	}
	if cfg.Binary != nil {
		cloned.Binary = make(map[string]methods.ACPAgentServerBinaryDistribution, len(cfg.Binary))
		for target, binary := range cfg.Binary {
			if binary.Args != nil {
				binary.Args = append([]string{}, binary.Args...)
			}
			if binary.Env != nil {
				binary.Env = cloneStringMap(binary.Env)
			}
			cloned.Binary[target] = binary
		}
	}
	if cfg.DefaultConfigOptions != nil {
		cloned.DefaultConfigOptions = cloneStringMap(cfg.DefaultConfigOptions)
	}
	if cfg.PinnedConfigOptions != nil {
		cloned.PinnedConfigOptions = cloneStringSlice(cfg.PinnedConfigOptions)
	}
	return cloned
}

func normalizeAssistantConfigAgentServers(agentServers methods.ACPAgentServers) (methods.ACPAgentServers, error) {
	normalized := methods.ACPAgentServers{}
	for name, cfg := range agentServers {
		name = normalizeAgentServerName(name)
		cfg.Type = strings.TrimSpace(cfg.Type)
		cfg.Command = strings.TrimSpace(cfg.Command)
		if cfg.Type == assistantConfigAgentServerTypeNative {
			if (cfg.Command != "claude" && cfg.Command != "codex") || len(cfg.Args) != 0 || len(cfg.Binary) != 0 {
				return nil, fmt.Errorf("invalid native provider configuration for %q", name)
			}
			normalized[name] = cfg
			continue
		}
		if cfg.Type == assistantConfigAgentServerTypeRegistry {
			normalized[name] = cfg
			continue
		}
		if isRetiredLocalAgentServer(name, cfg) {
			continue
		}
		cfg.Type = assistantConfigAgentServerTypeCustom
		if cfg.Command == "" && len(cfg.Binary) == 0 && name != defaultAgentServerName {
			return nil, fmt.Errorf("agent server %q command is required", name)
		}
		normalized[name] = cfg
	}
	return normalized, nil
}

func normalizeMigratedAgentServers(agentServers methods.ACPAgentServers) methods.ACPAgentServers {
	normalized := methods.ACPAgentServers{}
	for name, cfg := range agentServers {
		name = normalizeAgentServerName(name)
		if cfg.Type == assistantConfigAgentServerTypeRegistry || len(cfg.Binary) > 0 {
			cfg = methods.ACPAgentServerConfig{
				Type:                 assistantConfigAgentServerTypeRegistry,
				DefaultConfigOptions: cfg.DefaultConfigOptions,
				PinnedConfigOptions:  cfg.PinnedConfigOptions,
			}
		} else if cfg.Type != assistantConfigAgentServerTypeNative {
			cfg.Type = assistantConfigAgentServerTypeCustom
		}
		normalized[name] = cfg
	}
	return normalized
}

func compactAssistantConfigAgentServers(agentServers methods.ACPAgentServers) methods.ACPAgentServers {
	compacted := methods.ACPAgentServers{}
	for name, cfg := range agentServers {
		cfg = cloneAgentServerConfig(cfg)
		name = normalizeAgentServerName(name)
		if cfg.Type == assistantConfigAgentServerTypeRegistry || len(cfg.Binary) > 0 {
			compacted[name] = methods.ACPAgentServerConfig{
				Type:                 assistantConfigAgentServerTypeRegistry,
				DefaultConfigOptions: cfg.DefaultConfigOptions,
				PinnedConfigOptions:  cfg.PinnedConfigOptions,
			}
			continue
		}
		if cfg.Type == "" {
			cfg.Type = assistantConfigAgentServerTypeCustom
		}
		cfg.Binary = nil
		compacted[name] = cfg
	}
	return compacted
}

func resolveAssistantConfigAgentServers(agentServers, installedAgentServers methods.ACPAgentServers) methods.ACPAgentServers {
	resolved := methods.ACPAgentServers{}
	for name, cfg := range agentServers {
		name = normalizeAgentServerName(name)
		if cfg.Type != assistantConfigAgentServerTypeRegistry {
			if name == defaultAgentServerName && implicitPoolsideConfig(cfg) {
				continue
			}
			resolved[name] = cloneAgentServerConfig(cfg)
			continue
		}
		installed, ok := installedAgentServers[name]
		if !ok || !installedAssistantRegistryConfigAvailable(name, installed) {
			resolved[name] = cloneAgentServerConfig(cfg)
			continue
		}
		installed = cloneAgentServerConfig(installed)
		installed.Type = assistantConfigAgentServerTypeRegistry
		installed.DefaultConfigOptions = cloneStringMap(cfg.DefaultConfigOptions)
		installed.PinnedConfigOptions = cloneStringSlice(cfg.PinnedConfigOptions)
		resolved[name] = installed
	}
	return resolved
}

func implicitPoolsideConfig(cfg methods.ACPAgentServerConfig) bool {
	return cfg.Type != assistantConfigAgentServerTypeRegistry && len(cfg.Binary) == 0 &&
		(cfg.Command == "" || cfg.Command == "{{SELF}}" || cfg.Command == "{{$SELF}}")
}

func installedAssistantRegistryConfigAvailable(name string, cfg methods.ACPAgentServerConfig) bool {
	if cfg.Command != "" {
		return true
	}
	if len(cfg.Binary) == 0 {
		return false
	}
	return installedAssistantRegistryBinaryAvailable(name, cfg.Binary)
}

func installedAssistantRegistryBinaryAvailable(name string, binaries map[string]methods.ACPAgentServerBinaryDistribution) bool {
	target, err := acpregistry.BinaryTarget(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return false
	}
	binary, ok := binaries[target]
	if !ok || binary.Archive == "" || binary.Cmd == "" {
		return false
	}
	root, err := acpregistry.BinaryInstallRoot(name, binary.Archive, binary.SHA256)
	if err != nil {
		return false
	}
	command := filepath.Clean(filepath.Join(root, binary.Cmd))
	if !strings.HasPrefix(command, root+string(os.PathSeparator)) && command != root {
		return false
	}
	if _, err := os.Stat(command); err != nil {
		return false
	}
	return true
}

func cloneStringSlice(input []string) []string {
	if len(input) == 0 {
		return nil
	}
	return append([]string{}, input...)
}

func cloneStringMap(input map[string]string) map[string]string {
	if len(input) == 0 {
		return nil
	}
	out := make(map[string]string, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}
