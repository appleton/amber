//go:build integration

package ambercli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
)

func TestAttachEndToEnd(t *testing.T) {
	helper := identity.Getenv("AMBER_HELPER_BIN")
	require.NotEmpty(t, helper, "set AMBER_HELPER_BIN to a built amber-helper")
	helper, err := filepath.Abs(helper)
	require.NoError(t, err)
	fixture := filepath.Join(t.TempDir(), "owned-agent")
	build := exec.CommandContext(t.Context(), "go", "build", "-tags=fts5", "-o", fixture, "./testdata/owned-agent")
	output, err := build.CombinedOutput()
	require.NoError(t, err, "%s", output)

	t.Run("lost Ack paging and recovery", func(t *testing.T) {
		h := newAttachHarness(t, helper, fixture, false)
		h.start()
		left := h.watch(0)

		const prompt = "fixture long approval"
		id := uuid.NewString()
		// Only write the request on this connection. The approval on another
		// socket proves the helper dispatched it before we discard its reply.
		conn, err := newAttachClient().connect(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		require.NoError(t, conn.WriteJSON(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "amber/conversation/send",
			"params": map[string]any{"conversationId": attachTestConversation, "commandId": id, "dispatch": "start", "text": prompt},
		}))
		live := left.through("approvalRequested")
		require.NoError(t, conn.Close())
		require.Greater(t, len(live), 128)
		assert.Equal(t, 132, countAttachKinds(live, "acp")) // 131 text deltas and one tool call
		assert.Contains(t, string(live[2].Data), `"original":true`)
		initial := h.page(0)
		assert.Equal(t, int64(len(live)), initial.HeadSeq)
		assert.Equal(t, live[:128], initial.Events)
		right := h.watch(0)
		assert.Equal(t, live, right.through("approvalRequested"))
		right.stop()

		ack := h.send(id, "start", prompt)
		assert.Equal(t, methods.ConversationAck{CommandID: id, Seq: 2}, ack)
		assert.Equal(t, 1, countAttachKinds(live, "userMessage"))
		assert.Equal(t, 1, h.calls("session/prompt"))

		queued := h.send(uuid.NewString(), "queue", "fixture hello")
		right = h.watch(live[len(live)-1].Seq)
		leftBefore := left.through("queueChanged")
		rightBefore := right.through("queueChanged")
		require.Len(t, rightBefore, 1)
		assert.Equal(t, leftBefore[len(live):], rightBefore)
		assert.Equal(t, queued.Seq, rightBefore[0].Seq)

		h.stop(true)
		h.start()
		recovered := left.throughSeq(queued.Seq + 3)
		assert.Equal(t, recovered[len(live):], right.throughSeq(queued.Seq+3))
		assert.Equal(t, 1, countAttachKinds(recovered, "approvalResolved"))
		assert.Equal(t, 2, countAttachKinds(recovered, "queueChanged"))
		assert.Contains(t, string(recovered[len(recovered)-2].Data), `"status":"interrupted"`)
		assert.Contains(t, string(recovered[len(recovered)-1].Data), `"action":"dropped"`)
		head := recovered[len(recovered)-1].Seq
		assert.Equal(t, ack, h.send(id, "start", prompt))
		assert.Equal(t, 1, h.calls("session/prompt"))

		h.stop(false)
		h.start()
		page := h.page(head)
		assert.Equal(t, head, page.HeadSeq)
		assert.Empty(t, page.Events)
		assert.Equal(t, ack, h.send(id, "start", prompt))
		assert.Equal(t, 1, h.calls("session/prompt"))
	})

	t.Run("permission cancel and cold restore", func(t *testing.T) {
		h := newAttachHarness(t, helper, fixture, true)
		h.start()
		view := h.watch(0)
		h.send(uuid.NewString(), "start", "fixture approval")
		pending := view.through("approvalRequested")
		event := pending[len(pending)-1]
		var approval methods.ConversationApprovalRequested
		require.NoError(t, json.Unmarshal(event.Data, &approval))
		card := approval.Approval
		answer := methods.ACPApprovalsRespondParams{
			Kind: card.Kind, AgentServer: card.AgentServer, SessionID: card.SessionID, ID: card.ID, OptionID: "allow",
		}
		answerJSON, err := json.Marshal(answer)
		require.NoError(t, err)
		var answerAck methods.ConversationAck
		h.command(&answerAck, "respond", attachTestConversation, "--request-seq", strconv.FormatInt(event.Seq, 10), "--answer-json", string(answerJSON))
		settled := view.through("turnEnded")
		assert.Equal(t, 1, countAttachKinds(settled, "approvalResolved"))
		assert.Contains(t, view.output.String(), "Permission allow.")
		assert.Contains(t, string(settled[len(settled)-1].Data), `"status":"completed"`)
		head := settled[len(settled)-1].Seq
		view.stop()

		h.stop(false)
		h.start()
		view = h.watch(head)
		id := uuid.NewString()
		h.send(id, "start", "fixture approval")
		view.through("approvalRequested")
		var cancelAck methods.ConversationAck
		h.command(&cancelAck, "cancel", attachTestConversation, "--turn-id", attachTestConversation+"/"+id)
		stopped := view.through("turnEnded")
		assert.Equal(t, 1, countAttachKinds(stopped, "userMessage"))
		assert.NotContains(t, view.output.String(), "user_message_chunk", "cold restore must suppress historical ACP replay")
		assert.Equal(t, 1, countAttachKinds(stopped, "cancelRequested"))
		assert.Contains(t, string(stopped[len(stopped)-1].Data), `"status":"cancelled"`)
		assert.Equal(t, 2, h.calls("session/prompt"))
		assert.Equal(t, 1, h.calls("session/new"))
		assert.Equal(t, 1, h.calls("session/load"))
		assert.Equal(t, 1, h.calls("session/cancel"))
	})

	t.Run("pre-reply collision leaves incumbent intact", func(t *testing.T) {
		h := newAttachHarness(t, helper, fixture, false, "--early-new")
		h.start()
		seed := h.page(0)
		require.Len(t, seed.Events, 1)
		assert.Contains(t, string(seed.Events[0].Data), "Fixture before new reply.")
		assert.Contains(t, string(seed.Events[0].Data), `"sessionId":"session-1"`)

		view := h.watch(seed.HeadSeq)
		h.send(uuid.NewString(), "start", "fixture hello")
		settled := view.through("turnEnded")
		assert.Contains(t, string(settled[len(settled)-1].Data), `"status":"completed"`)
		view.stop()
		before := h.page(0)
		h.stop(false)

		// A new stateless agent reuses session-1 and emits a delta before
		// returning the ID. The candidate must never publish those frames
		// to the incumbent, even across another recovery.
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		output, err := h.seedCommand(ctx, "collision-candidate").CombinedOutput()
		var exit *exec.ExitError
		require.ErrorAs(t, err, &exit, "%s", output)
		require.Contains(t, string(output), "seed owned conversation: agent session binding already in use")
		assert.Equal(t, 2, h.calls("session/new"))
		assert.Equal(t, 1, h.calls("session/prompt"))

		for range 2 {
			h.start()
			after := h.page(0)
			assert.Equal(t, before.HeadSeq, after.HeadSeq)
			assert.Equal(t, before.Events, after.Events)
			assert.Equal(t, 1, h.calls("session/prompt"))
			h.stop(false)
		}
	})
}

