//go:build integration

package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	rpc "github.com/sourcegraph/jsonrpc2"
	wsrpc "github.com/sourcegraph/jsonrpc2/websocket"
	"github.com/stretchr/testify/require"
)

func pairTransport(t *testing.T, ctx context.Context, p *transportProbe, origin string) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	post := func(path string, body any) map[string]string {
		raw, err := json.Marshal(body)
		require.NoError(t, err)
		resp, err := client.Post(origin+path, "application/json", bytes.NewReader(raw))
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, 200, resp.StatusCode)
		var result map[string]any
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&result))
		fields := map[string]string{}
		for k, v := range result {
			fields[k], _ = v.(string)
		}
		return fields
	}
	var code methods.RemoteAccessPairingCode
	require.NoError(t, p.conn.Call(ctx, methods.RemoteAccessCreatePairingCodeMethod, transportObject{}, &code))
	attempt := post("/api/pair", transportObject{"code": code.Code, "deviceName": "integration phone"})
	require.NoError(t, p.conn.Call(ctx, methods.RemoteAccessConfirmPairingMethod, transportObject{"pairingId": attempt["pairingId"], "code": attempt["confirmationCode"]}, nil))
	device := post("/api/pair/complete", transportObject{"attemptToken": attempt["attemptToken"]})
	post("/api/session", transportObject{"deviceToken": device["deviceToken"]})
	return client
}

func dialTransport(t *testing.T, ctx context.Context, client *http.Client, origin, version, store string, want int) *transportProbe {
	t.Helper()
	resp, err := client.Get(origin + "/api/ws-ticket")
	require.NoError(t, err)
	defer resp.Body.Close()
	var ticket struct {
		Ticket                 string
		ConversationCapability *methods.ConversationCapability
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&ticket))
	require.NotEmpty(t, ticket.Ticket)
	require.NotNil(t, ticket.ConversationCapability)
	require.Equal(t, methods.NewConversationCapability(store), *ticket.ConversationCapability)
	ws, upgrade, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(origin, "http")+"/api/ws?ticket="+ticket.Ticket+"&conversationProtocol="+version, nil)
	require.NotNil(t, upgrade)
	defer upgrade.Body.Close()
	require.Equal(t, want, upgrade.StatusCode)
	if want != 101 {
		require.Error(t, err)
		return nil
	}
	require.NoError(t, err)
	p := probeTransport(ctx, wsrpc.NewObjectStream(ws))
	t.Cleanup(func() { _ = p.conn.Close() })
	return p
}

func enableTestPairing(t *testing.T, ctx context.Context, p *transportProbe) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())
	require.NoError(t, p.conn.Call(ctx, methods.RemoteAccessEnableMethod, methods.RemoteAccessEnableParams{Bind: "loopback", Port: port}, nil))
	return fmt.Sprintf("http://127.0.0.1:%d", port)
}

