package remoteaccess

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/appleton/amber/pkg/amber-helper/methods"
	names "github.com/appleton/amber/pkg/common/identity"
	"github.com/sourcegraph/jsonrpc2"
)

// StartDaemonControl publishes the same private discovery and newline-framed
// protocol used by amber CLI. Only dispatch enters the writer, with the
// original caller token. Never expose this listener through the paired router.
func StartDaemonControl(parent context.Context, dir, instance, version string, dispatch func(context.Context, json.RawMessage) (any, error)) (func(), error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "cli.sock")
	l, err := privateUnixListener(path)
	if err != nil {
		return nil, err
	}
	identity := map[string]any{
		"protocolVersion": 1, "instanceId": instance, "pid": os.Getpid(),
		"startedAt": time.Now().UTC().Format(time.RFC3339), "socketPath": path,
		"appVersion": version, "ready": true, "helperReady": true, "notificationBridgeReady": false,
	}
	data, err := json.Marshal(identity)
	if err != nil {
		l.Close()
		return nil, err
	}
	record := filepath.Join(dir, "daemon.json")
	if err = os.WriteFile(record+".tmp", data, 0600); err == nil {
		err = os.Rename(record+".tmp", record)
	}
	if err != nil {
		l.Close()
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 32)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := l.AcceptUnix()
			if err != nil {
				return
			}
			if !sameUser(c) {
				c.Close()
				continue
			}
			select {
			case slots <- struct{}{}:
			default:
				_ = c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
				_ = json.NewEncoder(c).Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": &jsonrpc2.Error{Code: -32005, Message: "control busy"}})
				c.Close()
				continue
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				serveControlClient(ctx, c, identity, instance, dispatch)
			}()
		}
	}()
	return func() { cancel(); l.Close(); wg.Wait(); os.Remove(record) }, nil
}

func serveControlClient(ctx context.Context, c *net.UnixConn, identity map[string]any, instance string, dispatch func(context.Context, json.RawMessage) (any, error)) {
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	_ = c.SetReadDeadline(time.Now().Add(35 * time.Second))
	const maxFrame = 1 << 20
	line, err := bufio.NewReader(io.LimitReader(c, maxFrame+1)).ReadBytes('\n')
	if err != nil || len(line) > maxFrame {
		return
	}
	var req struct {
		JSONRPC    string
		ID         json.RawMessage
		InstanceID string
		Method     string
		Params     json.RawMessage
	}
	reply := map[string]any{"jsonrpc": "2.0"}
	var result any
	switch {
	case json.Unmarshal(names.JSON(line), &req) != nil || req.JSONRPC != "2.0" || len(req.ID) == 0:
		err = &jsonrpc2.Error{Code: -32600, Message: "invalid control request"}
	case req.Method != "amber/control/handshake" && req.InstanceID != instance:
		err = &jsonrpc2.Error{Code: -32001, Message: "instance identity changed"}
	case req.Method == "amber/control/handshake" || req.Method == "amber/control/status":
		result = identity
	case req.Method == methods.ControlDispatchMethod:
		_ = c.SetReadDeadline(time.Time{})
		requestCtx, done := context.WithCancel(ctx)
		// The CLI opens a new connection per action and closes it on timeout.
		go func() { var extra [1]byte; _, _ = c.Read(extra[:]); done() }()
		result, err = dispatch(requestCtx, req.Params)
		done()
	default:
		err = &jsonrpc2.Error{Code: -32601, Message: "unknown control method"}
	}
	reply["id"] = req.ID
	if err != nil {
		var wire *jsonrpc2.Error
		if !errors.As(err, &wire) {
			wire = &jsonrpc2.Error{Code: -32000, Message: err.Error()}
		}
		reply["error"] = wire
	} else {
		reply["result"] = result
	}
	_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = json.NewEncoder(c).Encode(reply)
}

// The daemon holds its exclusive state lock while binding profile sockets.
func privateUnixListener(path string) (*net.UnixListener, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func sameUser(c *net.UnixConn) bool {
	raw, err := c.SyscallConn()
	if err != nil {
		return false
	}
	var valid bool
	err = raw.Control(func(fd uintptr) { uid, err := peerUID(int(fd)); valid = err == nil && uid == uint32(os.Geteuid()) })
	return err == nil && valid
}

type operatorListener struct{ *net.UnixListener }

func (l operatorListener) Accept() (net.Conn, error) {
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if sameUser(c) {
			return c, nil
		}
		c.Close()
	}
}
