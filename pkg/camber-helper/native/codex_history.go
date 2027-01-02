package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ReadCodexSubagent replays a persisted child without resuming either thread.
// The parent comes from Amber's conversation binding, never the webview.
func ReadCodexSubagent(ctx context.Context, binary string, env []string, parent, child, cursor string) ([]map[string]any, string, error) {
	if parent == "" || child == "" || child == parent {
		return nil, "", errors.New("invalid Codex subagent")
	}
	page, skip, err := parseHistoryCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	// The provider's newline-delimited response must fit its scanner before
	// we can fragment individual updates for the desktop transport.
	for _, limit := range []int{20, 5, 1} {
		updates, next, err := readCodexPage(ctx, binary, env, parent, child, page, skip, limit)
		if !errors.Is(err, bufio.ErrTooLong) {
			return updates, next, err
		}
	}
	return nil, "", bufio.ErrTooLong
}

func readCodexPage(ctx context.Context, binary string, env []string, parent, child, page string, skip, limit int) ([]map[string]any, string, error) {
	reader := &codexSession{requests: make(map[string]context.CancelFunc)}
	if err := reader.start(binary, "", env); err != nil {
		return nil, "", err
	}
	defer reader.rpc.close()
	if err := reader.handshake(ctx); err != nil {
		return nil, "", err
	}
	if err := verifyCodexDescendant(ctx, &reader.rpc, parent, child); err != nil {
		return nil, "", err
	}
	// Only replayed items can enter this detached transcript. Unsolicited
	// notifications on the reader's connection never reach the parent.
	history := &codexHistoryHost{updates: []codexObject{}, remaining: historyPageBytes, skip: skip}
	replay := &codexSession{id: child, host: history}
	next, err := replay.replayPage(ctx, &reader.rpc, page, limit)
	if errors.Is(err, errHistoryPageFull) {
		return history.updates, strconv.Itoa(skip+len(history.updates)) + ":" + page, nil
	}
	if err != nil {
		return nil, "", err
	}
	if history.skip != 0 {
		return nil, "", errors.New("codex history changed while reading")
	}
	if next != "" {
		next = "0:" + next
	}
	return history.updates, next, nil
}

// Only the bound root is trusted. Verify each link with the same provider
// before replaying a descendant, including on cursor requests.
func verifyCodexDescendant(ctx context.Context, rpc *codexRPC, root, child string) error {
	seen := make(map[string]bool)
	for id := child; id != "" && !seen[id] && len(seen) < 32; {
		seen[id] = true
		var result struct {
			Thread struct{ ID, ParentThreadID string }
		}
		if err := rpc.call(ctx, "thread/read", codexObject{"threadId": id, "includeTurns": false}, &result); err != nil {
			return err
		}
		if result.Thread.ID != id {
			break
		}
		id = result.Thread.ParentThreadID
		if id == root {
			return nil
		}
	}
	return errors.New("requested Codex thread does not belong to this conversation")
}

const historyPageBytes = 8 << 20

// A single provider page (even one turn) can exceed the remote transport
// limit. Resume within that page by replaying its prefix without emitting it.
func parseHistoryCursor(cursor string) (string, int, error) {
	if cursor == "" {
		return "", 0, nil
	}
	offset, page, ok := strings.Cut(cursor, ":")
	skip, err := strconv.Atoi(offset)
	if !ok || err != nil || skip < 0 {
		return "", 0, errors.New("invalid Codex history cursor")
	}
	return page, skip, nil
}

var errHistoryPageFull = errors.New("codex history page full")

