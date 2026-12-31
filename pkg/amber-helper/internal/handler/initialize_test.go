package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/adrg/xdg"
	"strings"
	"testing"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpnav"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/appleton/amber/pkg/amber-helper/internal/lsptest"
	"github.com/appleton/amber/pkg/amber-helper/methods"
)

// Initialization can migrate default config even when assistant.json is
// overridden (connectors, voice and inference settings still use defaults).
// Keep every handler test, including subprocess fixtures, off the user's config.
func TestMain(m *testing.M) {
	configHome, err := os.MkdirTemp("", "amber-handler-config-")
	if err != nil {
		panic(err)
	}
	originalHome, _ := os.UserHomeDir()
	if identity.Getenv("GOMODCACHE") == "" {
		_ = os.Setenv("GOMODCACHE", filepath.Join(originalHome, "go", "pkg", "mod"))
	}
	_ = os.Setenv("PATH", filepath.Join(runtime.GOROOT(), "bin")+string(os.PathListSeparator)+identity.Getenv("PATH"))
	for name, sub := range map[string]string{"HOME": "home", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache", "XDG_DATA_HOME": "data"} {
		path := filepath.Join(configHome, sub)
		if err := os.MkdirAll(path, 0o700); err != nil {
			panic(err)
		}
		if err := os.Setenv(name, path); err != nil {
			panic(err)
		}
	}
	xdg.Reload()
	code := m.Run()
	_ = os.RemoveAll(configHome)
	os.Exit(code)
}

func TestInitializeConfigDirectoryUpgrades(t *testing.T) {
	for _, scenario := range []string{"fresh", "legacy files", "database only", "legacy files and database", "explicit override"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
			t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", "")
			t.Setenv("AMBER_REMOTE_ACCESS_STATE", filepath.Join(root, "remote.json"))
			dbPath := filepath.Join(root, "nav.db")
			t.Setenv("AMBER_ACP_NAV_DB_PATH", dbPath)
			legacy := filepath.Join(root, "config", "poolside")
			current := filepath.Join(root, "config", "amber")
			if strings.Contains(scenario, "legacy files") {
				require.NoError(t, os.MkdirAll(legacy, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(legacy, "assistant.json"), []byte(`{"agent_servers":{"saved":{"type":"custom","command":"saved-command"}},"default_agent_server":"saved","unknown":{"keep":true}}`), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(legacy, "connectors.json"), []byte("private settings"), 0o600))
			}
			if strings.Contains(scenario, "database") {
				store, err := acpnav.Open(t.Context(), dbPath)
				require.NoError(t, err)
				defaultAgent := "database"
				require.NoError(t, store.SetAgentServers(t.Context(), methods.ACPAgentServers{
					"database": {Command: "database-command"},
				}, &defaultAgent, nil))
				require.NoError(t, store.Close())
			}
			if scenario == "explicit override" {
				path := filepath.Join(root, "override.json")
				t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", path)
				require.NoError(t, os.WriteFile(path, []byte(`{"agent_servers":{"override":{"type":"custom","command":"override-command"}}}`), 0o600))
			}
			// Repeat initialization to verify the migration runs only once and
			// legacy DB import still happens before default seeding.
			for range 2 {
				h := New()
				h.pprofStarted.Do(func() {})
				g := lsptest.NewDefaultGLSPTestCtx(t)
				_, err := h.initialize(g, &protocol.InitializeParams{})
				require.NoError(t, err)
				agents, err := h.acpNavHandler.AgentServers(t.Context())
				require.NoError(t, err)
				if strings.Contains(scenario, "legacy files") {
					require.Equal(t, "saved-command", agents["saved"].Command)
					data, err := os.ReadFile(filepath.Join(current, "connectors.json"))
					require.NoError(t, err)
					require.Equal(t, "private settings", string(data))
					data, err = os.ReadFile(filepath.Join(current, "assistant.json"))
					require.NoError(t, err)
					var config map[string]json.RawMessage
					require.NoError(t, json.Unmarshal(data, &config))
					require.JSONEq(t, `{"keep":true}`, string(config["unknown"]))
				}
				if strings.Contains(scenario, "database") {
					require.Equal(t, "database-command", agents["database"].Command)
				}
				if scenario == "explicit override" {
					require.Equal(t, "override-command", agents["override"].Command)
					_, err := os.Stat(filepath.Join(current, "assistant.json"))
					require.ErrorIs(t, err, os.ErrNotExist)
				}
				require.NoError(t, h.shutdown(g))
			}
		})
	}
}

