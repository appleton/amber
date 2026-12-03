package remoteaccess

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/big"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	pairingCodeTTL   = 5 * time.Minute
	sessionTTL       = 12 * time.Hour
	maxPairAttempts  = 10
	maxCodeFailures  = 200
	pairLockoutAfter = 5 * time.Minute
	// SessionCookieName carries the remote session token.
	SessionCookieName = "camber_remote_session"
)

// pairedDevice is the persisted record of a phone that completed pairing.
// Only a SHA-256 of the device token is stored.
type pairedDevice struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	TokenHash  string    `json:"tokenHash"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
}

type persistedState struct {
	Devices []pairedDevice `json:"devices"`
	// AutoStart records whether the server should start automatically when
	// the helper launches, and AutoStartBind which interface it binds then.
	AutoStart     bool   `json:"autoStart,omitempty"`
	AutoStartBind string `json:"autoStartBind,omitempty"`
}

type pairingCode struct {
	failures       int
	enrollFailures map[string]int
	code           string
	expiresAt      time.Time
}

type pendingPairing struct {
	id               string
	attemptToken     string
	confirmationCode string
	deviceName       string
	createdAt        time.Time
	expiresAt        time.Time
	confirmed        *confirmedPairing
}

type confirmedPairing struct {
	deviceToken string
	device      pairedDevice
}

type pendingPairingInfo struct {
	ID         string
	DeviceName string
	CreatedAt  time.Time
	ExpiresAt  time.Time
}

type session struct {
	deviceID  string
	expiresAt time.Time
}

// wsTicketTTL bounds how long a WebSocket ticket is valid. It is single-use and
// only needs to survive the round-trip from /api/ws-ticket to the WS upgrade.
const wsTicketTTL = 30 * time.Second

// Separate windows may renew independently using one paired credential.
const maxSessionsPerDevice = 64

type wsTicket struct {
	deviceID  string
	expiresAt time.Time
}

// authStore owns paired devices (persisted to a JSON state file), pending
// pairing codes, and live sessions (in memory only).
type authStore struct {
	mu            sync.Mutex
	path          string
	devices       []pairedDevice
	autoStart     bool
	autoStartBind string
	pending       []pairingCode
	pairings      []pendingPairing
	sessions      map[string]session
	wsTickets     map[string]wsTicket
	now           func() time.Time
	failures      int
	lockedTil     time.Time
}

func newAuthStore(path string) (*authStore, error) {
	s := &authStore{
		path:      path,
		sessions:  map[string]session{},
		wsTickets: map[string]wsTicket{},
		now:       time.Now,
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("remoteaccess: reading state file: %w", err)
	}
	var state persistedState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("remoteaccess: parsing state file: %w", err)
	}
	s.devices = state.Devices
	s.autoStart = state.AutoStart
	s.autoStartBind = state.AutoStartBind
	return s, nil
}

func (s *authStore) persistLocked() error {
	data, err := json.MarshalIndent(persistedState{
		Devices:       s.devices,
		AutoStart:     s.autoStart,
		AutoStartBind: s.autoStartBind,
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// autoStartConfig reports the persisted auto-start preference.
func (s *authStore) autoStartConfig() (enabled bool, bind string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.autoStart, s.autoStartBind
}

// setAutoStart persists the auto-start preference.
func (s *authStore) setAutoStart(enabled bool, bind string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	prevEnabled, prevBind := s.autoStart, s.autoStartBind
	s.autoStart = enabled
	s.autoStartBind = bind
	if err := s.persistLocked(); err != nil {
		s.autoStart, s.autoStartBind = prevEnabled, prevBind
		return fmt.Errorf("persisting auto-start preference: %w", err)
	}
	return nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func randomToken(bytes int) string {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("remoteaccess: crypto/rand failed: %v", err))
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

func randomDigits(length int) string {
	out := make([]byte, length)
	for i := range out {
		n, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			panic(fmt.Sprintf("remoteaccess: crypto/rand failed: %v", err))
		}
		out[i] = byte('0' + n.Int64())
	}
	return string(out)
}

// createPairingCode mints a short one-time code the desktop shows as a QR.
func (s *authStore) createPairingCode() (code string, expiresAt time.Time) {
	buf := make([]byte, 5)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Sprintf("remoteaccess: crypto/rand failed: %v", err))
	}
	code = base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(buf)
	expiresAt = s.now().Add(pairingCodeTTL)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.prunePendingLocked()
	// A new code supersedes older ones: exactly one valid code at a time
	// keeps the attack surface minimal.
	s.pending = []pairingCode{{code: code, expiresAt: expiresAt}}
	s.pairings = nil
	return code, expiresAt
}

func (s *authStore) prunePendingLocked() {
	now := s.now()
	kept := s.pending[:0]
	for _, p := range s.pending {
		if now.Before(p.expiresAt) {
			kept = append(kept, p)
		}
	}
	s.pending = kept
}

func (s *authStore) prunePairingsLocked() {
	now := s.now()
	kept := s.pairings[:0]
	for _, p := range s.pairings {
		if now.Before(p.expiresAt) {
			kept = append(kept, p)
		}
	}
	s.pairings = kept
}

// A new random code gets a fresh budget for each connecting source.
func (s *authStore) checkPairingCodeLocked(code, source string) int {
	s.prunePendingLocked()
	if len(s.pending) != 1 {
		return http.StatusUnauthorized
	}
	pending := &s.pending[0]
	if addr, err := netip.ParseAddr(source); err == nil {
		addr = addr.Unmap()
		if addr.Is6() {
			source = netip.PrefixFrom(addr, 64).Masked().String()
		} else {
			source = addr.String()
		}
	}
	if pending.enrollFailures[source] >= maxPairAttempts {
		return http.StatusTooManyRequests
	}
	if subtle.ConstantTimeCompare([]byte(pending.code), []byte(code)) == 1 {
		return http.StatusOK
	}
	if pending.enrollFailures == nil {
		pending.enrollFailures = make(map[string]int)
	}
	pending.failures++
	if pending.failures >= maxCodeFailures {
		s.pending = nil
		slog.Warn("remoteaccess: pairing code expired after too many failed attempts")
		return http.StatusTooManyRequests
	}
	pending.enrollFailures[source]++
	if pending.enrollFailures[source] >= maxPairAttempts {
		return http.StatusTooManyRequests
	}
	return http.StatusUnauthorized
}

// beginPairing consumes a QR enrollment secret and creates a pending phone
// challenge. The returned confirmation code is shown on the phone and must be
// typed on the desktop before a device token is created.
func (s *authStore) beginPairing(code, deviceName, source string) (id, attemptToken, confirmationCode string, expiresAt time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	switch s.checkPairingCodeLocked(code, source) {
	case http.StatusTooManyRequests:
		return "", "", "", time.Time{}, fmt.Errorf("pairing locked for this source")
	case http.StatusUnauthorized:
		return "", "", "", time.Time{}, fmt.Errorf("invalid or expired pairing code")
	}
	s.pending = nil

	if deviceName == "" {
		deviceName = "Remote device"
	}
	id = uuid.NewString()
	attemptToken = randomToken(32)
	confirmationCode = randomDigits(6)
	expiresAt = now.Add(pairingCodeTTL)
	s.pairings = []pendingPairing{{
		id:               id,
		attemptToken:     attemptToken,
		confirmationCode: confirmationCode,
		deviceName:       deviceName,
		createdAt:        now,
		expiresAt:        expiresAt,
	}}
	return id, attemptToken, confirmationCode, expiresAt, nil
}

// confirmPairing accepts a scanned phone only when the desktop user types the
// exact confirmation code displayed on that phone.
func (s *authStore) confirmPairing(pairingID, confirmationCode string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	if now.Before(s.lockedTil) {
		return fmt.Errorf("pairing locked, retry after %s", s.lockedTil.Sub(now).Round(time.Second))
	}

	s.prunePairingsLocked()
	matched := -1
	for i, p := range s.pairings {
		if p.id == pairingID {
			matched = i
			break
		}
	}
	if matched < 0 {
		return fmt.Errorf("unknown or expired pairing request")
	}
	p := &s.pairings[matched]
	if p.confirmed != nil {
		return nil
	}
	if subtle.ConstantTimeCompare([]byte(p.confirmationCode), []byte(confirmationCode)) != 1 {
		s.failures++
		if s.failures >= maxPairAttempts {
			s.lockedTil = now.Add(pairLockoutAfter)
			s.failures = 0
		}
		return fmt.Errorf("invalid confirmation code")
	}
	s.failures = 0

	deviceToken, device, err := s.addDeviceLocked(p.deviceName)
	if err != nil {
		return err
	}
	p.confirmed = &confirmedPairing{deviceToken: deviceToken, device: device}
	return nil
}

func (s *authStore) addDeviceLocked(name string) (string, pairedDevice, error) {
	now := s.now()
	deviceToken := randomToken(32)
	device := pairedDevice{
		ID:         uuid.NewString(),
		Name:       name,
		TokenHash:  hashToken(deviceToken),
		CreatedAt:  now,
		LastSeenAt: now,
	}
	s.devices = append(s.devices, device)
	if err := s.persistLocked(); err != nil {
		s.devices = s.devices[:len(s.devices)-1]
		return "", pairedDevice{}, fmt.Errorf("persisting paired device: %w", err)
	}
	return deviceToken, device, nil
}

// completePairing lets the phone retrieve its device token once the desktop has
// confirmed the code. Pending attempts return ok=false with no error.
func (s *authStore) completePairing(attemptToken string) (deviceToken string, device pairedDevice, ok bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.prunePairingsLocked()
	for i, p := range s.pairings {
		if subtle.ConstantTimeCompare([]byte(p.attemptToken), []byte(attemptToken)) != 1 {
			continue
		}
		if p.confirmed == nil {
			return "", pairedDevice{}, false, nil
		}
		confirmed := p.confirmed
		s.pairings = append(s.pairings[:i], s.pairings[i+1:]...)
		return confirmed.deviceToken, confirmed.device, true, nil
	}
	return "", pairedDevice{}, false, fmt.Errorf("unknown or expired pairing request")
}

func (s *authStore) listPendingPairings() []pendingPairingInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.prunePairingsLocked()
	out := make([]pendingPairingInfo, 0, len(s.pairings))
	for _, p := range s.pairings {
		if p.confirmed != nil {
			continue
		}
		out = append(out, pendingPairingInfo{
			ID:         p.id,
			DeviceName: p.deviceName,
			CreatedAt:  p.createdAt,
			ExpiresAt:  p.expiresAt,
		})
	}
	return out
}

// createSession exchanges a device token for a short-lived session token.
func (s *authStore) createSession(deviceToken string) (sessionToken string, deviceID string, err error) {
	tokenHash := hashToken(deviceToken)

	s.mu.Lock()
	defer s.mu.Unlock()
	// Another helper sharing this state file (camberqa worktree helpers all
	// default to the same path) may have paired or revoked devices since we
	// loaded it. Refresh from disk before matching — both so a phone paired
	// on any worktree is accepted by every worktree, and so the LastSeenAt
	// persist below does not clobber devices this helper never saw.
	s.reloadDevicesLocked()
	return s.createSessionLocked(tokenHash)
}

func (s *authStore) createSessionLocked(tokenHash string) (sessionToken string, deviceID string, err error) {
	for i := range s.devices {
		if subtle.ConstantTimeCompare([]byte(s.devices[i].TokenHash), []byte(tokenHash)) == 1 {
			now := s.now()
			deviceID = s.devices[i].ID
			s.devices[i].LastSeenAt = now
			_ = s.persistLocked()
			var oldest string
			count := 0
			for token, session := range s.sessions {
				if !now.Before(session.expiresAt) {
					delete(s.sessions, token)
					continue
				}
				if session.deviceID == deviceID {
					count++
					if oldest == "" || session.expiresAt.Before(s.sessions[oldest].expiresAt) {
						oldest = token
					}
				}
			}
			if count >= maxSessionsPerDevice {
				delete(s.sessions, oldest)
			}
			sessionToken = randomToken(32)
			s.sessions[sessionToken] = session{
				deviceID: deviceID, expiresAt: now.Add(sessionTTL),
			}
			return sessionToken, s.devices[i].ID, nil
		}
	}
	return "", "", fmt.Errorf("unknown device token")
}

// reloadDevicesLocked re-reads the persisted device list from disk, keeping
// the in-memory copy on read or parse errors (the file may be mid-rewrite by
// another helper). Auto-start preferences are left alone: they are per-helper
// runtime knobs, while the device list is the shared credential set.
func (s *authStore) reloadDevicesLocked() {
	data, err := os.ReadFile(s.path)
	if err != nil {
		return
	}
	var state persistedState
	if err := json.Unmarshal(data, &state); err != nil {
		return
	}
	s.devices = state.Devices
}

// validateSession returns the device ID for a live session token.
func (s *authStore) validateSession(sessionToken string) (deviceID string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, found := s.sessions[sessionToken]
	if !found {
		return "", false
	}
	if s.now().After(sess.expiresAt) {
		delete(s.sessions, sessionToken)
		return "", false
	}
	return sess.deviceID, true
}

// createWSTicket mints a short-lived, single-use ticket for a WebSocket
// upgrade. Browsers (notably iOS Safari) do not reliably send SameSite cookies
// on script-initiated WebSocket handshakes, so the client fetches a ticket over
// HTTP (where the cookie IS sent) and passes it in the WS URL instead.
func (s *authStore) createWSTicket(deviceID string) string {
	ticket := randomToken(24)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneWSTicketsLocked()
	s.wsTickets[ticket] = wsTicket{deviceID: deviceID, expiresAt: s.now().Add(wsTicketTTL)}
	return ticket
}

// redeemWSTicket consumes a ticket (single use) and returns its device ID.
func (s *authStore) redeemWSTicket(ticket string) (deviceID string, ok bool) {
	if ticket == "" {
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, found := s.wsTickets[ticket]
	if !found {
		return "", false
	}
	delete(s.wsTickets, ticket)
	if s.now().After(t.expiresAt) {
		return "", false
	}
	return t.deviceID, true
}

func (s *authStore) pruneWSTicketsLocked() {
	now := s.now()
	for k, t := range s.wsTickets {
		if now.After(t.expiresAt) {
			delete(s.wsTickets, k)
		}
	}
}

// revokeDevice removes a paired device and kills its live sessions.
func (s *authStore) revokeDevice(deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]pairedDevice, 0, len(s.devices))
	found := false
	for _, d := range s.devices {
		if d.ID == deviceID {
			found = true
			continue
		}
		kept = append(kept, d)
	}
	if !found {
		return fmt.Errorf("unknown device %q", deviceID)
	}
	previous := s.devices
	s.devices = kept
	if err := s.persistLocked(); err != nil {
		// Roll back like pairingConfirm/setAutoStart: without this a failed
		// persist leaves the device gone from memory (and the settings list)
		// but still valid on disk, so the "revoked" token would silently work
		// again after the next helper restart.
		s.devices = previous
		return err
	}
	for token, t := range s.wsTickets {
		if t.deviceID == deviceID {
			delete(s.wsTickets, token)
		}
	}
	for token, sess := range s.sessions {
		if sess.deviceID == deviceID {
			delete(s.sessions, token)
		}
	}
	return nil
}

func (s *authStore) listDevices() []pairedDevice {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]pairedDevice, len(s.devices))
	copy(out, s.devices)
	return out
}
