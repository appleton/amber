package control

import (
	"context"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func (s *Service) OwnedRespond(ctx context.Context, p *methods.ConversationRespond) (methods.ConversationAck, error) {
	if p == nil || p.RequestSeq < 1 || p.RequestSeq > methods.ConversationMaxSeq {
		return methods.ConversationAck{}, invalidOwned("Invalid approval request sequence")
	}
	r, unlock, err := s.beginOwned(ctx, p.ConversationCommand, "respond", p)
	if unlock == nil {
		return r.ack, err
	}
	defer unlock()
	request := approvals.OwnedRequest{ConversationID: p.ConversationID, Seq: p.RequestSeq}
	store := s.owned.approvals
	switch {
	case p.Answer.Kind == methods.ACPApprovalKindElicitation:
		r.rejection = ownedError("UNSUPPORTED", "Owned sessions do not support elicitations")
	case p.Answer.Kind != methods.ACPApprovalKindPermission || p.Answer.AgentServer == "" || p.Answer.ID == "" || p.Answer.SessionID == "":
		r.rejection = &jsonrpc2.WireError{Code: -32602, Message: "Invalid permission answer key"}
	case store == nil:
		r.rejection = ownedError("UNSUPPORTED", "Permission store is unavailable")
	default:
		out, err := store.RespondOwned(p.Answer, request, func() error {
			return s.nav.OwnedWrite(s.owned.ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
				seq, err := tx.Append("approvalResolved", methods.ConversationApprovalResolved{RequestSeq: p.RequestSeq, Reason: "answered"})
				if err != nil {
					return err
				}
				return r.save(tx, seq)
			})
		})
		if err != nil || out.Outcome == methods.ACPApprovalOutcomeAccepted {
			return r.result(err)
		}
		if out.Outcome == methods.ACPApprovalOutcomeInvalid {
			r.rejection = &jsonrpc2.WireError{Code: -32602, Message: "Invalid permission option"}
		} else {
			r.rejection = ownedError("ALREADY_RESOLVED", "No matching pending permission request")
		}
	}
	return r.result(s.nav.OwnedWrite(ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error { return r.save(tx, 0) }))
}

// Called under the approval store lock. Never acquire the conversation lock
// here: cancel and completion hold it while withdrawing pending permissions.
func (s *Service) requestOwnedApproval(card methods.ACPApproval, previous approvals.OwnedRequest) (approvals.OwnedRequest, error) {
	d := &s.owned
	d.captureMu.Lock()
	id := d.routes[sessionKey{card.AgentServer, card.SessionID}]
	d.captureMu.Unlock()
	if previous.Seq != 0 && previous.ConversationID != id {
		return approvals.OwnedRequest{}, ownedError("STALE_TURN", "Permission request owner changed")
	}
	if id == "" {
		return approvals.OwnedRequest{}, nil
	}
	if card.Kind != methods.ACPApprovalKindPermission {
		return approvals.OwnedRequest{}, ownedError("UNSUPPORTED", "Owned sessions do not support elicitations")
	}
	turn, ok := d.live.Load(id)
	if !ok || !turn.(*ownedTurn).permissionsOpen.Load() {
		return approvals.OwnedRequest{}, ownedError("STALE_TURN", "Turn is no longer accepting permission requests")
	}
	request := approvals.OwnedRequest{ConversationID: id}
	err := s.nav.OwnedWrite(d.ctx, id, func(tx *acpnav.OwnedTx) error {
		if previous.Seq != 0 {
			if _, err := tx.Append("approvalResolved", methods.ConversationApprovalResolved{RequestSeq: previous.Seq, Reason: "replaced"}); err != nil {
				return err
			}
		}
		var err error
		request.Seq, err = tx.Append("approvalRequested", methods.ConversationApprovalRequested{Approval: card})
		return err
	})
	if err != nil {
		return approvals.OwnedRequest{}, ownedStorageError(err)
	}
	return request, nil
}

func (s *Service) abandonOwnedApproval(request approvals.OwnedRequest) error {
	err := s.nav.OwnedWrite(s.owned.ctx, request.ConversationID, func(tx *acpnav.OwnedTx) error {
		_, err := tx.Append("approvalResolved", methods.ConversationApprovalResolved{RequestSeq: request.Seq, Reason: "abandoned"})
		return err
	})
	if err != nil {
		return ownedStorageError(err)
	}
	return nil
}

func (s *Service) closePermissionsLocked(t *ownedTurn) error {
	t.permissionsOpen.Store(false)
	if s.owned.approvals == nil || t.session.session == "" {
		return nil
	}
	return s.owned.approvals.CancelSession(t.session.agent, t.session.session)
}