func TestInitializeStopsBeforeSeedingWhenConfigMigrationFails(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", "")
	t.Setenv("AMBER_ACP_NAV_DB_PATH", filepath.Join(t.TempDir(), "nav.db"))
	require.NoError(t, os.Mkdir(filepath.Join(root, "poolside"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "poolside", "assistant.json"), []byte("saved"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "amber"), []byte("blocked"), 0o600))
	h := New()
	g := &glsp.Context{Context: t.Context()}
	defer func() { require.NoError(t, h.shutdown(g)) }()
	_, err := h.initialize(g, &protocol.InitializeParams{})
	require.ErrorContains(t, err, "not a directory")
	require.False(t, h.IsInitialized())
	data, err := os.ReadFile(filepath.Join(root, "poolside", "assistant.json"))
	require.NoError(t, err)
	require.Equal(t, "saved", string(data))
}

func TestInitializeSurvivesMalformedAssistantConfig(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	configPath := filepath.Join(dir, "assistant.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"agent_servers":`), 0o644))
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", configPath)
	t.Setenv("AMBER_ACP_NAV_DB_PATH", filepath.Join(dir, "acp-nav.db"))

	h := New()
	gCtx := lsptest.NewDefaultGLSPTestCtx(t)
	_, err := h.Initialize(gCtx, &protocol.InitializeParams{})
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, h.shutdown(gCtx))
	})

	_, err = h.ACPNavListAgentServers(
		context.Background(),
		&methods.ACPNavListAgentServersParams{},
		gCtx,
	)
	require.ErrorContains(t, err, "assistant config: parsing "+configPath)

	require.NoError(t, os.WriteFile(
		configPath,
		[]byte(`{"agent_servers":{"custom":{"command":"custom-agent"}}}`),
		0o644,
	))
	state, err := h.ACPNavListAgentServers(
		context.Background(),
		&methods.ACPNavListAgentServersParams{},
		gCtx,
	)
	require.NoError(t, err)
	require.Equal(t, "custom-agent", state.AgentServers["custom"].Command)
}

func TestStandaloneInitializeReadsSharedAgentConfig(t *testing.T) {
	ctx := t.Context()
	stateDir := t.TempDir()
	// The owned store refuses directories other users can read.
	require.NoError(t, os.Chmod(stateDir, 0700))
	navPath := filepath.Join(stateDir, "owned-nav.db")
	t.Setenv("AMBER_ACP_NAV_DB_PATH", navPath)

	// A leftover agent in the private DB triggers the desktop migration's
	// rewrite even when the shared config already contains agents.
	store, err := acpnav.Open(ctx, navPath)
	require.NoError(t, err)
	require.NoError(t, store.SetAgentServers(ctx, methods.ACPAgentServers{
		"private-agent": {Command: "private-command"},
	}, nil, nil))
	require.NoError(t, store.Close())

	configPath := filepath.Join(t.TempDir(), "assistant.json")
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", configPath)
	before := []byte(`{ "agent_servers": { "shared-agent": { "command": "shared-command" } } }`)
	require.NoError(t, os.WriteFile(configPath, before, 0600))
	h := NewWithOptions(&ServeOptions{StateDir: stateDir})
	h.pprofStarted.Do(func() {})
	g := &glsp.Context{Context: ctx}
	t.Cleanup(func() { require.NoError(t, h.shutdown(g)) })
	_, err = h.initialize(g, &protocol.InitializeParams{})
	require.NoError(t, err)

	agents, err := h.acpNavHandler.AgentServers(ctx)
	require.NoError(t, err)
	require.Equal(t, "shared-command", agents["shared-agent"].Command)
	require.NotContains(t, agents, "private-agent")
	after, err := os.ReadFile(configPath)
	require.NoError(t, err)
	require.Equal(t, before, after)
}

