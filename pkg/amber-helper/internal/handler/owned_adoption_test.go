package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/internal/handler/acpnav"
	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
	"github.com/google/uuid"
	rpc "github.com/sourcegraph/jsonrpc2"
	"github.com/stretchr/testify/require"
)

type transportObject = map[string]any
type framedPipes struct {
	io.Reader
	io.WriteCloser
}

type transportProbe struct {
	overviewRevision atomic.Int64
	workspaceChanges chan methods.WorkspaceChangedParams
	terminalWrites   chan methods.RemoteTerminalDidWriteParams
	conn             *rpc.Conn
	rows             chan methods.ConversationDeliveryV2
	legacy           chan string
	opened           chan string
	authProgress     chan string
	agentChanges     chan methods.ConversationAgentDidChange
}

func probeTransport(ctx context.Context, stream rpc.ObjectStream) *transportProbe {
	p := &transportProbe{workspaceChanges: make(chan methods.WorkspaceChangedParams, 32), terminalWrites: make(chan methods.RemoteTerminalDidWriteParams, 128), rows: make(chan methods.ConversationDeliveryV2, 512), legacy: make(chan string, 512), opened: make(chan string, 1), authProgress: make(chan string, 16), agentChanges: make(chan methods.ConversationAgentDidChange, 128)}
	deliver := func(raw json.RawMessage) (any, error) {
		var delivery struct {
			SubscriptionID string
			Event          methods.ConversationEventV2
			Events         []methods.ConversationEventV2
		}
		if err := json.Unmarshal(raw, &delivery); err != nil {
			return nil, err
		}
		if delivery.Events == nil {
			p.rows <- methods.ConversationDeliveryV2{SubscriptionID: delivery.SubscriptionID, Event: delivery.Event}
			return transportObject{}, nil
		}
		var seq int64
		for _, event := range delivery.Events {
			p.rows <- methods.ConversationDeliveryV2{SubscriptionID: delivery.SubscriptionID, Event: event}
			seq = event.Seq
		}
		return methods.ConversationBatchAck{AppliedSeq: seq}, nil
	}
	p.conn = rpc.NewConn(ctx, stream, rpc.HandlerWithError(func(_ context.Context, _ *rpc.Conn, r *rpc.Request) (any, error) {
		switch r.Method {
		case methods.ConversationOverviewDidChangeMethod:
			var change methods.ConversationOverviewDidChange
			if err := json.Unmarshal(*r.Params, &change); err != nil {
				return nil, err
			}
			p.overviewRevision.Store(change.Revision)
		case methods.WorkspaceFilesDidChangeMethod:
			var change methods.WorkspaceChangedParams
			if err := json.Unmarshal(*r.Params, &change); err != nil {
				return nil, err
			}
			p.workspaceChanges <- change
		case methods.RemoteTerminalDidWriteMethod:
			var write methods.RemoteTerminalDidWriteParams
			if err := json.Unmarshal(*r.Params, &write); err != nil {
				return nil, err
			}
			p.terminalWrites <- write
		case methods.ConversationAgentDidChangeMethod:
			var change methods.ConversationAgentDidChange
			if err := json.Unmarshal(*r.Params, &change); err != nil {
				return nil, err
			}
			p.agentChanges <- change
		case methods.DesktopAppOpenConversationMethod:
			var target methods.DesktopAppOpenConversationParams
			if err := json.Unmarshal(*r.Params, &target); err != nil {
				return nil, err
			}
			p.opened <- target.ConversationID
		case "amber/primary/deliver":
			var envelope struct {
				Method string
				Params json.RawMessage
			}
			if err := json.Unmarshal(*r.Params, &envelope); err != nil {
				return nil, err
			}
			if envelope.Method == methods.ConversationDidAppendMethod {
				return deliver(envelope.Params)
			} else if envelope.Method == methods.JSONRPCNotifyMethod {
				var update struct {
					Message struct {
						Method string
						Params struct{ Message string }
					}
				}
				if err := json.Unmarshal(envelope.Params, &update); err != nil {
					return nil, err
				}
				if update.Message.Method == "authenticate/update" {
					p.authProgress <- update.Message.Params.Message
				}
			}
		case methods.ConversationDidAppendMethod:
			return deliver(*r.Params)
		case methods.JSONRPCNotifyMethod, methods.ACPApprovalsDidChangeMethod:
			p.legacy <- r.Method
		}
		return transportObject{}, nil
	}))
	return p
}