func TestOwnedSidecarTransport(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	for name, file := range map[string]string{"CAMBER_ASSISTANT_CONFIG_PATH": "assistant.json", "CAMBER_ACP_NAV_DB_PATH": "nav.db", "CAMBER_REMOTE_ACCESS_STATE": "remote.json", "CAMBER_LOCAL_INFERENCE_MODELS_DIR": "models", "CAMBER_SHELL_ENV_CACHE_PATH": "shell.json"} {
		t.Setenv(name, filepath.Join(root, file))
	}
	t.Run("default owns conversations", func(t *testing.T) {
		p, init, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop"})
		require.NoError(t, err)
		require.Contains(t, init["capabilities"], "experimental")
		origin := enableTestPairing(t, ctx, p)
		phone := dialTransport(t, ctx, pairTransport(t, ctx, p, origin), origin, "2", init["capabilities"].(map[string]any)["experimental"].(map[string]any)["conversation"].(map[string]any)["storeId"].(string), 101)
		require.NoError(t, phone.conn.Call(ctx, methods.ACPNavListMethod, transportObject{}, nil))
		for _, client := range []*transportProbe{p, phone} {
			path := t.TempDir()
			require.NoError(t, p.conn.Call(ctx, methods.ACPNavUpsertProjectMethod, methods.ACPNavUpsertProjectParams{Path: path, Name: "temporary"}, nil))
			var result methods.ACPNavState
			require.NoError(t, client.conn.Call(ctx, methods.ACPNavRemoveProjectMethod, methods.ACPNavRemoveProjectParams{Path: path}, &result))
			for _, project := range result.Projects {
				require.NotEqual(t, path, project.Path)
			}
		}
		require.NoError(t, p.conn.Call(ctx, "camber/primary/attach", transportObject{"endpoint": "old"}, nil))
		require.FileExists(t, acpnav.DesktopStorePath(filepath.Join(root, "nav.db"))+".owned.lock")
		db, err := sql.Open("sqlite3", acpnav.DesktopStorePath(filepath.Join(root, "nav.db")))
		require.NoError(t, err)
		defer db.Close()
		var n int
		require.NoError(t, db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name LIKE 'owned_%'").Scan(&n))
		require.Positive(t, n)
		require.NoError(t, p.conn.Call(ctx, "shutdown", nil, nil))
	})
	t.Run("default desktop store", func(t *testing.T) {
		t.Setenv("CAMBER_ACP_NAV_DB_PATH", "")
		p, init, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop"})
		require.NoError(t, err)
		require.Contains(t, init["capabilities"], "experimental")
		require.NoError(t, p.conn.Call(ctx, "shutdown", nil, nil))
	})
	fixture := filepath.Join(root, "owned-agent")
	output, err := exec.CommandContext(ctx, "go", "build", "-tags=fts5", "-o", fixture, "../../../camber-cli/testdata/owned-agent").CombinedOutput()
	require.NoError(t, err, "%s", output)
	counter := filepath.Join(root, "calls.jsonl")
	config := transportObject{"agent_servers": transportObject{"owned-fixture": transportObject{"type": "custom", "command": fixture, "args": []string{"--counter", counter, "--history-dir", root, "--gate-dir", root}}}}
	raw, err := json.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "assistant.json"), raw, 0600))
	store, err := acpnav.OpenOwned(ctx, acpnav.DesktopStorePath(filepath.Join(root, "nav.db")))
	require.NoError(t, err)
	nav := acpnav.NewServer()
	nav.SetStore(store)
	for i, id := range []string{"demo", "unrelated", "local-only"} {
		sid := fmt.Sprintf("session-%d", i+1)
		history, err := json.Marshal(transportObject{"cwd": root, "updates": []any{}})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, sid+".json"), history, 0600))
		agent := "owned-fixture"
		if id == "local-only" {
			agent = methods.LocalAgentServerName
		}
		require.NoError(t, nav.CreateOwnedSeed(ctx, methods.ACPNavConversation{ID: id, AgentServer: agent, SessionID: sid, WorkspacePath: root, Cwd: root}, sid, nil))
	}
	require.NoError(t, store.Close())
	p, init, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop"})
	require.NoError(t, err)
	cap := init["capabilities"].(map[string]any)["experimental"].(map[string]any)["conversation"].(map[string]any)
	storeID := cap["storeId"].(string)
	require.EqualValues(t, 2, cap["protocolVersion"])
	origin := enableTestPairing(t, ctx, p)
	client := pairTransport(t, ctx, p, origin)
	dialTransport(t, ctx, client, origin, "1", storeID, 426)
	dial := func() *transportProbe { return dialTransport(t, ctx, client, origin, "2", storeID, 101) }
	first, second, other := dial(), dial(), dial()
	sub := "51d7d31b-0adb-497b-bb5f-050ab4f29302"
	subscribe := func(phone *transportProbe, id string, seq int64) methods.ConversationSubscriptionV2 {
		var page methods.ConversationSubscriptionV2
		require.NoError(t, phone.conn.Call(ctx, methods.ConversationSubscribeV2Method, transportObject{"storeId": storeID, "conversationId": id, "batchDelivery": true, "subscriptionId": sub, "afterSeq": seq}, &page))
		require.NoError(t, phone.conn.Call(ctx, methods.ConversationActivateSubscriptionMethod, transportObject{"subscriptionId": sub}, nil))
		return page
	}
	subscribe(first, "demo", 0)
	subscribe(second, "demo", 0)
	subscribe(other, "unrelated", 0)
	require.NoError(t, p.conn.Call(ctx, "camber/primary/attach", transportObject{"endpoint": "window-a"}, nil))
	call := func(method string, params any, out any) error {
		return p.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "window-a", "method": method, "params": params}, out)
	}
	require.NoError(t, call(methods.ConversationSubscribeV2Method, transportObject{"storeId": storeID, "conversationId": "demo", "batchDelivery": true, "subscriptionId": sub, "afterSeq": 0}, nil))
	require.NoError(t, call(methods.ConversationActivateSubscriptionMethod, transportObject{"subscriptionId": sub}, nil))
	require.Error(t, first.conn.Call(ctx, methods.ACPNewSessionMethod, transportObject{}, nil))
	const prompt = "fixture long approval"
	command := transportObject{"conversationId": "demo", "commandId": "d01962b1-37bd-48b6-90eb-a45475cabf78", "dispatch": "start", "text": prompt, "content": []transportObject{{"type": "text", "text": prompt}}}
	gate := filepath.Join(root, "prompt-received.hold")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	var ack, retry methods.ConversationAck
	require.NoError(t, call(methods.ConversationSendBlocksMethod, command, &ack))
	follower, peerInit, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "editor"})
	require.NoError(t, err)
	require.Equal(t, init, peerInit)
	require.NoError(t, follower.conn.Call(ctx, "camber/primary/attach", transportObject{"endpoint": "window-a"}, nil))
	var wire *rpc.Error
	refusal := follower.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "window-a", "method": methods.ConversationSubscribeV2Method, "params": transportObject{"storeId": storeID, "conversationId": "local-only", "batchDelivery": true, "subscriptionId": sub, "afterSeq": 0}}, nil)
	require.ErrorAs(t, refusal, &wire)
	require.EqualValues(t, -32040, wire.Code)
	require.JSONEq(t, `{"reason":"NOT_FOUND"}`, string(*wire.Data))
	pageParams := methods.ConversationReadTurns{StoreID: storeID, ConversationID: "local-only", Turns: 1}
	refusal = follower.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "window-a", "method": methods.ConversationReadTurnsMethod, "params": pageParams}, nil)
	require.ErrorAs(t, refusal, &wire)
	require.JSONEq(t, `{"reason":"NOT_FOUND"}`, string(*wire.Data))
	pageParams.ConversationID = "demo"
	pageParams.StartSeq = 2
	var tail methods.ConversationTurnPage
	require.NoError(t, first.conn.Call(ctx, methods.ConversationReadTurnsMethod, pageParams, &tail))
	require.NotEmpty(t, tail.Events)
	require.EqualValues(t, 2, tail.Events[0].Seq)
	invalid := call(methods.ConversationSendBlocksMethod, transportObject{"conversationId": "missing", "spoofed": true}, nil)
	require.ErrorAs(t, invalid, &wire)
	require.EqualValues(t, -32602, wire.Code)
	forward := func() error {
		return follower.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "window-a", "method": methods.ConversationSendBlocksMethod, "params": command}, &retry)
	}
	require.NoError(t, forward())
	require.Equal(t, ack, retry)
	next := func(phone *transportProbe, seq int64) methods.ConversationEventV2 {
		select {
		case d := <-phone.rows:
			require.Equal(t, "demo", d.Event.ConversationID)
			require.Equal(t, seq, d.Event.Seq)
			return d.Event
		case <-ctx.Done():
			t.Fatal("timeout waiting for row", seq)
			return methods.ConversationEventV2{}
		}
	}
	next(first, 1)
	require.NoError(t, first.conn.Call(ctx, methods.ConversationUnsubscribeMethod, transportObject{"subscriptionId": sub}, nil))
	require.NoError(t, first.conn.Close())
	require.NoError(t, os.Remove(gate))
	var head int64
	for seq := int64(1); ; seq++ {
		event := next(second, seq)
		require.Equal(t, event, next(p, seq))
		if event.Kind == "approvalRequested" {
			var approval methods.ConversationApprovalRequested
			require.NoError(t, json.Unmarshal(event.Data, &approval))
			card := approval.Approval
			answer := methods.ConversationRespond{ConversationCommand: methods.ConversationCommand{ConversationID: "demo", CommandID: "936406ba-8daa-48f8-887c-577014f03277"}, RequestSeq: seq, Answer: methods.ACPApprovalsRespondParams{Kind: card.Kind, AgentServer: card.AgentServer, SessionID: card.SessionID, ID: card.ID, OptionID: "allow"}}
			require.NoError(t, second.conn.Call(ctx, methods.ConversationRespondMethod, answer, nil))
		}
		if event.Kind == "turnEnded" {
			head = seq
			require.Contains(t, string(event.Data), "completed")
			break
		}
	}
	require.Greater(t, head, int64(128))
	resumed := dial()
	page := subscribe(resumed, "demo", 1)
	cursor := int64(1)
	for _, e := range page.Events {
		cursor++
		require.Equal(t, cursor, e.Seq)
	}
	for cursor < head {
		cursor++
		next(resumed, cursor)
	}
	select {
	case row := <-other.rows:
		t.Fatalf("unrelated delivery %d", row.Event.Seq)
	default:
	}
	for _, probe := range []*transportProbe{p, second, other} {
		select {
		case method := <-probe.legacy:
			t.Fatalf("legacy session broadcast %s", method)
		default:
		}
	}
	calls, err := os.ReadFile(counter)
	require.NoError(t, err)
	require.Equal(t, 1, bytes.Count(calls, []byte(`"session/prompt"`)))
	t.Logf("one fixture prompt, contiguous rows 1..%d, resumed from 1", head)
	require.NoError(t, p.conn.Call(ctx, "shutdown", nil, nil))
	require.NoError(t, forward(), "follower takes over after writer shutdown")
	require.Equal(t, ack, retry)
	calls, err = os.ReadFile(counter)
	require.NoError(t, err)
	require.Equal(t, 1, bytes.Count(calls, []byte(`"session/prompt"`)))
	require.NoError(t, follower.conn.Call(ctx, "shutdown", nil, nil))
}

