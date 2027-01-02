package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"
)

type codexObject = map[string]any

// A private app-server per thread isolates workspace settings and MCP processes.
// Codex stdio uses newline-delimited JSON-RPC without the jsonrpc field.
type codexRPC struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	writeMu sync.Mutex
	mu      sync.Mutex
	next    int
	pending map[string]chan codexFrame
	done    chan struct{}
	err     error
}

type codexFrame struct {
	ID     json.RawMessage      `json:"id"`
	Method string               `json:"method"`
	Params json.RawMessage      `json:"params"`
	Result json.RawMessage      `json:"result"`
	Error  *acpsdk.RequestError `json:"error"`
}

func (s *codexSession) start(binary, cwd string, env []string) error {
	r := &s.rpc
	r.cmd = exec.Command(binary, "app-server")
	r.cmd.Dir = cwd
	r.cmd.Env = env
	in, err := r.cmd.StdinPipe()
	if err != nil {
		return err
	}
	r.stdin = in
	out, err := r.cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err = r.cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return err
	}
	r.stdout = out
	r.done = make(chan struct{})
	r.pending = make(map[string]chan codexFrame)
	go func() {
		err := s.read(out)
		s.mu.Lock()
		s.disconnected = true
		if s.active != nil {
			s.active.cancel()
		}
		s.mu.Unlock()
		r.stdin.Close()
		// A broken protocol must not leave an orphaned app-server.
		_ = r.cmd.Process.Kill()
		if exit := r.cmd.Wait(); exit != nil && errors.Is(err, io.EOF) {
			err = exit
		}
		r.err = fmt.Errorf("codex app-server disconnected: %w", err)
		close(r.done)
	}()
	return nil
}

func (r *codexRPC) close() {
	timer := time.AfterFunc(2*time.Second, func() {
		_ = r.cmd.Process.Kill()
		// A descendant may still have a copy of the stdout descriptor.
		_ = r.stdout.Close()
	})
	r.stdin.Close()
	<-r.done
	timer.Stop()
}

func (s *codexSession) read(out io.Reader) error {
	scanner := bufio.NewScanner(out)
	scanner.Buffer(nil, 64<<20)
	for scanner.Scan() {
		var f codexFrame
		if err := json.Unmarshal(scanner.Bytes(), &f); err != nil {
			return fmt.Errorf("invalid Codex frame: %w", err)
		}
		switch {
		case f.Method == "":
			r := &s.rpc
			r.mu.Lock()
			ch := r.pending[string(f.ID)]
			r.mu.Unlock()
			if ch != nil {
				select {
				case ch <- f:
				default:
				}
			}
		case len(f.ID) > 0:
			// Approval dialogs must never block turn/interrupt or its response.
			s.request(f)
		default:
			if err := s.event(f); err != nil {
				return err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}

func (r *codexRPC) send(frame codexObject) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	return json.NewEncoder(r.stdin).Encode(frame)
}

func (r *codexRPC) call(ctx context.Context, method string, params any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ch := make(chan codexFrame, 1)
	r.mu.Lock()
	r.next++
	id := r.next
	key := fmt.Sprint(id)
	r.pending[key] = ch
	r.mu.Unlock()
	defer func() { r.mu.Lock(); delete(r.pending, key); r.mu.Unlock() }()
	// Interrupt a blocked pipe write if the server has stopped reading.
	stop := context.AfterFunc(ctx, func() { _ = r.cmd.Process.Kill() })
	err := r.send(codexObject{"id": id, "method": method, "params": params})
	stop()
	if err != nil {
		return err
	}
	var f codexFrame
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.done:
		// The reader publishes all replies before it closes done.
		select {
		case f = <-ch:
		default:
			return r.err
		}
	case f = <-ch:
	}
	if f.Error != nil {
		return f.Error
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(f.Result, out); err != nil {
		return fmt.Errorf("invalid Codex %s response: %w", method, err)
	}
	return nil
}