func startFramedHelper(t *testing.T, ctx context.Context, opts transportObject) (*transportProbe, transportObject, error) {
	t.Helper()
	bin := identity.Getenv("AMBER_HELPER_BIN")
	require.NotEmpty(t, bin)
	cmd := exec.CommandContext(ctx, bin)
	cmd.Stderr = os.Stderr
	// Isolate macOS app cache and user state even when the test inherits a
	// running desktop's launch environment.
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_STATE_HOME="+home, "XDG_CONFIG_HOME="+home, "XDG_CACHE_HOME="+home, "AMBER_CONTROL_DIR="+home)
	in, err := cmd.StdinPipe()
	require.NoError(t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	p := probeTransport(ctx, rpc.NewBufferedStream(framedPipes{out, in}, rpc.VSCodeObjectCodec{}))
	t.Cleanup(func() { _ = p.conn.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	var init transportObject
	err = p.conn.Call(ctx, "initialize", transportObject{"capabilities": transportObject{}, "initializationOptions": opts}, &init)
	return p, init, err
}

// TestOwnedAdoption boots real stdio helpers on one private, pre-owned nav DB.
func TestOwnedAdoption(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for name, file := range map[string]string{"AMBER_ASSISTANT_CONFIG_PATH": "assistant-v2.json", "AMBER_ACP_NAV_DB_PATH": "nav.db", "AMBER_REMOTE_ACCESS_STATE": "remote.json", "AMBER_SHELL_ENV_CACHE_PATH": "shell.json"} {
		t.Setenv(name, filepath.Join(root, file))
	}
	t.Setenv("AMBER_HELPER_BIN", fixtureBinary(t, ctx, root, "AMBER_HELPER_BIN", "helper", "../../../../cmd/amber-helper"))
	agent := fixtureBinary(t, ctx, root, "AMBER_OWNED_AGENT_BIN", "agent", "../../../amber-cli/testdata/owned-agent")
	path := identity.Getenv("AMBER_ACP_NAV_DB_PATH")
	store, err := acpnav.Open(ctx, path)
	require.NoError(t, err)
	require.NoError(t, store.Close())
	db, err := sql.Open("sqlite3", path)
	require.NoError(t, err)
	defer db.Close()
	seed, err := os.ReadFile("../../../amber-cli/testdata/legacy-nav/seed.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(seed))
	require.NoError(t, err)
	counter := filepath.Join(root, "calls")
	write := func(path string, v any) {
		t.Helper()
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0600))
	}
	configure := func(load bool) {
		args := []string{"--counter", counter, "--gate-dir", root}
		if load {
			args = append(args, "--history-dir", root)
		}
		cfg := transportObject{"type": "custom", "command": agent, "args": args}
		write(identity.Getenv("AMBER_ASSISTANT_CONFIG_PATH"), transportObject{"agent_servers": transportObject{"fixture-agent": cfg, "handoff-agent": cfg}})
	}
	update := transportObject{"sessionUpdate": "agent_message_chunk", "content": transportObject{"type": "text", "text": "native answer"}, "_meta": transportObject{"sourceTime": "2026-08-01T09:11:00Z"}}
	for _, sid := range []string{"native-17", "target-3", "archive-9", "cli-1"} {
		updates := []transportObject{update}
		if sid == "archive-9" {
			updates = nil
		}
		write(filepath.Join(root, sid+".session.json"), transportObject{"cwd": "/fixture/project", "updates": updates})
	}
	_, err = db.Exec("INSERT INTO conversations(id,workspace_path,agent_server,session_id,cwd,created_at,touched_at) SELECT 'cli-cold',workspace_path,agent_server,'cli-1',cwd,created_at,touched_at FROM conversations WHERE id='legacy-native'")
	require.NoError(t, err)
	opts := transportObject{"assistantHost": "desktop"}
	var n int
	stop := func(p *transportProbe) { require.NoError(t, p.conn.Call(ctx, "shutdown", nil, nil)) }
	var helper *transportProbe
	var storeID string
	boot := func() {
		var init transportObject
		helper, init, err = startFramedHelper(t, ctx, opts)
		require.NoError(t, err)
		storeID = init["capabilities"].(map[string]any)["experimental"].(map[string]any)["conversation"].(map[string]any)["storeId"].(string)
		require.NoError(t, helper.conn.Call(ctx, "amber/primary/attach", transportObject{"endpoint": "adoption"}, nil))
	}
	call := func(m string, p any, out any) error {
		return helper.conn.Call(ctx, "amber/primary/request", transportObject{"endpoint": "adoption", "method": m, "params": p}, out)
	}
	open := func(id, intent string) (out methods.ConversationOpenResult, err error) {
		err = call(methods.ConversationOpenMethod, methods.ConversationOpen{ConversationID: id, Intent: intent}, &out)
		return
	}
	page := func(id string) methods.ConversationSubscriptionV2 {
		var p methods.ConversationSubscriptionV2
		sub := uuid.NewString()
		require.NoError(t, call(methods.ConversationSubscribeV2Method, methods.ConversationSubscribeV2{ConversationSubscribe: methods.ConversationSubscribe{ConversationID: id, SubscriptionID: sub}, StoreID: storeID}, &p))
		require.NoError(t, call(methods.ConversationUnsubscribeMethod, methods.ConversationUnsubscribe{SubscriptionID: sub}, nil))
		return p
	}
	code := func(err error, want int64) {
		t.Helper()
		var wire *rpc.Error
		require.ErrorAs(t, err, &wire)
		require.EqualValues(t, want, wire.Code)
	}
	untouched := func() {
		var rows int
		require.NoError(t, db.QueryRow("SELECT count(*) FROM conversation_events WHERE conversation_id='legacy-native'").Scan(&rows))
		require.Zero(t, rows)
		var session, title string
		require.NoError(t, db.QueryRow("SELECT session_id,title FROM conversations WHERE id='legacy-native'").Scan(&session, &title))
		require.Equal(t, "native-17", session)
		require.Equal(t, "Native history", title)
	}
	configure(false)
	require.NoError(t, db.Close())
	boot()
	db, err = sql.Open("sqlite3", acpnav.DesktopStorePath(path))
	require.NoError(t, err)
	defer db.Close()
	_, err = open("legacy-native", "view")
	code(err, -32601)
	untouched()
	stop(helper)
	configure(true)
	boot()
	_, err = db.Exec("INSERT INTO metadata(key,value) VALUES('control/conversation/legacy-native','{\"status\":\"running\"}')")
	require.NoError(t, err)
	_, err = open("legacy-native", "view")
	code(err, -32040)
	require.Contains(t, err.Error(), "active")
	untouched()
	_, err = db.Exec("DELETE FROM metadata WHERE key='control/conversation/legacy-native'")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "load-auth.required"), nil, 0600))
	_, err = open("legacy-native", "view")
	code(err, -32000)
	untouched()
	require.NoError(t, os.Remove(filepath.Join(root, "load-auth.required")))
	count := func(method string) int {
		raw, err := os.ReadFile(counter)
		require.NoError(t, err)
		return bytes.Count(raw, []byte(`"method":"`+method+`"`))
	}
	before := count("session/load")
	out, err := open("legacy-native", "view")
	require.NoError(t, err)
	require.NotNil(t, out.Binding)
	require.Equal(t, "native-17", out.Binding.SessionID)
	original := page("legacy-native")
	require.NotEmpty(t, original.Events)
	var replay int
	for _, e := range original.Events {
		if e.Kind == "acp" {
			replay++
			require.Contains(t, string(e.Data), "native answer")
			require.Contains(t, string(e.Data), "2026-08-01T09:11:00Z")
		}
	}
	require.Equal(t, 1, replay)
	_, err = open("legacy-native", "view")
	require.NoError(t, err)
	require.Equal(t, before+1, count("session/load"))
	draft, err := open("legacy-sessionless", "view")
	require.NoError(t, err)
	require.Nil(t, draft.Binding)
	preview, err := open("legacy-archived", "inspect")
	require.NoError(t, err)
	require.True(t, preview.ReadOnly)
	require.Equal(t, "empty", preview.State.HistoryState)
	require.NotEmpty(t, page("legacy-archived").Events)
	var touched string
	require.NoError(t, db.QueryRow("SELECT touched_at FROM conversations WHERE id='legacy-archived' AND archived=1").Scan(&touched))
	require.Equal(t, "2026-08-01T09:25:00Z", touched)
	_, err = open("legacy-archived", "view")
	code(err, -32040)
	// Exercise one frozen + one active leg, retaining the most recent fixture boundary.
	_, err = db.Exec("DELETE FROM conversation_legs WHERE handoff_id='legacy-handoff-1'")
	require.NoError(t, err)
	_, err = open("legacy-multileg", "view")
	require.NoError(t, err)
	var legs int
	for _, e := range page("legacy-multileg").Events {
		if e.Kind == "legacyLeg" {
			legs++
			require.Contains(t, string(e.Data), "middle leg answer")
		}
	}
	require.Equal(t, 1, legs)
	// A persisted draft can change agents only with the expected source. The first
	// send to a new draft binds the stable nav ID. Retrying the command runs no second prompt.
	switchParams := transportObject{"intent": "draft", "conversationId": "legacy-sessionless", "agentServer": "changed-agent", "expectedDraftAgentServer": "fixture-agent"}
	require.NoError(t, call(methods.ConversationOpenMethod, switchParams, nil))
	code(call(methods.ConversationOpenMethod, switchParams, nil), -32040)
	switchParams["agentServer"] = "fixture-agent"
	switchParams["expectedDraftAgentServer"] = "changed-agent"
	require.NoError(t, call(methods.ConversationOpenMethod, switchParams, nil))
	require.NoError(t, call(methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": "new-draft", "agentServer": "fixture-agent", "cwd": root}, nil))
	var ack, again methods.ConversationAck
	send := transportObject{"conversationId": "new-draft", "commandId": uuid.NewString(), "dispatch": "start", "text": "hello", "content": []transportObject{{"type": "text", "text": "hello"}}}
	require.NoError(t, call(methods.ConversationSendBlocksMethod, send, &ack))
	require.NoError(t, call(methods.ConversationSendBlocksMethod, send, &again))
	require.Equal(t, ack, again)
	require.Eventually(t, func() bool {
		var n int
		err := db.QueryRow("SELECT count(*) FROM conversation_events WHERE conversation_id='new-draft' AND kind='turnEnded' AND json_extract(data_json,'$.status')='completed'").Scan(&n)
		return err == nil && n == 1
	}, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, 1, count("session/new"))
	require.Equal(t, 1, count("session/prompt"))
	// The CLI acquires the adoption reservation before the first frame is published.
	gate := filepath.Join(root, "load-replay.hold")
	if err := os.Remove(filepath.Join(root, "load-replay.reached")); err != nil {
		require.True(t, os.IsNotExist(err))
	}
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	loads := count("session/load")
	cli := transportObject{"command": "chat.send", "args": transportObject{"conversationId": "cli-cold", "requestId": "legacy-request", "text": "cli hello"}}
	var receipt, retried transportObject
	result := make(chan error, 2)
	go func() { result <- helper.conn.Call(ctx, methods.ControlDispatchMethod, cli, &receipt) }()
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, "load-replay.reached")); return err == nil }, 5*time.Second, 10*time.Millisecond)
	go func() { _, err := open("cli-cold", "view"); result <- err }()
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversation_events WHERE conversation_id='cli-cold'").Scan(&n))
	require.Zero(t, n)
	require.NoError(t, os.Remove(gate))
	require.NoError(t, <-result)
	require.NoError(t, <-result)
	require.Equal(t, "cli-cold/legacy-request", receipt["turnId"])
	require.NoError(t, helper.conn.Call(ctx, methods.ControlDispatchMethod, cli, &retried))
	require.Equal(t, receipt, retried)
	require.Equal(t, loads+1, count("session/load"))
	require.Eventually(t, func() bool { return count("session/prompt") == 2 }, time.Second, 10*time.Millisecond)
	sub := uuid.NewString()
	require.NoError(t, call(methods.ConversationSubscribeV2Method, transportObject{"conversationId": "new-draft", "subscriptionId": sub, "storeId": storeID, "afterSeq": 0}, nil))
	presence := transportObject{"subscriptionId": sub, "visible": true, "focused": true}
	require.NoError(t, call(methods.ConversationSetPresenceMethod, presence, nil))
	require.NoError(t, call(methods.ConversationUnsubscribeMethod, methods.ConversationUnsubscribe{SubscriptionID: sub}, nil))
	require.NoError(t, call(methods.ConversationSetPresenceMethod, presence, nil))
	// Stage on an idle source and commit only when the target's first send succeeds.
	origin, err := open("new-draft", "view")
	require.NoError(t, err)
	require.NotNil(t, origin.Binding)
	head := page("new-draft").HeadSeq
	handoff := transportObject{"conversationId": "new-draft", "commandId": uuid.NewString(), "expectedLeg": origin.Binding.LegID, "targetAgentServer": "handoff-agent", "sourceHeadSeq": head, "snapshot": transportObject{"schemaVersion": 1, "events": []any{}, "turns": []any{}, "plan": nil, "context": transportObject{"type": "text", "text": "<amber-handoff>fixture</amber-handoff>"}}}
	require.NoError(t, call(methods.ConversationStageHandoffMethod, handoff, &ack))
	require.NoError(t, call(methods.ConversationStageHandoffMethod, handoff, &again))
	require.Equal(t, ack, again)
	send["commandId"] = uuid.NewString()
	require.NoError(t, call(methods.ConversationSendBlocksMethod, send, &ack))
	require.Eventually(t, func() bool {
		var ended int
		err := db.QueryRow("SELECT count(*) FROM conversation_events WHERE conversation_id='new-draft' AND kind='turnEnded' AND json_extract(data_json,'$.status')='completed'").Scan(&ended)
		return err == nil && ended == 2
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversation_legs WHERE conversation_id='new-draft' AND target_agent_server='handoff-agent' AND committed=1").Scan(&n))
	require.Equal(t, 1, n)
	for _, raw := range []string{methods.ACPLoadSessionMethod, methods.ACPPromptMethod, methods.ACPNewSessionMethod} {
		code(helper.conn.Call(ctx, raw, transportObject{}, nil), -32601)
	}
	stop(helper)
	boot()
	_, err = open("legacy-native", "view")
	require.NoError(t, err)
	after := page("legacy-native")
	require.Equal(t, original.HeadSeq, after.HeadSeq)
	require.Equal(t, original.Events, after.Events)
	stop(helper)
}

func fixtureBinary(t *testing.T, ctx context.Context, root, env, name, pkg string) string {
	t.Helper()
	if v := identity.Getenv(env); v != "" {
		if !filepath.IsAbs(v) && identity.Getenv("TEST_SRCDIR") != "" {
			v = filepath.Join(identity.Getenv("TEST_SRCDIR"), v)
		}
		abs, err := filepath.Abs(v)
		require.NoError(t, err)
		return abs
	}
	dest := filepath.Join(root, name)
	out, err := exec.CommandContext(ctx, "go", "build", "-tags=fts5", "-o", dest, pkg).CombinedOutput()
	require.NoError(t, err, "%s", out)
	return dest
}

// Exercise both binaries through their real desktop stdio transports. The main
// process owns its checkpoint and shutdown before the byte baseline is taken.
func TestDesktopCopyUpgradeWithMainHelper(t *testing.T) {
	baseline := identity.Getenv("AMBER_BASELINE_HELPER_BIN")
	if baseline == "" {
		t.Skip("set AMBER_BASELINE_HELPER_BIN to the main helper")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	root := t.TempDir()
	source := filepath.Join(root, "legacy.db")
	for key, path := range map[string]string{"AMBER_ACP_NAV_DB_PATH": source, "AMBER_ASSISTANT_CONFIG_PATH": filepath.Join(root, "assistant.json"), "AMBER_REMOTE_ACCESS_STATE": filepath.Join(root, "remote.json"), "AMBER_SHELL_ENV_CACHE_PATH": filepath.Join(root, "shell.json")} {
		t.Setenv(key, path)
	}
	candidate := fixtureBinary(t, ctx, root, "AMBER_HELPER_BIN", "helper", "../../../../cmd/amber-helper")
	agent := fixtureBinary(t, ctx, root, "AMBER_OWNED_AGENT_BIN", "agent", "../../../amber-cli/testdata/owned-agent")
	cfg, err := json.Marshal(transportObject{"agent_servers": transportObject{"fixture": transportObject{"type": "custom", "command": agent, "args": []string{"--history-dir", root, "--counter", filepath.Join(root, "calls")}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(identity.Getenv("AMBER_ASSISTANT_CONFIG_PATH"), cfg, 0600))
	const id = "upgrade-oracle"
	opts := transportObject{"assistantHost": "desktop"}
	var original methods.ACPNavState
	t.Run("seed with main", func(t *testing.T) {
		t.Setenv("AMBER_HELPER_BIN", baseline)
		helper, _, err := startFramedHelper(t, ctx, opts)
		require.NoError(t, err)
		seed := methods.ACPNavConversation{ID: id, AgentServer: "fixture", Title: "Original oracle history", Cwd: root, WorkspacePath: root, SessionID: "session-77"}
		require.NoError(t, helper.conn.Call(ctx, methods.ACPNavUpsertConversationMethod, methods.ACPNavUpsertConversationParams{Conversation: seed}, nil))
		require.NoError(t, helper.conn.Call(ctx, methods.ACPNavListMethod, transportObject{}, &original))
		require.Len(t, original.Conversations, 1)
		require.NoError(t, helper.conn.Call(ctx, "shutdown", nil, nil))
	})
	hashes := func() map[string][32]byte {
		out := map[string][32]byte{}
		files, err := filepath.Glob(source + "*")
		require.NoError(t, err)
		for _, file := range files {
			if file == filepath.Dir(acpnav.DesktopStorePath(source)) {
				continue
			}
			raw, err := os.ReadFile(file)
			require.NoError(t, err)
			out[filepath.Base(file)] = sha256.Sum256(raw)
		}
		return out
	}
	before := hashes()
	require.Contains(t, before, filepath.Base(source))
	history, err := json.Marshal(transportObject{"cwd": root, "updates": []any{transportObject{"sessionUpdate": "agent_message_chunk", "content": transportObject{"type": "text", "text": "Original fixture answer"}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "session-77.session.json"), history, 0600))
	t.Run("adopt and send on copy", func(t *testing.T) {
		t.Setenv("AMBER_HELPER_BIN", candidate)
		h, _, err := startFramedHelper(t, ctx, opts)
		require.NoError(t, err)
		require.NoError(t, h.conn.Call(ctx, "amber/primary/attach", transportObject{"endpoint": "copy-test"}, nil))
		call := func(m string, params any, result any) error {
			return h.conn.Call(ctx, "amber/primary/request", transportObject{"endpoint": "copy-test", "method": m, "params": params}, result)
		}
		var opened methods.ConversationOpenResult
		require.NoError(t, call(methods.ConversationOpenMethod, methods.ConversationOpen{ConversationID: id, Intent: "view"}, &opened))
		require.NotNil(t, opened.Binding)
		require.Equal(t, "session-77", opened.Binding.SessionID)
		require.NoError(t, call(methods.ConversationSendBlocksMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "dispatch": "start", "text": "new turn on copy", "content": []any{transportObject{"type": "text", "text": "new turn on copy"}}}, nil))
		db, err := sql.Open("sqlite3", acpnav.DesktopStorePath(source))
		require.NoError(t, err)
		defer db.Close()
		require.Eventually(t, func() bool {
			var n int
			return db.QueryRow("SELECT count(*) FROM conversation_events WHERE conversation_id=? AND kind='turnEnded' AND json_extract(data_json,'$.status')='completed'", id).Scan(&n) == nil && n == 1
		}, 10*time.Second, 20*time.Millisecond)
		require.NoError(t, h.conn.Call(ctx, "shutdown", nil, nil))
	})
	require.Equal(t, before, hashes(), "legacy database, WAL, SHM and siblings after candidate shutdown")
	t.Run("reopen with main", func(t *testing.T) {
		t.Setenv("AMBER_HELPER_BIN", baseline)
		h, _, err := startFramedHelper(t, ctx, opts)
		require.NoError(t, err)
		var got methods.ACPNavState
		require.NoError(t, h.conn.Call(ctx, methods.ACPNavListMethod, transportObject{}, &got))
		require.Equal(t, original.Conversations, got.Conversations)
		require.NoError(t, h.conn.Call(ctx, "shutdown", nil, nil))
	})
}
