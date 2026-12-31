package acpproxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	"github.com/appleton/amber/pkg/common/identity"
)

// This subprocess writes the response and the first live frame back to back.
// Its request log survives a forced disconnect and agent generation change.
func TestOwnedLoadFixture(t *testing.T) {
	path := identity.Getenv("AMBER_TEST_LOAD_LOG")
	if path == "" {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		os.Exit(2)
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage
			Method string
			Params struct{ SessionID, Cwd string }
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(3)
		}
		fmt.Fprintln(file, req.Method, req.Params.Cwd)
		switch req.Method {
		case "initialize":
			fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}}}}`+"\n", req.ID)
		case acpsdk.AgentMethodSessionLoad, acpsdk.AgentMethodSessionResume:
			delta := func(id, text string) {
				fmt.Printf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":%q},"_meta":{"future":42}}}}`+"\n", id, text)
			}
			delta("active", "other")
			delta("unbound-probe", "probe")
			delta(req.Params.SessionID, req.Params.Cwd)
			if req.Params.Cwd == "/resume" {
				fmt.Printf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"session_info_update","title":"Full provider title on resume"}}}`+"\n", req.Params.SessionID)
			}
			if req.Params.Cwd == "/config" {
				fmt.Printf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%q,"update":{"sessionUpdate":"config_option_update","configOptions":[]}}}`+"\n", req.Params.SessionID)
			}
			switch {
			case req.Params.Cwd == "/missing-session":
				fmt.Printf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32002,"message":"Resource not found","data":{"sessionId":%q}}}`+"\n", req.ID, req.Params.SessionID)
			case req.Params.Cwd == "/exit":
				os.Exit(0)
			case req.Params.Cwd == "/gone" || (req.Params.Cwd == "/fallback" && req.Method == acpsdk.AgentMethodSessionResume):
				fmt.Printf(`{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"try another directory or method"}}`+"\n", req.ID)
			default:
				fmt.Printf(`{"jsonrpc":"2.0","id":%s,"result":{"_meta":{"fixture":true}}}`+"\n", req.ID)
				delta(req.Params.SessionID, "after reply")
			}
		}
	}
	os.Exit(0)
}

func newOwnedLoadFixture(t *testing.T) (*Handler, OwnedLoadParams, chan string, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "calls")
	exe, err := os.Executable()
	require.NoError(t, err)
	withUserShellEnvProvider(t, os.Environ)
	h := NewHandler(func() HandlerConfig {
		return HandlerConfig{AgentServers: map[string]AgentServerConfig{
			"fixture": {Command: exe, Args: []string{"-test.run=^TestOwnedLoadFixture$"}, Env: map[string]string{"AMBER_TEST_LOAD_LOG": path}},
		}}
	}, nil, nil)
	live := make(chan string, 32)
	h.SetOwnedCapture(func(_, _ string, frame json.RawMessage) error { live <- string(frame); return nil })
	t.Cleanup(func() { assert.NoError(t, h.Close()) })
	p := OwnedLoadParams{
		ACPLoadSessionParams: methods.ACPLoadSessionParams{
			ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: "fixture"},
			LoadSessionRequest:   acpsdk.LoadSessionRequest{SessionId: "target", Cwd: "/good"},
		},
		ConversationID: "conversation",
		Begin:          func(string) error { return nil },
		Stage:          func(json.RawMessage) error { return nil },
		Publish:        func(OwnedLoadResult) error { return nil },
	}
	return h, p, live, path
}

func TestOwnedLoadIsolatesAttemptsAndLiveFrames(t *testing.T) {
	h, p, live, path := newOwnedLoadFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	g := newGlspContext(nil, nil)
	_, err := h.Initialize(ctx, &methods.ACPInitializeParams{ACPAgentServerParams: p.ACPAgentServerParams}, g)
	require.NoError(t, err)
	gen, err := h.OwnedGeneration("fixture")
	require.NoError(t, err)
	require.NoError(t, gen.Bind("active", "other conversation", func() error { return nil }))
	turn, reserved := h.beginPromptInFlight("fixture", "active", "turn")
	require.True(t, reserved)
	defer h.completeTurn("fixture", "active", turn, nil, nil)

	var attempts, staged, committed []string
	p.Begin = func(cwd string) error { attempts = append(attempts, cwd); staged = nil; return nil }
	p.Stage = func(frame json.RawMessage) error { staged = append(staged, string(frame)); return nil }
	p.Publish = func(result OwnedLoadResult) error { committed = append(committed, staged...); return nil }
	p.Cwd = "/gone"
	p.FallbackCwds = []string{"", "/gone", "/good"}
	result, err := h.OwnedLoadSession(ctx, p, g)
	require.NoError(t, err)
	assert.Equal(t, []string{"/gone", "/good"}, attempts)
	require.Len(t, committed, 1)
	assert.Contains(t, committed[0], `"text":"/good"`)
	assert.Contains(t, committed[0], `"_meta":{"future":42}`)
	assert.Equal(t, "/good", result.Cwd)
	assert.Equal(t, true, result.Meta["fixture"])
	for _, expected := range []string{"other", "other", "after reply"} {
		select {
		case frame := <-live:
			assert.Contains(t, frame, `"text":"`+expected+`"`)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	log, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, []string{"initialize", "session/load", "/gone", "session/load", "/good"}, strings.Fields(string(log)))
}

func TestOwnedLoadRestartAndRestore(t *testing.T) {
	h, p, live, path := newOwnedLoadFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	g := newGlspContext(nil, nil)
	p.Cwd = "/exit"
	var staged []string
	p.Stage = func(frame json.RawMessage) error { staged = append(staged, string(frame)); return nil }
	p.Publish = func(OwnedLoadResult) error { assert.Fail(t, "disconnected load promoted"); return nil }
	_, err := h.OwnedLoadSession(ctx, p, g)
	require.Error(t, err)
	require.Len(t, staged, 1)
	assert.Empty(t, live)
	old, err := h.OwnedGeneration("fixture")
	require.NoError(t, err)
	_, err = h.RestartServer(ctx, &p.ACPAgentServerParams, g)
	require.NoError(t, err)
	p.Restore = true
	p.Cwd = "/fallback"
	p.Publish = func(OwnedLoadResult) error { return nil }
	resp, err := h.OwnedLoadSession(ctx, p, g)
	require.NoError(t, err)
	assert.False(t, resp.Resumed)
	require.Len(t, staged, 1)
	assert.ErrorContains(t, old.Bind("target", "conversation", func() error { return nil }), "exited")
	select {
	case frame := <-live:
		assert.Contains(t, frame, "after reply")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	p.Cwd = "/resume"
	resp, err = h.OwnedLoadSession(ctx, p, g)
	require.NoError(t, err)
	assert.True(t, resp.Resumed)
	assert.Equal(t, "Full provider title on resume", resp.Title)
	p.LoadTitle = true
	resp, err = h.OwnedLoadSession(ctx, p, g)
	require.NoError(t, err)
	assert.False(t, resp.Resumed)
	assert.Equal(t, "Full provider title on resume", resp.Title)
	require.Len(t, staged, 1)
	log, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, []string{"initialize", "session/load", "/exit", "initialize", "session/resume", "/fallback", "session/load", "/fallback", "session/resume", "/resume", "session/load", "/resume"}, strings.Fields(string(log)))
}

func TestOwnedLoadCancelledRequestDrainsOnWireReply(t *testing.T) {
	const target = `{"jsonrpc":"2.0","method":"_extension","params":{"sessionId":"target"}}` + "\n"
	const reply = `{"jsonrpc":"2.0","id":1,"result":{}}` + "\n"
	h := NewHandler(dummyConfig(), nil, nil)
	var live []string
	h.SetOwnedCapture(func(_, _ string, frame json.RawMessage) error { live = append(live, string(frame)); return nil })
	tr, r, w := h.ownedReplayIO("test", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(target+reply+target)), io.Discard)
	require.NoError(t, tr.generation.Bind("target", "owner", func() error { return nil }))
	a, err := tr.begin("target", "session/load", func(json.RawMessage) error { return errors.New("cancelled stage was used") })
	require.NoError(t, err)
	_, err = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"method":"session/load","params":{"sessionId":"target"}}`)
	require.NoError(t, err)
	tr.finish(a)
	_, err = tr.begin("target", "session/load", nil)
	require.ErrorContains(t, err, "draining")
	sdk, err := io.ReadAll(r)
	require.NoError(t, err)
	assert.Equal(t, reply+target, string(sdk))
	assert.Equal(t, []string{target}, live)
	next, err := tr.begin("target", "session/load", nil)
	require.NoError(t, err)
	tr.finish(next)
}

