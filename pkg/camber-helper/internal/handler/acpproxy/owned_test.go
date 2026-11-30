package acpproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestOwnedCaptureBeforeSDKRewrite(t *testing.T) {
	const compaction = `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"compaction_update","compactionId":"c","status":"running","future":7}}}`
	const extension = `{"jsonrpc":"2.0","method":"_future","params":{"sessionId":"s","update":{"content":[42]}}}`
	const request = `{"jsonrpc":"2.0","id":1,"method":"session/request_permission","params":{"sessionId":"s"}}`
	h := NewHandler(dummyConfig(), nil, nil)
	var captured []string
	h.SetOwnedCapture(func(agent, session string, frame json.RawMessage) error {
		assert.Equal(t, "agent", agent)
		assert.Equal(t, "s", session)
		captured = append(captured, strings.TrimSpace(string(frame)))
		return nil
	})
	reader := h.ownedProcessReader("agent", &sessionConfigurationCache{}, bufio.NewReader(strings.NewReader(strings.Join([]string{compaction, request, extension}, "\n"))))
	g, err := h.OwnedGeneration("agent")
	require.NoError(t, err)
	require.NoError(t, g.Bind("s", "chat", func() error { return nil }))
	sdk, err := io.ReadAll(reader)
	require.NoError(t, err)
	assert.Contains(t, string(sdk), compactionTransportMethod)
	release, err := h.beginSessionLoad(t.Context(), "agent", "s")
	require.NoError(t, err)
	_, err = reader.accept([]byte(compaction))
	require.NoError(t, err)
	release()
	_, err = reader.accept([]byte(extension))
	require.NoError(t, err)
	assert.Equal(t, []string{compaction, extension, extension}, captured)
}

func TestServeTokenInAgentEnvironment(t *testing.T) {
	const key = "CAMBER_SERVE_TOKEN"
	t.Setenv(key, "inherited")
	withUserShellEnvProvider(t, func() []string { return []string{key + "=shell"} })
	cfg := startConfig{env: map[string]string{key: "configured"}}
	desktop, err := buildProcessEnv(cfg)
	require.NoError(t, err)
	assert.Equal(t, "configured", lastEnvValue(desktop, key))
	cfg.standalone = true
	standalone, err := buildProcessEnv(cfg)
	require.NoError(t, err)
	for _, entry := range standalone {
		require.False(t, strings.HasPrefix(entry, key+"="))
	}
}

func TestOwnedCancelWaitsForPromptWrite(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	h.SetOwnedCapture(func(string, string, json.RawMessage) error { return nil })
	g := newGlspContext(nil, nil)
	proc, client := h.processFor(DefaultAgentServerName, g)
	reader, input := io.Pipe()
	defer reader.Close()
	defer input.Close()
	var frames bytes.Buffer
	writer := ownedPromptWriter{&frames, client}
	proc.conn = acpsdk.NewClientSideConnection(client, writer, reader)
	proc.state = processState{kind: processStateRunning}
	proc.initResp = &acpsdk.InitializeResponse{ProtocolVersion: acpsdk.ProtocolVersionNumber}
	turn, reserved := h.beginPromptInFlight(DefaultAgentServerName, "s", "turn")
	require.True(t, reserved)
	defer h.completeTurn(DefaultAgentServerName, "s", turn, nil, nil)
	req := &methods.ACPCancelParams{CancelNotification: acpsdk.CancelNotification{SessionId: "s", Meta: map[string]any{"camber/expectedTurnId": "turn"}}}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := h.Cancel(ctx, req, g)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Zero(t, frames.Len())

	_, err = writer.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"session/prompt","params":{"sessionId":"s"}}` + "\n"))
	require.NoError(t, err)
	afterWrite, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	_, err = h.Cancel(afterWrite, req, g)
	require.NoError(t, err)
	assert.Contains(t, frames.String(), `"method":"session/cancel"`)
}

func TestOwnedPromptWrittenBeforeRegistration(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	h.SetOwnedCapture(func(string, string, json.RawMessage) error { return nil })
	_, client := h.processFor(DefaultAgentServerName, newGlspContext(nil, nil))
	returned := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- h.WaitOwnedPromptWritten(ctx, DefaultAgentServerName, "s", "expected", returned) }()
	gate := ownedWriteKey{promptSessionKey{agentServer: DefaultAgentServerName, sessionID: "s"}, "expected"}
	require.Eventually(t, func() bool { _, ok := h.ownedLoads.Load(gate); return ok }, time.Second, time.Millisecond)
	turn, ok := h.beginPromptInFlight(DefaultAgentServerName, "s", "expected")
	require.True(t, ok)
	defer h.completeTurn(DefaultAgentServerName, "s", turn, nil, nil)
	w := ownedPromptWriter{io.Discard, client}
	_, err := w.Write([]byte(`{"method":"session/prompt","params":{"sessionId":"other"}}`))
	require.NoError(t, err)
	select {
	case <-done:
		require.FailNow(t, "wrong session released the waiter")
	default:
	}
	_, err = w.Write([]byte(`{"method":"session/prompt","params":{"sessionId":"s"}}`))
	require.NoError(t, err)
	require.NoError(t, <-done)
	require.NoError(t, h.WaitOwnedPromptWritten(ctx, DefaultAgentServerName, "s", "expected", returned))
	close(returned)
	require.ErrorContains(t, h.WaitOwnedPromptWritten(ctx, DefaultAgentServerName, "s", "stale", returned), "settled")
}
