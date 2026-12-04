package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/appleton/camber/pkg/camber-helper/internal/gopls/gotoolsinternal/jsonrpc2"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/approvals"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

// EnableOwnedInteractions is called once by the elected writer after
// SetupOwnedHost and before agents may start. Standalone keeps the v1 profile.
func (s *Service) EnableOwnedInteractions(canonicalDB string) error {
	store := s.owned.approvals
	if store == nil || !filepath.IsAbs(canonicalDB) {
		return errors.New("owned interaction store unavailable")
	}
	key, err := interactionReceiptKey(canonicalDB + ".owned-answer-key")
	if err != nil {
		return err
	}
	store.EnableInteractions(key, func(req approvals.OwnedRequest) error {
		return s.owned.checkWrite(s.nav.OwnedWrite(s.owned.ctx, req.ConversationID, func(tx *acpnav.OwnedTx) error {
			_, err := s.resolveInteraction(tx, req.Seq, "answered")
			return err
		}))
	})
	return nil
}

func (s *Service) OwnedRespond(ctx context.Context, p *methods.ConversationRespond) (methods.ConversationAck, error) {
	if p == nil || p.RequestSeq < 1 || p.RequestSeq > methods.ConversationMaxSeq {
		return methods.ConversationAck{}, invalidOwned("Invalid approval request sequence")
	}
	store := s.owned.approvals
	var digestInput any = p
	if store.InteractionsEnabled() && p.Answer.Kind == methods.ACPApprovalKindElicitation {
		digest, err := store.AnswerDigest(p)
		if err != nil {
			return methods.ConversationAck{}, invalidOwned("Invalid elicitation answer")
		}
		digestInput = digest
	}
	r, err := s.beginOwned(ctx, p.ConversationCommand, "respond", digestInput)
	if r.release == nil {
		return r.ack, err
	}
	defer r.release()
	request := approvals.OwnedRequest{ConversationID: p.ConversationID, Seq: p.RequestSeq}
	switch {
	case p.Answer.Kind == methods.ACPApprovalKindElicitation && !store.InteractionsEnabled():
		r.rejection = ownedError("UNSUPPORTED", "Owned sessions do not support elicitations")
	case (p.Answer.Kind != methods.ACPApprovalKindPermission && p.Answer.Kind != methods.ACPApprovalKindElicitation) || p.Answer.AgentServer == "" || p.Answer.ID == "" || p.Answer.SessionID == "":
		r.rejection = &jsonrpc2.WireError{Code: -32602, Message: "Invalid permission answer key"}
	case store == nil:
		r.rejection = ownedError("UNSUPPORTED", "Permission store is unavailable")
	default:
		out, err := store.RespondOwned(p.Answer, request, func() error {
			return s.nav.OwnedWrite(s.owned.ctx, p.ConversationID, func(tx *acpnav.OwnedTx) error {
				seq, err := s.resolveInteraction(tx, p.RequestSeq, "answered")
				if err != nil {
					return err
				}
				return r.save(tx, seq)
			})
		})
		if err != nil || out.Outcome == methods.ACPApprovalOutcomeAccepted {
			return r.result(err)
		}
		if p.Answer.Kind == methods.ACPApprovalKindElicitation && out.Outcome == methods.ACPApprovalOutcomeAlreadyResolved {
			r.rejection = ownedError("ALREADY_RESOLVED", "No matching pending elicitation request")
		} else if out.Outcome == methods.ACPApprovalOutcomeInvalid {
			r.rejection = &jsonrpc2.WireError{Code: -32602, Message: "Invalid permission option"}
			if p.Answer.Kind == methods.ACPApprovalKindElicitation {
				r.rejection.Message = "Invalid elicitation answer"
			}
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
	if id == "" && s.owned.approvals.InteractionsEnabled() {
		return approvals.OwnedRequest{}, ownedError("STALE_TURN", "Unknown interaction owner")
	}
	if id == "" {
		return approvals.OwnedRequest{}, nil
	}
	if card.Kind == methods.ACPApprovalKindElicitation && s.owned.approvals.InteractionsEnabled() {
		if card.Elicitation == nil || (card.Elicitation.Mode != methods.ElicitationModeURL && card.Elicitation.Mode != methods.ElicitationModeForm) {
			return approvals.OwnedRequest{}, invalidOwned("Invalid elicitation mode")
		}
		if err := redactElicitation(&card); err != nil {
			return approvals.OwnedRequest{}, invalidOwned("Invalid elicitation schema")
		}
	} else if card.Kind != methods.ACPApprovalKindPermission {
		return approvals.OwnedRequest{}, ownedError("UNSUPPORTED", "Owned sessions do not support elicitations")
	}
	if d.approvals.InteractionsEnabled() && s.callers != nil {
		raw, err := json.Marshal(card)
		if err != nil {
			return approvals.OwnedRequest{}, invalidOwned("Invalid interaction card")
		}
		if clean := s.callers.RedactCallerTokens(raw); !bytes.Equal(clean, raw) {
			var display methods.ACPApproval
			if json.Unmarshal(clean, &display) != nil || display.AgentServer != card.AgentServer || display.SessionID != card.SessionID || display.ID != card.ID {
				return approvals.OwnedRequest{}, invalidOwned("Invalid interaction identity")
			}
			card = display
		}
	}
	turn, ok := d.live.Load(id)
	if !ok || !turn.(*ownedTurn).permissionsOpen.Load() {
		return approvals.OwnedRequest{}, ownedError("STALE_TURN", "Turn is no longer accepting permission requests")
	}
	request := approvals.OwnedRequest{ConversationID: id}
	err := s.nav.OwnedWrite(d.ctx, id, func(tx *acpnav.OwnedTx) error {
		if previous.Seq != 0 {
			if _, err := s.resolveInteraction(tx, previous.Seq, "replaced"); err != nil {
				return err
			}
		}
		var err error
		var data any = methods.ConversationApprovalRequested{Approval: card}
		if d.approvals.InteractionsEnabled() {
			head, _, err := tx.HeadPage(0, 1)
			if err != nil {
				return err
			}
			data = methods.ConversationApprovalRequestedV2{Approval: card, Generation: strconv.FormatInt(head+1, 10)}
		}
		request.Seq, err = tx.Append("approvalRequested", data)
		return err
	})
	if err != nil {
		return approvals.OwnedRequest{}, ownedStorageError(err)
	}
	return request, nil
}

func (s *Service) resolveInteraction(tx *acpnav.OwnedTx, seq int64, reason string) (int64, error) {
	resolved := methods.ConversationApprovalResolved{RequestSeq: seq, Reason: reason}
	if s.owned.approvals.InteractionsEnabled() {
		return tx.Append("approvalResolved", methods.ConversationApprovalResolvedV2{ConversationApprovalResolved: resolved, Generation: strconv.FormatInt(seq, 10)})
	}
	return tx.Append("approvalResolved", resolved)
}

func (s *Service) abandonOwnedApproval(request approvals.OwnedRequest) error {
	err := s.nav.OwnedWrite(s.owned.ctx, request.ConversationID, func(tx *acpnav.OwnedTx) error {
		_, err := s.resolveInteraction(tx, request.Seq, "abandoned")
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

// Keep the HMAC key outside SQLite so a transcript/DB export cannot verify
// guesses for short answers. The elected writer owns this private directory.
func interactionReceiptKey(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() != sha256.Size {
			return nil, errors.New("invalid owned interaction receipt key file")
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		key := make([]byte, sha256.Size)
		_, err = io.ReadFull(f, key)
		return key, err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	key := make([]byte, sha256.Size)
	rand.Read(key)
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".owned-answer-key-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(key)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, err
	}
	// Publish a complete immutable key, never overwrite another writer's key.
	if err = os.Link(f.Name(), path); err != nil {
		return nil, err
	}
	d, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return key, d.Sync()
}

// URLs can carry single-use credentials. Secret defaults belong only to the live request.
func redactElicitation(card *methods.ACPApproval) error {
	display := *card.Elicitation
	display.URL = ""
	if len(display.RequestedSchema) > 0 {
		clean, err := safeSchema(display.RequestedSchema)
		if err != nil {
			return err
		}
		display.RequestedSchema = clean
	}
	card.Elicitation = &display
	return nil
}

// Walk the ordered JSON representation. Sorting properties would reorder form
// controls on reload. A secret child can also occur in its parent's default.
func safeSchema(raw json.RawMessage) (json.RawMessage, error) {
	var unresolved bool
	display, _, err := schemaDisplay(raw, false, false, &unresolved)
	if err == nil && unresolved {
		// Unsupported constraints can mark a sibling field secret through a
		// reference or pattern. Omit value annotations throughout this form.
		display, _, err = schemaDisplay(raw, false, true, &unresolved)
	}
	return display, err
}

func schemaDisplay(raw json.RawMessage, properties, inheritedMask bool, unresolved *bool) (json.RawMessage, bool, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, false, errors.New("empty schema")
	}
	if raw[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(raw, &items); err != nil {
			return nil, false, err
		}
		secret := false
		for i, item := range items {
			child, found, err := schemaDisplay(item, false, inheritedMask, unresolved)
			if err != nil {
				return nil, false, err
			}
			items[i] = child
			secret = secret || found
		}
		if !secret {
			return raw, false, nil
		}
		out, err := json.Marshal(items)
		return out, true, err
	}
	if raw[0] != '{' {
		return raw, false, nil
	}
	var flags struct {
		Meta       struct{ Codex struct{ IsSecret bool } } `json:"_meta"`
		Format     string
		Ref        json.RawMessage `json:"$ref"`
		DynamicRef json.RawMessage `json:"$dynamicRef"`
		WriteOnly  bool
		Secret     bool
	}
	if !properties {
		if err := json.Unmarshal(raw, &flags); err != nil {
			return nil, false, err
		}
	}
	masked := len(flags.Ref) > 0 || len(flags.DynamicRef) > 0 || inheritedMask || flags.Meta.Codex.IsSecret || flags.Format == "password" || flags.WriteOnly || flags.Secret
	secret := masked
	type member struct {
		name  string
		value json.RawMessage
	}
	var members []member
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil, false, err
	}
	for dec.More() {
		name, err := dec.Token()
		if err != nil {
			return nil, false, err
		}
		m := member{name: name.(string)}
		if err = dec.Decode(&m.value); err != nil {
			return nil, false, err
		}
		if properties || m.name == "properties" || m.name == "items" || m.name == "anyOf" || m.name == "oneOf" || m.name == "allOf" {
			child, found, err := schemaDisplay(m.value, !properties && m.name == "properties", masked, unresolved)
			if err != nil {
				return nil, false, err
			}
			m.value = child
			if !properties && found && (m.name == "anyOf" || m.name == "oneOf" || m.name == "allOf") {
				*unresolved = true
			}
			secret = secret || found
		}
		if !properties {
			switch m.name {
			case "$schema", "properties", "items", "anyOf", "oneOf", "allOf", "type", "title", "description", "default", "enum", "enumNames", "const", "required", "format", "writeOnly", "secret", "_meta", "minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems", "pattern", "examples", "example":
			default:
				*unresolved = true
				secret = true
				continue
			}
		}
		members = append(members, m)
	}
	if !secret {
		return raw, false, nil
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for _, m := range members {
		if !properties && (m.name == "default" || m.name == "examples" || m.name == "example") {
			continue
		}
		if masked && !properties {
			switch m.name {
			case "value", "const", "enum", "enumNames", "oneOf", "anyOf":
				continue
			}
		}
		if out.Len() > 1 {
			out.WriteByte(',')
		}
		key, _ := json.Marshal(m.name)
		out.Write(key)
		out.WriteByte(':')
		out.Write(m.value)
	}
	out.WriteByte('}')
	return out.Bytes(), true, nil
}

// LiveElicitationURL fills the interactive display from the waiter that still
// owns this exact sequence. Durable cards and CLI projections omit the URL.
func (s *Service) LiveElicitationURL(ctx context.Context, id string, seq int64) (string, error) {
	if err := checkOwnedSource(ctx); err != nil {
		return "", err
	}
	for _, live := range s.owned.approvals.PendingOwned(id) {
		e := live.Approval.Elicitation
		if live.RequestSeq == seq && e != nil && e.Mode == methods.ElicitationModeURL {
			if s.callers != nil {
				return string(s.callers.RedactCallerTokens([]byte(e.URL))), nil
			}
			return e.URL, nil
		}
	}
	return "", nil
}
