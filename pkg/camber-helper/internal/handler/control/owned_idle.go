package control

import (
	"context"
	"errors"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	acpsdk "github.com/coder/acp-go-sdk"
)

const ownedIdleTimeout = 10 * time.Minute

// SetVisible uses the endpoint-qualified subscription identity supplied by
// the subscription registry. Unsubscribe, expiry and disconnect release it.
func (d *OwnedSessions) SetVisible(ctx context.Context, id, claim string, visible bool) error {
	return d.setVisibility(ctx, id, claim, visible, visible, time.Time{})
}

// RenewVisibility bounds a forwarded claim if its ingress helper disappears.
func (d *OwnedSessions) RenewVisibility(ctx context.Context, id, claim string, visible, focused bool) error {
	return d.setVisibility(ctx, id, claim, visible, focused, d.now().Add(3*time.Minute))
}

func (d *OwnedSessions) setVisibility(ctx context.Context, id, claim string, visible, focused bool, until time.Time) error {
	if id == "" || claim == "" {
		return invalidOwned("missing presence identity")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	release := d.s.tryLockConversation(id)
	if release == nil {
		return nil
	}
	defer release()
	d.mu.Lock()
	defer d.mu.Unlock()
	_, exists := d.visible[id][claim]
	if !visible && !exists {
		return nil
	}
	if visible {
		d.visibilityDriven = true
		if d.visible[id] == nil {
			d.visible[id] = map[string]viewLease{}
		}
		d.visible[id][claim] = viewLease{until, focused}
	} else {
		delete(d.visible[id], claim)
		if len(d.visible[id]) == 0 {
			delete(d.visible, id)
		}
	}
	d.touchWarmLocked(id)
	return nil
}

// RunIdle checks the same minute interval and ten minute threshold as desktop.
func (d *OwnedSessions) RunIdle(ctx context.Context, onError func(error)) {
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			if err := d.CloseIdle(ctx, now); err != nil && onError != nil {
				onError(err)
			}
		}
	}
}

// A handoff source outlives its navigation binding only until close succeeds
// or the provider generation exits.
type handoffSource struct {
	owner      string
	binding    methods.ConversationBindingIdentity
	generation *acpproxy.OwnedCaptureGeneration
}

func (d *OwnedSessions) handoffSource(id string, b methods.ConversationBindingIdentity, caps methods.ConversationCapabilities) *handoffSource {
	d.mu.Lock()
	w, ok := d.warm[id]
	d.mu.Unlock()
	if !ok || w.binding != b || w.claude || caps.SessionCapabilities.Close == nil || caps.SessionCapabilities.Resume == nil {
		return nil
	}
	return d.sessionCloseSource(id, b)
}

func (d *OwnedSessions) sessionCloseSource(id string, b methods.ConversationBindingIdentity) *handoffSource {
	src := &handoffSource{owner: id, binding: b}
	if tracker, ok := d.s.agent.(ownedGenerationSource); ok {
		gen, err := tracker.OwnedGeneration(b.AgentServer)
		if err != nil || !gen.Owns(b.SessionID, id) {
			return nil
		}
		src.generation = gen
	}
	return src
}

func (d *OwnedSessions) closeHandoffSource(ctx context.Context, src handoffSource) error {
	b := src.binding
	if gen := src.generation; gen != nil {
		if !gen.Owns(b.SessionID, src.owner) {
			return nil
		}
		ctx = acpproxy.WithOwnedSessionGuard(ctx, gen, src.owner, b.SessionID, nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err := d.s.agent.CloseSession(ctx, &methods.ACPCloseSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: b.AgentServer}, CloseSessionRequest: acpsdk.CloseSessionRequest{SessionId: acpsdk.SessionId(b.SessionID)}}, d.s.owned.g)
	if err != nil {
		d.mu.Lock()
		d.pendingCloses = append(d.pendingCloses, src)
		d.mu.Unlock()
	}
	return err
}

