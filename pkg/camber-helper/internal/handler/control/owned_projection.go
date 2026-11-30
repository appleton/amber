package control

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// MarkRead applies the existing authorized, per-conversation command boundary
// before reading an acknowledgement or changing attention.
func (d *OwnedSessions) MarkRead(ctx context.Context, p *methods.ConversationMarkRead) (methods.ConversationAck, error) {
	if p == nil {
		return methods.ConversationAck{}, invalidOwned("Missing read acknowledgement")
	}
	if err := d.validateAction(p); err != nil {
		return methods.ConversationAck{}, err
	}
	s := d.s
	unlock, err := s.lockConversation(ctx, p.ConversationID)
	if err != nil {
		return methods.ConversationAck{}, err
	}
	defer unlock()
	if err := checkOwnedSource(ctx); err != nil {
		return methods.ConversationAck{}, err
	}
	if s.owned.ctx != nil {
		if err := context.Cause(s.owned.ctx); err != nil {
			return methods.ConversationAck{}, err
		}
	}
	ack, err := s.nav.MarkOwnedRead(ctx, *p)
	switch {
	case errors.Is(err, acpnav.ErrOwnedNotFound):
		return ack, ownedError("NOT_FOUND", "Owned conversation not found")
	case errors.Is(err, acpnav.ErrOwnedCursorAhead):
		return ack, ownedError("STALE_REVISION", "Read cursor exceeds the conversation head")
	case errors.Is(err, acpnav.ErrOwnedReceiptConflict):
		return ack, ownedError("ID_CONFLICT", "Command id already belongs to a different request")
	case errors.Is(err, acpnav.ErrOwnedStorageFull):
		return ack, ownedError("STORAGE_FULL", "Owned storage is full")
	default:
		return ack, err
	}
}

// OwnedCompletionViewed snapshots surviving endpoint claims at settlement.
// A subscription held solely for background refresh does not count.
func (d *OwnedSessions) OwnedCompletionViewed(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	for _, lease := range d.visible[id] {
		if lease.focused && (lease.until.IsZero() || lease.until.After(now)) {
			return true
		}
	}
	return false
}

// RunOwnedOverview watches committed revisions independently of callbacks
// delivering transcript frames. WAL readers also observe writes through the
// polling path, including nav mutations that don't append a stream event.
func RunOwnedOverview(ctx context.Context, nav *acpnav.Server, publish func(methods.ConversationOverviewDidChange), onError func(error)) {
	if publish == nil {
		return
	}
	last := int64(-1)
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for ctx.Err() == nil {
		wake := nav.OwnedAppendWake()
		revision, err := nav.OwnedOverviewRevision(ctx)
		if err != nil {
			if ctx.Err() == nil && onError != nil {
				onError(err)
			}
			// Keep storage failures from spinning if commits are arriving.
			select {
			case <-ctx.Done():
			case <-tick.C:
			}
			continue
		}
		if revision != last {
			last = revision
			publish(methods.ConversationOverviewDidChange{Revision: revision})
		}
		select {
		case <-ctx.Done():
		case <-wake:
		case <-tick.C:
		}
	}
}

// RedactOwnedCLIError includes structured helper error data in v2 redaction.
// The legacy Dispatch path retains its existing envelope handling.
func (d *OwnedSessions) RedactOwnedCLIError(err error) error {
	var rpcErr *methods.JSONRPCError
	if d.s.callers == nil || !errors.As(err, &rpcErr) || rpcErr.Data == nil {
		return d.s.redactError(err)
	}
	data, encodeErr := json.Marshal(rpcErr.Data)
	if encodeErr != nil {
		return d.s.redactError(err)
	}
	out := *rpcErr
	out.Message = string(d.s.callers.RedactCallerTokens([]byte(out.Message)))
	var safe methods.JSONRPCErrorData
	if decodeErr := json.Unmarshal(d.s.callers.RedactCallerTokens(data), &safe); decodeErr != nil {
		out.Data = nil
	} else {
		out.Data = &safe
	}
	return &out
}
