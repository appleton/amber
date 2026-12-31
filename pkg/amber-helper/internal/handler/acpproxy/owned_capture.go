package acpproxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"sync"
	"sync/atomic"

	acpsdk "github.com/coder/acp-go-sdk"
	"github.com/google/uuid"
)

// OwnedCaptureGeneration lives for one stdout reader. A route can be
// confirmed only by the seed/restore that witnessed the session on it.
type OwnedCaptureGeneration struct {
	mu            sync.Mutex
	authState     string
	authChanged   chan struct{}
	standardAuth  bool
	owners        map[string]string
	seeding       bool
	seedTransport bool // stdio correlates session/new before releasing frames
	retired       bool
	debug         *OwnedDebug
	agent, id     string
	seedOwner     atomic.Pointer[string]
	sanitizer     *OwnedSanitizer
	cache         *sessionConfigurationCache
}

// Bind publishes the route and its storage commit at one callback boundary.
func (g *OwnedCaptureGeneration) Bind(session, owner string, publish func() error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cache != nil {
		g.cache.mu.Lock()
		defer g.cache.mu.Unlock()
	}
	if !g.currentLocked() {
		return errors.New("owned agent generation has exited")
	}
	if previous := g.owners[session]; previous != "" && previous != owner {
		return errors.New("owned agent session already in use by a different owner")
	}
	if err := publish(); err != nil {
		return err
	}
	if g.owners == nil {
		g.owners = make(map[string]string)
	}
	g.owners[session] = owner
	if g.debug != nil {
		g.debug.Bind(g.agent, owner, g.id, session)
	}
	g.seeding = false
	g.seedOwner.Store(nil)
	return nil
}

func (g *OwnedCaptureGeneration) Owns(session, owner string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.retired && owner != "" && g.owners[session] == owner
}

// AuthState returns only the connection's readiness and a signal for the next
// change. Account details, API key metadata and vendor fields stay private.
func (g *OwnedCaptureGeneration) AuthState() (string, <-chan struct{}) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.authState, g.authChanged
}

func (g *OwnedCaptureGeneration) recordAuthLocked(method string, frame []byte) {
	var e struct {
		Params struct {
			State      string
			AuthStatus struct{ Kind string }
		}
	}
	if json.Unmarshal(frame, &e) != nil {
		return
	}
	state := e.Params.State
	if method == "_auth/status_update" {
		if g.standardAuth {
			return
		}
		switch e.Params.AuthStatus.Kind {
		case "none":
			state = "unauthenticated"
		case "account", "api_key", "gateway", "external":
			state = "authenticated"
		default:
			return
		}
	} else {
		switch state {
		case "authenticated", "unauthenticated", "not_required":
			g.standardAuth = true
		default:
			return
		}
	}
	if state != g.authState {
		g.authState = state
		close(g.authChanged)
		g.authChanged = make(chan struct{})
	}
}

func (g *OwnedCaptureGeneration) Retire() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.retired = true
	if g.authChanged != nil {
		close(g.authChanged)
		g.authChanged = nil
	}
	if g.debug != nil {
		g.debug.DropProcess(g.agent, g.id)
	}
}

func (g *OwnedCaptureGeneration) currentLocked() bool {
	return !g.retired && (g.cache == nil || !g.cache.invalid)
}

type ownedGenerationKey string // distinct from promptSessionKey load markers

func (h *Handler) OwnedGeneration(agent string) (*OwnedCaptureGeneration, error) {
	v, ok := h.ownedLoads.Load(ownedGenerationKey(agent))
	if !ok {
		return nil, errors.New("owned agent has no generation-scoped reader")
	}
	return v.(*OwnedCaptureGeneration), nil
}

// ownedProcessReader is the standalone SDK input. Unconfirmed session
// notifications go only to seed staging. Passing them to the SDK here would
// also update the incumbent's title, cached config and legacy session log.
func (h *Handler) ownedProcessReader(agent string, cache *sessionConfigurationCache, input *bufio.Reader) *ownedCaptureReader {
	g := &OwnedCaptureGeneration{cache: cache, authChanged: make(chan struct{})}
	if h.ownedDebug != nil {
		g.agent, g.id, g.debug = agent, uuid.NewString(), h.ownedDebug
	}
	if h.approvals != nil && h.approvals.InteractionsEnabled() {
		g.sanitizer = h.NewOwnedSanitizer()
	}
	if previous, ok := h.ownedLoads.LoadAndDelete(ownedGenerationKey(agent)); ok {
		previous.(*OwnedCaptureGeneration).Retire()
	}
	h.ownedLoads.Store(ownedGenerationKey(agent), g)
	return &ownedCaptureReader{input: input, accept: func(frame []byte) (bool, error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.cache != nil {
			g.cache.mu.Lock()
			defer g.cache.mu.Unlock()
		}
		if !g.currentLocked() {
			return false, errors.New("owned agent generation has exited")
		}
		var envelope ownedEnvelope
		if json.Unmarshal(frame, &envelope) != nil || envelope.JSONRPC != "2.0" || envelope.Method == "" {
			return true, nil
		}
		if envelope.ID == nil && (envelope.Method == "auth/status_update" || envelope.Method == "_auth/status_update") {
			g.recordAuthLocked(envelope.Method, frame)
			return false, nil
		}
		if envelope.Params.SessionID == "" {
			return true, nil
		}
		session := envelope.Params.SessionID
		confirmed := (!g.seeding || g.seedTransport) && g.owners[session] != ""
		if envelope.ID != nil {
			if !confirmed {
				return false, errors.New("agent request for unconfirmed owned session")
			}
			return true, nil
		}
		// Load replay is consumed by the SDK's load barrier even when the
		// restored session has not yet been confirmed for live capture.
		if replay := h.observeOwnedNotification(agent, &envelope, frame); replay {
			return !g.seeding, nil
		}
		if g.seeding || confirmed {
			if !confirmed && h.ownedSeedFrame != nil {
				return false, g.captureWith(h.ownedSeedFrame, agent, session, envelope.Method, frame)
			}
			return confirmed, g.capture(h, agent, session, envelope.Method, frame)
		}
		return false, nil
	}}
}

