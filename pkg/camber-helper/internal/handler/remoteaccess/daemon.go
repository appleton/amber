package remoteaccess

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// ServeDaemon exposes operator actions only on the profile's private Unix socket.
func (s *Server) ServeDaemon(ctx context.Context, socket, bind, ip string, port int, doctor func(context.Context) map[string]any) error {
	admin, err := privateUnixListener(socket)
	if err != nil {
		return err
	}
	defer admin.Close()
	if _, err = s.enable(methods.RemoteAccessEnableParams{Bind: bind, Port: port}, ip); err != nil {
		return err
	}
	defer s.Disable()
	s.mu.Lock()
	serveDone := s.serveDone
	s.mu.Unlock()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /doctor", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, doctor(r.Context())) })
	mux.HandleFunc("POST /code", func(w http.ResponseWriter, r *http.Request) {
		code, _ := s.auth.createPairingCode()
		fmt.Fprintln(w, code)
	})
	mux.HandleFunc("GET /devices", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, s.Status().Devices) })
	mux.HandleFunc("POST /revoke/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := s.RevokeDevice(r.PathValue("id")); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.WriteHeader(204)
	})
	srv := &http.Server{Handler: mux, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(operatorListener{admin}) }()
	defer srv.Close()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-serveDone:
		return err
	case err := <-done:
		return err
	}
}

func (s *Server) handleEnroll(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.TLS == nil || !checkOrigin(r) {
		http.Error(w, "verified HTTPS origin required", http.StatusForbidden)
		return
	}
	var body struct{ Code, DeviceName string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, requestBodyMax)).Decode(&body); err != nil || strings.TrimSpace(body.DeviceName) == "" || len(body.DeviceName) > 256 {
		http.Error(w, "invalid enrollment request", 400)
		return
	}
	token, id, status := s.auth.enroll(strings.ToUpper(strings.TrimSpace(body.Code)), strings.TrimSpace(body.DeviceName))
	if status != 200 {
		http.Error(w, http.StatusText(status), status)
		return
	}
	writeJSON(w, 200, map[string]string{"deviceToken": token, "deviceId": id})
}

func (s *authStore) enroll(code, name string) (string, string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if now.Before(s.lockedTil) {
		return "", "", 429
	}
	s.prunePendingLocked()
	if len(s.pending) != 1 || subtle.ConstantTimeCompare([]byte(s.pending[0].code), []byte(code)) != 1 {
		s.failures++
		if s.failures >= maxPairAttempts {
			s.failures = 0
			s.lockedTil = now.Add(pairLockoutAfter)
			return "", "", 429
		}
		return "", "", 401
	}
	token, device, err := s.addDeviceLocked(name)
	if err != nil {
		return "", "", 500
	}
	s.pending = nil
	s.failures = 0
	return token, device.ID, 200
}

func (s *authStore) hasDevice(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, device := range s.devices {
		if device.ID == id {
			return true
		}
	}
	return false
}

// The dedicated daemon binds the IPv4 address reported by tailscaled itself.
// Other VPNs can also have an interface in the CGNAT range.
func daemonTailnetIP() (string, error) {
	bin, err := tailscaleBinary()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	raw, err := tailscaleCommand(ctx, bin, "ip", "-4").Output()
	if err != nil {
		return "", fmt.Errorf("read Tailscale IP: %w", err)
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(string(raw)))
	if err != nil || !tailscaleCGNAT.Contains(addr) {
		return "", fmt.Errorf("no Tailscale IPv4 address")
	}
	return addr.String(), nil
}

// Recheck on the first TLS handshake each hour. The existing certificate
// helper fetches only when the cached certificate is near expiry.
func renewDaemonCert(dir, name string, current tls.Certificate, now func() time.Time) func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	var mu sync.Mutex
	next := now().Add(time.Hour)
	return func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
		mu.Lock()
		defer mu.Unlock()
		if !now().Before(next) {
			fresh, dns, err := tailscaleCert(dir)
			if err == nil && dns == name {
				current = fresh
				next = now().Add(time.Hour)
			} else {
				next = now().Add(time.Minute)
			}
		}
		leaf := current.Leaf
		if leaf == nil {
			var err error
			leaf, err = x509.ParseCertificate(current.Certificate[0])
			if err != nil {
				return nil, err
			}
		}
		if now().Before(leaf.NotBefore) || !now().Before(leaf.NotAfter) {
			return nil, fmt.Errorf("expired Tailscale certificate")
		}
		cert := current
		return &cert, nil
	}
}
