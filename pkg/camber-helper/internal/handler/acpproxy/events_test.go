package acpproxy

import (
	"context"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestActiveSessionLoadAndCloseFailSafely(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	_, reserved := h.beginPromptInFlight(DefaultAgentServerName, "running", "turn")
	require.True(t, reserved)
	// Even callers that raced the initial active check cannot reload the agent.
	_, err := h.beginSessionLoad(context.Background(), DefaultAgentServerName, "running")
	require.ErrorContains(t, err, "still running")
	_, err = h.CloseSession(context.Background(), &methods.ACPCloseSessionParams{
		ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: DefaultAgentServerName},
		CloseSessionRequest:  acpsdk.CloseSessionRequest{SessionId: "running"},
	}, newGlspContext(nil, nil))
	require.ErrorContains(t, err, "busy")
}

func TestLoadingSessionExcludesNewPrompt(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	release, err := h.beginSessionLoad(context.Background(), DefaultAgentServerName, "loading")
	require.NoError(t, err)
	_, reserved := h.beginPromptInFlight(DefaultAgentServerName, "loading", "turn")
	assert.False(t, reserved)
	release()
	_, reserved = h.beginPromptInFlight(DefaultAgentServerName, "loading", "turn")
	assert.True(t, reserved)
}

func TestPromptReservationRechecksCompletedRetry(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	first, reserved := h.beginPromptInFlight(DefaultAgentServerName, "session", "turn")
	require.True(t, reserved)
	h.completeTurn(DefaultAgentServerName, "session", first, &methods.ACPPromptOutput{StopReason: acpsdk.StopReasonEndTurn}, nil)
	retry, reserved := h.beginPromptInFlight(DefaultAgentServerName, "session", "turn")
	assert.False(t, reserved)
	assert.Same(t, first, retry)
}

func TestBeginSessionLoadSerializesPerSession(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)

	release1, err := h.beginSessionLoad(context.Background(), DefaultAgentServerName, "s1")
	require.NoError(t, err)

	second := make(chan struct{})
	go func() {
		release2, err := h.beginSessionLoad(context.Background(), DefaultAgentServerName, "s1")
		assert.NoError(t, err)
		release2()
		close(second)
	}()

	select {
	case <-second:
		t.Fatal("second load must wait for the first to release")
	case <-time.After(50 * time.Millisecond):
	}

	release1()
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Fatal("second load never proceeded after release")
	}

	// A load on a different session does not serialize against s1.
	release3, err := h.beginSessionLoad(context.Background(), DefaultAgentServerName, "s2")
	require.NoError(t, err)
	release3()
}

func TestBeginSessionLoadHonorsContextCancel(t *testing.T) {
	h := NewHandler(dummyConfig(), nil, nil)
	release, err := h.beginSessionLoad(context.Background(), DefaultAgentServerName, "s1")
	require.NoError(t, err)
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = h.beginSessionLoad(ctx, DefaultAgentServerName, "s1")
	require.Error(t, err)
}
