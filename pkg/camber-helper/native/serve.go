package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	acp "github.com/coder/acp-go-sdk"

	protocol "github.com/appleton/camber/pkg/acp"
)

// Serve runs inside an amber-helper child, preserving the helper's existing
// process isolation, recording, cancellation and permission routing. Provider
// subprocesses never have to speak Amber's internal protocol.
func Serve(provider, executable string, input io.Reader, output io.Writer) error {
	if !filepath.IsAbs(executable) {
		return errors.New("expected absolute provider CLI path")
	}
	switch provider {
	case "claude":
		serve(input, output, func(h Host) Driver { return NewClaude(h, executable) })
	case "codex":
		serve(input, output, func(h Host) Driver { return NewCodex(h, executable) })
	default:
		return fmt.Errorf("unknown native provider %q", provider)
	}
	return nil
}

func serve(input io.Reader, output io.Writer, create func(Host) Driver) {
	// NewConnection starts dispatching immediately. Publish the transport and
	// driver together before allowing even the first initialize to proceed.
	ready := make(chan struct{})
	var driver Driver
	conn := acp.NewConnection(func(ctx context.Context, method string, params json.RawMessage) (any, *acp.RequestError) {
		<-ready
		result, err := driver.Handle(ctx, method, params)
		return result, driverError(method, err)
	}, output, input)
	driver = create(connectionHost{conn})
	close(ready)
	<-conn.Done()
	driver.Close()
}

var errSessionNotFound = errors.New("native session not found")

func driverError(method string, err error) *acp.RequestError {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return acp.NewRequestCancelled(nil)
	}
	if method == "session/prompt" && errors.Is(err, errSessionNotFound) {
		return &acp.RequestError{Code: protocol.NativeSessionUnavailable, Message: err.Error()}
	}
	var rpc *acp.RequestError
	if !errors.As(err, &rpc) {
		rpc = &acp.RequestError{Code: -32603, Message: err.Error()}
	}
	// Legacy adapters use these codes with free-form text to request
	// recovery. A CLI can return the same codes or words after tool effects.
	if method == "session/prompt" && (rpc.Code == -32603 || rpc.Code == -32002 || rpc.Code == protocol.NativeSessionUnavailable) {
		return &acp.RequestError{Code: protocol.NativePromptFailed, Message: rpc.Message, Data: rpc.Data}
	}
	return rpc
}

type connectionHost struct{ conn *acp.Connection }

func (h connectionHost) Notify(method string, params any) error {
	return h.conn.SendNotification(context.Background(), method, params)
}

func (h connectionHost) Call(ctx context.Context, method string, params any, result any) error {
	reply, err := acp.SendRequest[json.RawMessage](h.conn, ctx, method, params)
	if err != nil || result == nil {
		return err
	}
	return json.Unmarshal(reply, result)
}
