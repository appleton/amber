package userconfig

import (
	"os"
	"path/filepath"

	"github.com/adrg/xdg"

	"github.com/appleton/amber/pkg/common/identity"
)

// Directory returns the OS abs path for the directory containing user-specific config files.
// Uses XDG_CONFIG_HOME if set, otherwise defaults to $HOME/.config.
func Directory() string {
	configHome := identity.Getenv("XDG_CONFIG_HOME")
	if configHome == "" {
		homeDir, err := os.UserHomeDir()
		if err == nil {
			configHome = filepath.Join(homeDir, ".config")
		}
	}
	return configHome
}

// AmberDirectory returns Amber's config directory. Call Migrate before using it.
func AmberDirectory() string {
	return filepath.Join(Directory(), "amber")
}

// AmberConfigFile returns OS abs to a config file in amber config directory
func AmberConfigFile(name string) string {
	return filepath.Join(AmberDirectory(), name)
}

// StateDirectory returns the path to amber's XDG state directory for data that should
// persist between application restarts but is not important enough to store in $XDG_DATA_HOME
// (e.g. logs, history, recently used files).
//
// macOS: $HOME/Library/Application Support/amber
//
// Linux: $HOME/.local/state/amber
func StateDirectory() string {
	return filepath.Join(xdg.StateHome, "amber")
}

// CacheDirectory returns Amber's platform cache directory. PrepareStorage must
// finish before consumers create files there.
func CacheDirectory() (string, error) {
	home, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "amber"), nil
}

// StoragePathAliases describes only roots already migrated by Amber. Consumers
// use it to update structural database paths without rewriting arbitrary user
// paths or immutable conversation history. Separate legacy directories are not
// aliases and must never be rewritten.
func StoragePathAliases() map[string]string {
	homes := []string{Directory(), xdg.StateHome}
	if cache, err := os.UserCacheDir(); err == nil {
		homes = append(homes, cache)
	}
	aliases := map[string]string{}
	for _, home := range homes {
		if home == "" {
			continue
		}
		absolute, err := filepath.Abs(home)
		if err != nil {
			continue
		}
		parent, err := filepath.EvalSymlinks(absolute)
		if err != nil {
			continue
		}
		old := filepath.Join(parent, "poolside")
		if target, err := os.Readlink(old); err != nil || target != "amber" {
			continue
		}
		current, err := filepath.EvalSymlinks(filepath.Join(parent, "amber"))
		if err == nil {
			if info, err := os.Stat(current); err == nil && info.IsDir() {
				aliases[old] = current
			}
		}
	}
	return aliases
}