// Exercise the installed entry points, credential exchange and recovery without
// a primary client. Use a short path for AF_UNIX even on macOS.
func TestDaemonPairedConversation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	root, err := os.MkdirTemp("/tmp", "camber-daemon-test-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	helper := fixtureBinary(t, ctx, root, "CAMBER_HELPER_BIN", "helper", "../../../../cmd/camber-helper")
	cli := fixtureBinary(t, ctx, root, "CAMBER_CLI_BIN", "camber", "../../../../cmd/camber")
	agent := fixtureBinary(t, ctx, root, "CAMBER_OWNED_AGENT_BIN", "agent", "../../../camber-cli/testdata/owned-agent")
	for key, sub := range map[string]string{"HOME": "home", "XDG_CACHE_HOME": "cache", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "XDG_DATA_HOME": "data", "CAMBER_ACP_NAV_DB_PATH": "unused.db", "CAMBER_CONTROL_DIR": "control", "CAMBER_ASSISTANT_CONFIG_PATH": "unused.json", "CAMBER_REMOTE_ACCESS_STATE": "unused-remote.json"} {
		t.Setenv(key, filepath.Join(root, sub))
	}
	require.NoError(t, os.MkdirAll(os.Getenv("HOME"), 0700))
	t.Setenv("CAMBER_WORKTREE_ID", "")
	t.Setenv("CAMBER_CALLER_TOKEN", "")
	t.Setenv("CAMBER_INSTANCE_ID", "")
	diagnostic := strings.Repeat("initialize detail\n", 40) + "CODEX_HOME points to a nonexistent directory"
	broken := filepath.Join(root, "exiting-agent")
	require.NoError(t, os.WriteFile(broken, []byte("#!/bin/sh\nsleep 5.1\necho '"+diagnostic+"' >&2\nexit 1\n"), 0700))
	agents := transportObject{
		"fixture": transportObject{"type": "custom", "command": agent, "args": []string{"--counter", filepath.Join(root, "calls"), "--gate-dir", root, "--history-dir", root}},
		"broken":  transportObject{"type": "custom", "command": broken},
		"absent":  transportObject{"type": "custom", "command": "missing-r6-executable", "env": map[string]string{"CODEX_HOME": filepath.Join(root, "private-location"), "NODE_PATH": root + string(os.PathListSeparator) + os.Getenv("HOME")}},
	}
	agents["verification-timeout"] = transportObject{"type": "custom", "command": filepath.Join(root, "login-agent"), "env": map[string]string{"FIXTURE_PROVIDER": "verification-timeout", "FIXTURE_HOME": root}}
	loginMethods := map[string]string{"claude-agent-acp": "camber-claude-account", "codex-acp": "camber-codex-device"}
	loginFixture := filepath.Join(root, "login-agent")
	require.NoError(t, os.WriteFile(loginFixture, []byte(`#!/usr/bin/env python3
import json, os, pathlib, sys, threading, time, uuid
provider = os.environ["FIXTURE_PROVIDER"]
marker = pathlib.Path(os.environ["FIXTURE_HOME"]) / (provider + ".credential")
args = sys.argv[1:]
if args == ["--cli", "auth", "status"]:
    print("invalid status" if marker.with_suffix(".invalid").exists() else json.dumps({"loggedIn": marker.exists()}))
elif args in (["--cli","auth","login","--claudeai"], ["cli","login","--device-auth"]):
    assert os.environ["BROWSER"] == "/usr/bin/false"
    print("https://example.test/verify CODE-R6", flush=True)
    if input().strip() == "mock-reply":
        marker.write_text("fixture credential")
else:
    def status_changes():
        signal = marker.with_suffix(".notify")
        last = None
        while True:
            if signal.exists():
                state = signal.read_text()
                if state and state != last:
                    print(json.dumps({"jsonrpc":"2.0","method":"auth/status_update","params":{"state":state}}),flush=True)
                    last = state
            time.sleep(0.05)
    if provider == "claude-agent-acp":
        threading.Thread(target=status_changes,daemon=True).start()
    for line in sys.stdin:
        req = json.loads(line)
        if "id" not in req:
            continue
        reply = {"id": req["id"], "jsonrpc":"2.0"}
        if req["method"] == "initialize":
            reply["result"] = {"protocolVersion":1, "agentInfo":{"name":"@agentclientprotocol/"+provider,"version":"1"}, "agentCapabilities":{}, "authMethods":[{"id":"login","name":"Login"}]}
            if provider == "codex-acp":
                reply["result"]["authMethods"] = [{"id":"api-key","name":"API Key","_meta":{"api-key":{"provider":"openai"}}},{"id":"chat-gpt","name":"ChatGPT"},{"id":"chat-gpt-device-code","name":"ChatGPT (device code)"}]
                reply["result"]["agentCapabilities"]["_meta"] = {"authStatus":{}}
        elif provider == "verification-timeout":
            reply["error"] = {"code":-32603,"message":"context deadline exceeded"}
        elif req["method"] == "session/prompt":
            reply["result"] = {"stopReason":"end_turn"}
        else:
            reply["result"] = {"sessionId":str(uuid.uuid4()),"configOptions":[]}
        if provider == "codex-acp" and req["method"] == "session/new":
            print(json.dumps({"jsonrpc":"2.0","method":"_auth/status_update","params":{"authStatus":{"kind":"account" if marker.exists() else "none"}}}),flush=True)
        print(json.dumps(reply),flush=True)
`), 0700))
	for provider := range loginMethods {
		agents[provider] = transportObject{"type": "custom", "command": loginFixture, "env": map[string]string{"FIXTURE_PROVIDER": provider, "FIXTURE_HOME": root}}
	}
	cfg, err := json.Marshal(transportObject{"agent_servers": agents})
	require.NoError(t, err)
	config := filepath.Join(root, "agents.json")
	require.NoError(t, os.WriteFile(config, cfg, 0600))
	port, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := port.Addr().String()
	require.NoError(t, port.Close())
	profile := filepath.Join(root, "profile")
	command := func(args ...string) *exec.Cmd {
		return exec.CommandContext(ctx, helper, append([]string{"daemon", "--state-dir", profile}, args...)...)
	}
	operator := func(args ...string) string {
		cmd := command(args...)
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	operator("init")
	var logPath string
	start := func() func() {
		cmd := command("--listen", addr, "--tailscale=false", "--agent-config", config, "--terminal-shell", "/bin/bash")
		log, err := os.CreateTemp(root, "log-")
		require.NoError(t, err)
		logPath = log.Name()
		cmd.Stderr = log
		require.NoError(t, cmd.Start())
		require.NoError(t, log.Close())
		var stopped bool
		stop := func() {
			if !stopped {
				stopped = true
				_ = cmd.Process.Signal(syscall.SIGTERM)
				err := cmd.Wait()
				if err != nil {
					b, _ := os.ReadFile(log.Name())
					require.NoError(t, err, "%s", b)
				}
			}
		}
		t.Cleanup(stop)
		require.Eventually(t, func() bool { return command("devices").Run() == nil }, 10*time.Second, 50*time.Millisecond)
		return stop
	}
	t.Setenv("CAMBER_TEST_SERVER_MARKER", uuid.NewString())
	stop := start()
	diagnosticReport := operator("doctor")
	require.NotContains(t, diagnosticReport, "private-location")
	require.NotContains(t, diagnosticReport, "--history-dir")
	var doctor struct {
		Argv                       []string
		ShellSource                string
		Environment, AgentCommands map[string]*string
	}
	require.NoError(t, json.Unmarshal([]byte(diagnosticReport), &doctor))
	require.Equal(t, []string{"/bin/bash", "-il"}, doctor.Argv)
	require.Equal(t, "--terminal-shell", doctor.ShellSource)
	require.NotNil(t, doctor.Environment["XDG_CONFIG_HOME"])
	require.Equal(t, os.Getenv("XDG_CONFIG_HOME"), *doctor.Environment["XDG_CONFIG_HOME"])
	require.NotNil(t, doctor.AgentCommands["fixture"])
	require.Equal(t, agent, *doctor.AgentCommands["fixture"])
	readLog := func() string { b, e := os.ReadFile(logPath); require.NoError(t, e); return string(b) }
	require.Contains(t, readLog(), "missing-r6-executable")
	require.Contains(t, readLog(), "env.CODEX_HOME")
	require.NotContains(t, readLog(), "private-location")
	require.NotContains(t, readLog(), "env.NODE_PATH")
	agents["changed"] = transportObject{"type": "custom", "command": broken, "args": []string{filepath.Join(root, "missing")}}
	cfg, err = json.Marshal(transportObject{"agent_servers": agents})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(config, cfg, 0600))
	require.Eventually(t, func() bool { return strings.Contains(readLog(), "args[0]") }, 5*time.Second, 50*time.Millisecond)
	client := newDaemonTestClient(t, ctx, addr, filepath.Join(profile, "remote-access-ca.pem"))
	code := operator("code")
	enroll := transportObject{"code": code, "deviceName": "test Mac"}
	var device struct{ DeviceID, DeviceToken string }
	client.request("/api/enroll", enroll, 200, &device)
	require.NotEmpty(t, device.DeviceToken)
	require.Contains(t, operator("devices"), device.DeviceID)
	client.request("/api/enroll", enroll, 401, nil)
	credential := transportObject{"deviceToken": device.DeviceToken}
	client.request("/api/session", credential, 200, nil)
	p, store := client.dial()
	call := func(method string, params, out any) {
		t.Helper()
		require.NoError(t, p.conn.Call(ctx, method, params, out))
	}
	var timedOut methods.ConversationAgentStateResult
	call(methods.ConversationAgentRefreshConfigMethod, transportObject{"agentServer": "verification-timeout", "cwd": root}, &timedOut)
	require.NotNil(t, timedOut.Error)
	require.Contains(t, timedOut.Error.Message, "agent executable on the server")
	other, _ := client.dial()
	for provider, method := range loginMethods {
		var state methods.ConversationAgentStateResult
		probe := transportObject{"agentServer": provider, "cwd": root}
		call(methods.ConversationAgentRefreshConfigMethod, probe, &state)
		require.Equal(t, "authenticationRequired", state.Readiness)
		require.NotNil(t, state.Error)
		require.Contains(t, state.Error.Message, "login terminal")
		require.Len(t, state.AuthMethods, 1)
		require.NotNil(t, state.AuthMethods[0].Terminal)
		require.Equal(t, method, state.AuthMethods[0].Terminal.Id)
		var created methods.RemoteTerminalCreateOutput
		call("camber/remoteTerminal/createLogin", probe, &created)
		id := created.Tab.ID
		var output strings.Builder
		for !strings.Contains(output.String(), "https://example.test/verify CODE-R6") {
			select {
			case write := <-p.terminalWrites:
				if write.TerminalID == id {
					output.WriteString(write.Data)
				}
			case <-ctx.Done():
				require.NoError(t, ctx.Err())
			}
		}
		var tabs methods.RemoteTerminalListOutput
		require.NoError(t, other.conn.Call(ctx, methods.RemoteTerminalListMethod, transportObject{}, &tabs))
		require.Empty(t, tabs.Tabs)
		var attached methods.RemoteTerminalAttachOutput
		require.NoError(t, other.conn.Call(ctx, methods.RemoteTerminalAttachMethod, methods.RemoteTerminalAttachParams{Sessions: []methods.RemoteTerminalAttachSession{{TerminalID: id}}}, &attached))
		require.Len(t, attached.Sessions, 1)
		require.False(t, attached.Sessions[0].Alive)
		require.Empty(t, attached.Sessions[0].Data)
		paste := methods.RemoteTerminalWriteParams{TerminalID: id, Data: "mock-reply\n"}
		require.Error(t, other.conn.Call(ctx, methods.RemoteTerminalWriteMethod, paste, nil))
		call(methods.RemoteTerminalWriteMethod, paste, nil)
		select {
		case event := <-other.terminalWrites:
			require.FailNow(t, "login PTY output reached another connection", event.TerminalID)
		default:
		}
		require.Eventually(t, func() bool {
			b, _ := os.ReadFile(filepath.Join(root, provider+".credential"))
			return string(b) == "fixture credential"
		}, 5*time.Second, 20*time.Millisecond)
		if provider == "claude-agent-acp" {
			path := filepath.Join(root, provider+".invalid")
			require.NoError(t, os.WriteFile(path, nil, 0600))
			call(methods.ConversationAgentRefreshConfigMethod, probe, &state)
			require.Equal(t, "failed", state.Readiness)
			require.NotNil(t, state.Error)
			require.Contains(t, state.Error.Message, "could not verify")
			require.NoError(t, os.Remove(path))
		}
		call(methods.ConversationAgentRefreshConfigMethod, probe, &state)
		require.Equal(t, "ready", state.Readiness)
		chat := "signed-in-" + provider
		call(methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": chat, "cwd": root, "agentServer": provider}, nil)
		sub := uuid.NewString()
		call(methods.ConversationSubscribeV2Method, transportObject{"storeId": store, "conversationId": chat, "batchDelivery": true, "subscriptionId": sub, "afterSeq": 0}, nil)
		call(methods.ConversationActivateSubscriptionMethod, transportObject{"subscriptionId": sub}, nil)
		call(methods.ConversationSendBlocksMethod, transportObject{"conversationId": chat, "commandId": uuid.NewString(), "dispatch": "start", "text": "hello", "content": []transportObject{{"type": "text", "text": "hello"}}}, nil)
		for {
			select {
			case row := <-p.rows:
				if row.Event.Kind != "turnEnded" {
					continue
				}
				require.Contains(t, string(row.Event.Data), "completed")
			case <-ctx.Done():
				require.NoError(t, ctx.Err())
			}
			break
		}
		if provider == "claude-agent-acp" {
			for _, update := range []struct{ status, want string }{{"unauthenticated", "authenticationRequired"}, {"authenticated", "ready"}} {
				require.NoError(t, os.WriteFile(filepath.Join(root, provider+".notify"), []byte(update.status), 0600))
				require.Eventually(t, func() bool {
					var latest methods.ConversationAgentStateResult
					return p.conn.Call(ctx, methods.ConversationAgentStateMethod, probe, &latest) == nil && latest.Readiness == update.want
				}, 5*time.Second, 50*time.Millisecond)
			}
		}
		call(methods.RemoteTerminalDeleteMethod, methods.RemoteTerminalDeleteParams{TerminalID: id}, nil)
	}
	require.NoError(t, other.conn.Close())
	call(methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": "broken-draft", "cwd": root, "agentServer": "broken"}, nil)
	var failed methods.ConversationAgentStateResult
	call(methods.ConversationAgentRefreshConfigMethod, transportObject{"agentServer": "broken", "cwd": root}, &failed)
	require.Equal(t, "failed", failed.Readiness)
	require.NotNil(t, failed.Error)
	require.Contains(t, failed.Error.Message, diagnostic)
	require.Contains(t, failed.Error.Message, "exit status 1")
	var rejection *rpc.Error
	err = p.conn.Call(ctx, methods.ConversationSendBlocksMethod, transportObject{"conversationId": "broken-draft", "commandId": uuid.NewString(), "dispatch": "start", "text": "hello", "content": []transportObject{{"type": "text", "text": "hello"}}}, nil)
	require.ErrorAs(t, err, &rejection)
	require.Contains(t, rejection.Message, diagnostic)
	require.Contains(t, rejection.Message, "exit status 1")
	p = exerciseDaemonWorkspace(t, ctx, root, p, client.dial)
	for _, method := range []string{"chat-gpt", "api-key", "fixture-login"} {
		var blocked *rpc.Error
		err := p.conn.Call(ctx, methods.ConversationAgentAuthenticateMethod, transportObject{"agentServer": "codex-acp", "methodId": method, "requestId": uuid.NewString()}, nil)
		require.ErrorAs(t, err, &blocked)
		require.EqualValues(t, methods.ConversationErrorCode, blocked.Code)
		require.Contains(t, blocked.Message, "device code")
	}
	var rpcErr *rpc.Error
	require.ErrorAs(t, p.conn.Call(ctx, methods.ControlDispatchMethod, transportObject{"command": "chat.list"}, nil), &rpcErr)
	require.EqualValues(t, -32601, rpcErr.Code)
	require.ErrorAs(t, p.conn.Call(ctx, "camber/mcpServers/authenticate", transportObject{"name": "test"}, nil), &rpcErr)
	require.EqualValues(t, methods.ConversationErrorCode, rpcErr.Code)
	require.NotNil(t, rpcErr.Data)
	require.JSONEq(t, `{"reason":"UNSUPPORTED"}`, string(*rpcErr.Data))
	// Use the same two paired RPCs as a project-less desktop draft.
	createChat := func(id string) string {
		t.Helper()
		var dir methods.ACPNavCreateChatOutput
		call(methods.ACPNavCreateChatMethod, transportObject{"sessionId": id}, &dir)
		require.Equal(t, filepath.Join(profile, "state", "poolside", "chats", fmt.Sprintf("%x", sha256.Sum256([]byte(id)))), dir.Path)
		require.DirExists(t, dir.Path)
		call(methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": id, "cwd": dir.Path, "agentServer": "fixture"}, nil)
		return dir.Path
	}
	firstDir := createChat("remote")
	secondDir := createChat("second-chat")
	require.NotEqual(t, firstDir, secondDir)
	chatFile := filepath.Join(secondDir, "notes.txt")
	require.NoError(t, os.WriteFile(chatFile, []byte("chat files"), 0600))
	home := os.Getenv("HOME")
	sentinel := filepath.Join(home, "keep")
	require.NoError(t, os.WriteFile(sentinel, []byte("home"), 0600))
	for id, cwd := range map[string]string{"legacy-chat": home, "legacy-root": "/"} {
		call(methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": id, "cwd": cwd, "agentServer": "fixture"}, nil)
	}
	subscribe := func(after int64) methods.ConversationSubscriptionV2 {
		sub := uuid.NewString()
		var page methods.ConversationSubscriptionV2
		call(methods.ConversationSubscribeV2Method, transportObject{"storeId": store, "conversationId": "remote", "batchDelivery": true, "subscriptionId": sub, "afterSeq": after}, &page)
		call(methods.ConversationActivateSubscriptionMethod, transportObject{"subscriptionId": sub}, nil)
		return page
	}
	subscribe(0)
	const prompt = "fixture approval"
	call(methods.ConversationSendBlocksMethod, transportObject{"conversationId": "remote", "commandId": uuid.NewString(), "dispatch": "start", "text": prompt, "content": []transportObject{{"type": "text", "text": prompt}}}, nil)
	var cursor, head int64
	for head == 0 {
		select {
		case row := <-p.rows:
			switch row.Event.Kind {
			case "approvalRequested":
				cursor = row.Event.Seq
				var approval methods.ConversationApprovalRequested
				require.NoError(t, json.Unmarshal(row.Event.Data, &approval))
				card := approval.Approval
				call(methods.ConversationRespondMethod, methods.ConversationRespond{ConversationCommand: methods.ConversationCommand{ConversationID: "remote", CommandID: uuid.NewString()}, RequestSeq: cursor, Answer: methods.ACPApprovalsRespondParams{Kind: card.Kind, AgentServer: card.AgentServer, SessionID: card.SessionID, ID: card.ID, OptionID: "allow"}}, nil)
			case "turnEnded":
				head = row.Event.Seq
				require.Contains(t, string(row.Event.Data), "completed")
			}
		case <-ctx.Done():
			require.NoError(t, ctx.Err())
		}
	}
	require.Positive(t, cursor)
	var overview methods.ConversationOverviewResult
	call(methods.ConversationOverviewMethod, transportObject{}, &overview)
	var title string
	for _, summary := range overview.Summaries {
		if summary.ConversationID == "remote" {
			title = summary.Title
			require.NotNil(t, summary.Binding)
			data, err := os.ReadFile(filepath.Join(root, summary.Binding.SessionID+".json"))
			require.NoError(t, err)
			var history struct{ Cwd string }
			require.NoError(t, json.Unmarshal(data, &history))
			require.Equal(t, firstDir, history.Cwd, "cwd recorded by the ACP fixture")
		}
	}
	require.Equal(t, prompt, title)
	stop()
	start()
	client.request("/api/session", credential, 200, nil)
	p, reopened := client.dial()
	require.Equal(t, store, reopened)
	var nav methods.ACPNavState
	call(methods.ACPNavListMethod, transportObject{}, &nav)
	stored := map[string]string{}
	for _, row := range nav.Conversations {
		if row.WorkspacePath == "CHAT" {
			stored[row.ID] = row.Cwd
		}
	}
	for id, cwd := range map[string]string{"remote": firstDir, "second-chat": secondDir, "legacy-chat": home, "legacy-root": "/"} {
		require.Equal(t, cwd, stored[id])
	}
	call(methods.ConversationRenameMethod, methods.ConversationRename{
		ConversationCommand: methods.ConversationCommand{ConversationID: "second-chat", CommandID: uuid.NewString()},
		Title:               "Notes",
	}, nil)
	manageDraft := func(id, action string) {
		t.Helper()
		call(methods.ConversationManageMethod, methods.ConversationManage{
			ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()},
			Action:              action,
		}, nil)
	}
	manageDraft("second-chat", "archive")
	require.FileExists(t, chatFile)
	manageDraft("second-chat", "delete")
	call(methods.ConversationOpenMethod, transportObject{"intent": "view", "conversationId": "legacy-chat"}, nil)
	manageDraft("legacy-chat", "delete")
	call(methods.ConversationOpenMethod, transportObject{"intent": "view", "conversationId": "legacy-root"}, nil)
	require.NoDirExists(t, secondDir)
	require.DirExists(t, firstDir)
	data, err := os.ReadFile(sentinel)
	require.NoError(t, err)
	require.Equal(t, "home", string(data))

	for provider := range loginMethods {
		var state methods.ConversationAgentStateResult
		call(methods.ConversationAgentRefreshConfigMethod, transportObject{"agentServer": provider, "cwd": root}, &state)
		require.Equal(t, "ready", state.Readiness)
	}
	page := subscribe(cursor)
	require.GreaterOrEqual(t, page.HeadSeq, head)
	for _, ev := range page.Events {
		cursor++
		require.Equal(t, cursor, ev.Seq)
		if cursor == head {
			require.Equal(t, "turnEnded", ev.Kind)
			require.Contains(t, string(ev.Data), "completed")
		}
	}
	require.Equal(t, page.HeadSeq, cursor)
	// Discover this daemon through camber's normal local control protocol.
	t.Setenv("CAMBER_CONTROL_DIR", filepath.Join(profile, "control"))
	runCLI := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, cli, append([]string{"--json"}, args...)...).CombinedOutput()
		return string(out), err
	}
	// Test the permission check while the daemon is idle. Project removal reports
	// BUSY before checking the caller if another conversation has a live turn.
	refusal, e := runCLI("projects", "remove", root)
	require.Error(t, e)
	require.Contains(t, refusal, "PERMISSION_ESCALATION")

	created, err := runCLI("chat", "new", "--chat", "--agent", "fixture", "--text", "fixture hello", "--request-id", uuid.NewString())
	require.NoError(t, err, created)
	var cliChat struct{ Conversation methods.ACPNavConversation }
	require.NoError(t, json.Unmarshal([]byte(created), &cliChat))
	require.Equal(t, "CHAT", cliChat.Conversation.WorkspacePath)
	chatsRoot, err := filepath.EvalSymlinks(filepath.Dir(firstDir))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(chatsRoot, fmt.Sprintf("%x", sha256.Sum256([]byte(cliChat.Conversation.ID)))), cliChat.Conversation.Cwd)
	require.DirExists(t, cliChat.Conversation.Cwd)
	listing, err := runCLI("chat", "list")
	require.NoError(t, err, listing)
	require.Contains(t, listing, "remote")
	openErr, e := runCLI("chat", "open", "remote")
	require.Error(t, e)
	require.Contains(t, openErr, "UNSUPPORTED")
	child, e := runCLI("chat", "subagent", "remote", "--agent", "fixture", "--text", "fixture hello", "--request-id", uuid.NewString())
	require.NoError(t, e, child)
	children, e := runCLI("chat", "children", "remote")
	require.NoError(t, e, children)
	require.Contains(t, children, "fixture")
	stale, _ := client.ticket()
	var revocation struct {
		RemainingDevices []json.RawMessage
		LiveTerminals    []string
	}
	require.NoError(t, json.Unmarshal([]byte(operator("revoke", device.DeviceID)), &revocation))
	require.NotNil(t, revocation.LiveTerminals)
	select {
	case <-p.conn.DisconnectNotify():
	case <-ctx.Done():
		require.NoError(t, ctx.Err())
	}
	client.request("/api/ws-ticket", nil, 401, nil)
	client.request("/api/session", credential, 401, nil)
	d := websocket.Dialer{TLSClientConfig: client.tls}
	_, resp, err := d.DialContext(ctx, "wss://"+addr+"/api/ws?conversationProtocol=2&ticket="+stale, nil)
	require.Error(t, err)
	require.NotNil(t, resp)
	defer resp.Body.Close()
	require.Equal(t, 401, resp.StatusCode)
	code = operator("code")
	for i := 0; i < 9; i++ {
		client.request("/api/enroll", transportObject{"code": "wrong", "deviceName": "mac"}, 401, nil)
	}
	client.request("/api/enroll", transportObject{"code": "wrong", "deviceName": "mac"}, 429, nil)
	client.request("/api/enroll", transportObject{"code": code, "deviceName": "mac"}, 429, nil)
}

