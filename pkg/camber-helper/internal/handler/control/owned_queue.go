package control

import (
	"context"
	"encoding/json"
	"slices"

	acpsdk "github.com/coder/acp-go-sdk"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpproxy"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func (p ownedPrompt) itemID() string {
	if p.rich != nil && p.rich.ItemID != nil {
		return *p.rich.ItemID
	}
	return p.CommandID
}

func (p ownedPrompt) appendQueue(tx *acpnav.OwnedTx, action string, before *string) (int64, error) {
	if p.rich == nil {
		return tx.Append("queueChanged", methods.ConversationQueueChanged{CommandID: p.CommandID, Text: p.Text, Action: action})
	}
	// Use the append cursor as the queue revision. Intervening transcript
	// frames never change the stored revision.
	head, _, err := tx.HeadPage(0, 1)
	if err != nil {
		return 0, err
	}
	event := methods.ConversationQueueChangedV2{CommandID: p.CommandID, ItemID: p.itemID(), Text: p.Text, Action: action, Revision: head + 1, BeforeItemID: before, Content: &p.rich.Content, Options: &p.rich.ConversationDraftSetup}
	seq, err := tx.Append("queueChanged", event)
	if err != nil {
		return 0, err
	}
	return seq, tx.SetControlRecord("ownedQueueRevision/"+p.ConversationID, seq)
}

func (d *OwnedSessions) UpdateQueue(ctx context.Context, p *methods.ConversationUpdateQueue, caller string) (methods.ConversationAck, error) {
	p, err := freezeOwnedAction(d, p)
	if err != nil {
		return methods.ConversationAck{}, err
	}
	s := d.s
	r, err := s.beginOwned(ctx, p.ConversationCommand, "updateQueue", p)
	if r.release == nil {
		return r.ack, err
	}
	defer r.release()
	var rev int64
	if err = s.nav.ReadControlState(ctx, "ownedQueueRevision/"+p.ConversationID, &rev); err != nil {
		return r.ack, err
	}
	current, ok := s.owned.live.Load(p.ConversationID)
	if !ok || rev != p.ExpectedQueueRevision {
		return s.rejectAction(ctx, &r, "STALE_REVISION", "Queue changed")
	}
	t := current.(*ownedTurn)
	index := slices.IndexFunc(t.queue, func(q ownedPrompt) bool { return q.itemID() == p.ItemID })
	if index < 0 {
		return s.rejectAction(ctx, &r, "STALE_REVISION", "Queue item no longer exists")
	}
	item := t.queue[index]
	v, err := s.view(ctx, p.ConversationID)
	if err != nil {
		return r.ack, err
	}
	if v.Archived || s.checkPromptEscalation(ctx, v, caller, "changing the queue for") != nil {
		return s.rejectAction(ctx, &r, "FORBIDDEN", "Permission mode disallows this change")
	}
	rest := slices.Delete(slices.Clone(t.queue), index, index+1)
	before := p.BeforeItemID
	action := "moved"
	switch p.Action {
	case "edit":
		rich := *item.rich
		if p.Text != nil {
			rich.Text = *p.Text
			item.Text = *p.Text
		}
		if p.Content != nil {
			rich.Content = *p.Content
		} else if p.Text != nil && plainTextPrompt(item.rich) {
			raw, _ := json.Marshal(acpsdk.TextBlock(*p.Text))
			rich.Content = []methods.ConversationContentBlock{{RawMessage: raw}}
		}
		item.rich = &rich
		item.caller = caller
		item.origin = methods.ClientOriginFromContext(ctx)
		item.instance = acpproxy.ControlInstance(ctx)
		item.checkCaller, _ = ctx.Value(ownedCallerProofKey{}).(func() bool)
		if err := d.validateAction(&rich); err != nil {
			return r.ack, err
		}
		action = "edited"
		rest = slices.Insert(rest, index, item)
	case "remove":
		action = "dropped"
	case "move":
		to := len(rest)
		if before != nil {
			to = slices.IndexFunc(rest, func(q ownedPrompt) bool { return q.itemID() == *before })
			if to < 0 {
				return s.rejectAction(ctx, &r, "STALE_REVISION", "Destination item no longer exists")
			}
		}
		rest = slices.Insert(rest, to, item)
	case "dispatch":
		switch *p.DispatchPolicy {
		case "idle":
			return s.rejectAction(ctx, &r, "BUSY", "Conversation already has a running turn")
		case "steer":
			item.Dispatch = "steer"
			return s.steerOwnedLocked(ctx, &r, t, item, true)
		case "interrupt":
			if len(rest) > 0 {
				id := rest[0].itemID()
				before = &id
			}
			rest = slices.Insert(rest, 0, item)
			if err = s.cancelTargetLocked(ctx, &r, t); err != nil || r.rejection != nil {
				return r.result(err)
			}
		}
	}
	err = s.nav.OwnedWrite(s.owned.ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
		if p.Action == "dispatch" {
			if _, err := t.appendCancel(tx); err != nil {
				return err
			}
		}
		seq, err := item.appendQueue(tx, action, before)
		if err != nil {
			return err
		}
		return r.save(tx, seq)
	})
	if err == nil {
		t.queue = rest
	}
	return r.result(err)
}

