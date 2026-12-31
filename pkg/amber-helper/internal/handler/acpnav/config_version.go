package acpnav

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/appleton/amber/pkg/common/identity"
)

// DesktopConfigStore opens a separate generation of the default config. The
// navigation DB keeps its stable agent keys, so the original app can continue
// using assistant.json with the same conversation bindings after a downgrade.
func DesktopConfigStore() *AssistantConfigAgentServerStore {
	path := AssistantConfigPath()
	s := NewAssistantConfigAgentServerStore(path)
	if filepath.Base(path) == assistantConfigFilename {
		s.path = filepath.Join(filepath.Dir(path), "assistant-v2.json")
		s.previousPath = path
	}
	return s
}

// SharedConfigStore follows an existing desktop upgrade without importing
// files on behalf of a read-only standalone helper.
func SharedConfigStore() *AssistantConfigAgentServerStore {
	s := DesktopConfigStore()
	if s.previousPath != "" {
		if _, err := os.Stat(s.path); errors.Is(err, os.ErrNotExist) || identity.Getenv("AMBER_NATIVE_PROVIDERS") == "0" {
			s.path = s.previousPath
		}
		s.previousPath = ""
	}
	return s
}

// Publish the initial copy without overwriting another process's config or
// exposing a partially written file. A malformed v1 remains the file to fix.
func (s *AssistantConfigAgentServerStore) importPreviousLocked() error {
	if s.previousPath == "" {
		return nil
	}
	if _, err := os.Lstat(s.path); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := os.ReadFile(s.previousPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var cfg assistantConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return &assistantConfigParseError{path: s.previousPath, err: err}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return &assistantConfigParseError{path: s.previousPath, err: err}
	}
	if fields == nil {
		return &assistantConfigParseError{path: s.previousPath, err: errors.New("expected object")}
	}
	var schema string
	if raw := fields["$schema"]; raw == nil || json.Unmarshal(raw, &schema) == nil && schema == previousAssistantConfigSchemaURL {
		fields["$schema"], _ = json.Marshal(assistantConfigSchemaURL)
	}
	data, err = json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	return publishVersionedConfig(s.path, data, false)
}

// Save regular files atomically so a crash during conversion cannot leave a
// truncated v2 shadowing the intact v1. Preserve operator-managed symlinks.
func (s *AssistantConfigAgentServerStore) writeConfigLocked(data []byte) error {
	if s.previousPath == "" {
		return writePrivateConfig(s.path, data)
	}
	if info, err := os.Lstat(s.path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		dest, err := os.Stat(s.path)
		if err != nil {
			return err
		}
		if original, err := os.Stat(s.previousPath); err == nil && os.SameFile(original, dest) {
			return errors.New("versioned assistant configuration points to original file")
		}
		return writePrivateConfig(s.path, data)
	}
	return publishVersionedConfig(s.path, data, true)
}

func publishVersionedConfig(path string, data []byte, replace bool) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".assistant-v2-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(append(data, '\n')); err == nil {
		err = temp.Sync()
	}
	if err = errors.Join(err, temp.Close()); err != nil {
		return err
	}
	if replace {
		return os.Rename(temp.Name(), path)
	}
	if err = os.Link(temp.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("publish %s: %w", path, err)
	}
	return nil
}
