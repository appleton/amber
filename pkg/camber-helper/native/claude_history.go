package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Older Amber installations may only have the session UUID, without an
// imported event log. --resume restores model context but does not stream the
// transcript. Only session/load needs to replay the local history.
func (s *claudeSession) replay(ctx context.Context) error {
	dir := os.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, ".claude")
	}
	if !filepath.IsAbs(dir) {
		return errors.New("expected absolute Claude profile directory")
	}
	root, err := os.OpenRoot(filepath.Join(dir, "projects"))
	if err != nil {
		return fmt.Errorf("open Claude history: %w", err)
	}
	defer root.Close()
	dirs, err := os.ReadDir(root.Name())
	if err != nil {
		return err
	}
	// The CLI has already accepted this UUID. A workspace may have moved
	// since the conversation was created, so do not derive its path from cwd.
	for _, project := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !project.IsDir() {
			continue
		}
		path := filepath.Join(project.Name(), s.id+".jsonl")
		info, err := root.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("invalid Claude transcript")
		}
		f, err := root.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return s.replayTranscript(ctx, f)
	}
	return errors.New("original Claude transcript not found in this profile")
}

type claudeRecord struct {
	UUID, Type string
	IsMeta     bool
	Message    claudeChatMessage
}

func (s *claudeSession) replayTranscript(ctx context.Context, f *os.File) error {
	// Follow the most recent conversation branch. A linear scan alone would
	// show discarded turns after a rewind. Index offsets instead of retaining
	// all prior message payloads and attachments in memory.
	type record struct {
		parent string
		offset int64
		size   int
	}
	records := map[string]record{}
	var leaf string
	var offset int64
	scanner := bufio.NewScanner(f)
	scanner.Buffer(nil, 64<<20)
	// Include the line delimiter so byte offsets also work with CRLF and
	// a final record without a trailing newline.
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			return i + 1, data[:i+1], nil
		}
		if atEOF && len(data) > 0 {
			return len(data), data, nil
		}
		return 0, nil, nil
	})
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := scanner.Bytes()
		var header struct {
			UUID, ParentUUID, Type, SessionID string
			IsSidechain                       bool
		}
		if err := json.Unmarshal(line, &header); err != nil {
			return fmt.Errorf("invalid Claude transcript: %w", err)
		}
		if header.UUID != "" && !header.IsSidechain && (header.SessionID == s.id || header.SessionID == "") {
			records[header.UUID] = record{header.ParentUUID, offset, len(line)}
			if header.Type == "user" || header.Type == "assistant" {
				leaf = header.UUID
			}
		}
		offset += int64(len(line))
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if leaf == "" {
		return errors.New("no conversation found in Claude transcript")
	}
	var chain []record
	for leaf != "" {
		r, ok := records[leaf]
		if !ok {
			break
		}
		if len(chain) >= len(records) {
			return errors.New("cyclic Claude transcript")
		}
		chain = append(chain, r)
		leaf = r.parent
	}
	slices.Reverse(chain)
	stream := claudeStream{session: s}
	for _, rec := range chain {
		if err := ctx.Err(); err != nil {
			return err
		}
		data := make([]byte, rec.size)
		if _, err := f.ReadAt(data, rec.offset); err != nil {
			return err
		}
		var m claudeRecord
		if err := json.Unmarshal(data, &m); err != nil {
			return err
		}
		if m.IsMeta || (m.Type != "assistant" && m.Type != "user") {
			continue
		}
		if m.Type == "user" {
			if err := s.replayUser(m); err != nil {
				return err
			}
		}
		if err := stream.handle(claudeMessage{Type: m.Type, Message: m.Message}); err != nil {
			return err
		}
	}
	return nil
}

func (s *claudeSession) replayUser(m claudeRecord) error {
	var parts []struct {
		Type, Text string
		Source     struct {
			Data      string
			MediaType string `json:"media_type"`
		}
	}
	raw := m.Message.Content
	if len(raw) == 0 {
		return nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		return s.replayText(m.UUID, text)
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return err
	}
	for _, part := range parts {
		switch part.Type {
		case "text":
			if err := s.replayText(m.UUID, part.Text); err != nil {
				return err
			}
		case "image":
			if part.Source.Data != "" {
				if err := s.update(claudeJSON{"sessionUpdate": "user_message_chunk", "messageId": m.UUID, "content": claudeJSON{"type": "image", "data": part.Source.Data, "mimeType": part.Source.MediaType}}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *claudeSession) replayText(id, text string) error {
	text, _, _ = strings.Cut(text, `<context ref="camber://host-context.md">`)
	text, _, _ = strings.Cut(text, "camber://host-context.md")
	text, _, _ = strings.Cut(text, "<camber-system-instructions>")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	return s.update(claudeJSON{"sessionUpdate": "user_message_chunk", "messageId": id, "content": claudeText(text)})
}
