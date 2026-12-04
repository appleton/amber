package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
	"github.com/tliron/glsp"
)

// The tombstone survives the conversation FK cascade. Keep only the fields
// needed to authorize a retry and replay its definitive outcome.
type OwnedDeleteReceipt struct {
	AgentServer string
	Workspace   string
	CommandID   string
	Digest      string
	Ack         methods.ConversationAck
	Outcome     string
}

func (d *OwnedSessions) Manage(ctx context.Context, p methods.ConversationManage) (methods.ConversationAck, error) {
	if p.RestoreWorkspace != nil && p.Action != "restore" {
		return methods.ConversationAck{}, invalidOwned("Workspace applies only to restore")
	}
	return d.manage(ctx, p.ConversationCommand, p.Action, "", p.ExpectedBinding, p.ExpectedSessionID, p)
}
func (d *OwnedSessions) Rename(ctx context.Context, p methods.ConversationRename) (methods.ConversationAck, error) {
	return d.manage(ctx, p.ConversationCommand, "rename", p.Title, p.ExpectedBinding, p.ExpectedSessionID, p)
}

func (d *OwnedSessions) manage(ctx context.Context, c methods.ConversationCommand, action, title string, binding *methods.ConversationBindingIdentity, expectedSession string, params any) (methods.ConversationAck, error) {
	s := d.s
	id := c.ConversationID
	key := "ownedDelete/" + id
	r, err := s.beginOwned(ctx, c, "manage", params)
	if r.release == nil {
		return r.ack, err
	}
	defer r.release()
	var tomb *OwnedDeleteReceipt
	if err = s.nav.ReadControlState(ctx, key, &tomb); err != nil {
		return r.ack, err
	}
	if tomb != nil && tomb.CommandID == c.CommandID {
		if tomb.Digest != r.digest {
			return r.ack, ownedError("ID_CONFLICT", "Delete command changed")
		}
		switch tomb.Outcome {
		case "succeeded":
			return tomb.Ack, nil
		case "failed":
			return r.ack, ownedError("UNSUPPORTED", "Delete failed")
		}
		return r.ack, ownedError("DELIVERY_UNKNOWN", "Inspect the conversation before retrying")
	}
	if tomb != nil && tomb.Outcome == "pending" {
		return r.ack, ownedError("DELIVERY_UNKNOWN", "A delete is still unconfirmed")
	}
	view, err := s.nav.ControlConversation(ctx, id)
	if err != nil {
		return r.ack, err
	}
	parent := ctx
	ctx = WithOwnedSourceCheck(ctx, func() error {
		if err := checkOwnedSource(parent); err != nil {
			return err
		}
		current, _, err := s.nav.OwnedImportBinding(parent, id)
		if err != nil {
			return err
		}
		if binding == nil {
			nav, err := s.nav.ControlConversation(parent, id)
			if err != nil {
				return err
			}
			if nav.SessionID != expectedSession {
				return ownedError("STALE_REVISION", "Navigation session changed")
			}
		}
		if !reflect.DeepEqual(binding, current) {
			return ownedError("STALE_REVISION", "Conversation binding changed")
		}
		return nil
	})
	if err = checkOwnedSource(ctx); err != nil {
		return r.ack, err
	}
	if action == "restore" || action == "delete" {
		var state methods.ConversationOpenResult
		if err := s.nav.ReadControlState(ctx, "ownedOpen/"+id, &state); err != nil {
			return r.ack, err
		}
		if state.ReadOnly {
			return r.ack, ownedError("READ_ONLY", "Provider session is read-only")
		}
	}
	args, err := json.Marshal(conversationActionArgs{ConversationID: id, Name: title, Confirm: action == "delete"})
	if err != nil {
		return r.ack, err
	}
	err = s.nav.WriteOwnedBinding(ctx, id, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
		// Metadata actions can be the first owned operation on a legacy row.
		if _, err := db.ExecContext(ctx, `INSERT INTO owned_conversations(conversation_id) SELECT id FROM conversations WHERE id=? ON CONFLICT DO NOTHING`, id); err != nil {
			return err
		}
		return r.savePending(tx)
	})
	if err != nil {
		return r.ack, err
	}
	r.release() // The shared management path takes the hierarchy locks in sorted order.
	command := "chat." + action
	registered := registeredActions[command]
	run := registered.Run
	attempted := false
	registered.Run = func(ctx context.Context, s *Service, raw json.RawMessage, caller string, g *glsp.Context) (any, error) {
		// All binding, permission, delete capability and cancellation checks have
		// succeeded. Hold these same reservations until the outcome is durable.
		if action == "delete" {
			err := s.nav.WriteOwnedBinding(ctx, id, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
				var head int64
				if err := db.QueryRowContext(ctx, "SELECT coalesce(max(seq),0) FROM conversation_events WHERE conversation_id=?", id).Scan(&head); err != nil {
					return err
				}
				tomb = &OwnedDeleteReceipt{AgentServer: view.AgentServer, Workspace: view.WorkspacePath, CommandID: c.CommandID, Digest: r.digest, Ack: methods.ConversationAck{CommandID: c.CommandID, Seq: head}, Outcome: "pending"}
				return tx.SetControlRecord(key, tomb)
			})
			if err != nil {
				return nil, err
			}
		}
		attempted = true
		if p, ok := params.(methods.ConversationManage); ok && p.RestoreWorkspace != nil {
			ctx = context.WithValue(ctx, ownedRestoreWorkspaceKey{}, *p.RestoreWorkspace)
		}
		result, callErr := run(ctx, s, raw, caller, g)
		finish := context.WithoutCancel(ctx)
		if action == "delete" {
			if callErr != nil {
				r.rejection = ownedError("DELIVERY_UNKNOWN", "Delete could not be confirmed")
				err := s.nav.WriteOwnedBinding(finish, id, func(tx *acpnav.OwnedTx, db *sql.Tx) error {
					res, err := db.ExecContext(finish, `DELETE FROM metadata WHERE key=? AND EXISTS(SELECT 1 FROM conversations WHERE id=?)`, "control/"+key, id)
					if err != nil {
						return err
					}
					n, err := res.RowsAffected()
					if err != nil || n == 0 {
						return err
					}
					return r.save(tx, 0)
				})
				if err != nil {
					return nil, err
				}
				return nil, r.rejection
			}
			tomb.Outcome = "succeeded"
			if err := s.nav.WriteControlState(finish, key, tomb); err != nil {
				return nil, err
			}
			r.ack = tomb.Ack
			return result, nil
		}
		if archive, ok := result.(ManagedConversation); ok && action == "archive" && callErr == nil {
			r.ack.ArchivedIDs = append(append([]string{}, archive.Archived...), archive.Descendants...)
		}
		outcome := "succeeded"
		if callErr != nil {
			outcome = "deliveryUnknown"
			r.rejection = ownedError("DELIVERY_UNKNOWN", "Management operation could not be confirmed")
		}
		return result, d.settleManagement(finish, &r, action, title, outcome)
	}
	_, err = d.cliManage(ctx, command, args, id, registered)
	if err != nil && !attempted {
		// The registered action never ran. Preserve a deterministic refusal
		// without blocking a later, independently authorized command.
		if !errors.As(err, &r.rejection) {
			r.rejection = ownedError("UNSUPPORTED", "Management operation was refused")
		}
		return r.ack, d.settleManagement(context.WithoutCancel(ctx), &r, action, title, "failed")
	}
	return r.ack, err
}

func (d *OwnedSessions) settleManagement(ctx context.Context, r *ownedReceipt, action, title, outcome string) error {
	err := d.s.nav.WriteOwnedBinding(ctx, r.command.ConversationID, func(tx *acpnav.OwnedTx, _ *sql.Tx) error {
		if action == "rename" && outcome == "succeeded" {
			if _, err := tx.Append(methods.ConversationKindSummaryChanged, methods.ConversationSummaryChanged{ChangedFields: []string{"title"}, Title: &title}); err != nil {
				return err
			}
		}
		seq, err := tx.Append(methods.ConversationKindOperationSettled, methods.ConversationOperationSettled{CommandID: r.command.CommandID, Operation: action, Outcome: outcome})
		if err != nil {
			return err
		}
		return r.save(tx, seq)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return ownedError("DELIVERY_UNKNOWN", "Conversation was deleted")
	}
	_, err = r.result(err)
	return err
}

type ownedRestoreWorkspaceKey struct{}
