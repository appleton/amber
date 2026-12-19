package remoteaccess

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/appleton/camber/pkg/camber-helper/internal/workspacegit"
)

func (s *Server) handleWorkspaceGit(w http.ResponseWriter, r *http.Request) {
	if !s.opts.Daemon || s.pairedOwnedTransport() == nil {
		http.NotFound(w, r)
		return
	}
	if r.TLS == nil || len(r.Header.Values("Origin")) > 1 || !checkOrigin(r) {
		http.Error(w, "verified HTTPS origin required", http.StatusForbidden)
		return
	}
	deviceID, ok := s.auth.redeemWSTicket(r.URL.Query().Get("ticket"))
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	connID := deviceID + "/" + uuid.NewString()
	s.mu.Lock()
	// Check the device and register for revocation under the same lock used
	// to collect connections in RevokeDevice and Disable.
	if !s.enabled || !s.auth.hasDevice(deviceID) {
		s.mu.Unlock()
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	s.closeFns[connID] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.closeFns, connID)
		s.mu.Unlock()
	}()

	workspacegit.Serve(w, r.WithContext(ctx))
}
