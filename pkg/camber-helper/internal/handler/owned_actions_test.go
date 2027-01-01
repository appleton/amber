package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/ownedwriter"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/google/uuid"
	rpc "github.com/sourcegraph/jsonrpc2"
	"github.com/stretchr/testify/require"
)

func TestOwnedActions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	for key, file := range map[string]string{"CAMBER_ASSISTANT_CONFIG_PATH": "assistant.json", "CAMBER_ACP_NAV_DB_PATH": "nav.db", "CAMBER_REMOTE_ACCESS_STATE": "remote.json", "CAMBER_SHELL_ENV_CACHE_PATH": "shell.json"} {
		t.Setenv(key, filepath.Join(root, file))
	}
	t.Setenv("CAMBER_HELPER_BIN", fixtureBinary(t, ctx, root, "CAMBER_HELPER_BIN", "helper", "../../../../cmd/amber-helper"))
	agent := fixtureBinary(t, ctx, root, "CAMBER_OWNED_AGENT_BIN", "agent", "../../../camber-cli/testdata/owned-agent")
	counter := filepath.Join(root, "calls")
	cfg, err := json.Marshal(transportObject{"agent_servers": transportObject{"unused": transportObject{"type": "custom", "command": agent}, "fixture": transportObject{"type": "custom", "command": agent, "args": []string{"--counter", counter, "--history-dir", root, "--gate-dir", root}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(os.Getenv("CAMBER_ASSISTANT_CONFIG_PATH"), cfg, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "auth-progress.enabled"), nil, 0600))
	const id = "actions"
	opts := transportObject{"assistantHost": "desktop"}
	t.Setenv("CAMBER_INSTANCE_ID", "fixture-leader")
	helper, init, err := startFramedHelper(t, ctx, opts)
	require.NoError(t, err)
	t.Setenv("CAMBER_INSTANCE_ID", "fixture-peer")
	peer, _, err := startFramedHelper(t, ctx, opts)
	require.NoError(t, err)
	call := func(p *transportProbe, method string, params, out any) error {
		return p.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "actions", "method": method, "params": params}, out)
	}
	for _, p := range []*transportProbe{helper, peer} {
		require.NoError(t, p.conn.Call(ctx, "camber/primary/attach", transportObject{"endpoint": "actions"}, nil))
	}
	require.NoError(t, call(helper, methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": id, "cwd": root, "agentServer": "fixture"}, nil))
	store := init["capabilities"].(map[string]any)["experimental"].(map[string]any)["conversation"].(map[string]any)["storeId"]
	var capture methods.ConversationDebugState
	require.NoError(t, call(helper, methods.ConversationDebugSetCaptureMethod, transportObject{"agentServer": "fixture", "conversationId": id, "enabled": true}, &capture))
	require.NoError(t, peer.conn.Call(ctx, methods.ControlDispatchMethod, transportObject{"command": "chat.list"}, nil))
	require.NoError(t, peer.conn.Call(ctx, methods.AppSetDefaultAgentServerMethod, transportObject{"agentServer": "fixture", "pinned": true}, nil))
	require.Error(t, call(peer, methods.ConversationDebugReadMethod, methods.ConversationDebugRead{ConversationDebugTarget: methods.ConversationDebugTarget{CaptureID: &capture.CaptureID, AgentServer: "fixture"}}, nil))
	var sequence []string
	var seen int64
	for _, p := range []*transportProbe{helper, peer} {
		sub := uuid.NewString()
		var page methods.ConversationSubscriptionV2
		require.NoError(t, call(p, methods.ConversationSubscribeV2Method, transportObject{"conversationId": id, "storeId": store, "subscriptionId": sub, "afterSeq": 0}, &page))
		seen = page.HeadSeq
		require.NoError(t, call(p, methods.ConversationActivateSubscriptionMethod, transportObject{"subscriptionId": sub}, nil))
	}
	db, err := sql.Open("sqlite3", acpnav.DesktopStorePath(os.Getenv("CAMBER_ACP_NAV_DB_PATH")))
	require.NoError(t, err)
	defer db.Close()
	next := func(kind string) methods.ConversationEventV2 {
		t.Helper()
		for {
			var row methods.ConversationEventV2
			for i, p := range []*transportProbe{helper, peer} {
				select {
				case delivery := <-p.rows:
					require.Equal(t, seen+1, delivery.Event.Seq)
					if i == 0 {
						row = delivery.Event
					} else {
						require.Equal(t, row, delivery.Event)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			seen++
			sequence = append(sequence, row.Kind)
			var durable, persisted string
			require.NoError(t, db.QueryRow("SELECT kind,data_json FROM conversation_events WHERE conversation_id=? AND seq=?", id, seen).Scan(&durable, &persisted))
			require.Equal(t, row.Kind, durable)
			require.JSONEq(t, persisted, string(row.Data))
			if row.Kind == kind {
				return row
			}
		}
	}
	runCLI := actionsCLI(t, ctx, root, peer)
	checkCLI := func(turn string) {
		t.Helper()
		for _, args := range [][]string{{"chat", "snapshot", id}, {"chat", "watch", id, "--turn", turn, "--follow=false"}} {
			var out struct{ TurnID string }
			require.NoError(t, json.Unmarshal(runCLI(args...), &out))
			require.Equal(t, turn, out.TurnID)
		}
	}
	upload := methods.ConversationUploadIdentity{ConversationID: id, UploadID: uuid.NewString()}
	blocks := []byte(`[{"type":"image","mimeType":"image/png","data":"` + strings.Repeat("YWFh", methods.ConversationInlinePageBytes/4+1) + `"}]`)
	digest := fmt.Sprintf("%x", sha256.Sum256(blocks))
	require.NoError(t, call(helper, methods.ConversationBeginUploadMethod, methods.ConversationBeginUpload{ConversationUploadIdentity: upload, Size: int64(len(blocks)), Digest: digest}, nil))
	for i := 0; i < len(blocks); i += methods.ConversationPayloadChunkBytes {
		require.NoError(t, call(helper, methods.ConversationWriteUploadMethod, methods.ConversationWriteUpload{ConversationUploadIdentity: upload, Offset: int64(i), Bytes: blocks[i:min(i+methods.ConversationPayloadChunkBytes, len(blocks))]}, nil))
	}
	var finished methods.ConversationFinishUploadResult
	require.NoError(t, call(helper, methods.ConversationFinishUploadMethod, methods.ConversationFinishUpload{ConversationUploadIdentity: upload, Digest: digest}, &finished))
	gate := filepath.Join(root, "prompt-received.hold")
	require.NoError(t, os.WriteFile(gate, nil, 0600))
	command := transportObject{"conversationId": id, "commandId": uuid.NewString(), "dispatch": "start", "text": "", "content": []any{}, "uploadHandle": finished.Handle}
	var ack, dup methods.ConversationAck
	require.NoError(t, call(helper, methods.ConversationSendBlocksMethod, command, &ack))
	require.NoError(t, call(helper, methods.ConversationSendBlocksMethod, command, &dup))
	require.Equal(t, ack, dup)
	var start methods.ConversationTurnStarted
	require.NoError(t, json.Unmarshal(next("turnStarted").Data, &start))
	msg := next("userMessage")
	var ref methods.ConversationExternalPayload
	require.NoError(t, json.Unmarshal(msg.Data, &ref))
	require.Greater(t, ref.PayloadRef.Size, int64(methods.ConversationInlinePageBytes))
	var payload bytes.Buffer
	for int64(payload.Len()) < ref.PayloadRef.Size {
		var chunk methods.ConversationReadPayloadResult
		require.NoError(t, call(peer, methods.ConversationReadPayloadMethod, methods.ConversationReadPayload{ConversationID: id, EventSeq: &msg.Seq, Offset: int64(payload.Len()), Length: methods.ConversationPayloadChunkBytes}, &chunk))
		require.Equal(t, ref.PayloadRef.Digest, chunk.Digest)
		require.NotEmpty(t, chunk.Bytes)
		payload.Write(chunk.Bytes)
	}
	require.Equal(t, ref.PayloadRef.Digest, fmt.Sprintf("%x", sha256.Sum256(payload.Bytes())))
	var user methods.ConversationUserMessageV2
	require.NoError(t, json.Unmarshal(payload.Bytes(), &user))
	require.Empty(t, user.Text)
	restored, err := json.Marshal(user.Content)
	require.NoError(t, err)
	require.JSONEq(t, string(blocks), string(restored))
	checkCLI(start.TurnID)
	require.ErrorContains(t, peer.conn.Call(ctx, methods.AppRemoveAgentServerMethod, transportObject{"agentServer": "fixture"}, nil), "Stop it or wait for it to finish")
	// An active turn on fixture must not block removal of an unrelated definition.
	require.NoError(t, peer.conn.Call(ctx, methods.AppRemoveAgentServerMethod, transportObject{"agentServer": "unused"}, nil))
	// Other destructive definition mutations retain their global live-turn guard.
	require.ErrorContains(t, peer.conn.Call(ctx, methods.AppSaveCustomAgentServerMethod, transportObject{"agentServer": "fixture", "command": agent}, nil), "BUSY")
	require.ErrorContains(t, peer.conn.Call(ctx, methods.ControlDispatchMethod, transportObject{"command": "agents.edit", "args": transportObject{"agentServer": "fixture", "command": agent}}, nil), "BUSY")
	// Removal reaches its existing caller authorization instead of the global guard.
	err = helper.conn.Call(ctx, methods.ControlDispatchMethod, transportObject{"command": "agents.remove", "args": transportObject{"agentServer": "unused"}}, nil)
	require.ErrorContains(t, err, "PERMISSION_ESCALATION")

	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, "prompt-received.reached")); return err == nil }, 5*time.Second, time.Millisecond)
	var cursor *string
	var imageSeen bool
	for {
		var page methods.ConversationDebugReadResult
		require.NoError(t, call(helper, methods.ConversationDebugReadMethod, methods.ConversationDebugRead{ConversationDebugTarget: methods.ConversationDebugTarget{CaptureID: &capture.CaptureID, AgentServer: "fixture"}, Cursor: cursor}, &page))
		for _, entry := range page.Entries {
			if entry.Method == "session/prompt" && entry.Type == "request" {
				var params struct{ Prompt []json.RawMessage }
				require.NoError(t, json.Unmarshal(entry.Params, &params))
				for _, block := range params.Prompt {
					var decoded struct{ Type, Data, MimeType string }
					require.NoError(t, json.Unmarshal(block, &decoded))
					if decoded.Type == "image" {
						require.Equal(t, "image/png", decoded.MimeType)
						require.Equal(t, strings.Repeat("YWFh", methods.ConversationInlinePageBytes/4+1), decoded.Data)
						imageSeen = true
					}
				}
			}
		}
		if page.NextCursor == nil {
			break
		}
		cursor = page.NextCursor
	}
	require.True(t, imageSeen)
	send := func(text, dispatch string) transportObject {
		return transportObject{"conversationId": id, "commandId": uuid.NewString(), "dispatch": dispatch, "text": text, "content": []transportObject{{"type": "text", "text": text}}}
	}
	queue := send("queued", "queue")
	var queued methods.ConversationAck
	require.NoError(t, call(peer, methods.ConversationSendBlocksMethod, queue, &queued))
	next("queueChanged")
	checkCLI(start.TurnID)
	require.NoError(t, call(helper, methods.ConversationUpdateQueueMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "itemId": queue["commandId"], "expectedQueueRevision": queued.Seq, "action": "remove"}, nil))
	next("queueChanged")
	checkCLI(start.TurnID)
	steer := send("adjust", "steer")
	steer["turnId"] = start.TurnID
	require.NoError(t, call(peer, methods.ConversationSendBlocksMethod, steer, nil))
	checkCLI(start.TurnID)
	require.NoError(t, call(helper, methods.ConversationCancelTurnMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "queuePolicy": "drop", "turnId": start.TurnID}, nil))
	next("turnEnded")
	checkCLI(start.TurnID)
	require.NoError(t, os.Remove(gate))
	require.NoError(t, call(helper, methods.ConversationSendBlocksMethod, send("fixture approval", "start"), nil))
	require.NoError(t, json.Unmarshal(next("turnStarted").Data, &start))
	card := next("approvalRequested")
	var request methods.ConversationApprovalRequested
	require.NoError(t, json.Unmarshal(card.Data, &request))
	var overview methods.ConversationOverviewResult
	require.NoError(t, call(peer, methods.ConversationOverviewMethod, transportObject{}, &overview))
	require.Len(t, overview.Pending, 1)
	checkCLI(start.TurnID)
	a := request.Approval
	answers := make(chan error, 2)
	for _, p := range []*transportProbe{helper, peer} {
		go func(p *transportProbe) {
			answer := methods.ConversationRespond{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, RequestSeq: card.Seq, Answer: methods.ACPApprovalsRespondParams{Kind: a.Kind, ID: a.ID, AgentServer: a.AgentServer, SessionID: a.SessionID, OptionID: "allow"}}
			answers <- call(p, methods.ConversationRespondMethod, answer, nil)
		}(p)
	}
	first, second := <-answers, <-answers
	require.NotEqual(t, first == nil, second == nil)
	next("approvalResolved")
	next("turnEnded")
	checkCLI(start.TurnID)
	followed := runCLI("chat", "watch", id, "--turn", start.TurnID)
	var terminal struct {
		TurnID, Status string
		Terminal       bool
	}
	lines := bytes.Split(bytes.TrimSpace(followed), []byte("\n"))
	require.NoError(t, json.Unmarshal(lines[len(lines)-1], &terminal))
	require.Equal(t, start.TurnID, terminal.TurnID)
	require.True(t, terminal.Terminal)
	require.Equal(t, "completed", terminal.Status)
	// Release the terminal reply at the same time as an interrupt. Either
	// order is legitimate. Only one terminal event may be committed.
	terminalGate := filepath.Join(root, "terminal-reply.hold")

	require.NoError(t, os.WriteFile(terminalGate, nil, 0600))
	require.NoError(t, call(helper, methods.ConversationSendBlocksMethod, send("race", "start"), nil))
	require.NoError(t, json.Unmarshal(next("turnStarted").Data, &start))
	require.Eventually(t, func() bool { _, err := os.Stat(filepath.Join(root, "terminal-reply.reached")); return err == nil }, 5*time.Second, time.Millisecond)
	stopResult := make(chan error, 1)
	go func() {
		stopResult <- call(peer, methods.ConversationCancelTurnMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "queuePolicy": "drop", "turnId": start.TurnID}, nil)
	}()
	require.NoError(t, os.Remove(terminalGate))
	if err := <-stopResult; err != nil {
		var wire *rpc.Error
		require.ErrorAs(t, err, &wire)
		require.NotNil(t, wire.Data)
		require.JSONEq(t, `{"reason":"STALE_TURN"}`, string(*wire.Data))
	}
	next("turnEnded")
	checkCLI(start.TurnID)
	var ended int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversation_events WHERE conversation_id=? AND kind='turnEnded' AND json_extract(data_json,'$.turnId')=?", id, start.TurnID).Scan(&ended))
	require.Equal(t, 1, ended)
	var opened methods.ConversationOpenResult
	require.NoError(t, call(helper, methods.ConversationOpenMethod, methods.ConversationOpen{ConversationID: id, Intent: "view"}, &opened))
	require.NotNil(t, opened.Binding)
	runCLI("chat", "open", id)
	select {
	case selected := <-peer.opened:
		require.Equal(t, id, selected)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case <-helper.opened:
		t.Fatal("writer opened its own window")
	default:
	}
	require.NoError(t, call(peer, methods.ConversationMarkReadMethod, methods.ConversationMarkRead{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, ThroughSeq: seen}, nil))
	var history methods.ConversationAgentHistoryResult
	agentParams := transportObject{"agentServer": "fixture", "cwd": root}
	var refreshed methods.ConversationAgentStateResult
	require.NoError(t, call(peer, methods.ConversationAgentRefreshConfigMethod, agentParams, &refreshed))
	for _, client := range []*transportProbe{helper, peer} {
		received := false
		for !received {
			select {
			case change := <-client.agentChanges:
				received = change.AgentServer == "fixture" && change.Revision >= refreshed.Revision
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	require.NoError(t, call(peer, methods.ConversationAgentStateMethod, agentParams, nil))
	require.NoError(t, call(peer, methods.ConversationAgentHistoryMethod, agentParams, &history))
	require.Nil(t, history.Error)
	require.Len(t, history.Sessions, 1)
	require.Equal(t, opened.Binding.SessionID, string(history.Sessions[0].SessionId))
	require.ErrorContains(t, call(peer, methods.ConversationMCPSettingsMethod, transportObject{"conversationId": id}, nil), "MCP")
	operation := transportObject{"type": "setServerDisabled", "serverName": "fixture", "disabled": true}
	require.ErrorContains(t, call(peer, methods.ConversationMCPChangeMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "operation": operation}, nil), "MCP")
	require.Error(t, call(peer, methods.ConversationGoalActionMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "action": "pause", "expectedLeg": opened.Binding.LegID}, nil))
	require.Error(t, call(peer, methods.ConversationConfigureMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "modeId": "absent", "expectedLeg": "old-leg"}, nil))
	require.ErrorContains(t, call(peer, methods.ConversationRetryMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "failedTurnId": "old", "intent": "resend"}, nil), "retryable")
	for _, method := range []string{methods.ConversationAgentAuthenticateMethod, methods.ConversationAgentLogoutMethod} {
		params := transportObject{"agentServer": "fixture", "requestId": uuid.NewString()}
		if method == methods.ConversationAgentAuthenticateMethod {
			params["methodId"] = "absent"
		}
		var op methods.ConversationAgentOperationResult
		require.NoError(t, call(peer, method, params, &op))
		require.Equal(t, "failed", op.Outcome)
	}
	// The login stays blocked until the issuing peer receives progress.
	authGate := filepath.Join(root, "authenticate.hold")
	require.NoError(t, os.WriteFile(authGate, nil, 0600))
	var login methods.ConversationAgentOperationResult
	loggedIn := make(chan error, 1)
	go func() {
		loggedIn <- call(peer, methods.ConversationAgentAuthenticateMethod, transportObject{"agentServer": "fixture", "requestId": uuid.NewString(), "methodId": "fixture-login"}, &login)
	}()
	select {
	case msg := <-peer.authProgress:
		require.Equal(t, "scoped fixture login", msg)
	case err := <-loggedIn:
		t.Fatalf("login finished before progress: %v (%+v)", err, login)
	case <-time.After(5 * time.Second):
		t.Fatal("missing live login instructions")
	}
	require.NoError(t, os.Remove(authGate))
	require.NoError(t, <-loggedIn)
	require.Equal(t, "succeeded", login.Outcome)
	select {
	case <-helper.authProgress:
		t.Fatal("login progress reached another instance")
	default:
	}
	var leaked int
	require.NoError(t, db.QueryRow("SELECT count(*) FROM conversation_events WHERE data_json LIKE '%scoped fixture login%'").Scan(&leaked))
	require.Zero(t, leaked)
	require.NoError(t, call(helper, methods.ConversationDebugClearMethod, methods.ConversationDebugTarget{AgentServer: "fixture", CaptureID: &capture.CaptureID}, nil))
	// The real fixture advertises session/list but cannot delete a bound session.
	// A definitive refusal must be replayable and leave later management possible.
	deniedDelete := methods.ConversationManage{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, Action: "delete", ExpectedBinding: &opened.Binding.ConversationBindingIdentity}
	for _, client := range []*transportProbe{helper, peer} {
		var wire *rpc.Error
		require.ErrorAs(t, call(client, methods.ConversationManageMethod, deniedDelete, nil), &wire)
		require.NotNil(t, wire.Data)
		require.JSONEq(t, `{"reason":"UNSUPPORTED"}`, string(*wire.Data))
	}
	require.NoError(t, call(peer, methods.ConversationRenameMethod, methods.ConversationRename{ConversationCommand: methods.ConversationCommand{ConversationID: id, CommandID: uuid.NewString()}, ExpectedBinding: &opened.Binding.ConversationBindingIdentity, Title: "Chosen name"}, nil))
	const empty = "empty-delete"
	require.NoError(t, call(helper, methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": empty, "agentServer": "fixture"}, nil))
	remove := methods.ConversationManage{ConversationCommand: methods.ConversationCommand{ConversationID: empty, CommandID: uuid.NewString()}, Action: "delete"}
	var deleted, replayed methods.ConversationAck
	require.NoError(t, call(helper, methods.ConversationManageMethod, remove, &deleted))
	require.NoError(t, call(peer, methods.ConversationManageMethod, remove, &replayed))
	require.Equal(t, deleted, replayed)
	var restart methods.ConversationAgentOperationResult
	require.NoError(t, call(peer, methods.ConversationAgentRestartMethod, transportObject{"agentServer": "fixture", "requestId": uuid.NewString()}, &restart))
	require.Equal(t, "succeeded", restart.Outcome)
	// Simulate a cold, previously configured bypass conversation. An unproven
	// native caller must be refused before the provider receives a new prompt.
	require.NoError(t, peer.conn.Call(ctx, "shutdown", nil, nil))
	require.NoError(t, helper.conn.Call(ctx, "shutdown", nil, nil))
	_, err = db.Exec(`UPDATE conversations SET metadata_json=json_set(coalesce(metadata_json,'{}'),'$.sessionConfig',json('{"selections":{"mode":"bypassPermissions"},"modeId":"bypassPermissions"}')) WHERE id=?`, id)
	require.NoError(t, err)
	cold, _, err := startFramedHelper(t, ctx, opts)
	require.NoError(t, err)
	refusal := cold.conn.Call(ctx, methods.ControlDispatchMethod, transportObject{"command": "chat.send", "args": transportObject{"conversationId": id, "requestId": "cold-unproven", "text": "forbidden"}}, nil)
	require.Error(t, refusal)
	require.Contains(t, strings.ToLower(refusal.Error()), "permission")
	calls, err := os.ReadFile(counter)
	require.NoError(t, err)
	require.Equal(t, 3, bytes.Count(calls, []byte(`"session/prompt"`)))
	require.Equal(t, 1, bytes.Count(calls, []byte(`"_session/steering"`)))
	t.Logf("durable sequence: %s", strings.Join(sequence, ", "))
	t.Logf("three prompts, one steer, one winning answer, both viewers matched durable rows through %d", seen)
}

// actionsCLI supplies the desktop socket handshake and relays control dispatch
// unchanged. The production CLI performs discovery, cursor handling and output.
func actionsCLI(t *testing.T, ctx context.Context, root string, peer *transportProbe) func(...string) []byte {
	t.Helper()
	bin := fixtureBinary(t, ctx, root, "CAMBER_CLI_BIN", "camber", "../../../../cmd/amber")
	dir, err := os.MkdirTemp("/tmp", "camber-4f-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "control.sock")
	listener, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	const instance = "fixture-actions"
	manifest, err := json.Marshal(transportObject{"instanceId": instance, "protocolVersion": 1, "socketPath": socket})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "fixture.json"), manifest, 0600))
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			func() {
				defer conn.Close()
				var req struct {
					Method, InstanceID string
					ID                 int
					Params             json.RawMessage
				}
				if json.NewDecoder(conn).Decode(&req) != nil || req.InstanceID != instance {
					return
				}
				reply := transportObject{"jsonrpc": "2.0", "id": req.ID}
				switch req.Method {
				case "camber/control/handshake":
					reply["result"] = transportObject{"instanceId": instance, "protocolVersion": 1}
				case methods.ControlDispatchMethod:
					var raw json.RawMessage
					if err := peer.conn.Call(ctx, req.Method, req.Params, &raw); err != nil {
						reply["error"] = transportObject{"code": -32603, "message": err.Error()}
					} else {
						reply["result"] = raw
					}
				default:
					return
				}
				_ = json.NewEncoder(conn).Encode(reply)
			}()
		}
	}()
	return func(args ...string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, append([]string{"--instance", instance, "--json"}, args...)...)
		cmd.Env = append(os.Environ(), "CAMBER_CONTROL_DIR="+dir, "CAMBER_CALLER_TOKEN=")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return out
	}
}