type codexHistoryHost struct {
	remaining, skip int
	updates         []codexObject
	nextTurnID      string
	nextTurnStatus  string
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
		if h.nextTurnStatus != "" {
			meta["camber/codexTurnStatus"] = h.nextTurnStatus
		}
		h.nextTurnID = ""
	}
	// A replay uses the same completed item for start and finish. Send
	// command output once, in the completion's display content, instead of
	// also embedding it in both raw payloads and the start's content.
	if update["kind"] == "execute" {
		field := "rawOutput"
		if update["sessionUpdate"] == "tool_call" {
			field = "rawInput"
			delete(update, "content")
		}
		if raw, ok := update[field].(json.RawMessage); ok {
			var command map[string]json.RawMessage
			if err := json.Unmarshal(raw, &command); err != nil {
				return err
			}
			delete(command, "aggregatedOutput")
			update[field] = command
		}
	}
	raw, err := json.Marshal(update)
	if err != nil {
		return err
	}
	if len(raw)+1 <= historyPageBytes {
		return h.appendUpdate(update, len(raw)+1)
	}
	// A single update can include a large diff, MCP result or image. Preserve
	// its exact JSON across transport slices. Escaping an already encoded
	// UTF-8 string at most doubles its size, leaving room for the envelope.
	// Keep the live turn marker visible to the paging client without
	// requiring it to decode an oversized event on every poll.
	firstFragment := true
	for len(raw) > 0 {
		end := min(len(raw), 3<<20)
		for end < len(raw) && !utf8.RuneStart(raw[end]) {
			end--
		}
		part := codexObject{"historyFragment": string(raw[:end]), "final": end == len(raw)}
		if firstFragment {
			if meta, ok := update["_meta"].(codexObject); ok && meta["camber/codexTurnStatus"] == "inProgress" {
				part["_meta"] = codexObject{"camber/codexTurnStatus": "inProgress"}
			}
			firstFragment = false
		}
		encoded, err := json.Marshal(part)
		if err != nil {
			return err
		}
		if err := h.appendUpdate(part, len(encoded)+1); err != nil {
			return err
		}
		raw = raw[end:]
	}
	return nil
}

func (h *codexHistoryHost) appendUpdate(update codexObject, size int) error {
	if h.skip > 0 {
		h.skip--
		return nil
	}
	if size > h.remaining {
		return errHistoryPageFull
	}
	h.remaining -= size
	h.updates = append(h.updates, update)
	return nil
}

func (*codexHistoryHost) Call(context.Context, string, any, any) error {
	return errors.New("read-only Codex history")
}

// An import needs historical updates. Normal restores use session/resume
// and Amber's existing event log, without reading the native transcript.
func (s *codexSession) replay(ctx context.Context, rpc *codexRPC) error {
	var cursor string
	for {
		next, err := s.replayPage(ctx, rpc, cursor, 20)
		if err != nil || next == "" {
			return err
		}
		cursor = next
	}
}

func (s *codexSession) replayPage(ctx context.Context, rpc *codexRPC, cursor string, limit int) (string, error) {
	params := codexObject{"threadId": s.id, "sortDirection": "asc", "itemsView": "full", "limit": limit}
	if cursor != "" {
		params["cursor"] = cursor
	}
	var page struct {
		Data []struct {
			ID        string
			Status    string
			Items     []json.RawMessage
			ItemsView string
		}
		NextCursor string
	}
	if err := rpc.call(ctx, "thread/turns/list", params, &page); err != nil {
		return "", err
	}
	for _, turn := range page.Data {
		if turn.ItemsView != "" && turn.ItemsView != "full" {
			return "", errors.New("native Codex returned incomplete turn history")
		}
		t := &codexTurn{}
		// Multi-agent v2 omits the delegated message. Its parent reports
		// completion by turn ID, so mark the first update for the UI.
		if history, ok := s.host.(*codexHistoryHost); ok {
			history.nextTurnID = turn.ID
			history.nextTurnStatus = turn.Status
		}
		for _, raw := range turn.Items {
			var item struct {
				Type, ID string
				Content  json.RawMessage
			}
			if err := json.Unmarshal(raw, &item); err != nil {
				return "", err
			}
			if item.Type == "userMessage" {
				t.activity = nil
				if err := s.replayInput(item.ID, item.Content); err != nil {
					return "", err
				}
			} else {
				if err := s.item(t, raw, false); err != nil {
					return "", err
				}
				if err := s.item(t, raw, true); err != nil {
					return "", err
				}
			}
		}
	}
	if page.NextCursor != "" && page.NextCursor == cursor {
		return "", errors.New("native Codex repeated its history cursor")
	}
	return page.NextCursor, nil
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
