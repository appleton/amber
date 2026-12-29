//go:build darwin || linux

package userconfig

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"

	"github.com/adrg/xdg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/amber/pkg/common/identity"
)

func TestMigratePreservesLegacyDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	legacy := filepath.Join(home, "poolside")
	current := filepath.Join(home, "amber")
	require.NoError(t, os.MkdirAll(filepath.Join(legacy, "skills", "custom"), 0o700))
	// Migration is opaque: malformed/unknown config and private connector data
	// must survive byte-for-byte, along with nested data and absolute references.
	files := map[string]string{
		"assistant.json":                   `{"agent_servers":`,
		"assistant-registry-installs.json": `{"unknown":"preserved"}`,
		"connectors.json":                  "private tokens\n",
		"settings.yaml":                    "user_setting: true\n",
		"voice-input.json":                 "voice\n",
		"local-inference.json":             "inference\n",
		"skills/custom/SKILL.md":           "custom skill\n",
	}
	for name, contents := range files {
		require.NoError(t, os.WriteFile(filepath.Join(legacy, name), []byte(contents), 0o600))
	}
	before, err := os.Stat(legacy)
	require.NoError(t, err)
	require.NoError(t, os.Symlink("settings.yaml", filepath.Join(legacy, "relative-link")))
	require.NoError(t, Migrate())
	assert.Equal(t, current, AmberDirectory())
	assert.Equal(t, filepath.Join(current, "assistant.json"), AmberConfigFile("assistant.json"))
	after, err := os.Stat(current)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after), "move preserves directory metadata and open handles")
	for name, contents := range files {
		for _, directory := range []string{current, legacy} {
			data, err := os.ReadFile(filepath.Join(directory, name))
			require.NoError(t, err)
			assert.Equal(t, contents, string(data))
		}
		info, err := os.Stat(filepath.Join(current, name))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
	link, err := os.Readlink(filepath.Join(current, "relative-link"))
	require.NoError(t, err)
	assert.Equal(t, "settings.yaml", link)
	// A legacy writer's atomic replacement must reach new readers too.
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "tmp"), []byte("changed"), 0o600))
	require.NoError(t, os.Rename(filepath.Join(legacy, "tmp"), filepath.Join(legacy, "settings.yaml")))
	require.NoError(t, Migrate())
	data, err := os.ReadFile(filepath.Join(current, "settings.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "changed", string(data))
}

func TestMigrateFreshAndInterruptedInstall(t *testing.T) {
	for _, interrupted := range []bool{false, true} {
		t.Run(map[bool]string{false: "fresh", true: "interrupted after rename"}[interrupted], func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "config")
			if interrupted {
				require.NoError(t, os.MkdirAll(filepath.Join(home, "amber"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(home, "amber", "assistant.json"), []byte("saved"), 0o600))
			}
			for range 2 {
				require.NoError(t, migrateDirectory(home))
			}
			link, err := os.Readlink(filepath.Join(home, "poolside"))
			require.NoError(t, err)
			assert.Equal(t, "amber", link)
			info, err := os.Stat(filepath.Join(home, "amber"))
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
			_, err = os.Stat(filepath.Join(home, "amber", "assistant.json"))
			if interrupted {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, os.ErrNotExist, "migration must not seed config")
			}
		})
	}
}

