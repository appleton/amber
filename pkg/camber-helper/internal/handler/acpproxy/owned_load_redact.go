package acpproxy

import (
	"encoding/json"
	"strings"
)

// Redact before the first private staging write. Agent history can outlive the
// caller-token registry, so remove injected user context even after restart.
// Preserve future envelope/content fields and leave ordinary frames verbatim.
func (a *ownedReplayAttempt) replayFrame(h *Handler, msg *ownedEnvelope, frame []byte) (json.RawMessage, error) {
	frame = h.RedactCallerTokens(frame)
	var update struct {
		SessionUpdate string
		Content       struct {
			Type, Text string
			Resource   struct{ URI string }
		}
	}
	if json.Unmarshal(msg.Params.Update, &update) != nil {
		return frame, nil
	}
	text := update.Content.Text
	path := []string{"params", "update", "content", "text"}
	var clean string
	switch update.SessionUpdate {
	case "user_message_chunk":
		if update.Content.Type == "resource" && update.Content.Resource.URI == controlHostContextURI {
			path = []string{"params", "update", "content", "resource", "text"}
		} else if update.Content.Type == "text" {
			clean = text
			for _, pattern := range injectedTitlePatterns {
				clean = pattern.ReplaceAllString(clean, "")
			}
			if clean == text {
				return frame, nil
			}
			clean = strings.TrimSpace(clean)
		} else {
			return frame, nil
		}
	case "agent_message_chunk", "agent_thought_chunk":
		if text == "" {
			return frame, nil
		}
		// Revocation protects authority. Also redact the suffix of any token
		// completed by this chunk, so joining stored deltas cannot recover it.
		if a.tails == nil {
			a.tails = make(map[string]string)
		}
		prev := a.tails[update.SessionUpdate]
		tail := text
		if len(text) < leakWindowBytes {
			tail = prev + text
		}
		if len(tail) > leakWindowBytes {
			tail = tail[len(tail)-leakWindowBytes:]
		}
		a.tails[update.SessionUpdate] = strings.Clone(tail)
		h.callers.mu.Lock()
		clean = text
		redact := func(token string) {
			// Partial matches can only begin in the last token-length bytes
			// before this chunk. Whole occurrences are also removed.
			for n := min(len(prev), len(token)-1); n > 0; n-- {
				if strings.HasSuffix(prev, token[:n]) && strings.HasPrefix(clean, token[n:]) {
					clean = "[redacted]" + clean[len(token)-n:]
					break
				}
			}
			clean = strings.ReplaceAll(clean, token, "[redacted]")
		}
		for token := range h.callers.byToken {
			redact(token)
		}
		for _, token := range h.callers.revoked {
			redact(token)
		}
		h.callers.mu.Unlock()
		if clean == text {
			return frame, nil
		}
	default:
		return frame, nil
	}
	// Updating one raw field avoids converting unknown numbers to float64.
	clean = string(h.RedactCallerTokens([]byte(clean)))
	value, err := json.Marshal(clean)
	if err != nil {
		return nil, err
	}
	return replaceReplayField(frame, path, value)
}

func replaceReplayField(raw json.RawMessage, path []string, value json.RawMessage) (json.RawMessage, error) {
	if len(path) == 0 {
		return value, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	field, err := replaceReplayField(obj[path[0]], path[1:], value)
	if err != nil {
		return nil, err
	}
	obj[path[0]] = field
	return json.Marshal(obj)
}