const attachTestConversation = "owned-parity"

type attachHarness struct {
	t                          *testing.T
	helper, root, state, count string
	address, token             string
	process                    *exec.Cmd
	done                       chan error
	log                        *os.File
}

func newAttachHarness(t *testing.T, helper, agent string, persisted bool, fixtureOptions ...string) *attachHarness {
	t.Helper()
	root := t.TempDir()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())
	token := make([]byte, 32)
	_, err = rand.Read(token)
	require.NoError(t, err)
	h := &attachHarness{
		t: t, helper: helper, root: root, state: filepath.Join(root, "state"),
		count: filepath.Join(root, "calls.jsonl"), address: address, token: hex.EncodeToString(token),
	}
	require.NoError(t, os.Mkdir(h.state, 0o700))
	args := append([]string{"--counter", h.count}, fixtureOptions...)
	if persisted {
		args = append(args, "--history-dir", filepath.Join(root, "history"))
	}
	config, err := json.Marshal(map[string]any{
		"default_agent_server": "owned-fixture",
		"agent_servers": map[string]any{
			"owned-fixture": map[string]any{"type": "custom", "command": agent, "args": args},
		},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "assistant.json"), config, 0o600))
	t.Setenv("AMBER_SERVE_URL", "http://"+address)
	t.Setenv("AMBER_SERVE_TOKEN", h.token)
	t.Cleanup(func() {
		h.stop(false)
		if t.Failed() {
			log, _ := os.ReadFile(filepath.Join(root, "helper.log"))
			t.Logf("standalone helper log:\n%s", log)
		}
	})
	return h
}

