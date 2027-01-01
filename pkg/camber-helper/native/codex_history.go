package native

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// ReadCodexSubagent replays a persisted child without resuming either thread.
// The parent comes from Amber's conversation binding, never the webview.
func ReadCodexSubagent(ctx context.Context, binary string, env []string, parent, child string) ([]map[string]any, error) {
	if parent == "" || child == "" || child == parent {
		return nil, errors.New("invalid Codex subagent")
	}
	reader := &codexSession{requests: make(map[string]context.CancelFunc)}
	if err := reader.start(binary, "", env); err != nil {
		return nil, err
	}
	defer reader.rpc.close()
	if err := reader.handshake(ctx); err != nil {
		return nil, err
	}
	var result struct {
		Thread struct{ ID, ParentThreadID string }
	}
	if err := reader.rpc.call(ctx, "thread/read", codexObject{"threadId": child, "includeTurns": false}, &result); err != nil {
		return nil, err
	}
	if result.Thread.ID != child || result.Thread.ParentThreadID != parent {
		return nil, errors.New("requested Codex thread does not belong to this conversation")
	}
	// Only replayed items can enter this detached transcript. Unsolicited
	// notifications on the reader's connection never reach the parent.
	history := &codexHistoryHost{updates: []codexObject{}}
	replay := &codexSession{id: child, host: history}
	if err := replay.replay(ctx, &reader.rpc); err != nil {
		return nil, err
	}
	return history.updates, nil
}

type codexHistoryHost struct {
	updates    []codexObject
	nextTurnID string
}

func (h *codexHistoryHost) Notify(method string, params any) error {
	frame, _ := params.(codexObject)
	update, _ := frame["update"].(codexObject)
	if method != "session/update" || update == nil {
		return errors.New("unexpected Codex history update")
	}
	if h.nextTurnID != "" {
		meta, _ := update["_meta"].(codexObject)
		if meta == nil {
			meta = codexObject{}
			update["_meta"] = meta
		}
		meta["camber/codexTurnId"] = h.nextTurnID
		h.nextTurnID = ""
	}
	h.updates = append(h.updates, update)
	return nil
}

func (*codexHistoryHost) Call(context.Context, string, any, any) error {
	return errors.New("read-only Codex history")
}

// An import needs historical updates. Normal restores use session/resume
// and Amber's existing event log, without reading the native transcript.
func (s *codexSession) replay(ctx context.Context, rpc *codexRPC) error {
	params := codexObject{"threadId": s.id, "sortDirection": "asc", "itemsView": "full", "limit": 20}
	for {
		var page struct {
			Data []struct {
				ID        string
				Items     []json.RawMessage
				ItemsView string
			}
			NextCursor string
		}
		if err := rpc.call(ctx, "thread/turns/list", params, &page); err != nil {
			return err
		}
		for _, turn := range page.Data {
			if turn.ItemsView != "" && turn.ItemsView != "full" {
				return errors.New("native Codex returned incomplete turn history")
			}
			t := &codexTurn{}
			// Multi-agent v2 omits the delegated message. Its parent reports
			// completion by turn ID, so mark the first update for the UI.
			if history, ok := s.host.(*codexHistoryHost); ok {
				history.nextTurnID = turn.ID
			}
			for _, raw := range turn.Items {
				var item struct {
					Type, ID string
					Content  json.RawMessage
				}
				if err := json.Unmarshal(raw, &item); err != nil {
					return err
				}
				if item.Type == "userMessage" {
					t.activity = nil
					if err := s.replayInput(item.ID, item.Content); err != nil {
						return err
					}
				} else {
					if err := s.item(t, raw, false); err != nil {
						return err
					}
					if err := s.item(t, raw, true); err != nil {
						return err
					}
				}
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		if params["cursor"] == page.NextCursor {
			return errors.New("native Codex repeated its history cursor")
		}
		params["cursor"] = page.NextCursor
	}
}

func (s *codexSession) replayInput(id string, raw json.RawMessage) error {
	var blocks []struct{ Type, Text, Path, URL, Name, FileID string }
	if err := json.Unmarshal(raw, &blocks); err != nil {
		return err
	}
	for _, block := range blocks {
		text := block.Text
		switch block.Type {
		case "text":
			// The CLI flattens embedded context into user text. Keep the helper's
			// private origin resource out of imported user messages.
			if start := strings.Index(text, `<context ref="camber://host-context.md">`); start >= 0 {
				text = text[:start]
			}
		case "image", "audio":
			mime, data, ok := strings.Cut(block.URL, ";base64,")
			if ok && strings.HasPrefix(mime, "data:"+block.Type+"/") {
				content := codexObject{"type": block.Type, "mimeType": strings.TrimPrefix(mime, "data:"), "data": data}
				if err := s.notify(codexObject{"sessionUpdate": "user_message_chunk", "messageId": id, "content": content}); err != nil {
					return err
				}
				continue
			}
			text = block.URL + block.FileID
		case "localImage", "localAudio", "skill", "mention":
			text = block.Path
		default:
			return errors.New("unsupported Codex history input: " + block.Type)
		}
		if err := s.chunk("user_message_chunk", id, text); err != nil {
			return err
		}
	}
	return nil
}
