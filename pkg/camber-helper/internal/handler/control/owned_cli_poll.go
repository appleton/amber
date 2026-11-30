package control

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/appleton/camber/pkg/camber-helper/internal/handler/acpnav"
	"github.com/appleton/camber/pkg/camber-helper/internal/handler/remoteaccess"
	"github.com/appleton/camber/pkg/camber-helper/methods"
)

type cliTurnBounds struct {
	id, store, turn string
	start, end      int64
	member          bool
}

type cliCursor struct {
	Store        string
	Conversation string
	Turn         string
	Seq          int64
	Block        int // next content block within the row immediately after Seq
}

func (b cliTurnBounds) cursor(after int64, block int) string {
	raw, _ := json.Marshal(cliCursor{b.store, b.id, b.turn, after, block})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func (d *OwnedSessions) cliBounds(ctx context.Context, id, turn string) (cliTurnBounds, error) {
	b := cliTurnBounds{id: id, turn: turn}
	err := d.s.nav.ReadOwnedBinding(ctx, id, func(_ *acpnav.OwnedTx, tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT store_id, EXISTS(SELECT 1 FROM owned_conversations WHERE conversation_id=?),
			coalesce(min(CASE kind WHEN 'turnStarted' THEN seq END),0),
			coalesce(max(CASE kind WHEN 'turnEnded' THEN seq END),0)
			FROM owned_schema LEFT JOIN conversation_events ON conversation_id=? AND kind IN ('turnStarted','turnEnded')
				AND json_extract(data_json,'$.turnId')=? WHERE singleton=1 GROUP BY store_id`, id, id, turn).Scan(&b.store, &b.member, &b.start, &b.end)
	})
	return b, err
}

func (d *OwnedSessions) cliPollPage(ctx context.Context, v View, a Args, command string) (View, remoteaccess.ControlPoll, bool, bool, error) {
	page := remoteaccess.ControlPoll{Events: []remoteaccess.ControlEvent{}}
	turn := a.TurnID
	if turn == "" {
		turn = v.TurnID
	}
	b, err := d.cliBounds(ctx, v.ID, turn)
	if err != nil || !b.member || (turn != "" && b.start == 0) {
		return v, page, false, false, err
	}
	if turn != "" && (v.TurnID != turn || b.end > 0) {
		var saved Record
		if err := d.s.nav.ReadControlState(ctx, "turn/"+turn, &saved); err != nil {
			return v, page, false, true, err
		}
		if saved.TurnID != turn {
			return v, page, false, true, errors.New("turnId does not belong to this conversation or is no longer retained")
		}
		v.Record = saved
	}
	after := b.start
	if command == "chat.snapshot" {
		after = 0
	}
	block := 0
	if a.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(a.Cursor)
		if err != nil {
			return v, page, false, true, fmt.Errorf("invalid cursor: %w", err)
		}
		var c cliCursor
		if err = json.Unmarshal(raw, &c); err != nil {
			return v, page, false, true, fmt.Errorf("invalid cursor: %w", err)
		}
		switch {
		case c.Store == "" || c.Store != b.store:
			page.ResetRequired = true
		case c.Conversation != v.ID || c.Turn != turn:
			return v, page, false, true, errors.New("cursor belongs to a different conversation or turn")
		case c.Seq < 0 || c.Block < 0 || b.end > 0 && c.Seq > b.end || command != "chat.snapshot" && c.Seq < b.start:
			return v, page, false, true, errors.New("cursor is outside the selected turn")
		default:
			after, block = c.Seq, c.Block
		}
	}
	v.Cursor = b.cursor(b.start, 0)
	v.EndCursor = ""
	if b.end > 0 {
		v.EndCursor = b.cursor(b.end, 0)
	}
	running := turn != "" && b.end == 0
	if !page.ResetRequired {
		head, rows, err := d.s.nav.OwnedV2Page(ctx, v.ID, after, methods.ConversationPageSize)
		switch {
		case errors.Is(err, acpnav.ErrOwnedCursorAhead):
			page.ResetRequired = true
			after = head
			block = 0
		case err != nil:
			return v, page, false, true, err
		default:
			upper := head
			if b.end > 0 && b.end < upper {
				upper = b.end
			}
			leg, err := d.cliLegAt(ctx, v, after)
			if err != nil {
				return v, page, false, true, err
			}
			size := 0
		readRows:
			for _, row := range rows {
				if row.Seq > upper {
					break
				}
				// Settlement may have committed between the bounds and page reads.
				if row.Kind == "turnEnded" && running {
					var ended methods.ConversationTurnEnded
					if err := json.Unmarshal(row.Data, &ended); err != nil {
						return v, page, false, true, err
					}
					if ended.TurnID == turn {
						// Refresh the terminal record, result and immutable end together.
						return d.cliPollPage(ctx, v, a, command)
					}
				}
				var external methods.ConversationExternalPayload
				if json.Unmarshal(row.Data, &external) == nil && external.PayloadRef.Digest != "" {
					if err := d.s.nav.ReadOwnedBinding(ctx, v.ID, func(tx *acpnav.OwnedTx, _ *sql.Tx) error { return tx.HydrateOwnedEvent(&row) }); err != nil {
						return v, page, false, true, err
					}
				}
				if row.Kind == "sessionBound" {
					var binding methods.ConversationBinding
					if err := json.Unmarshal(row.Data, &binding); err != nil {
						return v, page, false, true, err
					}
					leg.AgentServer, leg.SessionID = binding.AgentServer, binding.SessionID
				}
				events, err := cliRowEvents(leg, b.store, row)
				if err != nil {
					return v, page, false, true, err
				}
				if block > len(events) {
					return v, page, false, true, errors.New("invalid block cursor")
				}
				for i, event := range events[block:] {
					event, length, reduced, agentText, err := d.cliBoundEvent(event)
					if err != nil {
						return v, page, false, true, err
					}
					if size > 0 && size+length > 256*1024 {
						block += i
						break readRows
					}
					if reduced {
						page.ReducedEvents++
						page.AgentTextReduced = page.AgentTextReduced || agentText
					}
					size += length
					page.Events = append(page.Events, event)
				}
				after = row.Seq
				block = 0
			}
			page.HasMore = after < upper
		}
	}
	page.Cursor = b.cursor(after, block)
	page.NextCursor = page.Cursor
	return v, page, running, true, nil
}

func cliRowEvents(v View, store string, row methods.ConversationEvent) ([]remoteaccess.ControlEvent, error) {
	wrap := func(message any) remoteaccess.ControlEvent {
		return remoteaccess.ControlEvent{Seq: row.Seq, Method: methods.JSONRPCNotifyMethod, Params: map[string]any{"agentServer": v.AgentServer, "message": message, methods.BridgeSessionSeqKey: row.Seq, methods.BridgeSessionEpochKey: store}}
	}
	switch row.Kind {
	case "acp":
		return []remoteaccess.ControlEvent{wrap(row.Data)}, nil
	case "userMessage":
		var user methods.ConversationUserMessageV2
		if err := json.Unmarshal(row.Data, &user); err != nil {
			return nil, err
		}
		if len(user.Content) == 0 {
			raw, _ := json.Marshal(content(user.Text)[0])
			user.Content = []methods.ConversationContentBlock{{RawMessage: raw}}
		}
		if user.MessageID == "" {
			user.MessageID = user.CommandID
		}
		events := make([]remoteaccess.ControlEvent, 0, len(user.Content))
		for _, part := range user.Content {
			update := map[string]any{"sessionUpdate": "user_message_chunk", "messageId": user.MessageID, "content": part}
			if user.Dispatch == "steer" {
				update["_meta"] = map[string]bool{methods.ACPUserMessageSteerMetaKey: true}
			}
			events = append(events, wrap(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": v.SessionID, "update": update}}))
		}
		return events, nil
	}
	return nil, nil
}

// Apply the same 192 KiB event and 256 KiB page budgets as SessionLog. The
// redactor runs before truncation so a partial secret cannot escape in a page.
func (d *OwnedSessions) cliBoundEvent(event remoteaccess.ControlEvent) (remoteaccess.ControlEvent, int, bool, bool, error) {
	raw, err := json.Marshal(event)
	if err != nil || len(raw) <= 192*1024 {
		return event, len(raw), false, false, err
	}
	original := len(raw)
	if redact := d.s.redactor(); redact != nil {
		raw = redact(raw)
	}
	var safe struct{ Params json.RawMessage }
	if err = json.Unmarshal(raw, &safe); err != nil {
		return event, 0, false, false, err
	}
	var envelope struct {
		Message struct {
			Params struct {
				Update struct{ SessionUpdate string }
			}
		}
	}
	if err = json.Unmarshal(safe.Params, &envelope); err != nil {
		return event, 0, false, false, err
	}
	event.Params = remoteaccess.ReduceControlValue(safe.Params, original, 96*1024)
	raw, err = json.Marshal(event)
	return event, len(raw), true, envelope.Message.Params.Update.SessionUpdate == "agent_message_chunk", err
}

// The active nav binding can belong to a newer handoff leg. Resolve the
// binding at the cursor, then consume any sessionBound rows on this page.
func (d *OwnedSessions) cliLegAt(ctx context.Context, v View, after int64) (View, error) {
	err := d.s.nav.ReadOwnedBinding(ctx, v.ID, func(_ *acpnav.OwnedTx, tx *sql.Tx) error {
		var raw []byte
		err := tx.QueryRowContext(ctx, `SELECT data_json FROM conversation_events WHERE conversation_id=? AND kind='sessionBound' AND seq<=? ORDER BY seq DESC LIMIT 1`, v.ID, after).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var binding methods.ConversationBinding
		if err = json.Unmarshal(raw, &binding); err != nil {
			return err
		}
		v.AgentServer, v.SessionID = binding.AgentServer, binding.SessionID
		return nil
	})
	return v, err
}