func (d *OwnedSessions) CloseIdle(ctx context.Context, now time.Time) error {
	d.mu.Lock()
	pending := d.pendingCloses
	d.pendingCloses = nil
	d.mu.Unlock()
	var result error
	for i, src := range pending {
		if err := ctx.Err(); err != nil {
			d.mu.Lock()
			d.pendingCloses = append(d.pendingCloses, pending[i:]...)
			d.mu.Unlock()
			return errors.Join(result, err)
		}
		release := d.s.tryLockConversation(src.owner)
		if release == nil {
			d.mu.Lock()
			d.pendingCloses = append(d.pendingCloses, src)
			d.mu.Unlock()
			continue
		}

		// A removed worktree's archived conversation may have been reopened
		// before the next sweep. Its new lease supersedes the deferred close.
		if !d.isWarm(src.owner, src.binding) {
			result = errors.Join(result, d.closeHandoffSource(ctx, src))
		}
		release()
	}
	d.mu.Lock()
	if !d.visibilityDriven {
		d.mu.Unlock()
		return result
	}
	// A peer can disappear while displaying even a cold archive or draft.
	for id, claims := range d.visible {
		for key, lease := range claims {
			if !lease.until.IsZero() && !lease.until.After(now) {
				delete(claims, key)
			}
		}
		if len(claims) == 0 {
			delete(d.visible, id)
		}
	}
	ids := make([]string, 0, len(d.warm))
	for id := range d.warm {
		ids = append(ids, id)
	}
	d.mu.Unlock()
	for _, id := range ids {
		result = errors.Join(result, d.closeIdle(ctx, id, now))
	}
	return result
}

func (d *OwnedSessions) closeIdle(ctx context.Context, id string, now time.Time) error {
	release, err := d.s.lockConversation(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	d.mu.Lock()
	w, ok := d.warm[id]
	visible := len(d.visible[id]) > 0
	d.mu.Unlock()
	if !ok {
		return nil
	}
	v, err := d.s.view(ctx, id)
	if err != nil {
		return err
	}
	if v.Archived {
		d.mu.Lock()
		delete(d.warm, id)
		d.mu.Unlock()
		return nil
	}
	var pending *ownedHandoff
	if err := d.s.nav.ReadControlState(ctx, "ownedHandoff/"+id, &pending); err != nil {
		return err
	}
	if _, busy := d.s.owned.live.Load(id); visible || busy || ownedBusy(v) || pending != nil || v.Error != "" {
		d.mu.Lock()
		w.since = now
		d.warm[id] = w
		d.mu.Unlock()
		return nil
	}
	if now.Sub(w.since) < ownedIdleTimeout {
		return nil
	}
	releaseAgent, err := d.reserveAgent(ctx, w.binding.AgentServer)
	if err != nil {
		return err
	}
	defer releaseAgent()
	if !d.isWarm(id, w.binding) || v.SessionID != w.binding.SessionID || acpproxy.NormalizeAgentServerName(v.AgentServer) != w.binding.AgentServer {
		d.mu.Lock()
		delete(d.warm, id)
		d.mu.Unlock()
		return nil
	}
	// Claude can run silent background shells between prompts. ACP has no
	// idle acknowledgement from the adapter that covers those tasks.
	if w.claude {
		return nil
	}
	var out methods.ConversationOpenResult
	if err = d.s.nav.ReadControlState(ctx, "ownedOpen/"+id, &out); err != nil {
		return err
	}
	caps := out.State.Capabilities.SessionCapabilities
	if caps.Close == nil || caps.Resume == nil {
		return nil
	}
	// A confirmed agent can publish updates even after its prompt settles.
	lastEvent, err := d.s.nav.LastOwnedEventTime(ctx, id)
	if err != nil || now.Sub(lastEvent) < ownedIdleTimeout {
		return err
	}
	_, err = d.s.agent.CloseSession(ctx, &methods.ACPCloseSessionParams{ACPAgentServerParams: methods.ACPAgentServerParams{AgentServer: w.binding.AgentServer}, CloseSessionRequest: acpsdk.CloseSessionRequest{SessionId: acpsdk.SessionId(w.binding.SessionID)}}, d.s.owned.g)
	if err != nil {
		return err
	}
	d.s.owned.captureMu.Lock()
	delete(d.s.owned.routes, sessionKey{w.binding.AgentServer, w.binding.SessionID})
	d.s.owned.captureMu.Unlock()
	d.mu.Lock()
	delete(d.warm, id)
	d.mu.Unlock()
	out.State.LoadState = "idle"
	return d.s.nav.OwnedWrite(ctx, id, func(tx *acpnav.OwnedTx) error {
		if _, err := tx.Append("sessionState", out.State); err != nil {
			return err
		}
		return tx.SetControlRecord("ownedOpen/"+id, out)
	})
}