func (h *attachHarness) start() {
	h.t.Helper()
	cmd := h.seedCommand(context.Background(), attachTestConversation)
	log, err := os.OpenFile(filepath.Join(h.root, "helper.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	require.NoError(h.t, err)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		_ = log.Close()
		require.NoError(h.t, err)
	}
	h.process, h.log = cmd, log
	done := make(chan error, 1)
	h.done = done
	go func() { done <- cmd.Wait() }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			h.process = nil
			_ = log.Close()
			require.FailNow(h.t, "helper exited before readiness", "%v", err)
		default:
		}
		ctx, cancel := context.WithTimeout(h.t.Context(), 200*time.Millisecond)
		var result json.RawMessage
		err := newAttachClient().call(ctx, "amber/conversation/list", struct{}{}, &result)
		cancel()
		if err == nil {
			var list methods.ConversationListResult
			h.command(&list, "list")
			require.Len(h.t, list.Conversations, 1)
			require.Equal(h.t, attachTestConversation, list.Conversations[0].ConversationID)
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	require.FailNow(h.t, "helper failed to become ready")
}

func (h *attachHarness) seedCommand(ctx context.Context, seed string) *exec.Cmd {
	_, port, err := net.SplitHostPort(h.address)
	require.NoError(h.t, err)
	cmd := exec.CommandContext(ctx, h.helper, "serve", "--state-dir", h.state, "--port", port,
		"--seed", seed, "--agent", "owned-fixture", "--workspace", h.root)
	cmd.Dir = h.root
	cmd.Env = []string{
		"HOME=" + h.root,
		"PATH=" + identity.Getenv("PATH"),
		"AMBER_SERVE_TOKEN=" + h.token,
		"AMBER_ASSISTANT_CONFIG_PATH=" + filepath.Join(h.root, "assistant.json"),
		"XDG_CONFIG_HOME=" + h.root,
		"XDG_CACHE_HOME=" + h.root,
		"XDG_STATE_HOME=" + filepath.Join(h.root, "xdg-state"),
	}
	return cmd
}

func (h *attachHarness) stop(crash bool) {
	h.t.Helper()
	if h.process == nil {
		return
	}
	if crash {
		assert.NoError(h.t, h.process.Process.Kill())
	} else {
		if err := h.process.Process.Signal(syscall.SIGTERM); !errors.Is(err, os.ErrProcessDone) {
			assert.NoError(h.t, err)
		}
	}
	select {
	case err := <-h.done:
		if !crash {
			assert.NoError(h.t, err)
		}
	case <-time.After(5 * time.Second):
		_ = h.process.Process.Kill()
		<-h.done
		assert.Fail(h.t, "timed out stopping standalone helper")
	}
	_ = h.log.Close()
	h.process = nil
}

func (h *attachHarness) command(result any, args ...string) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 5*time.Second)
	defer cancel()
	var output bytes.Buffer
	require.NoError(h.t, runAttachCLI(ctx, &output, args...))
	require.NoError(h.t, json.Unmarshal(output.Bytes(), result), "%s", output.String())
}

