package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"slices"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Seal records all bound conversations, including archives, when called
// without IDs during elected writer shutdown. Single-conversation callers
// reserve the same conversation lock as Open.
func (d *OwnedSessions) Seal(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		err := d.s.nav.ReadOwnedBinding(ctx, "", func(_ *acpnav.OwnedTx, db *sql.Tx) error {
			var unsettled bool
			if err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM owned_turns)
                OR EXISTS(SELECT 1 FROM owned_queue) OR EXISTS(SELECT 1 FROM owned_approvals)
                OR EXISTS(SELECT 1 FROM conversation_receipts WHERE state='pending')
                OR EXISTS(SELECT 1 FROM owned_imports)
                OR EXISTS(SELECT 1 FROM metadata WHERE key GLOB 'control/ownedHandoff/*' AND value <> 'null')`).Scan(&unsettled); err != nil {
				return err
			}
			if unsettled {
				return ownedError("BUSY", "Rollback requires settled conversations")
			}
			rows, err := db.QueryContext(ctx, `SELECT DISTINCT conversation_id FROM owned_legs ORDER BY conversation_id`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					return err
				}
				ids = append(ids, id)
			}
			return rows.Err()
		})
		if err != nil {
			return err
		}
	} else {
		ids = slices.Clone(ids)
		slices.Sort(ids)
		ids = slices.Compact(ids)
	}
	seals := make(map[string]ownedSeal, len(ids))
	for _, id := range ids {
		release, err := d.s.lockConversation(ctx, id)
		if err != nil {
			return err
		}
		defer release()
		seal, err := d.prepareSeal(ctx, id)
		if err != nil {
			return fmt.Errorf("seal conversation %s: %w", id, err)
		}
		seals[id] = seal
	}
	return d.s.nav.WriteOwnedBinding(ctx, "", func(tx *acpnav.OwnedTx, _ *sql.Tx) error {
		for id, seal := range seals {
			if err := tx.SetControlRecord("ownedSeal/"+id, seal); err != nil {
				return err
			}
		}
		return nil
	})
}

func (d *OwnedSessions) prepareSeal(ctx context.Context, id string) (ownedSeal, error) {
	v, err := d.s.view(ctx, id, d.s.owned.g)
	if err != nil {
		return ownedSeal{}, err
	}
	if _, busy := d.s.owned.live.Load(id); busy || ownedBusy(v) {
		return ownedSeal{}, ownedError("BUSY", "Conversation still active")
	}
	b, rev, err := d.s.nav.OwnedImportBinding(ctx, id)
	if err != nil {
		return ownedSeal{}, err
	}
	if b == nil {
		return ownedSeal{}, acpnav.ErrOwnedNotFound
	}
	head, _, err := d.s.nav.OwnedInspectPage(ctx, id, 0, 1)
	if err != nil {
		return ownedSeal{}, err
	}
	legs, err := d.s.nav.GetConversationHistory(ctx, &methods.ACPNavGetConversationHistoryParams{ConversationID: id}, nil)
	if err != nil {
		return ownedSeal{}, err
	}
	digest, err := digestLegs(legs)
	if err != nil {
		return ownedSeal{}, err
	}
	return ownedSeal{Binding: *b, Revision: rev, Head: head, Legs: digest}, nil
}

type ownedSeal struct {
	Binding        methods.ConversationBindingIdentity
	Revision, Head int64
	Legs           string
}

func digestLegs(h methods.ACPNavConversationHistory) (string, error) {
	raw, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw)), nil
}
func (s ownedSeal) matchesLegs(h methods.ACPNavConversationHistory) bool {
	digest, err := digestLegs(h)
	return err == nil && s.Legs == digest
}

// Compare the sealed active transcript with the prefix of the new replay.
// Provider rewrites that cannot be correlated fail closed. The old sequence
// space, receipts and committed frozen legs remain available after the swap.
func (s ownedSeal) publish(tx *acpnav.OwnedTx, id string, replay *methods.ConversationSeqRange, out methods.ConversationOpenResult) error {
	head, _, err := tx.HeadPage(0, 1)
	if err != nil {
		return err
	}
	if replay != nil {
		head = replay.FirstSeq - 1
	}
	if head != s.Head+1 {
		return acpnav.ErrOwnedImportStale
	}
	frozen := []json.RawMessage{}
	old := sealTranscript{digest: sha256.New()}
	fresh := sealTranscript{digest: sha256.New()}
	var after int64
	for after < s.Head {
		_, page, err := tx.HeadPage(after, 128)
		if err != nil {
			return err
		}
		for _, e := range page {
			after = e.Seq
			if after > s.Head {
				break
			}
			switch e.Kind {
			case "legacyLeg":
				frozen = append(frozen, e.Data)
			case "sessionBound":
				old = sealTranscript{digest: sha256.New()}
			case "acp", "userMessage":
				if err := old.append(e, s.Binding.SessionID); err != nil {
					return err
				}
			}
		}
	}
	if replay != nil && old.parts > 0 {
		after = replay.FirstSeq - 1
	replayPages:
		for after < replay.LastSeq {
			_, page, err := tx.HeadPage(after, 128)
			if err != nil {
				return err
			}
			for _, e := range page {
				after = e.Seq
				if after > replay.LastSeq {
					break
				}
				// The next user turn belongs to the off interval once the
				// entire sealed message sequence has been accounted for.
				if fresh.parts == old.parts && startsUserTurn(e, fresh) {
					break replayPages
				}
				if err := fresh.append(e, s.Binding.SessionID); err != nil {
					return err
				}
			}
		}
	}
	old.finishText()
	fresh.finishText()
	if fresh.parts != old.parts || !bytes.Equal(old.digest.Sum(nil), fresh.digest.Sum(nil)) {
		return errors.New("agent replay diverges from sealed transcript")
	}
	_, err = tx.Append("historyRebased", struct {
		methods.ConversationHistoryRebased
		Legs []json.RawMessage `json:"legacyLegs"`
	}{methods.ConversationHistoryRebased{PreviousRevision: s.Revision, Revision: out.Revision, ActiveLegID: s.Binding.LegID, StagedReplayRange: replay}, frozen})
	if err != nil {
		return err
	}
	return tx.SetControlRecord("ownedSeal/"+id, nil)
}

// The digest contains ordered message blocks with their role and message
// boundaries. A provider can assign new IDs and annotate chunks on load.
// Other notifications have provider-specific semantics and compare in full.
type sealTranscript struct {
	digest           hash.Hash
	parts            int64
	lastKind, lastID string
	display          sealMessageDisplay
	text             hash.Hash
}

// These metadata fields affect the rendered message. Other provider
// annotations and transport IDs stay on the stored event only.
type sealMessageDisplay struct {
	ParentToolUseID string
	Steer           bool
}

type sealFrame struct {
	Method string
	Params struct {
		SessionID string
		Update    sealUpdate
	}
}

type sealUpdate struct {
	Kind      string `json:"sessionUpdate"`
	Content   json.RawMessage
	MessageID *string
	Meta      struct {
		StepID     string `json:"camber/step_id"`
		Steer      bool   `json:"camber/steer"`
		ClaudeCode struct{ ParentToolUseID string }
	} `json:"_meta"`
}

func (u sealUpdate) id() string {
	if u.MessageID != nil {
		return *u.MessageID
	}
	return u.Meta.StepID
}

func startsUserTurn(e methods.ConversationEvent, prefix sealTranscript) bool {
	var frame sealFrame
	if json.Unmarshal(e.Data, &frame) != nil {
		return false
	}
	u := frame.Params.Update
	return frame.Method == "session/update" && u.Kind == "user_message_chunk" &&
		(prefix.lastKind != u.Kind || prefix.lastID != u.id())
}

func (t *sealTranscript) append(e methods.ConversationEvent, session string) error {
	if e.Kind == "userMessage" {
		var msg struct {
			Text, Dispatch, MessageID string
			Content                   []json.RawMessage
		}
		if err := json.Unmarshal(e.Data, &msg); err != nil {
			return err
		}
		if len(msg.Content) == 0 {
			block, err := json.Marshal(map[string]string{"type": "text", "text": msg.Text})
			if err != nil {
				return err
			}
			msg.Content = []json.RawMessage{block}
		}
		t.display = sealMessageDisplay{Steer: msg.Dispatch == "steer"}
		for i, block := range msg.Content {
			if err := t.write("user_message_chunk", session, i == 0, block); err != nil {
				return err
			}
		}
		t.lastKind, t.lastID = "user_message_chunk", msg.MessageID
		return nil
	}
	var frame sealFrame
	if err := json.Unmarshal(e.Data, &frame); err != nil {
		return err
	}
	u := frame.Params.Update
	if frame.Method == "session/update" {
		switch u.Kind {
		case "user_message_chunk", "agent_message_chunk", "agent_thought_chunk":
			display := sealMessageDisplay{ParentToolUseID: u.Meta.ClaudeCode.ParentToolUseID, Steer: u.Kind == "user_message_chunk" && u.Meta.Steer}
			start := t.lastKind != u.Kind || t.lastID != u.id() || t.display != display
			t.lastKind, t.lastID, t.display = u.Kind, u.id(), display
			return t.write(u.Kind, frame.Params.SessionID, start, u.Content)
		}
	}
	t.lastKind, t.lastID, t.display = "", "", sealMessageDisplay{}
	return t.write("acp", "", false, e.Data)
}

func (t *sealTranscript) write(kind, session string, start bool, data json.RawMessage) error {
	var value any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return err
	}
	// Consecutive plain text chunks within one message render as a single
	// text block. Hash their concatenation without buffering a long reply.
	block, _ := value.(map[string]any)
	text, plain := block["text"].(string)
	if kind != "acp" && plain && len(block) == 2 && block["type"] == "text" {
		if start || t.text == nil {
			t.finishText()
			if err := json.NewEncoder(t.digest).Encode([]any{kind, session, start, t.display, "text"}); err != nil {
				return err
			}
			t.parts++
			t.text = sha256.New()
		}
		_, err := t.text.Write([]byte(text))
		return err
	}
	t.finishText()
	t.parts++
	return json.NewEncoder(t.digest).Encode([]any{kind, session, start, t.display, value})
}

func (t *sealTranscript) finishText() {
	if t.text != nil {
		t.digest.Write(t.text.Sum(nil))
		t.text = nil
	}
}