func TestMigrateExistingAmberWinsWithoutMerging(t *testing.T) {
	home := t.TempDir()
	for _, dir := range []string{"poolside", "amber"} {
		require.NoError(t, os.Mkdir(filepath.Join(home, dir), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(home, dir, "assistant.json"), []byte(dir), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(home, "poolside", "legacy-only"), []byte("keep"), 0o600))
	require.NoError(t, migrateDirectory(home))
	for _, dir := range []string{"poolside", "amber"} {
		data, err := os.ReadFile(filepath.Join(home, dir, "assistant.json"))
		require.NoError(t, err)
		assert.Equal(t, dir, string(data))
	}
	_, err := os.Stat(filepath.Join(home, "amber", "legacy-only"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestMigrateSymlinkedLegacyDirectory(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(home, "custom"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "custom", "assistant.json"), []byte("custom"), 0o600))
	require.NoError(t, os.Symlink("custom", filepath.Join(home, "poolside")))
	require.NoError(t, migrateDirectory(home))
	link, err := os.Readlink(filepath.Join(home, "amber"))
	require.NoError(t, err)
	assert.Equal(t, "custom", link)
	data, err := os.ReadFile(filepath.Join(home, "poolside", "assistant.json"))
	require.NoError(t, err)
	assert.Equal(t, "custom", string(data))
}

func TestMigrateRefusesInvalidPathsWithoutMutation(t *testing.T) {
	for _, name := range []string{"amber", "poolside"} {
		for _, symlink := range []bool{false, true} {
			t.Run(name+map[bool]string{false: " file", true: " dangling symlink"}[symlink], func(t *testing.T) {
				home := t.TempDir()
				path := filepath.Join(home, name)
				if symlink {
					require.NoError(t, os.Symlink("missing", path))
				} else {
					require.NoError(t, os.WriteFile(path, []byte("preserve"), 0o600))
				}
				require.Error(t, migrateDirectory(home))
				entries, err := os.ReadDir(home)
				require.NoError(t, err)
				require.Len(t, entries, 1)
				assert.Equal(t, name, entries[0].Name())
			})
		}
	}
}

func TestMigrateNeverReplacesEvenEmptyDestination(t *testing.T) {
	home := t.TempDir()
	from, to := filepath.Join(home, "poolside"), filepath.Join(home, "amber")
	require.NoError(t, os.Mkdir(from, 0o700))
	require.NoError(t, os.Mkdir(to, 0o700))
	require.NoError(t, migrateDirectory(home))
	assert.DirExists(t, from)
	assert.DirExists(t, to)
}

func TestMigrateUsesXDGOrHomeOnly(t *testing.T) {
	home, xdgHome := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdgHome)
	require.NoError(t, Migrate())
	assert.DirExists(t, filepath.Join(xdgHome, "amber"))
	assert.NoDirExists(t, filepath.Join(home, ".config"))
	t.Setenv("XDG_CONFIG_HOME", "")
	require.NoError(t, Migrate())
	assert.DirExists(t, filepath.Join(home, ".config", "amber"))
	t.Setenv("HOME", "")
	require.Error(t, Migrate())
}

func TestMigrateConcurrentProcesses(t *testing.T) {
	if home := identity.Getenv("AMBER_TEST_MIGRATION_HOME"); home != "" {
		require.NoError(t, migrateDirectory(home))
		return
	}
	home := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(home, "poolside"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "poolside", "settings.yaml"), []byte("saved"), 0o600))
	var wg sync.WaitGroup
	errors := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			cmd := exec.Command(os.Args[0], "-test.run=^TestMigrateConcurrentProcesses$")
			cmd.Env = append(os.Environ(), "AMBER_TEST_MIGRATION_HOME="+home)
			_, err := cmd.CombinedOutput()
			errors <- err
		})
	}
	wg.Wait()
	close(errors)
	for err := range errors {
		assert.NoError(t, err)
	}
	data, err := os.ReadFile(filepath.Join(home, "amber", "settings.yaml"))
	require.NoError(t, err)
	assert.Equal(t, "saved", string(data))
	link, err := os.Readlink(filepath.Join(home, "poolside"))
	require.NoError(t, err)
	assert.Equal(t, "amber", link)
}

func TestMigrateResumesAfterDestinationReservation(t *testing.T) {
	home := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(home, "poolside"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, "poolside", "assistant.json"), []byte("saved"), 0o600))
	require.NoError(t, os.Symlink("amber", filepath.Join(home, "amber")))
	require.NoError(t, migrateDirectory(home))
	data, err := os.ReadFile(filepath.Join(home, "amber", "assistant.json"))
	require.NoError(t, err)
	assert.Equal(t, "saved", string(data))
	link, err := os.Readlink(filepath.Join(home, "poolside"))
	require.NoError(t, err)
	assert.Equal(t, "amber", link)
}

func TestPrepareStoragePreservesStateAndCache(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	previous := xdg.StateHome
	xdg.StateHome = filepath.Join(root, "state")
	t.Cleanup(func() { xdg.StateHome = previous })
	cacheHome, err := os.UserCacheDir()
	require.NoError(t, err)
	homes := []string{Directory(), xdg.StateHome, cacheHome}
	for _, home := range homes {
		require.NoError(t, os.MkdirAll(filepath.Join(home, "poolside", "nested"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(home, "poolside", "nested", "saved"), []byte("preserve"), 0o600))
	}
	for range 2 {
		require.NoError(t, PrepareStorage())
		require.NoError(t, PrepareCache())
	}
	for _, home := range homes {
		oldInfo, err := os.Stat(filepath.Join(home, "poolside", "nested", "saved"))
		require.NoError(t, err)
		newInfo, err := os.Stat(filepath.Join(home, "amber", "nested", "saved"))
		require.NoError(t, err)
		assert.True(t, os.SameFile(oldInfo, newInfo))
	}
	assert.Equal(t, filepath.Join(xdg.StateHome, "amber"), StateDirectory())
	cache, err := CacheDirectory()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(cacheHome, "amber"), cache)
}

