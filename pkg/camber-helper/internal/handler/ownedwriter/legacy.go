package ownedwriter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

func (w *Writer) legacySocket() string {
	stat := w.identity.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("/tmp/camber-writer-%d/%x-%x.sock", os.Geteuid(), stat.Dev, stat.Ino)
}

// Probe without credentials and only after authenticated readiness failed.
// A stale lock may still hold an earlier authenticated owner's secret.
func (w *Writer) legacyOwnerRunning(ctx context.Context) bool {
	client := http.Client{Timeout: 250 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", w.legacySocket())
		if err == nil && !sameUser(conn) {
			conn.Close()
			return nil, errors.New("invalid legacy writer peer")
		}
		return conn, err
	}}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://writer/ready", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusNoContent
}

// The old follower retries connection failures but stops on a non-204 HTTP
// response. This listener has no access to dispatch or election credentials.
func (w *Writer) refuseLegacyFollowers() func() {
	socket := w.legacySocket()
	dir := filepath.Dir(socket)
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return nil
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return nil
	}
	// Only the exclusive lock holder may retire a crashed owner's old socket.
	if old, err := os.Lstat(socket); err == nil && old.Mode()&os.ModeSocket != 0 {
		if os.Remove(socket) != nil {
			return nil
		}
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil
	}
	if err = os.Chmod(socket, 0600); err != nil {
		listener.Close()
		return nil
	}
	message := fmt.Sprintf("A newer Camber is running with conversation store %s; quit the older Camber and restart it using the same build.", w.path)
	var warned sync.Once
	server := &http.Server{ReadTimeout: time.Second, WriteTimeout: time.Second, Handler: http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		warned.Do(func() { slog.Warn(message) })
		http.Error(rw, message, http.StatusUpgradeRequired)
	})}
	server.SetKeepAlivesEnabled(false)
	go server.Serve(writerListener{listener})
	return func() {
		listener.Close() // Unlink before releasing the election lock, even if Serve has not started.
		server.Close()
	}
}