func TestOwnedShellActions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0700))
	for key, file := range map[string]string{"CAMBER_ASSISTANT_CONFIG_PATH": "assistant.json", "CAMBER_ACP_NAV_DB_PATH": "nav.db", "CAMBER_REMOTE_ACCESS_STATE": "remote.json", "CAMBER_SHELL_ENV_CACHE_PATH": "shell.json"} {
		t.Setenv(key, filepath.Join(root, file))
	}
	t.Setenv("CAMBER_HELPER_BIN", fixtureBinary(t, ctx, root, "CAMBER_HELPER_BIN", "helper", "../../../../cmd/amber-helper"))
	agent := fixtureBinary(t, ctx, root, "CAMBER_OWNED_AGENT_BIN", "agent", "../../../camber-cli/testdata/owned-agent")
	counter := filepath.Join(root, "calls")
	cfg, err := json.Marshal(transportObject{"agent_servers": transportObject{"fixture": transportObject{"type": "custom", "command": agent, "args": []string{"--counter", counter, "--history-dir", root, "--gate-dir", root}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(os.Getenv("CAMBER_ASSISTANT_CONFIG_PATH"), cfg, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "auth-progress.enabled"), nil, 0600))

	require.NoError(t, os.WriteFile(filepath.Join(root, "config.enabled"), nil, 0600))
	source, _ := json.Marshal(transportObject{"cwd": root, "updates": []any{}})
	require.NoError(t, os.WriteFile(filepath.Join(root, "session-8.json"), source, 0600))
	locked, _ := json.Marshal(transportObject{"cwd": root, "readOnly": true})
	require.NoError(t, os.WriteFile(filepath.Join(root, "session-9.json"), locked, 0600))
	helper, _, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop"})
	require.NoError(t, err)
	require.NoError(t, helper.conn.Call(ctx, "camber/primary/attach", transportObject{"endpoint": "shell"}, nil))
	call := func(method string, params, out any) error {
		return helper.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "shell", "method": method, "params": params}, out)
	}
	db, err := sql.Open("sqlite3", acpnav.DesktopStorePath(os.Getenv("CAMBER_ACP_NAV_DB_PATH")))
	require.NoError(t, err)
	defer db.Close()
	var settings methods.ConversationMCPSettingsResult
	require.NoError(t, call(methods.ConversationMCPSettingsMethod, transportObject{"agentServer": "fixture"}, &settings))
	require.Equal(t, []string{"fixture"}, settings.LocalMCPServerNames)
	mutation := transportObject{"agentServer": "fixture", "commandId": uuid.NewString(), "operation": transportObject{"type": "setServerDisabled", "serverName": "fixture", "disabled": true}}
	for range 2 {
		require.NoError(t, call(methods.ConversationMCPChangeMethod, mutation, nil))
	}
	records, err := os.ReadFile(counter)
	require.NoError(t, err)
	require.Equal(t, 1, bytes.Count(records, []byte(`"_poolside/mcp/set_server_disabled"`)))
	var visible int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM conversations").Scan(&visible))
	require.Zero(t, visible)
	var view methods.ConversationOpenResult
	historical := transportObject{"intent": "inspect", "conversationId": "prior", "agentServer": "fixture", "discoveredSessionId": "session-8", "cwd": root, "workspace": "IDE"}
	require.NoError(t, call(methods.ConversationOpenMethod, historical, &view))
	require.True(t, view.ReadOnly)
	require.NotNil(t, view.Binding)
	require.Equal(t, "session-8", view.Binding.SessionID)
	require.NoError(t, call(methods.ConversationManageMethod, transportObject{"conversationId": "prior", "commandId": uuid.NewString(), "expectedBinding": view.Binding.ConversationBindingIdentity, "action": "restore", "restoreWorkspace": root}, nil))
	var workspace string
	require.NoError(t, db.QueryRow("SELECT workspace_path FROM conversations WHERE id='prior' AND archived=0").Scan(&workspace))
	canonical, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	require.Equal(t, canonical, workspace)
	immutable := transportObject{"intent": "inspect", "conversationId": "locked", "agentServer": "fixture", "discoveredSessionId": "session-9", "cwd": root, "workspace": root}
	require.NoError(t, call(methods.ConversationOpenMethod, immutable, &view))
	require.NotNil(t, view.Binding)
	require.ErrorContains(t, call(methods.ConversationManageMethod, transportObject{"conversationId": "locked", "commandId": uuid.NewString(), "expectedBinding": view.Binding.ConversationBindingIdentity, "action": "restore"}, nil), "read-only")
	historical["conversationId"] = "duplicate"
	require.Error(t, call(methods.ConversationOpenMethod, historical, nil))
	var count int
	require.NoError(t, db.QueryRow("SELECT COUNT(*) FROM conversations WHERE id='duplicate'").Scan(&count))
	require.Zero(t, count)
	require.NoError(t, call(methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": "model", "agentServer": "fixture", "cwd": root}, nil))
	var title string
	require.NoError(t, db.QueryRow("SELECT title FROM conversations WHERE id=?", "model").Scan(&title))
	require.Equal(t, "New conversation", title)
	id := uuid.NewString()
	p := transportObject{"commandId": id, "conversationId": "model", "dispatch": "start", "text": "hello", "content": []any{transportObject{"type": "text", "text": "hello"}}, "draftConfig": transportObject{"selections": transportObject{"model": "large", "fast": true, "smallOnly": true, "mode": "no-longer-offered"}}}
	require.NoError(t, call(methods.ConversationSendBlocksMethod, p, nil))
	require.NoError(t, call(methods.ConversationSendBlocksMethod, p, nil))
	p["draftConfig"] = transportObject{"selections": transportObject{"model": "small"}}
	require.Error(t, call(methods.ConversationSendBlocksMethod, p, nil))
	var model string
	var fast, smallOnly sql.NullString
	require.NoError(t, db.QueryRow("SELECT json_extract(metadata_json,'$.sessionConfig.selections.model'),json_extract(metadata_json,'$.sessionConfig.selections.fast'),json_extract(metadata_json,'$.sessionConfig.selections.smallOnly') FROM conversations WHERE id=?", "model").Scan(&model, &fast, &smallOnly))
	require.Equal(t, "large", model)
	require.False(t, fast.Valid)
	require.False(t, smallOnly.Valid)
	require.Eventually(t, func() bool { raw, _ := os.ReadFile(counter); return bytes.Count(raw, []byte(`"session/prompt"`)) == 1 }, time.Second, time.Millisecond)
	project := filepath.Join(root, "command-project")
	require.NoError(t, os.Mkdir(project, 0700))
	require.NoError(t, helper.conn.Call(ctx, methods.ACPNavUpsertProjectMethod, transportObject{"path": project, "name": "Command fixture"}, nil))
	require.NoError(t, helper.conn.Call(ctx, methods.ACPNavSetProjectSettingsMethod, transportObject{"path": project, "userPrompt": "Fixture project instructions"}, nil))
	require.NoError(t, call(methods.ConversationOpenMethod, transportObject{"intent": "draft", "conversationId": "slash", "agentServer": "fixture", "cwd": project, "workspace": project}, nil))
	require.NoError(t, call(methods.ConversationSendBlocksMethod, transportObject{"conversationId": "slash", "commandId": uuid.NewString(), "dispatch": "start", "text": "/help", "content": []any{transportObject{"type": "text", "text": "/help"}}, "newSessionMeta": transportObject{"useHostContext": true, "claudeCode": transportObject{}}}, nil))
	// Admission returns before the fixture finishes writing its history.
	// Let the final turn settle before removing the fixture's directory.
	require.Eventually(t, func() bool {
		var ended int
		err := db.QueryRow("SELECT COUNT(*) FROM conversation_events WHERE conversation_id = 'slash' AND kind = 'turnEnded'").Scan(&ended)
		return err == nil && ended == 1
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, helper.conn.Call(ctx, "shutdown", nil, nil))
}

func TestOwnedWorktreeRemoval(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	for key, file := range map[string]string{"CAMBER_ASSISTANT_CONFIG_PATH": "assistant.json", "CAMBER_ACP_NAV_DB_PATH": "nav.db", "CAMBER_REMOTE_ACCESS_STATE": "remote.json", "CAMBER_SHELL_ENV_CACHE_PATH": "shell.json"} {
		t.Setenv(key, filepath.Join(root, file))
	}
	t.Setenv("CAMBER_HELPER_BIN", fixtureBinary(t, ctx, root, "CAMBER_HELPER_BIN", "helper", "../../../../cmd/amber-helper"))
	agent := fixtureBinary(t, ctx, root, "CAMBER_OWNED_AGENT_BIN", "agent", "../../../camber-cli/testdata/owned-agent")
	counter := filepath.Join(root, "calls")
	config, err := json.Marshal(transportObject{"agent_servers": transportObject{"fixture": transportObject{"type": "custom", "command": agent, "args": []string{"--counter", counter, "--history-dir", root, "--gate-dir", root}}}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(os.Getenv("CAMBER_ASSISTANT_CONFIG_PATH"), config, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "claude.enabled"), nil, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "auth-progress.enabled"), nil, 0600))
	helper, init, err := startFramedHelper(t, ctx, transportObject{"assistantHost": "desktop"})
	require.NoError(t, err)
	runCLI := actionsCLI(t, ctx, root, helper)
	require.NoError(t, helper.conn.Call(ctx, "camber/primary/attach", transportObject{"endpoint": "worktree"}, nil))
	call := func(method string, p any) {
		t.Helper()
		require.NoError(t, helper.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "worktree", "method": method, "params": p}, nil))
	}
	repo := filepath.Join(root, "repo")
	git := func(args ...string) {
		t.Helper()
		out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}
	git("init", repo)
	git("-C", repo, "-c", "user.name=Fixture", "-c", "user.email=f@example.invalid", "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "fixture")
	target, other := filepath.Join(root, "idle-worktree"), filepath.Join(root, "busy-worktree")
	require.NoError(t, helper.conn.Call(ctx, methods.ACPNavUpsertProjectMethod, methods.ACPNavUpsertProjectParams{Path: repo}, nil))
	for _, path := range []string{target, other} {
		git("-C", repo, "worktree", "add", "--detach", path)
		require.NoError(t, helper.conn.Call(ctx, methods.ACPNavUpsertProjectMethod, methods.ACPNavUpsertProjectParams{Path: path, ParentPath: &repo, IsWorktree: true}, nil))
	}

	db, err := sql.Open("sqlite3", acpnav.DesktopStorePath(os.Getenv("CAMBER_ACP_NAV_DB_PATH")))
	require.NoError(t, err)
	defer db.Close()
	waitEnd := func(id string) {
		t.Helper()
		require.Eventually(t, func() bool {
			var status string
			return db.QueryRowContext(ctx, "SELECT json_extract(data_json,'$.status') FROM conversation_events WHERE conversation_id=? AND kind='turnEnded'", id).Scan(&status) == nil && status == "completed"
		}, 10*time.Second, 10*time.Millisecond)
	}
	draft := func(id, path string) {
		t.Helper()
		call(methods.ConversationOpenMethod, transportObject{"conversationId": id, "intent": "draft", "agentServer": "fixture", "workspace": path, "cwd": path})
	}
	send := func(id, text string) {
		t.Helper()
		call(methods.ConversationSendBlocksMethod, transportObject{"conversationId": id, "commandId": uuid.NewString(), "dispatch": "start", "text": text, "content": []transportObject{{"type": "text", "text": text}}})
	}
	draft("idle-draft", target)
	for _, id := range []string{"archived", "warm-claude"} {
		draft(id, target)
		send(id, "fixture hello")
		waitEnd(id)
	}
	runCLI("chat", "archive", "archived")
	var warmSession string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT session_id FROM conversations WHERE id='warm-claude'").Scan(&warmSession))
	sub := uuid.NewString()
	storeID := init["capabilities"].(map[string]any)["experimental"].(map[string]any)["conversation"].(map[string]any)["storeId"]
	call(methods.ConversationSubscribeV2Method, transportObject{"conversationId": "warm-claude", "storeId": storeID, "subscriptionId": sub, "afterSeq": 0})
	call(methods.ConversationSetPresenceMethod, transportObject{"subscriptionId": sub, "visible": true, "focused": true})
	draft("active-chat", other)
	send("active-chat", "fixture approval")
	var seq int64
	var data []byte
	require.Eventually(t, func() bool {
		return db.QueryRowContext(ctx, "SELECT seq, data_json FROM conversation_events WHERE conversation_id='active-chat' AND kind='approvalRequested'").Scan(&seq, &data) == nil
	}, 5*time.Second, 10*time.Millisecond)
	var card methods.ConversationApprovalRequested
	require.NoError(t, json.Unmarshal(data, &card))

	// Registration has the write lock, but readers still see a standalone
	// workspace. Removal must wait for registration before checking live turns.
	_, err = db.ExecContext(ctx, "UPDATE projects SET parent_path=NULL WHERE path=?", other)
	require.NoError(t, err)
	registration, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer registration.Rollback()
	_, err = registration.ExecContext(ctx, "UPDATE projects SET parent_path=? WHERE path=?", repo, other)
	require.NoError(t, err)
	removal, err := helper.conn.DispatchCall(ctx, methods.ACPNavRemoveProjectMethod, methods.ACPNavRemoveProjectParams{Path: repo})
	require.NoError(t, err)
	result := make(chan error, 1)
	go func() { result <- removal.Wait(ctx, nil) }()
	select {
	case err := <-result:
		t.Fatalf("removal returned before registration committed: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	require.NoError(t, registration.Commit())
	require.ErrorContains(t, <-result, "BUSY")
	var workspace string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT workspace_path FROM conversations WHERE id='active-chat'").Scan(&workspace))
	require.Equal(t, other, workspace)

	// The active child worktree protects its parent project, while an
	// unrelated project can be removed with the turn still running.
	unrelated := filepath.Join(root, "unrelated-project")
	require.NoError(t, os.Mkdir(unrelated, 0700))
	require.NoError(t, helper.conn.Call(ctx, methods.ACPNavUpsertProjectMethod, methods.ACPNavUpsertProjectParams{Path: unrelated}, nil))
	require.ErrorContains(t, helper.conn.Call(ctx, methods.ACPNavRemoveProjectMethod, methods.ACPNavRemoveProjectParams{Path: repo}, nil), "BUSY")
	var nav methods.ACPNavState
	require.NoError(t, helper.conn.Call(ctx, methods.ACPNavRemoveProjectMethod, methods.ACPNavRemoveProjectParams{Path: unrelated}, &nav))
	for _, project := range nav.Projects {
		require.NotEqual(t, unrelated, project.Path)
	}

	// Keep the provider waiting for user input while removing another worktree.
	authGate := filepath.Join(root, "authenticate.hold")
	require.NoError(t, os.WriteFile(authGate, nil, 0600))
	var loginResult methods.ConversationAgentOperationResult
	login := make(chan error, 1)
	go func() {
		login <- helper.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "worktree", "method": methods.ConversationAgentAuthenticateMethod, "params": transportObject{"agentServer": "fixture", "requestId": uuid.NewString(), "methodId": "fixture-login"}}, &loginResult)
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(root, "authenticate.reached"))
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	// Pause inside teardown, after the helper has reserved the target. An open
	// elsewhere must succeed, even when a login and teardown are both pending.
	settings := methods.ACPNavSetProjectSettingsParams{Path: repo, TeardownScript: "touch ../teardown.reached && while test -f ../teardown.hold; do sleep 0.05; done"}
	require.NoError(t, helper.conn.Call(ctx, methods.ACPNavSetProjectSettingsMethod, settings, nil))
	teardownGate := filepath.Join(root, "teardown.hold")
	require.NoError(t, os.WriteFile(teardownGate, nil, 0600))
	removed := make(chan error, 1)
	go func() {
		removed <- helper.conn.Call(ctx, methods.ControlDispatchMethod, transportObject{"command": "worktrees.remove", "args": transportObject{"workspacePath": target}}, nil)
	}()
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(root, "teardown.reached"))
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	draft("unrelated-draft", other)
	err = helper.conn.Call(ctx, "camber/primary/request", transportObject{"endpoint": "worktree", "method": methods.ConversationOpenMethod, "params": transportObject{
		"conversationId": "overlapping-draft", "intent": "draft", "agentServer": "fixture", "workspace": other, "cwd": other, "workingDirectories": []string{target},
	}}, nil)
	require.ErrorContains(t, err, "Workspace has an operation in progress")
	select {
	case msg := <-helper.authProgress:
		require.Equal(t, "scoped fixture login", msg)
	case <-time.After(5 * time.Second):
		t.Fatal("missing live login instructions")
	}
	require.NoError(t, helper.conn.Call(ctx, methods.ControlDispatchMethod, transportObject{"command": "chat.list"}, nil))
	require.NoError(t, os.Remove(authGate))
	require.NoError(t, <-login)
	require.Equal(t, "succeeded", loginResult.Outcome)

	err = helper.conn.Call(ctx, methods.ControlDispatchMethod, transportObject{"command": "worktrees.remove", "args": transportObject{"workspacePath": other}}, nil)
	require.ErrorContains(t, err, "active-chat has a running turn")
	require.DirExists(t, other)
	a := card.Approval
	call(methods.ConversationRespondMethod, methods.ConversationRespond{
		ConversationCommand: methods.ConversationCommand{ConversationID: "active-chat", CommandID: uuid.NewString()}, RequestSeq: seq,
		Answer: methods.ACPApprovalsRespondParams{Kind: a.Kind, ID: a.ID, AgentServer: a.AgentServer, SessionID: a.SessionID, OptionID: "allow"},
	})
	waitEnd("active-chat")
	require.NoError(t, os.Remove(teardownGate))
	require.NoError(t, <-removed)
	require.NoDirExists(t, target)
	var draftCount int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM conversations WHERE id='idle-draft'").Scan(&draftCount))
	require.Zero(t, draftCount)
	for _, id := range []string{"archived", "warm-claude"} {
		var archived bool
		var workspace string
		require.NoError(t, db.QueryRowContext(ctx, "SELECT archived, workspace_path FROM conversations WHERE id=?", id).Scan(&archived, &workspace))
		require.True(t, archived)
		require.Equal(t, repo, workspace)
	}
	records, err := os.ReadFile(counter)
	require.NoError(t, err)
	require.Contains(t, string(records), fmt.Sprintf(`{"method":"session/close","sessionId":%q}`, warmSession))

	runCLI("worktrees", "remove", other)
	require.NoDirExists(t, other)
}

