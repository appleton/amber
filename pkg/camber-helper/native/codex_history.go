package native

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// An import needs historical updates. Normal restores use session/resume
// and Amber's existing event log, without reading the native transcript.
func (s *codexSession) replay(ctx context.Context) error {
	params := codexObject{"threadId": s.id, "sortDirection": "asc", "itemsView": "full", "limit": 20}
	for {
		var page struct {
			Data []struct {
				Items     []json.RawMessage
				ItemsView string
			}
			NextCursor string
		}
		if err := s.rpc.call(ctx, "thread/turns/list", params, &page); err != nil {
			return err
		}
		for _, turn := range page.Data {
			if turn.ItemsView != "" && turn.ItemsView != "full" {
				return errors.New("native Codex returned incomplete turn history")
			}
			t := &codexTurn{}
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
