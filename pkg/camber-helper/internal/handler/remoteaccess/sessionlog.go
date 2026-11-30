package remoteaccess

import (
	"sync"

	"github.com/google/uuid"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Bounds for the compatibility cursor buffer.
const (
	sessionLogBufferCap   = 2048
	sessionLogMaxSessions = 128
)

// SessionCursorInfo describes a session's live-event stream position.
type SessionCursorInfo struct {
	Epoch        string
	Seq          int64
	TurnActive   bool
	TurnStartSeq int64
}

type sessionLogKey struct {
	agentServer string
	sessionID   string
}

type loggedEvent struct {
	seq    int64
	method string
	params any
}

type sessionLogEntry struct {
	seq    int64
	events []loggedEvent
	// activeTurns counts BeginTurn calls not yet matched by EndTurn. A turn's
	// EndTurn rides the per-client notification queue behind the turn's final
	// publishes, so it can land after the next turn's synchronous BeginTurn;
	// counting keeps that next turn marked active where a boolean would not.
	activeTurns  int
	turnStartSeq int64
	// lastUse orders whole-session eviction (monotonic counter, not time).
	lastUse int64
}

// SessionLog retains bounded CLI cursor records for this helper epoch.
type SessionLog struct {
	epoch string

	mu       sync.Mutex
	sessions map[sessionLogKey]*sessionLogEntry
	useTick  int64
}

func NewSessionLog() *SessionLog {
	return &SessionLog{
		epoch:    uuid.NewString(),
		sessions: map[sessionLogKey]*sessionLogEntry{},
	}
}

func (l *SessionLog) Publish(agentServer, sessionID string, message map[string]any) int64 {
	l.mu.Lock()
	entry := l.entryLocked(agentServer, sessionID)
	entry.seq++
	seq := entry.seq
	params := map[string]any{
		"agentServer":                 agentServer,
		"message":                     message,
		methods.BridgeSessionSeqKey:   seq,
		methods.BridgeSessionEpochKey: l.epoch,
	}
	entry.events = append(entry.events, loggedEvent{
		seq:    seq,
		method: methods.JSONRPCNotifyMethod,
		params: params,
	})
	l.compactLocked(entry)
	l.mu.Unlock()
	return seq
}

func (l *SessionLog) BeginTurn(agentServer, sessionID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.entryLocked(agentServer, sessionID)
	entry.activeTurns++
	entry.turnStartSeq = entry.seq + 1
}

func (l *SessionLog) EndTurn(agentServer, sessionID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.entryLocked(agentServer, sessionID)
	if entry.activeTurns > 0 {
		entry.activeTurns--
	}
}

// Cursor reports the session's current stream position for stamping into a
// session/load response. It is a pure read: an unknown session reports seq 0
// without gaining a slot (see peekLocked).
func (l *SessionLog) Cursor(agentServer, sessionID string) SessionCursorInfo {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry := l.peekLocked(agentServer, sessionID)
	return SessionCursorInfo{
		Epoch:        l.epoch,
		Seq:          entry.seq,
		TurnActive:   entry.activeTurns > 0,
		TurnStartSeq: entry.turnStartSeq,
	}
}

// ForgetSession drops a session's slot and buffered events. It is for
// throwaway sessions (config probes) closed right after creation; a session
// with a turn in flight is kept so its stream stays intact.
func (l *SessionLog) ForgetSession(agentServer, sessionID string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	key := sessionLogKey{agentServer: agentServer, sessionID: sessionID}
	if entry := l.sessions[key]; entry != nil && entry.activeTurns == 0 {
		delete(l.sessions, key)
	}
}

// entryLocked returns the session's entry, creating it (and evicting the least
// recently used idle session when full) and bumping its recency. Only writers
// — publishes, turn boundaries, history marks — may call it.
func (l *SessionLog) entryLocked(agentServer, sessionID string) *sessionLogEntry {
	key := sessionLogKey{agentServer: agentServer, sessionID: sessionID}
	entry := l.sessions[key]
	if entry == nil {
		if len(l.sessions) >= sessionLogMaxSessions {
			l.evictIdleSessionLocked()
		}
		entry = &sessionLogEntry{}
		l.sessions[key] = entry
	}
	l.useTick++
	entry.lastUse = l.useTick
	return entry
}

// peekLocked returns the session's entry without creating it or bumping its
// recency, so reads (control polls, cursors) across many conversations cannot
// evict the retained history of sessions that are actually publishing. An
// unknown session reads as an empty stream at seq 0 in the current epoch; a
// cursor taken from it stays valid because the first publish creates the entry
// and stamps seq 1. The returned zero entry is detached and must not be
// mutated.
func (l *SessionLog) peekLocked(agentServer, sessionID string) *sessionLogEntry {
	if entry := l.sessions[sessionLogKey{agentServer: agentServer, sessionID: sessionID}]; entry != nil {
		return entry
	}
	return &sessionLogEntry{}
}

func (l *SessionLog) compactLocked(entry *sessionLogEntry) {
	excess := len(entry.events) - sessionLogBufferCap
	if excess <= 0 {
		return
	}
	entry.events = append([]loggedEvent(nil), entry.events[excess:]...)
}

// evictIdleSessionLocked removes the least recently used session that has no
// turn or load in flight; resumes targeting it will fail and fall back to a reload.
func (l *SessionLog) evictIdleSessionLocked() {
	var oldestKey sessionLogKey
	var oldest *sessionLogEntry
	for key, entry := range l.sessions {
		if entry.activeTurns > 0 {
			continue
		}
		if oldest == nil || entry.lastUse < oldest.lastUse {
			oldestKey, oldest = key, entry
		}
	}
	if oldest != nil {
		delete(l.sessions, oldestKey)
	}
}
