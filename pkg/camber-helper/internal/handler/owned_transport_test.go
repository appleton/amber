//go:build integration

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/gorilla/websocket"
	rpc "github.com/sourcegraph/jsonrpc2"
	wsrpc "github.com/sourcegraph/jsonrpc2/websocket"
	"github.com/stretchr/testify/require"
)

type transportObject = map[string]any
type framedPipes struct {
	io.Reader
	io.WriteCloser
}

type transportProbe struct {
	conn   *rpc.Conn
	rows   chan methods.ConversationDeliveryV2
	legacy chan string
}

func probeTransport(ctx context.Context, stream rpc.ObjectStream) *transportProbe {
	p := &transportProbe{rows: make(chan methods.ConversationDeliveryV2, 512), legacy: make(chan string, 512)}
	p.conn = rpc.NewConn(ctx, stream, rpc.HandlerWithError(func(_ context.Context, _ *rpc.Conn, r *rpc.Request) (any, error) {
		switch r.Method {
		case "camber/primary/deliver":
			var envelope struct {
				Params methods.ConversationDeliveryV2
			}
			if err := json.Unmarshal(*r.Params, &envelope); err != nil {
				return nil, err
			}
			p.rows <- envelope.Params
		case methods.ConversationDidAppendMethod:
			var d methods.ConversationDeliveryV2
			if err := json.Unmarshal(*r.Params, &d); err != nil {
				return nil, err
			}
			p.rows <- d
		case methods.JSONRPCNotifyMethod, methods.ACPApprovalsDidChangeMethod:
			p.legacy <- r.Method
		}
		return transportObject{}, nil
	}))
	return p
}

func startFramedHelper(t *testing.T, ctx context.Context, opts transportObject) (*transportProbe, transportObject, error) {
	t.Helper()
	bin := os.Getenv("CAMBER_HELPER_BIN")
	require.NotEmpty(t, bin)
	cmd := exec.CommandContext(ctx, bin)
	cmd.Stderr = os.Stderr
	// Isolate macOS app cache and user state even when the test inherits a
	// running desktop's launch environment.
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+home, "XDG_STATE_HOME="+home, "XDG_CONFIG_HOME="+home, "XDG_CACHE_HOME="+home, "CAMBER_CONTROL_DIR="+home)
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
	if store == "" {
		require.Nil(t, ticket.ConversationCapability)
	} else {
		require.Equal(t, methods.NewConversationCapability(store), *ticket.ConversationCapability)
	}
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
	t.Run("flag off", func(t *testing.T) {
		p, init, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop"})
		require.NoError(t, err)
		require.NotContains(t, init["capabilities"], "experimental")
		origin := enableTestPairing(t, ctx, p)
		phone := dialTransport(t, ctx, pairTransport(t, ctx, p, origin), origin, "", "", 101)
		require.NoError(t, phone.conn.Call(ctx, methods.ACPNavListMethod, transportObject{}, nil))
		require.Error(t, p.conn.Call(ctx, "camber/primary/attach", transportObject{"endpoint": "old"}, nil))
		require.NoFileExists(t, filepath.Join(root, "nav.db.owned.lock"))
		db, err := sql.Open("sqlite3", filepath.Join(root, "nav.db"))
		require.NoError(t, err)
		defer db.Close()
		var n int
		require.NoError(t, db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name LIKE 'owned_%'").Scan(&n))
		require.Zero(t, n)
		require.NoError(t, p.conn.Call(ctx, "shutdown", nil, nil))
	})
	t.Run("main oracle", func(t *testing.T) {
		baseline := os.Getenv("CAMBER_BASELINE_HELPER_BIN")
		if baseline == "" {
			t.Skip("set CAMBER_BASELINE_HELPER_BIN to compare the immutable main oracle")
		}
		launch := func(bin string) (transportObject, json.RawMessage) {
			t.Helper()
			t.Setenv("CAMBER_HELPER_BIN", bin)
			t.Setenv("CAMBER_ACP_NAV_DB_PATH", filepath.Join(t.TempDir(), "nav.db"))
			p, result, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop"})
			require.NoError(t, err)
			var nav json.RawMessage
			require.NoError(t, p.conn.Call(ctx, methods.ACPNavListMethod, transportObject{}, &nav))
			require.NoError(t, p.conn.Call(ctx, "shutdown", nil, nil))
			return result, nav
		}
		candidate := os.Getenv("CAMBER_HELPER_BIN")
		want, nav := launch(baseline)
		got, actual := launch(candidate)
		require.Equal(t, want, got)
		require.Equal(t, nav, actual)
	})
	t.Run("old protocol", func(t *testing.T) {
		_, _, err := startFramedHelper(t, ctx, transportObject{"serverOwnedConversations": true, "conversationProtocolVersion": 1})
		require.Error(t, err)
		require.NoFileExists(t, filepath.Join(root, "nav.db.owned.lock"))
	})
	t.Run("default desktop store", func(t *testing.T) {
		t.Setenv("CAMBER_ACP_NAV_DB_PATH", "")
		p, init, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop", "serverOwnedConversations": true, "conversationProtocolVersion": 2})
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
	store, err := acpnav.OpenOwned(ctx, filepath.Join(root, "nav.db"))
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
	p, init, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop", "serverOwnedConversations": true, "conversationProtocolVersion": 2})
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
		require.NoError(t, phone.conn.Call(ctx, methods.ConversationSubscribeV2Method, transportObject{"storeId": storeID, "conversationId": id, "subscriptionId": sub, "afterSeq": seq}, &page))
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
	require.NoError(t, call(methods.ConversationSubscribeV2Method, transportObject{"storeId": storeID, "conversationId": "demo", "subscriptionId": sub, "afterSeq": 0}, nil))
	require.NoError(t, call(methods.ConversationActivateSubscriptionMethod, transportObject{"subscriptionId": sub}, nil))
	require.Error(t, first.conn.Call(ctx, methods.ACPNewSessionMethod, transportObject{}, nil))
	const prompt = "fixture long approval"
	command := transportObject{"conversationId": "demo", "commandId": "d01962b1-37bd-48b6-90eb-a45475cabf78", "dispatch": "start", "text": prompt, "content": []transportObject{{"type": "text", "text": prompt}}}
	gate := filepath.Join(root, "prompt-received.hold")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	var ack, retry methods.ConversationAck
	require.NoError(t, call(methods.ConversationSendBlocksMethod, command, &ack))
	follower, peerInit, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "editor", "serverOwnedConversations": true, "conversationProtocolVersion": 2})
	require.NoError(t, err)
	require.Equal(t, init, peerInit)
	require.NoError(t, follower.conn.Call(ctx, "camber/primary/attach", transportObject{"endpoint": "window-a"}, nil))
	var wire *rpc.Error
	refusal := follower.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "window-a", "method": methods.ConversationSubscribeV2Method, "params": transportObject{"storeId": storeID, "conversationId": "local-only", "subscriptionId": sub, "afterSeq": 0}}, nil)
	require.ErrorAs(t, refusal, &wire)
	require.EqualValues(t, -32040, wire.Code)
	require.JSONEq(t, `{"reason":"NOT_FOUND"}`, string(*wire.Data))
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