// TestPublishedDaemon uses a separately managed fixture daemon, allowing a native
// client and server to run on different operating systems.
func TestPublishedDaemon(t *testing.T) {
	addr := os.Getenv("CAMBER_TEST_DAEMON_ADDR")
	if addr == "" {
		t.Skip("requires an external fixture daemon")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	client := newDaemonTestClient(t, ctx, addr, os.Getenv("CAMBER_TEST_DAEMON_CA"))
	code, err := os.ReadFile(os.Getenv("CAMBER_TEST_DAEMON_CODE_FILE"))
	require.NoError(t, err)
	var device struct{ DeviceToken string }
	client.request("/api/enroll", transportObject{"code": strings.TrimSpace(string(code)), "deviceName": "external process test"}, 200, &device)
	require.NotEmpty(t, device.DeviceToken)
	client.request("/api/session", transportObject{"deviceToken": device.DeviceToken}, 200, nil)
	p, store := client.dial()
	call := func(method string, params, out any) {
		t.Helper()
		require.NoError(t, p.conn.Call(ctx, method, params, out))
	}
	root := os.Getenv("CAMBER_TEST_DAEMON_PROJECT")
	var read methods.WorkspaceReadOutput
	call("camber/workspaceFiles/read", transportObject{"root": root, "path": "hello.txt"}, &read)
	require.Contains(t, read.Content, "server content")
	id, sub := uuid.NewString(), uuid.NewString()
	call(methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": id, "cwd": root, "workspace": root, "agentServer": "fixture"}, nil)
	call(methods.ConversationSubscribeV2Method, transportObject{"storeId": store, "conversationId": id, "batchDelivery": true, "subscriptionId": sub, "afterSeq": 0}, nil)
	call(methods.ConversationActivateSubscriptionMethod, transportObject{"subscriptionId": sub}, nil)
	const prompt = "fixture hello"
	call(methods.ConversationSendBlocksMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "dispatch": "start", "text": prompt, "content": []transportObject{{"type": "text", "text": prompt}}}, nil)
	for {
		select {
		case row := <-p.rows:
			if row.Event.Kind == "turnEnded" {
				require.Contains(t, string(row.Event.Data), "completed")
				return
			}
		case <-ctx.Done():
			require.NoError(t, ctx.Err())
		}
	}
}

type daemonTestClient struct {
	t    *testing.T
	ctx  context.Context
	addr string
	http *http.Client
	tls  *tls.Config
}

func newDaemonTestClient(t *testing.T, ctx context.Context, addr, caPath string) *daemonTestClient {
	t.Helper()
	ca, err := os.ReadFile(caPath)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(ca))
	tlsConfig := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{
		Timeout:       5 * time.Second,
		Jar:           jar,
		Transport:     &http.Transport{TLSClientConfig: tlsConfig},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(client.CloseIdleConnections)
	return &daemonTestClient{t: t, ctx: ctx, addr: addr, http: client, tls: tlsConfig}
}

func (c *daemonTestClient) request(path string, body any, status int, out any) {
	c.t.Helper()
	var resp *http.Response
	var err error
	if body == nil {
		resp, err = c.http.Get("https://" + c.addr + path)
	} else {
		raw, e := json.Marshal(body)
		require.NoError(c.t, e)
		resp, err = c.http.Post("https://"+c.addr+path, "application/json", bytes.NewReader(raw))
	}
	require.NoError(c.t, err)
	defer resp.Body.Close()
	require.Equal(c.t, status, resp.StatusCode)
	if out != nil {
		require.NoError(c.t, json.NewDecoder(resp.Body).Decode(out))
	}
}

func (c *daemonTestClient) ticket() (string, methods.ConversationCapability) {
	c.t.Helper()
	var reply struct {
		Ticket                 string
		ConversationCapability methods.ConversationCapability
	}
	c.request("/api/ws-ticket", nil, 200, &reply)
	return reply.Ticket, reply.ConversationCapability
}

func (c *daemonTestClient) dial() (*transportProbe, string) {
	c.t.Helper()
	tok, cap := c.ticket()
	require.Equal(c.t, methods.NewConversationCapability(cap.StoreID), cap)
	require.NotEmpty(c.t, cap.StoreID)
	d := websocket.Dialer{TLSClientConfig: c.tls}
	ws, _, err := d.DialContext(c.ctx, "wss://"+c.addr+"/api/ws?conversationProtocol=2&ticket="+tok, nil)
	require.NoError(c.t, err)
	p := probeTransport(c.ctx, wsrpc.NewObjectStream(ws))
	c.t.Cleanup(func() { _ = p.conn.Close() })
	return p, cap.StoreID
}

func exerciseDaemonWorkspace(t *testing.T, ctx context.Context, parent string, p *transportProbe, dial func() (*transportProbe, string)) *transportProbe {
	t.Helper()
	root := filepath.Join(parent, "project")
	require.NoError(t, os.Mkdir(root, 0700))
	require.NoError(t, exec.CommandContext(ctx, "git", "init", "--quiet", root).Run())
	path := func(name string) transportObject { return transportObject{"root": root, "path": name} }
	call := func(method string, in, out any) {
		t.Helper()
		require.NoError(t, p.conn.Call(ctx, method, in, out))
	}
	files := methods.WorkspaceFilesPrefix
	call(files+"watch", transportObject{"root": root}, nil)
	call(files+"create", path("empty"), nil)
	call(files+"write", transportObject{"root": root, "path": "empty", "content": "changed on the server"}, nil)
	var edited methods.WorkspaceReadOutput
	call(files+"read", path("empty"), &edited)
	require.Equal(t, "changed on the server", edited.Content)
	require.Error(t, p.conn.Call(ctx, files+"write", path("empty"), nil))
	call(files+"upload", transportObject{"root": root, "path": "hello.txt", "data": []byte("server content\n")}, nil)
	var read methods.WorkspaceReadOutput
	call(files+"read", path("hello.txt"), &read)
	require.Equal(t, "server content\n", read.Content)
	var tree methods.WorkspaceListOutput
	call(files+"list", path("."), &tree)
	require.Contains(t, tree.Entries, methods.WorkspaceEntry{Kind: "file", Path: filepath.Join(root, "hello.txt"), RelativePath: "hello.txt"})
	select {
	case change := <-p.workspaceChanges:
		require.NotEmpty(t, change.Changes)
	case <-ctx.Done():
		require.NoError(t, ctx.Err())
	}
	call(files+"unwatch", transportObject{"root": root}, nil)
	var status methods.GitStatusOutput
	call(methods.GitStatusMethod, methods.GitStatusParams{Path: root}, &status)
	require.True(t, status.IsRepo)
	var diff methods.GitDiffFileOutput
	call(methods.GitDiffFileMethod, methods.GitDiffFileParams{Path: root, File: "hello.txt", Untracked: true}, &diff)
	require.Contains(t, diff.Patch, "+server content")
	search := func() []methods.SearchFile {
		var matches methods.SearchFilesOutput
		params := methods.SearchFilesParams{Query: "renamed", Workspaces: []methods.SearchFilesWorkspaceFolder{{Name: "project", Path: root}}}
		call(params.MethodName(), params, &matches)
		return matches.Files
	}
	require.Empty(t, search())
	call(files+"move", transportObject{"root": root, "path": "hello.txt", "destination": "renamed"}, nil)
	matches := search()
	require.Len(t, matches, 1)
	require.Equal(t, "renamed", matches[0].Name.Value)
	var trash methods.WorkspaceTrashOutput
	call(files+"trash", path("renamed"), &trash)
	require.FileExists(t, trash.RecoveryPath)
	require.NoFileExists(t, filepath.Join(root, "renamed"))
	require.NoError(t, os.Symlink(parent, filepath.Join(root, "outside")))
	for _, name := range []string{"../agents.json", "outside/agents.json"} {
		require.Error(t, p.conn.Call(ctx, files+"read", path(name), nil))
		require.Error(t, p.conn.Call(ctx, files+"write", transportObject{"root": root, "path": name, "content": "blocked"}, nil))
	}
	var rpcErr *rpc.Error
	require.ErrorAs(t, p.conn.Call(ctx, files+"newMethod", path("."), nil), &rpcErr)
	require.EqualValues(t, -32601, rpcErr.Code)
	require.ErrorAs(t, p.conn.Call(ctx, files+"read", transportObject{"root": 123}, nil), &rpcErr)
	require.EqualValues(t, -32602, rpcErr.Code)
	var created methods.RemoteTerminalCreateOutput
	call(methods.RemoteTerminalCreateMethod, methods.RemoteTerminalCreateParams{Cwd: root}, &created)
	id := created.Tab.ID
	call(methods.RemoteTerminalWriteMethod, methods.RemoteTerminalWriteParams{TerminalID: id, Data: "echo \"$CAMBER_TEST_SERVER_MARKER\"\n"}, nil)
	var output strings.Builder
	for !strings.Contains(output.String(), os.Getenv("CAMBER_TEST_SERVER_MARKER")) {
		select {
		case write := <-p.terminalWrites:
			if write.TerminalID == id {
				output.WriteString(write.Data)
			}
		case <-ctx.Done():
			require.NoError(t, ctx.Err())
		}
	}
	require.NoError(t, p.conn.Close())
	p, _ = dial()
	var attached methods.RemoteTerminalAttachOutput
	call(methods.RemoteTerminalAttachMethod, methods.RemoteTerminalAttachParams{Sessions: []methods.RemoteTerminalAttachSession{{TerminalID: id}}}, &attached)
	require.Len(t, attached.Sessions, 1)
	require.True(t, attached.Sessions[0].Alive)
	require.Contains(t, attached.Sessions[0].Data, os.Getenv("CAMBER_TEST_SERVER_MARKER"))
	call(methods.RemoteTerminalDeleteMethod, methods.RemoteTerminalDeleteParams{TerminalID: id}, nil)
	return p
}