func (h *attachHarness) send(id, dispatch, text string) methods.ConversationAck {
	h.t.Helper()
	var ack methods.ConversationAck
	h.command(&ack, "send", attachTestConversation, "--command-id", id, "--dispatch", dispatch, "--text", text)
	return ack
}

func (h *attachHarness) page(after int64) attachSubscription {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 5*time.Second)
	defer cancel()
	var result json.RawMessage
	id := uuid.NewString()
	require.NoError(h.t, newAttachClient().call(ctx, "amber/conversation/subscribe", map[string]any{
		"conversationId": attachTestConversation, "subscriptionId": id, "afterSeq": after,
	}, &result))
	var page attachSubscription
	require.NoError(h.t, json.Unmarshal(result, &page))
	require.Equal(h.t, id, page.SubscriptionID)
	return page
}

func (h *attachHarness) calls(method string) int {
	h.t.Helper()
	raw, err := os.ReadFile(h.count)
	require.NoError(h.t, err)
	count := 0
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
		var call struct{ Method string }
		require.NoError(h.t, json.Unmarshal(line, &call))
		if call.Method == method {
			count++
		}
	}
	return count
}

type attachWatcher struct {
	t      *testing.T
	after  int64
	output attachSafeBuffer
	cancel context.CancelFunc
	done   chan error
}

func (h *attachHarness) watch(after int64) *attachWatcher {
	h.t.Helper()
	ctx, cancel := context.WithCancel(h.t.Context())
	w := &attachWatcher{t: h.t, after: after, cancel: cancel, done: make(chan error, 1)}
	go func() {
		w.done <- runAttachCLI(ctx, &w.output, "watch", attachTestConversation, "--after", strconv.FormatInt(after, 10))
	}()
	h.t.Cleanup(w.stop)
	return w
}

func (w *attachWatcher) stop() {
	w.t.Helper()
	if w.done == nil {
		return
	}
	w.cancel()
	select {
	case err := <-w.done:
		assert.ErrorIs(w.t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		assert.Fail(w.t, "attach watch did not exit after cancellation")
	}
	w.done = nil
}

func (w *attachWatcher) through(kind string) []attachEvent {
	w.t.Helper()
	return w.until(kind, func(event attachEvent) bool { return event.Kind == kind })
}

func (w *attachWatcher) throughSeq(seq int64) []attachEvent {
	w.t.Helper()
	return w.until(strconv.FormatInt(seq, 10), func(event attachEvent) bool { return event.Seq == seq })
}

func (w *attachWatcher) until(description string, matches func(attachEvent) bool) []attachEvent {
	w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	var events []attachEvent
	for time.Now().Before(deadline) {
		events = events[:0]
		for line := range strings.SplitSeq(w.output.String(), "\n") {
			if line == "" {
				continue
			}
			var event attachEvent
			require.NoError(w.t, json.Unmarshal([]byte(line), &event))
			require.Equal(w.t, w.after+int64(len(events))+1, event.Seq)
			require.Equal(w.t, attachTestConversation, event.ConversationID)
			events = append(events, event)
			if matches(event) {
				return events
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	require.FailNow(w.t, "watch did not reach "+description, "received %d rows, last rows: %+v", len(events), events[max(0, len(events)-4):])
	return nil
}

func runAttachCLI(ctx context.Context, output io.Writer, args ...string) error {
	cmd := NewCommand()
	cmd.SetOut(output)
	cmd.SetArgs(append([]string{"attach"}, args...))
	return cmd.ExecuteContext(ctx)
}

func countAttachKinds(events []attachEvent, kind string) int {
	count := 0
	for _, e := range events {
		if e.Kind == kind {
			count++
		}
	}
	return count
}
