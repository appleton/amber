package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// Seal is called after admissions and agents have drained at rollback.
func (d *OwnedSessions) Seal(ctx context.Context, id string) error {
	release, err := d.s.lockConversation(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	v, err := d.s.view(ctx, id, d.s.owned.g)
	if err != nil {
		return err
	}
	if _, busy := d.s.owned.live.Load(id); busy || ownedBusy(v) {
		return ownedError("BUSY", "Conversation still active")
	}
	b, rev, err := d.s.nav.OwnedImportBinding(ctx, id)
	if err != nil {
		return err
	}
	if b == nil {
		return acpnav.ErrOwnedNotFound
	}
	head, _, err := d.s.nav.OwnedInspectPage(ctx, id, 0, 1)
	if err != nil {
		return err
	}
	legs, err := d.s.nav.GetConversationHistory(ctx, &methods.ACPNavGetConversationHistoryParams{ConversationID: id}, nil)
	if err != nil {
		return err
	}
	digest, err := digestLegs(legs)
	if err != nil {
		return err
	}
	return d.s.nav.WriteControlState(ctx, "ownedSeal/"+id, ownedSeal{Binding: *b, Revision: rev, Head: head, Legs: digest})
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
	old := sha256.New()
	fresh := sha256.New()
	var need, seen int64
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
				old.Reset()
				need = 0
			case "acp", "userMessage":
				for _, part := range sealParts(e, s.Binding.SessionID) {
					old.Write(part)
					need++
				}
			}
		}
	}
	if replay != nil {
		after = replay.FirstSeq - 1
		for after < replay.LastSeq && seen < need {
			_, page, err := tx.HeadPage(after, 128)
			if err != nil {
				return err
			}
			for _, e := range page {
				after = e.Seq
				if after > replay.LastSeq || seen >= need {
					break
				}
				for _, part := range sealParts(e, s.Binding.SessionID) {
					fresh.Write(part)
					seen++
				}
			}
		}
	}
	if seen != need || !bytes.Equal(old.Sum(nil), fresh.Sum(nil)) {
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

// Hash framed canonical JSON values to preserve message and block boundaries.
func sealParts(e methods.ConversationEvent, session string) [][]byte {
	var values []json.RawMessage
	if e.Kind == "userMessage" {
		var msg struct {
			Text    string
			Content []json.RawMessage
		}
		if json.Unmarshal(e.Data, &msg) == nil {
			values = msg.Content
			if len(values) == 0 {
				v, _ := json.Marshal(map[string]string{"type": "text", "text": msg.Text})
				values = []json.RawMessage{v}
			}
		}
		// Expected legacy replay of a synthetic owned user message. Preserve
		// all fields of historical ACP rows, including metadata on user chunks.
		for i, block := range values {
			values[i], _ = json.Marshal(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": session, "update": map[string]any{"sessionUpdate": "user_message_chunk", "content": block}}})
		}
	}
	if len(values) == 0 {
		values = []json.RawMessage{e.Data}
	}
	var parts [][]byte
	for _, v := range values {
		var canonical any
		dec := json.NewDecoder(bytes.NewReader(v))
		dec.UseNumber()
		if dec.Decode(&canonical) != nil {
			canonical = string(v)
		}
		raw, _ := json.Marshal(canonical)
		sum := sha256.Sum256(raw)
		parts = append(parts, sum[:])
	}
	return parts
}