func TestOwnedLoadProbeFence(t *testing.T) {
	const active = `{"jsonrpc":"2.0","method":"_test","params":{"sessionId":"active"}}` + "\n"
	const probe = `{"jsonrpc":"2.0","method":"_test","params":{"sessionId":"probe"}}` + "\n"
	for _, id := range []string{"probe", "active"} {
		t.Run(id, func(t *testing.T) {
			h := NewHandler(dummyConfig(), nil, nil)
			var live []string
			h.SetOwnedCapture(func(_, _ string, frame json.RawMessage) error { live = append(live, string(frame)); return nil })
			reply := fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"result":{"sessionId":%q}}`+"\n", id)
			tr, r, w := h.ownedReplayIO("test", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(active+probe+reply+probe)), io.Discard)
			require.NoError(t, tr.generation.Bind("active", "owner", func() error { return nil }))
			_, err := io.WriteString(w, `{"jsonrpc":"2.0","id":4,"method":"session/new","params":{"_meta":{"amber/configProbe":true}}}`)
			require.NoError(t, err)
			_, err = tr.begin("target", "session/load", nil)
			require.ErrorContains(t, err, "unresolved config probe")
			sdk, err := io.ReadAll(r)
			if id == "active" {
				require.ErrorContains(t, err, "ambiguous")
				assert.Empty(t, live)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, active+reply, string(sdk))
			assert.Equal(t, []string{active}, live)
			_, err = tr.begin("probe", "session/load", nil)
			require.ErrorContains(t, err, "probe cannot become")
		})
	}
}

func TestMissingSessionRestoreSkipsCwdFallback(t *testing.T) {
	h, p, _, logPath := newOwnedLoadFixture(t)
	p.Cwd = "/missing-session"
	p.FallbackCwds = []string{"/good"}
	p.Restore = true
	_, err := h.OwnedLoadSession(t.Context(), p, newGlspContext(nil, nil))
	require.ErrorContains(t, err, "Resource not found")
	log, err := os.ReadFile(logPath)
	require.NoError(t, err)
	assert.Equal(t, []string{"initialize", "session/resume", "/missing-session"}, strings.Fields(string(log)))
}

func TestOwnedLoadStagingFailureNeverPublishes(t *testing.T) {
	h, p, live, path := newOwnedLoadFixture(t)
	p.Stage = func(json.RawMessage) error { return errors.New("staging unavailable") }
	p.FallbackCwds = []string{"/another"}
	p.Publish = func(OwnedLoadResult) error { return errors.New("unexpected promotion") }
	_, err := h.OwnedLoadSession(t.Context(), p, newGlspContext(nil, nil))
	require.ErrorContains(t, err, "staging unavailable")
	assert.Empty(t, live)
	log, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, []string{"initialize", "session/load", "/good"}, strings.Fields(string(log)))
}

func TestOwnedLoadPrivateContext(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	token := h.CallerToken("conversation")
	var staged []string
	a := ownedReplayAttempt{id: "1", stage: func(frame json.RawMessage) error { staged = append(staged, string(frame)); return nil }}
	write := func(kind string, content any) {
		frame, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "s", "update": map[string]any{"sessionUpdate": kind, "content": content}}})
		require.NoError(t, err)
		var msg ownedEnvelope
		require.NoError(t, json.Unmarshal(frame, &msg))
		require.True(t, a.consume(h, "agent", &msg, frame))
		require.NoError(t, a.err)
	}
	write("user_message_chunk", map[string]any{"type": "resource", "resource": map[string]string{"uri": controlHostContextURI, "text": "retired credential"}})
	write("user_message_chunk", map[string]string{"type": "text", "text": "user text <amber-system-instructions>retired credential</amber-system-instructions>"})
	write("agent_message_chunk", map[string]string{"type": "text", "text": token[:10]})
	write("agent_message_chunk", map[string]string{"type": "text", "text": token[10:]})
	require.Len(t, staged, 4)
	assert.NotContains(t, strings.Join(staged, ""), "retired credential")
	assert.Contains(t, staged[1], `"text":"user text"`)
	assert.NotContains(t, staged[3], token[10:])
	_, valid := h.ResolveCallerToken(token)
	assert.False(t, valid)
}

func TestOwnedLoadUsesReplyConfigAfterHistoryReplay(t *testing.T) {
	h, p, _, _ := newOwnedLoadFixture(t)
	p.Cwd = "/config"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var staged []string
	p.Stage = func(frame json.RawMessage) error {
		staged = append(staged, string(frame))
		return nil
	}
	result, err := h.OwnedLoadSession(ctx, p, newGlspContext(nil, nil))
	require.NoError(t, err)
	assert.Contains(t, strings.Join(staged, "\n"), "config_option_update")
	assert.Nil(t, result.ConfigOptions, "the load reply omits current config")
}

func TestOwnedLoadConcurrentInitialization(t *testing.T) {
	h, p, _, path := newOwnedLoadFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	g := newGlspContext(nil, nil)
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, id := range []string{"first", "second"} {
		go func(p OwnedLoadParams, id string) {
			p.ConversationID = id
			p.SessionId = acpsdk.SessionId(id)
			p.Cwd = "/config"
			p.Restore = true
			<-start
			result, err := h.OwnedLoadSession(ctx, p, g)
			if err == nil && result.ConfigOptions == nil {
				err = errors.New("missing explicit empty config update")
			}
			results <- err
		}(p, id)
	}
	close(start)
	for range 2 {
		require.NoError(t, <-results)
	}
	log, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(log), "initialize "))
	assert.Equal(t, 2, strings.Count(string(log), "session/resume /config"))
}

func TestOwnedLoadRetiredReaderCannotStage(t *testing.T) {
	const frame = `{"jsonrpc":"2.0","method":"_future","params":{"sessionId":"target"}}` + "\n"
	h := NewHandler(dummyConfig(), nil, nil)
	cache := &sessionConfigurationCache{}
	tr, reader, writer := h.ownedReplayIO("agent", cache, bufio.NewReader(strings.NewReader(frame)), io.Discard)
	called := false
	a, err := tr.begin("target", "session/load", func(json.RawMessage) error { called = true; return nil })
	require.NoError(t, err)
	defer tr.finish(a)
	_, err = io.WriteString(writer, `{"jsonrpc":"2.0","method":"session/load","id":1,"params":{"sessionId":"target"}}`)
	require.NoError(t, err)
	cache.invalidate()
	_, err = io.ReadAll(reader)
	require.ErrorContains(t, err, "exited")
	assert.False(t, called)
}
