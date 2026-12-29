package acpproxy

import (
	"bytes"
	"encoding/json"
	"errors"
)

// A probe's session ID is not known until session/new replies. A broken
// provider can return an already-routed ID. Hold only incumbent frames during
// this window and release them in stdout order once the IDs are disambiguated.
// Exceeding the transient budget fails the ambiguous connection closed.
type ownedPendingProbe struct {
	id   string
	held [][]byte
	size int
}

func (t *ownedReplayTransport) onNew(id string, probe bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.probe != nil {
		return errors.New("owned agent has an unresolved config probe")
	}
	if t.active.Load() != 0 {
		return errors.New("owned agent is loading a session")
	}
	if !probe {
		if t.generation.seedOwner.Load() != nil {
			t.seed.Store(&ownedPendingProbe{id: id})
		}
		t.newID = id
		t.active.Add(1)
		return nil
	}
	t.generation.mu.Lock()
	seeding := t.generation.seeding
	t.generation.mu.Unlock()
	if seeding {
		return errors.New("owned agent is creating a session")
	}
	t.probe = &ownedPendingProbe{id: id}
	t.active.Add(1)
	return nil
}

func (t *ownedReplayTransport) endNew(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.newID == id {
		t.newID = ""
		t.active.Add(-1)
	}
}

// Only the stdout reader mutates the held frames. Return handled when the
// caller should advance past this frame (possibly draining reader.pending).
func (t *ownedReplayTransport) probeFrame(msg *ownedEnvelope, frame []byte, reader *ownedCaptureReader, forward func([]byte) (bool, error)) (bool, error) {
	t.mu.Lock()
	probe := t.probe
	t.mu.Unlock()
	if probe == nil {
		return false, nil
	}
	if msg.Method == "" && string(msg.ID) == probe.id {
		var reply struct{ Result struct{ SessionID string } }
		if err := json.Unmarshal(frame, &reply); err != nil {
			return true, err
		}
		t.generation.mu.Lock()
		owner := t.generation.owners[reply.Result.SessionID]
		t.generation.mu.Unlock()
		if owner != "" || (reply.Result.SessionID == "" && len(probe.held) > 0) {
			return true, errors.New("config probe reply has ambiguous session identity")
		}
		var pending bytes.Buffer
		for _, held := range probe.held {
			ok, err := forward(held)
			if err != nil {
				return true, err
			}
			if ok {
				pending.Write(rewriteCompactionNotification(held))
			}
		}
		pending.Write(frame)
		reader.pending.Reset(pending.Bytes())
		t.mu.Lock()
		if reply.Result.SessionID != "" {
			t.hasProbes.Store(true)
			t.probeIDs.Store(reply.Result.SessionID, struct{}{})
		}
		t.probe = nil
		t.active.Add(-1)
		t.mu.Unlock()
		return true, nil
	}
	if msg.Method == "" || msg.ID != nil || msg.Params.SessionID == "" {
		return false, nil
	}
	t.generation.mu.Lock()
	confirmed := t.generation.owners[msg.Params.SessionID] != ""
	t.generation.mu.Unlock()
	if confirmed {
		const maxPending = 8 << 20
		if len(frame) > maxPending-probe.size {
			return true, errors.New("ambiguous config probe exceeds pending frame limit")
		}
		probe.held = append(probe.held, frame)
		probe.size += len(frame)
	}
	return true, nil
}

// seedFrames runs ahead of debug capture, interaction routing and the SDK.
// Even an incumbent prompt reply must wait behind its preceding deltas.
// A colliding reply cannot authorize any of the ambiguous frames.
func (t *ownedReplayTransport) seedFrames(seed *ownedPendingProbe, frame []byte) ([][]byte, error) {
	var msg ownedEnvelope
	if err := json.Unmarshal(frame, &msg); err != nil {
		return nil, err
	}
	if msg.Method == "" && string(msg.ID) == seed.id {
		var reply struct{ Result struct{ SessionID string } }
		if err := json.Unmarshal(frame, &reply); err != nil {
			return nil, err
		}
		t.generation.mu.Lock()
		owner := t.generation.owners[reply.Result.SessionID]
		t.generation.mu.Unlock()
		_, probe := t.probeIDs.Load(reply.Result.SessionID)
		if owner != "" || probe || (reply.Result.SessionID == "" && len(seed.held) > 0) {
			return nil, errors.New("agent session binding already in use or ambiguous")
		}
		t.seed.Store(nil)
		return append(seed.held, frame), nil
	}
	// A provider awaiting a new session's permission cannot authenticate it
	// before returning the ID. Fail closed instead of opening a provisional card.
	if msg.Method != "" && msg.ID != nil {
		t.generation.mu.Lock()
		confirmed := t.generation.owners[msg.Params.SessionID] != ""
		t.generation.mu.Unlock()
		if !confirmed {
			return nil, errors.New("agent request for unconfirmed owned session")
		}
	}
	if len(frame) > 8<<20-seed.size {
		return nil, errors.New("ambiguous session/new exceeds pending frame limit")
	}
	seed.held = append(seed.held, frame)
	seed.size += len(frame)
	return nil, nil
}