func TestInteractiveWorktreeRemovalAdmission(t *testing.T) {
	h := &CamberHandler{}
	mode := &desktopConversations{}
	h.desktopOwned.Store(mode)
	request := ownedwriter.Request{Method: methods.ACPNavRemoveWorktreeMethod}
	mode.admissions.Lock()
	_, err := h.dispatchDesktopCommand(t.Context(), nil, nil, request)
	mode.admissions.Unlock()
	require.EqualError(t, err, conversationError(methods.ConversationReasonBusy).Error())
	mode.admissions.RLock()
	defer mode.admissions.RUnlock()
	_, err = h.dispatchDesktopCommand(t.Context(), nil, nil, request)
	require.EqualError(t, err, conversationError(methods.ConversationReasonForbidden).Error())
}

func TestAgentRemovalWaitsForConfigRefresh(t *testing.T) {
	mode := &desktopConversations{}
	mode.admissions.RLock()
	result := make(chan error, 1)
	go func() { result <- mode.lockAgentRemoval(t.Context()) }()
	select {
	case err := <-result:
		mode.admissions.RUnlock()
		require.FailNowf(t, "removal returned during config refresh", "%v", err)
	case <-time.After(50 * time.Millisecond):
		mode.admissions.RUnlock()
	}
	require.NoError(t, <-result)
	defer mode.admissions.Unlock()
	require.False(t, mode.admissions.TryRLock())
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, mode.lockAgentRemoval(ctx), context.DeadlineExceeded)
}