func (d *OwnedSessions) CancelTurn(ctx context.Context, p *methods.ConversationCancelTurn) (methods.ConversationAck, error) {
	if err := d.validateAction(p); err != nil {
		return methods.ConversationAck{}, err
	}
	s := d.s
	method := "cancelTurn"
	var digest any = p
	if p.QueuePolicy == "drain" {
		method = "cancel"
		digest = &methods.ConversationCancel{ConversationCommand: p.ConversationCommand, TurnID: p.TurnID}
	}
	r, err := s.beginOwned(ctx, p.ConversationCommand, method, digest)
	if r.release == nil {
		return r.ack, err
	}
	defer r.release()
	active, ok := s.owned.live.Load(p.ConversationID)
	if !ok || active.(*ownedTurn).id != p.TurnID {
		return s.rejectAction(ctx, &r, "STALE_TURN", "Target turn is no longer running")
	}
	t := active.(*ownedTurn)
	if err = s.cancelTargetLocked(ctx, &r, t); err != nil || r.rejection != nil {
		return r.result(err)
	}
	err = s.nav.OwnedWrite(s.owned.ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
		seq, err := t.appendCancel(tx)
		if err != nil {
			return err
		}
		if p.QueuePolicy == "drop" {
			for _, q := range t.queue {
				seq, err = q.appendQueue(tx, "dropped", nil)
				if err != nil {
					return err
				}
			}
		}
		return r.save(tx, seq)
	})
	if err == nil && p.QueuePolicy == "drop" {
		t.queue = nil
	}
	return r.result(err)
}

func (s *Service) cancelTargetLocked(ctx context.Context, r *ownedReceipt, t *ownedTurn) error {
	if t.stopping {
		return nil
	}
	if err := s.waitOwnedTarget(ctx, t); err != nil {
		r.rejection = ownedError("STALE_TURN", err.Error())
		return s.nav.OwnedWrite(ctx, r.command.ConversationID, func(tx *acpnav.OwnedTx) error { return r.save(tx, 0) })
	}
	ctx = s.owned.ctx
	if err := s.nav.OwnedWrite(ctx, r.command.ConversationID, func(tx *acpnav.OwnedTx) error { return reserveTurnControl(tx, r, t, "cancel") }); err != nil {
		return err
	}
	if _, err := s.stop(ctx, Args{ConversationID: r.command.ConversationID, TurnID: t.proxyTarget()}, s.owned.g); err != nil {
		r.rejection = s.turnControlFailure(err)
		return s.nav.OwnedWrite(ctx, r.command.ConversationID, func(tx *acpnav.OwnedTx) error { return r.save(tx, 0) })
	}
	t.stopping = true
	return s.closePermissionsLocked(t)
}

// Text alone can replace a simple text prompt. For structured content it is
// the display label; replacing the blocks would discard files or images.
func plainTextPrompt(p *methods.ConversationSendBlocks) bool {
	if len(p.Content) != 1 {
		return false
	}
	var b map[string]any
	return json.Unmarshal(p.Content[0].RawMessage, &b) == nil && len(b) == 2 && b["type"] == "text" && b["text"] == p.Text
}

// Record the resolved target even for updateQueue dispatch, whose wire
// parameters identify an item and revision rather than an ACP turn.
func reserveTurnControl(tx *acpnav.OwnedTx, r *ownedReceipt, t *ownedTurn, operation string) error {
	if err := tx.SetControlRecord("ownedTurnControl/"+r.command.ConversationID, map[string]string{"commandId": r.command.CommandID, "turnId": t.id, "proxyTurnId": t.proxyTarget(), "operation": operation}); err != nil {
		return err
	}
	return r.savePending(tx)
}

func (t *ownedTurn) appendCancel(tx *acpnav.OwnedTx) (int64, error) {
	if t.cancelSeq != 0 {
		return t.cancelSeq, nil
	}
	seq, err := tx.Append("cancelRequested", methods.ConversationTurnStarted{TurnID: t.id})
	if err == nil {
		t.cancelSeq = seq
	}
	return seq, err
}