func TestMigrateLeavesLiveWriterStorageInPlace(t *testing.T) {
	home := t.TempDir()
	owned := filepath.Join(home, "poolside", "acp-nav-v1.db.owned-v2")
	require.NoError(t, os.MkdirAll(owned, 0o700))
	lock, err := os.OpenFile(filepath.Join(owned, "nav.db.owned.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	defer lock.Close()
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	require.ErrorContains(t, migrateDirectory(home), "close other Amber instances")
	assert.NoDirExists(t, filepath.Join(home, "amber"))
	assert.DirExists(t, owned)
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
	require.NoError(t, migrateDirectory(home))
	assert.DirExists(t, filepath.Join(home, "amber", "acp-nav-v1.db.owned-v2"))
}

func TestMigrateFindsWriterLeasesInLiteralPaths(t *testing.T) {
	for _, name := range []string{"[profile]", "profile*", "profile?", `profile\name`} {
		for _, layout := range []string{"direct", "owned-v2"} {
			t.Run(name+"/"+layout, func(t *testing.T) {
				home := filepath.Join(t.TempDir(), name)
				legacy := filepath.Join(home, "poolside")
				owned := legacy
				if layout == "owned-v2" {
					owned = filepath.Join(legacy, "[nav]*.db.owned-v2")
				}
				require.NoError(t, os.MkdirAll(owned, 0o700))
				lock, err := os.OpenFile(filepath.Join(owned, "[nav]*.owned.lock"), os.O_CREATE|os.O_RDWR, 0o600)
				require.NoError(t, err)
				defer lock.Close()
				require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

				require.ErrorContains(t, migrateDirectory(home), "close other Amber instances")
				assert.NoDirExists(t, filepath.Join(home, "amber"))
				info, err := os.Lstat(legacy)
				require.NoError(t, err)
				assert.True(t, info.IsDir(), "the live storage must remain in place")

				require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
				require.NoError(t, migrateDirectory(home))
				assert.FileExists(t, filepath.Join(owned, "[nav]*.owned.lock"))
				assert.DirExists(t, filepath.Join(home, "amber"))
			})
		}
	}
}

func TestPrepareStorageDoesNotMoveStateUnderLiveCacheWriter(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	previous := xdg.StateHome
	xdg.StateHome = filepath.Join(root, "state")
	t.Cleanup(func() { xdg.StateHome = previous })
	state := filepath.Join(xdg.StateHome, "poolside")
	require.NoError(t, os.MkdirAll(state, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(state, "saved"), []byte("state"), 0o600))
	cacheHome, err := os.UserCacheDir()
	require.NoError(t, err)
	owned := filepath.Join(cacheHome, "poolside", "acp-nav-v1.db.owned-v2")
	require.NoError(t, os.MkdirAll(owned, 0o700))
	lock, err := os.OpenFile(filepath.Join(owned, "nav.db.owned.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	defer lock.Close()
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	require.ErrorContains(t, PrepareStorage(), "close other Amber instances")
	assert.NoDirExists(t, StateDirectory())
	assert.FileExists(t, filepath.Join(state, "saved"))
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
	require.NoError(t, PrepareStorage())
	assert.FileExists(t, filepath.Join(StateDirectory(), "saved"))
}

func TestPublishDirectoryDoesNotReplaceEmptyExistingDirectory(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "prepared"), filepath.Join(root, "unmarked")
	require.NoError(t, os.Mkdir(from, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(from, "owner"), []byte("checkout"), 0o600))
	require.NoError(t, os.Mkdir(to, 0o700))
	before, err := os.Stat(to)
	require.NoError(t, err)
	require.ErrorIs(t, PublishDirectory(from, to), os.ErrExist)
	after, err := os.Stat(to)
	require.NoError(t, err)
	assert.True(t, os.SameFile(before, after))
	entries, err := os.ReadDir(to)
	require.NoError(t, err)
	assert.Empty(t, entries)
	assert.FileExists(t, filepath.Join(from, "owner"))
}
