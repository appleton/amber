package acpproxy

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"slices"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// agentReplayIO composes the v2 probe observer with the interaction reader.
// Each subprocess has its own observer and validated probe session identity.
func (c *acpClient) agentReplayIO(cache *sessionConfigurationCache, input *bufio.Reader, w io.Writer) (*ownedReplayTransport, io.Reader, io.Writer) {
	t, r, out := c.interactionReplayIO(cache, input, w)
	if !c.handler.approvals.InteractionsEnabled() {
		return t, r, out
	}
	reader := r.(*ownedCaptureReader)
	observeOwnedProbeReader(t, reader)
	return t, r, out
}
func observeOwnedProbeReader(t *ownedReplayTransport, reader *ownedCaptureReader) {
	var observer ownedProbeObserver
	forward := reader.accept
	reader.accept = func(frame []byte) (bool, error) {
		if t.active.Load() != 0 || t.hasProbes.Load() {
			var msg ownedEnvelope
			if json.Unmarshal(frame, &msg) == nil && msg.JSONRPC == "2.0" {
				if err := observer.observe(t, &msg, frame); err != nil {
					return false, err
				}
			}
		}
		return forward(frame)
	}
}

// The generation cache owns one active probe. Consumers wait on changed and
// re-read, so a slow nav writer cannot stall the ACP stdout reader.
type ownedProbeCommands struct {
	session  string
	commands []methods.ConversationAvailableCommand
	changed  chan struct{}
}

func (p *ownedProbeCommands) retire() {
	if p.changed != nil {
		close(p.changed)
	}
	*p = ownedProbeCommands{}
}
func (p *ownedProbeCommands) publish(commands []methods.ConversationAvailableCommand) {
	if p.changed != nil {
		close(p.changed)
	}
	p.commands = commands
	p.changed = make(chan struct{})
}

// ownedProbeObserver runs on one reader immediately before probeFrame. Until
// session/new replies, keep only the latest command update per candidate ID.
type ownedProbeObserver struct {
	pending map[string]json.RawMessage
	bytes   int
}

func (o *ownedProbeObserver) observe(t *ownedReplayTransport, msg *ownedEnvelope, frame []byte) error {
	cache := t.generation.cache
	if cache == nil {
		return nil
	}
	t.mu.Lock()
	probe := t.probe
	t.mu.Unlock()
	if probe != nil && msg.Method == "" && string(msg.ID) == probe.id {
		var reply struct{ Result struct{ SessionID string } }
		if err := json.Unmarshal(frame, &reply); err != nil {
			return err
		}
		t.generation.mu.Lock()
		collision := t.generation.owners[reply.Result.SessionID] != ""
		t.generation.mu.Unlock()
		if collision {
			return errors.New("config probe reused an owned session")
		}
		return o.commit(t, reply.Result.SessionID)
	}
	if msg.Method != "session/update" || msg.ID != nil || msg.Params.SessionID == "" {
		return nil
	}
	var kind struct{ SessionUpdate string }
	raw := msg.Params.Update
	if json.Unmarshal(raw, &kind) != nil || kind.SessionUpdate != "available_commands_update" {
		return nil
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.invalid {
		return nil
	}
	if cache.probeCommands.session == msg.Params.SessionID {
		return decodeOwnedCommands(&cache.probeCommands, raw)
	}
	if probe == nil {
		return nil
	}
	if o.pending == nil {
		o.pending = map[string]json.RawMessage{}
	}
	o.bytes += len(raw) - len(o.pending[msg.Params.SessionID])
	if o.bytes > 8<<20 || len(o.pending) >= 4096 {
		return errors.New("ambiguous probe command updates exceed buffer")
	}
	o.pending[msg.Params.SessionID] = raw
	return nil
}
func (o *ownedProbeObserver) commit(t *ownedReplayTransport, session string) error {
	defer func() { o.pending = nil; o.bytes = 0 }()
	cache := t.generation.cache
	if cache == nil || session == "" {
		return nil
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if cache.invalid {
		return nil
	}
	p := &cache.probeCommands
	p.retire()
	p.session = session
	p.changed = make(chan struct{})
	if raw := o.pending[session]; raw != nil {
		return decodeOwnedCommands(p, raw)
	}
	return nil
}
func decodeOwnedCommands(p *ownedProbeCommands, raw json.RawMessage) error {
	var u struct {
		AvailableCommands []methods.ConversationAvailableCommand
	}
	if err := json.Unmarshal(raw, &u); err != nil {
		return err
	}
	if u.AvailableCommands == nil {
		return errors.New("missing probe command list")
	}
	p.publish(u.AvailableCommands)
	return nil
}

func (g *OwnedCaptureGeneration) ProbeCommands(session string) ([]methods.ConversationAvailableCommand, <-chan struct{}) {
	if g.cache == nil {
		return nil, nil
	}
	c := g.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.invalid || c.probeCommands.session != session {
		return nil, nil
	}
	return slices.Clone(c.probeCommands.commands), c.probeCommands.changed
}