// BenchmarkInitializeReady measures the actual initialize request, separately
// from handler construction. Everything stays in temporary stores; the custom
// amber entry prevents background registry/network repair in this fixture.
func BenchmarkInitializeReady(b *testing.B) {
	for _, scenario := range []string{"fresh", "existing", "history"} {
		b.Run(scenario, func(b *testing.B) {
			dir := b.TempDir()
			b.Setenv("AMBER_REMOTE_ACCESS_STATE", filepath.Join(dir, "remote.json"))
			b.Setenv("AMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
			require.NoError(b, os.Chmod(dir, 0700))
			dbPath := filepath.Join(dir, "nav.db")
			b.Setenv("AMBER_ACP_NAV_DB_PATH", dbPath)
			require.NoError(b, os.WriteFile(filepath.Join(dir, "assistant.json"), []byte(`{"agent_servers":{"poolside":{"type":"custom","command":"fixture-agent"}}}`), 0o600))
			ctx := context.Background()
			if scenario != "fresh" {
				store, err := acpnav.Open(ctx, dbPath)
				require.NoError(b, err)
				require.NoError(b, store.Close())
			}
			if scenario == "history" {
				db, err := sql.Open("sqlite3", dbPath)
				require.NoError(b, err)
				tx, err := db.Begin()
				require.NoError(b, err)
				metadata := `{"summary":"` + strings.Repeat("history", 128) + `"}`
				for i := 0; i < 10_000; i++ {
					_, err = tx.Exec(`INSERT INTO conversations(id, workspace_path, agent_server, session_id, cwd, title, metadata_json, created_at, touched_at) VALUES (?,'/fixture','poolside',?,'/fixture','fixture',?,'2026-09-07','2026-09-07')`, fmt.Sprint(i), fmt.Sprint(i), metadata)
					require.NoError(b, err)
				}
				require.NoError(b, tx.Commit())
				require.NoError(b, db.Close())
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				b.StopTimer()
				if scenario == "fresh" {
					require.NoError(b, os.RemoveAll(filepath.Dir(acpnav.DesktopStorePath(dbPath))))
					require.NoError(b, os.RemoveAll(dbPath))
					require.NoError(b, os.RemoveAll(dbPath+"-wal"))
					require.NoError(b, os.RemoveAll(dbPath+"-shm"))
				}
				h := New()
				h.pprofStarted.Do(func() {})
				gCtx := &glsp.Context{Context: ctx}
				b.StartTimer()
				_, err := h.initialize(gCtx, &protocol.InitializeParams{})
				b.StopTimer()
				require.NoError(b, err)
				require.True(b, h.IsInitialized())
				require.NoError(b, h.shutdown(gCtx))
				b.StartTimer()
			}
		})
	}
}

func TestInitializeAlwaysElectsConversationWriter(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AMBER_ACP_NAV_DB_PATH", filepath.Join(dir, "profile", "nav.db"))
	t.Setenv("AMBER_REMOTE_ACCESS_STATE", filepath.Join(dir, "remote.json"))
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
	var storeID string
	for range 2 {
		h := New()
		h.pprofStarted.Do(func() {})
		g := lsptest.NewDefaultGLSPTestCtx(t)
		_, err := h.initialize(g, &protocol.InitializeParams{InitializationOptions: map[string]any{"assistantHost": "desktop"}})
		require.NoError(t, err)
		mode := h.desktopOwned.Load()
		require.NotNil(t, mode)
		require.NotNil(t, mode.settings.Load())
		require.NotEmpty(t, mode.capability.StoreID)
		if storeID != "" {
			require.Equal(t, storeID, mode.capability.StoreID)
		}
		storeID = mode.capability.StoreID
		req := *g
		req.Method = methods.ControlDispatchMethod
		req.Params = []byte(`{"command":"status"}`)
		result, _, _, err := h.Handle(&req)
		require.NoError(t, err)
		raw, err := json.Marshal(result)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"ready":true`)
		require.NoError(t, h.shutdown(g))
	}
}

func TestServeHoldsExclusiveDatabaseLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "owned-nav.db.owned.lock")
	release, err := lockServeFile(path)
	require.NoError(t, err)
	_, err = lockServeFile(path)
	require.Error(t, err)
	release()
	release, err = lockServeFile(path)
	require.NoError(t, err)
	release()
}

// Exercise the upgrade from a nav-only database, including the real agent load,
// SQLite promotion and a second helper opening the same store after shutdown.
func TestInitializeAdoptsExistingConversation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	path := filepath.Join(dir, "nav.db")
	t.Setenv("AMBER_ACP_NAV_DB_PATH", path)
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
	t.Setenv("AMBER_REMOTE_ACCESS_STATE", filepath.Join(dir, "remote.json"))
	agent := fixtureBinary(t, ctx, dir, "AMBER_OWNED_AGENT_BIN", "agent", "../../../amber-cli/testdata/owned-agent")
	store, err := acpnav.Open(ctx, path)
	require.NoError(t, err)
	nav := acpnav.NewServer()
	nav.SetStore(store)
	_, err = nav.UpsertConversation(ctx, &methods.ACPNavUpsertConversationParams{Conversation: methods.ACPNavConversation{ID: "existing", AgentServer: "fixture-agent", SessionID: "native-17", Cwd: dir, WorkspacePath: dir, Title: "Before upgrade"}}, nil)
	require.NoError(t, err)
	require.NoError(t, nav.Close())
	write := func(path string, v any) {
		t.Helper()
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0600))
	}
	write(identity.Getenv("AMBER_ASSISTANT_CONFIG_PATH"), transportObject{"agent_servers": transportObject{"fixture-agent": transportObject{"type": "custom", "command": agent, "args": []string{"--history-dir", dir, "--counter", filepath.Join(dir, "calls")}}}})
	write(filepath.Join(dir, "native-17.session.json"), transportObject{"cwd": dir, "updates": []any{transportObject{"sessionUpdate": "agent_message_chunk", "content": transportObject{"type": "text", "text": "Before upgrade answer"}}}})
	var previous []methods.ConversationEvent
	for range 2 {
		func() {
			h := New()
			h.pprofStarted.Do(func() {})
			g := lsptest.NewDefaultGLSPTestCtx(t)
			_, err := h.initialize(g, &protocol.InitializeParams{InitializationOptions: transportObject{"assistantHost": "desktop"}})
			require.NoError(t, err)
			defer func() { require.NoError(t, h.shutdown(g)) }()
			req := *g
			req.Method = "amber/primary/attach"
			req.Params = []byte(`{"endpoint":"test"}`)
			_, _, _, err = h.Handle(&req)
			require.NoError(t, err)
			req = *g
			req.Method = "amber/primary/request"
			req.Params = []byte(`{"endpoint":"test","method":"amber/conversation/open","params":{"conversationId":"existing","intent":"view"}}`)
			_, _, _, err = h.Handle(&req)
			require.NoError(t, err)
			_, rows, err := h.acpNavHandler.OwnedInspectPage(ctx, "existing", 0, 128)
			require.NoError(t, err)
			raw, err := json.Marshal(rows)
			require.NoError(t, err)
			require.Equal(t, 1, strings.Count(string(raw), "Before upgrade answer"))
			if previous != nil {
				require.Equal(t, previous, rows)
			}
			previous = rows
		}()
	}
}

func TestStandaloneRejectsExplicitDesktopSource(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	state := filepath.Join(root, "private")
	require.NoError(t, os.Mkdir(state, 0700))
	path := filepath.Join(state, "owned-nav.db")
	t.Setenv(navPathOverride, path)
	_, absentErr := prepareServeNavDB(state)
	require.ErrorContains(t, absentErr, "desktop database")
	require.NoFileExists(t, path)
	require.NoError(t, os.WriteFile(path, []byte("desktop"), 0600))
	_, err := prepareServeNavDB(state)
	require.ErrorContains(t, err, "desktop database")
	original, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "desktop", string(original))
}

func TestStandaloneV1Exchange(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	agent := fixtureBinary(t, ctx, dir, "AMBER_OWNED_AGENT_BIN", "agent", "../../../amber-cli/testdata/owned-agent")
	counter := filepath.Join(dir, "calls")
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
	cfg, err := json.Marshal(transportObject{"agent_servers": transportObject{"fixture-agent": transportObject{"type": "custom", "command": agent, "args": []string{"--counter", counter, "--history-dir", dir}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(identity.Getenv("AMBER_ASSISTANT_CONFIG_PATH"), cfg, 0600))
	opts := &ServeOptions{StateDir: dir, SeedID: "demo", Workspace: dir, Agent: "fixture-agent", Streams: &stagedTestStream{}}
	h := NewWithOptions(opts)
	g := lsptest.NewDefaultGLSPTestCtx(t)
	h.pprofStarted.Do(func() {})
	_, err = h.initialize(g, &protocol.InitializeParams{})
	require.NoError(t, err)
	defer func() { require.NoError(t, h.shutdown(g)) }()
	require.NoError(t, h.prepareOwnedDriver(ctx, opts))
	call := func(method, params string) any {
		t.Helper()
		req := *g
		req.Method, req.Params = method, []byte(params)
		value, valid, validParams, err := h.HandleRemote("standalone/client", &req)
		require.NoError(t, err)
		require.True(t, valid && validParams)
		return value
	}
	const send = `{"conversationId":"demo","commandId":"7e78328b-362c-4ac2-b015-42af210f1ca1","dispatch":"start","text":"hello"}`
	ack := call(methods.ConversationSendMethod, send)
	raw, err := json.Marshal(ack)
	require.NoError(t, err)
	require.JSONEq(t, `{"commandId":"7e78328b-362c-4ac2-b015-42af210f1ca1","seq":2}`, string(raw))
	require.Equal(t, ack, call(methods.ConversationSendMethod, send))
	var result methods.ConversationSubscription
	require.Eventually(t, func() bool {
		page := call(methods.ConversationSubscribeMethod, `{"conversationId":"demo","subscriptionId":"2adc6ded-8018-41da-980a-00d4314472d0","afterSeq":0}`)
		raw, err := json.Marshal(page)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(raw, &result))
		return len(result.Events) > 0 && result.Events[len(result.Events)-1].Kind == methods.ConversationKindTurnEnded
	}, 5*time.Second, 10*time.Millisecond)
	for i, event := range result.Events {
		require.EqualValues(t, i+1, event.Seq)
	}
	require.Contains(t, string(result.Events[len(result.Events)-1].Data), "completed")
	data, err := os.ReadFile(counter)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(string(data), `"method":"session/prompt"`))
}

func TestInitializeForwardsNavWorktreeRemoval(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AMBER_ACP_NAV_DB_PATH", filepath.Join(dir, "profile", "nav.db"))
	t.Setenv("AMBER_REMOTE_ACCESS_STATE", filepath.Join(dir, "remote.json"))
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
	h := New()
	h.pprofStarted.Do(func() {})
	g := lsptest.NewDefaultGLSPTestCtx(t)
	_, err := h.initialize(g, &protocol.InitializeParams{InitializationOptions: transportObject{"assistantHost": "desktop"}})
	require.NoError(t, err)
	defer func() { require.NoError(t, h.shutdown(g)) }()
	parent, err := h.acpNavHandler.UpsertProject(t.Context(), &methods.ACPNavUpsertProjectParams{Path: dir}, nil)
	require.NoError(t, err)
	child := filepath.Join(dir, "worktree")
	_, err = h.acpNavHandler.UpsertProject(t.Context(), &methods.ACPNavUpsertProjectParams{Path: child, IsWorktree: true, ParentPath: &parent.Path}, nil)
	require.NoError(t, err)
	req := *g
	req.Method = methods.ACPNavRemoveWorktreeMethod
	req.Params, err = json.Marshal(methods.ACPNavRemoveWorktreeParams{Path: child})
	require.NoError(t, err)
	value, valid, params, err := h.HandleRemote("remote:test/client", &req)
	require.NoError(t, err)
	require.True(t, valid && params)
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	var state methods.ACPNavState
	require.NoError(t, json.Unmarshal(raw, &state))
	require.Len(t, state.Projects, 1)
	require.Equal(t, parent.Path, state.Projects[0].Path)
}

func TestInitializeMigratesDefaultPairingStateBeforeRead(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("AMBER_REMOTE_ACCESS_STATE", "")
	t.Setenv("AMBER_ACP_NAV_DB_PATH", filepath.Join(root, "nav.db"))
	config := filepath.Join(root, "assistant.json")
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", config)
	require.NoError(t, os.WriteFile(config, []byte(`{"agent_servers":{"fixture":{"type":"custom","command":"fixture"}}}`), 0o600))
	cacheHome, err := os.UserCacheDir()
	require.NoError(t, err)
	legacy := filepath.Join(cacheHome, "poolside")
	current := filepath.Join(cacheHome, "amber")
	require.NoError(t, os.MkdirAll(legacy, 0o700))
	paired := []byte(`{"devices":[{"id":"saved-phone","name":"Saved phone","tokenHash":"fixture-token-hash","createdAt":"2026-01-01T00:00:00Z","lastSeenAt":"2026-01-01T00:00:00Z"}]}`)
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "remote-access.json"), paired, 0o600))
	h := New()
	require.Nil(t, h.remoteAccess, "constructing handlers must not read an unmigrated pairing store")
	require.NoDirExists(t, current)
	h.pprofStarted.Do(func() {})
	g := lsptest.NewDefaultGLSPTestCtx(t)
	defer func() { require.NoError(t, h.shutdown(g)) }()
	_, err = h.initialize(g, &protocol.InitializeParams{})
	require.NoError(t, err)
	require.NotNil(t, h.remoteAccess)
	// Status can report saved devices without discovering a real Tailscale CLI.
	t.Setenv("PATH", root)
	devices := h.remoteAccess.Status().Devices
	require.Len(t, devices, 1)
	require.Equal(t, "saved-phone", devices[0].ID)
	data, err := os.ReadFile(filepath.Join(current, "remote-access.json"))
	require.NoError(t, err)
	require.Equal(t, paired, data)
}

func TestServePreparesStorageBeforeTakingItsOwnWriterLease(t *testing.T) {
	// xdg caches process-global roots. Other initialization tests can still be
	// finishing legacy cleanup, so change those roots only in an isolated process.
	if identity.Getenv("AMBER_TEST_STORAGE_LEASE_FIXTURE") != "1" {
		command := exec.Command(os.Args[0], "-test.run=^TestServePreparesStorageBeforeTakingItsOwnWriterLease$")
		command.Env = append(os.Environ(), "AMBER_TEST_STORAGE_LEASE_FIXTURE=1")
		output, err := command.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}
	previous := xdg.StateHome
	xdg.StateHome = filepath.Join(t.TempDir(), "state")
	t.Cleanup(func() { xdg.StateHome = previous })
	legacy := filepath.Join(xdg.StateHome, "poolside")
	require.NoError(t, os.MkdirAll(legacy, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "saved"), []byte("state"), 0o600))
	t.Setenv("AMBER_ACP_NAV_DB_PATH", "")
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o700))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := Serve(ctx, ServeOptions{StateDir: dir, Token: strings.Repeat("a", 64)})
	require.ErrorIs(t, err, context.Canceled)
	require.FileExists(t, filepath.Join(xdg.StateHome, "amber", "saved"))
}

func TestNativeProviderDiscoveryOnStartup(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "assistant.json")
	bin := filepath.Join(root, "bin")
	require.NoError(t, os.MkdirAll(bin, 0700))
	for _, provider := range []string{"claude", "codex"} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, provider), []byte("#!/bin/sh\ntouch "+filepath.Join(root, "invoked")+"\nexit 1\n"), 0700))
	}
	t.Setenv("AMBER_SKIP_LOGIN_SHELL", "1")
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", config)
	t.Setenv("AMBER_ACP_NAV_DB_PATH", filepath.Join(root, "nav.db"))
	t.Setenv("AMBER_REMOTE_ACCESS_STATE", filepath.Join(root, "remote.json"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+identity.Getenv("PATH"))
	for _, enabled := range []string{"0", "", ""} {
		t.Setenv("AMBER_NATIVE_PROVIDERS", enabled)
		h := New()
		h.pprofStarted.Do(func() {})
		g := lsptest.NewDefaultGLSPTestCtx(t)
		_, err := h.initialize(g, &protocol.InitializeParams{})
		require.NoError(t, err)
		agents, err := h.acpNavHandler.AgentServers(t.Context())
		require.NoError(t, err)
		require.NoError(t, h.shutdown(g))
		require.NoFileExists(t, filepath.Join(root, "invoked"))
		for _, provider := range []string{"claude", "codex"} {
			if enabled == "0" {
				require.NotContains(t, agents, provider+"-native")
				continue
			}
			agent := agents[provider+"-native"]
			require.Equal(t, "native", agent.Type)
			require.Equal(t, provider, agent.Command)
		}
	}
}

func TestNativeStartupUsesConfiguredCodexExecutable(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "assistant.json")
	exe := filepath.Join(root, "provider")
	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\nexit 1\n"), 0700))
	legacy := methods.ACPAgentServerConfig{Type: "custom", Command: "npx", Args: []string{"-y", "@agentclientprotocol/codex-acp@2.6.0"}, Env: map[string]string{"CODEX_PATH": exe, "CODEX_HOME": root}, PinnedConfigOptions: []string{"model"}, DefaultConfigOptions: map[string]string{"model": "test"}}
	original := methods.ACPAgentServers{"codex-acp": legacy}
	name, pin := "codex-acp", true
	store := acpnav.NewAssistantConfigAgentServerStore(config)
	require.NoError(t, store.SetAgentServers(t.Context(), original, &name, &pin))
	t.Setenv("AMBER_SKIP_LOGIN_SHELL", "1")
	t.Setenv("AMBER_NATIVE_PROVIDERS", "1")
	t.Setenv("AMBER_ASSISTANT_CONFIG_PATH", config)
	t.Setenv("AMBER_ACP_NAV_DB_PATH", filepath.Join(root, "nav.db"))
	t.Setenv("AMBER_REMOTE_ACCESS_STATE", filepath.Join(root, "remote.json"))
	t.Setenv("CODEX_PATH", filepath.Join(root, "not-found"))
	t.Setenv("CLAUDE_PATH", filepath.Join(root, "not-found"))
	h := New()
	h.pprofStarted.Do(func() {})
	g := lsptest.NewDefaultGLSPTestCtx(t)
	_, err := h.initialize(g, &protocol.InitializeParams{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, h.shutdown(g)) })
	agents, err := h.acpNavHandler.AgentServers(t.Context())
	require.NoError(t, err)
	require.Equal(t, "native", agents[name].Type)
	require.Equal(t, legacy.Env, agents[name].Env)
	require.NotContains(t, agents, "codex-native")
	unchanged, err := store.ListAgentServers(t.Context())
	require.NoError(t, err)
	require.Equal(t, original, unchanged)
	store = acpnav.DesktopConfigStore()
	require.NotContains(t, agents, "claude-native")
	def, err := store.GetDefaultAgentServer(t.Context())
	require.NoError(t, err)
	require.Equal(t, name, def)
	pinned, err := store.GetDefaultAgentServerPinned(t.Context())
	require.NoError(t, err)
	require.True(t, pinned)
	_, err = h.InstallACPNavAgentServer(t.Context(), &methods.ACPNavInstallAgentServerParams{AgentServer: "claude-native", Config: methods.ACPAgentServerConfig{Type: "native", Command: "claude"}}, nil)
	require.ErrorContains(t, err, "detected automatically")

	require.NoError(t, os.Remove(exe))
	state, err := h.ACPNavListAgentServers(t.Context(), nil, nil)
	require.NoError(t, err)
	require.NotContains(t, state.AgentServers, "codex-native")
	require.NotContains(t, state.AgentServers, name)
	require.Empty(t, state.DefaultAgentServer)
	require.False(t, state.DefaultAgentServerPinned)

	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\nexit 1\n"), 0700))
	state, err = h.ACPNavListAgentServers(t.Context(), nil, nil)
	require.NoError(t, err)
	require.Equal(t, legacy.Env, state.AgentServers[name].Env)
	require.Equal(t, name, state.DefaultAgentServer)
	require.True(t, state.DefaultAgentServerPinned)
}