type ownedCaptureReader struct {
	input     *bufio.Reader
	transport *ownedReplayTransport
	ready     [][]byte
	accept    func([]byte) (bool, error)
	pending   bytes.Reader
	err       error
}

func (r *ownedCaptureReader) Read(buf []byte) (int, error) {
	for r.pending.Len() == 0 {
		var frame []byte
		if len(r.ready) == 0 {
			if r.err != nil {
				return 0, r.err
			}
			frame, r.err = r.input.ReadBytes('\n')
			if len(frame) == 0 {
				continue
			}
			if r.transport != nil {
				if seed := r.transport.seed.Load(); seed != nil {
					held, err := r.transport.seedFrames(seed, frame)
					if err != nil {
						r.err = err
						return 0, err
					}
					if len(held) == 0 {
						continue
					}
					r.ready = held
				}
			}
		}
		if len(r.ready) > 0 {
			frame = r.ready[0]
			r.ready[0] = nil
			r.ready = r.ready[1:]
		}
		forward, err := r.accept(frame)
		if err != nil {
			r.err = err
			return 0, err
		}
		if forward {
			r.pending.Reset(rewriteCompactionNotification(frame))
		}
	}
	return r.pending.Read(buf)
}

// BeginSeed snapshots the already confirmed routes so notifications for
// other, unambiguous sessions can be released after the new ID is known.
func (g *OwnedCaptureGeneration) BeginSeed(owner string) (map[string]string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cache != nil {
		g.cache.mu.Lock()
		defer g.cache.mu.Unlock()
	}
	if !g.currentLocked() || g.seeding {
		return nil, errors.New("owned agent unavailable for seed")
	}
	g.seeding = true
	g.seedOwner.Store(&owner)
	return maps.Clone(g.owners), nil
}

func (g *OwnedCaptureGeneration) EndSeed() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.seeding = false
	g.seedOwner.Store(nil)
}

// StopOwnedGeneration fences only the process whose reply was ambiguous.
// Its normal exit watcher owns reaping and the live-session cleanup.
func (h *Handler) StopOwnedGeneration(agent string, g *OwnedCaptureGeneration) error {
	h.mu.Lock()
	proc := h.procs[agent]
	h.mu.Unlock()
	if proc == nil {
		return nil
	}
	proc.mu.Lock()
	defer proc.mu.Unlock()
	if proc.configuration != g.cache || proc.cmd == nil {
		return nil
	}
	proc.configuration.invalidate()
	return killProcessTree(proc.cmd)
}

func (g *OwnedCaptureGeneration) capture(h *Handler, agent, session, method string, frame json.RawMessage) error {
	return g.captureWith(h.ownedFrame, agent, session, method, frame)
}

func (g *OwnedCaptureGeneration) captureWith(emit func(string, string, json.RawMessage) error, agent, session, method string, frame json.RawMessage) error {
	if g.sanitizer != nil {
		clean, err := g.sanitizer.Notification(agent, session, method, frame)
		if err != nil {
			return err
		}
		frame = clean
	}
	return emit(agent, session, frame)
}

func (g *OwnedCaptureGeneration) DebugIdentity(session, conversation string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.retired || g.owners[session] != conversation {
		return ""
	}
	return g.id
}

// WithOwnedSessionGuard pins a native mutation to the exact verified
// connection. Reusing an ACP session ID on a replacement process is insufficient.
func WithOwnedSessionGuard(ctx context.Context, gen *OwnedCaptureGeneration, owner, session string, authorize func(context.Context) error) context.Context {
	return context.WithValue(ctx, ownedSessionGuardKey{}, ownedSessionGuard{generation: gen, owner: owner, session: session, authorize: authorize})
}

type ownedSessionGuardKey struct{}

type ownedSessionGuard struct {
	authorize      func(context.Context) error
	generation     *OwnedCaptureGeneration
	owner, session string
}

func checkOwnedSessionGuard(ctx context.Context, proc *process, conn *acpsdk.ClientSideConnection, session string) error {
	pin, ok := ctx.Value(ownedSessionGuardKey{}).(ownedSessionGuard)
	if !ok {
		return nil
	}
	if pin.session != session || pin.generation.cache == nil || proc.configurationForConn(conn) != pin.generation.cache {
		return errors.New("owned session generation changed")
	}
	if pin.authorize != nil {
		if err := pin.authorize(ctx); err != nil {
			return err
		}
	}
	if !pin.generation.Owns(session, pin.owner) {
		return errors.New("owned session generation changed")
	}
	return nil
}
