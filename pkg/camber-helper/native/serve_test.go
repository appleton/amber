package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	acp "github.com/coder/acp-go-sdk"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	protocol "github.com/appleton/camber/pkg/acp"
)

func TestPromptRecoveryRequiresLocalPreDispatchError(t *testing.T) {
	const prompt = "session/prompt"
	assert.Equal(t, protocol.NativeSessionUnavailable, driverError(prompt, errSessionNotFound).Code)
	for _, err := range []error{
		errors.New("native session not found"),
		&acp.RequestError{Code: -32603, Message: "session not found", Data: "agent_session_pkey"},
		&acp.RequestError{Code: -32002, Message: "resource not found"},
		&acp.RequestError{Code: protocol.NativeSessionUnavailable, Message: "provider error"},
	} {
		got := driverError(prompt, err)
		require.NotNil(t, got)
		assert.Equal(t, protocol.NativePromptFailed, got.Code)
		assert.NotEmpty(t, got.Message)
	}
	assert.Equal(t, -32000, driverError(prompt, acp.NewAuthRequired(nil)).Code)
	assert.Equal(t, -32603, driverError("session/load", errSessionNotFound).Code)
}

func TestTransportRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	input, send := io.Pipe()
	receive, output := io.Pipe()
	defer receive.Close()
	defer send.Close()
	stopped := make(chan struct{})
	go func() {
		defer output.Close()
		serve(input, output, func(h Host) Driver { return &transportFixture{Host: h, stopped: stopped} })
	}()
	events := make(chan string, 2)
	client := acp.NewConnection(func(_ context.Context, method string, _ json.RawMessage) (any, *acp.RequestError) {
		events <- method
		return map[string]bool{"allowed": false}, nil
	}, send, receive)
	_, err := acp.SendRequest[any](client, ctx, "session/new", struct{}{})
	var rpc *acp.RequestError
	require.ErrorAs(t, err, &rpc)
	assert.Equal(t, -32000, rpc.Code)
	accepted, err := acp.SendRequest[bool](client, ctx, "session/prompt", struct{}{})
	require.NoError(t, err)
	assert.False(t, accepted)
	var received []string
	for range 2 {
		select {
		case got := <-events:
			received = append(received, got)
		case <-ctx.Done():
			require.NoError(t, ctx.Err())
		}
	}
	assert.ElementsMatch(t, []string{"session/update", "session/request_permission"}, received)
	require.NoError(t, send.Close())
	select {
	case <-stopped:
	case <-ctx.Done():
		require.NoError(t, ctx.Err())
	}
}

type transportFixture struct {
	Host
	stopped chan struct{}
}

func (f *transportFixture) Close() { close(f.stopped) }
func (f *transportFixture) Handle(ctx context.Context, method string, _ json.RawMessage) (any, error) {
	if method == "session/new" {
		return nil, acp.NewAuthRequired(nil)
	}
	if err := f.Notify("session/update", struct{}{}); err != nil {
		return nil, err
	}
	var response struct{ Allowed bool }
	err := f.Call(ctx, "session/request_permission", struct{}{}, &response)
	return response.Allowed, err
}
