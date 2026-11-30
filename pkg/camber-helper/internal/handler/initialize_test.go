package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/stretchr/testify/require"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"

	"github.com/appleton/camber/pkg/camber-helper/internal/lsptest"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestInitializeSurvivesMalformedAssistantConfig(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	configPath := filepath.Join(dir, "assistant.json")
	require.NoError(t, os.WriteFile(configPath, []byte(`{"agent_servers":`), 0o644))
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", configPath)
	t.Setenv("CAMBER_ACP_NAV_DB_PATH", filepath.Join(dir, "acp-nav.db"))

	h := New()
	h.electWriter = electTestWriter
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
	t.Setenv("CAMBER_ACP_NAV_DB_PATH", navPath)

	// A leftover agent in the private DB triggers the desktop migration's
	// rewrite even when the shared config already contains agents.
	store, err := acpnav.Open(ctx, navPath)
	require.NoError(t, err)
	require.NoError(t, store.SetAgentServers(ctx, methods.ACPAgentServers{
		"private-agent": {Command: "private-command"},
	}, nil, nil))
	require.NoError(t, store.Close())

	configPath := filepath.Join(t.TempDir(), "assistant.json")
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", configPath)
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
// camber entry prevents background registry/network repair in this fixture.
func BenchmarkInitializeReady(b *testing.B) {
	for _, scenario := range []string{"fresh", "existing", "history"} {
		b.Run(scenario, func(b *testing.B) {
			dir := b.TempDir()
			b.Setenv("CAMBER_REMOTE_ACCESS_STATE", filepath.Join(dir, "remote.json"))
			b.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
			require.NoError(b, os.Chmod(dir, 0700))
			dbPath := filepath.Join(dir, "nav.db")
			b.Setenv("CAMBER_ACP_NAV_DB_PATH", dbPath)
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

// The in-process transport exercises writer setup and dispatch without a socket.
type localTestWriter struct {
	path     string
	dispatch ownedwriter.Dispatch
	stop     func()
}

func electTestWriter(path string, start ownedwriter.Start) (conversationWriter, error) {
	d, stop, err := start(path)
	if err != nil {
		return nil, err
	}
	return &localTestWriter{path: path, dispatch: d, stop: stop}, nil
}
func (w *localTestWriter) Path() string { return w.path }
func (w *localTestWriter) Close() error { w.stop(); return nil }
func (w *localTestWriter) Call(ctx context.Context, r ownedwriter.Request) (json.RawMessage, error) {
	return w.dispatch(ctx, r)
}

func TestInitializeAlwaysElectsConversationWriter(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CAMBER_ACP_NAV_DB_PATH", filepath.Join(dir, "profile", "nav.db"))
	t.Setenv("CAMBER_REMOTE_ACCESS_STATE", filepath.Join(dir, "remote.json"))
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
	var storeID string
	for _, opts := range []map[string]any{{"assistantHost": "desktop"}, {"assistantHost": "desktop", "serverOwnedConversations": false}} {
		h := New()
		elections := 0
		h.electWriter = func(path string, start ownedwriter.Start) (conversationWriter, error) {
			elections++
			return electTestWriter(path, start)
		}
		h.pprofStarted.Do(func() {})
		g := lsptest.NewDefaultGLSPTestCtx(t)
		_, err := h.initialize(g, &protocol.InitializeParams{InitializationOptions: opts})
		require.NoError(t, err)
		mode := h.desktopOwned.Load()
		require.NotNil(t, mode)
		require.NotNil(t, mode.settings.Load())
		require.Equal(t, 1, elections)
		require.NotEmpty(t, mode.capability.StoreID)
		if storeID != "" {
			require.Equal(t, storeID, mode.capability.StoreID)
		}
		storeID = mode.capability.StoreID
		raw, err := h.dispatchControlForTest(g)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"ready":true`)
		require.NoError(t, h.shutdown(g))
	}
}

func (h *CamberHandler) dispatchControlForTest(g *glsp.Context) (json.RawMessage, error) {
	req := *g
	req.Method = methods.ControlDispatchMethod
	req.Params = []byte(`{"command":"status"}`)
	handled, out, err := h.handleDesktopConversation(g.Context, h.desktopOwned.Load(), &req, methods.PrimaryClientOrigin)
	if !handled {
		return nil, fmt.Errorf("control dispatcher missed the elected writer")
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(out)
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
	t.Setenv("CAMBER_ACP_NAV_DB_PATH", path)
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
	t.Setenv("CAMBER_REMOTE_ACCESS_STATE", filepath.Join(dir, "remote.json"))
	agent := fixtureBinary(t, ctx, dir, "CAMBER_OWNED_AGENT_BIN", "agent", "../../../camber-cli/testdata/owned-agent")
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
	write(os.Getenv("CAMBER_ASSISTANT_CONFIG_PATH"), transportObject{"agent_servers": transportObject{"fixture-agent": transportObject{"type": "custom", "command": agent, "args": []string{"--history-dir", dir, "--counter", filepath.Join(dir, "calls")}}}})
	write(filepath.Join(dir, "native-17.session.json"), transportObject{"cwd": dir, "updates": []any{transportObject{"sessionUpdate": "agent_message_chunk", "content": transportObject{"type": "text", "text": "Before upgrade answer"}}}})
	var previous []methods.ConversationEvent
	for range 2 {
		func() {
			h := New()
			h.electWriter = electTestWriter
			h.pprofStarted.Do(func() {})
			g := lsptest.NewDefaultGLSPTestCtx(t)
			_, err := h.initialize(g, &protocol.InitializeParams{InitializationOptions: transportObject{"assistantHost": "desktop"}})
			require.NoError(t, err)
			defer func() { require.NoError(t, h.shutdown(g)) }()
			req := *g
			req.Method = "camber/primary/attach"
			req.Params = []byte(`{"endpoint":"test"}`)
			_, _, _, err = h.Handle(&req)
			require.NoError(t, err)
			req = *g
			req.Method = "camber/primary/request"
			req.Params = []byte(`{"endpoint":"test","method":"camber/conversation/open","params":{"conversationId":"existing","intent":"view"}}`)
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
	agent := fixtureBinary(t, ctx, dir, "CAMBER_OWNED_AGENT_BIN", "agent", "../../../camber-cli/testdata/owned-agent")
	counter := filepath.Join(dir, "calls")
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
	cfg, err := json.Marshal(transportObject{"agent_servers": transportObject{"fixture-agent": transportObject{"type": "custom", "command": agent, "args": []string{"--counter", counter, "--history-dir", dir}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(os.Getenv("CAMBER_ASSISTANT_CONFIG_PATH"), cfg, 0600))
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
	t.Setenv("CAMBER_ACP_NAV_DB_PATH", filepath.Join(dir, "profile", "nav.db"))
	t.Setenv("CAMBER_REMOTE_ACCESS_STATE", filepath.Join(dir, "remote.json"))
	t.Setenv("CAMBER_ASSISTANT_CONFIG_PATH", filepath.Join(dir, "assistant.json"))
	h := New()
	h.electWriter = electTestWriter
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
