package acpproxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

const ownedCallerTokenPrefix = "camber_ct_"
const ownedCallerTokenBytes = 26
const ownedRedaction = "[redacted]"

var ownedTokenPattern = regexp.MustCompile(ownedCallerTokenPrefix + `[A-Z2-7]{26}`)
var ownedContextStart = regexp.MustCompile(`<context\s+ref="camber://(?:host-context\.md|handoff/[^"]+)">|<camber-system-instructions>|<camber-handoff>`)

var ownedCredentialKeyReplacer = strings.NewReplacer("_", "", "-", "")

const ownedBase32 = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

// OwnedSanitizer runs on original ordered frames before staging, projection
// or debug storage. Give each independently consumed frame stream its own
// instance (or pass distinct stream identifiers).
type OwnedSanitizer struct {
	debug     bool
	handler   *Handler
	mu        sync.Mutex
	tails     map[ownedSecretStream]ownedSecretTail
	saturated map[string]bool
}

type ownedSecretTail struct {
	raw        string
	contextEnd string
}

type ownedSecretStream struct {
	source, session, kind string
}

// EnableOwnedCallerTokens enables restart-detectable tokens on the v2 writer.
// Tokens issued before this call remain valid for the helper lifetime.
func (h *Handler) EnableOwnedCallerTokens() {
	h.callers.mu.Lock()
	defer h.callers.mu.Unlock()
	h.callers.ownedIngress = true
}

func (h *Handler) NewOwnedSanitizer() *OwnedSanitizer {
	return &OwnedSanitizer{handler: h, tails: make(map[ownedSecretStream]ownedSecretTail), saturated: make(map[string]bool)}
}

// Notification preserves the raw frame when it contains nothing sensitive.
// Call after leak observation on the original frame. The source distinguishes
// processes and directions. Correlated debug replies supply their RPC method.
func (s *OwnedSanitizer) Notification(source, session, method string, raw json.RawMessage) (json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var value any
	if !json.Valid(raw) || dec.Decode(&value) != nil {
		return nil, errors.New("invalid owned frame JSON")
	}
	tokens := s.handler.ownedTokenSnapshot()
	changed := false
	root, _ := value.(map[string]any)
	if method == "" {
		method, _ = root["method"].(string)
	}
	params, _ := root["params"].(map[string]any)
	if session == "" {
		session, _ = params["sessionId"].(string)
	}
	update, _ := params["update"].(map[string]any)
	kind, _ := update["sessionUpdate"].(string)
	if kind == "compaction_update" && (update["status"] == "completed" || update["status"] == "failed") {
		if id, ok := update["compactionId"].(string); ok && id != "" {
			s.mu.Lock()
			delete(s.tails, ownedSecretStream{source, session, "compaction_summary_chunk\x00" + id})
			s.mu.Unlock()
		}
	}
	if kind != "" && session != "" {
		if content, ok := update["content"].(map[string]any); ok {
			if text, ok := content["text"].(string); ok {
				compactionID, _ := update["compactionId"].(string)
				stream := ownedSecretStream{source, session, kind + "\x00" + compactionID}
				if clean := s.streamText(stream, text, tokens); clean != text {
					content["text"] = clean
					changed = true
				}
			}
		}
	}
	// Credential operations stay useful in a trajectory by retaining their
	// method and correlation. Arbitrary result/error shapes are provider-defined.
	if ownedSensitiveReply(method) {
		for _, key := range []string{"result", "error"} {
			if _, exists := root[key]; exists {
				delete(root, key)
				changed = true
			}
		}
	}
	if ownedCredentialMethod(method) {
		for key := range params {
			switch key {
			case "schema", "requestedSchema":
				if method != "elicitation/create" && method != "_poolside/elicitation" {
					delete(params, key)
					changed = true
				}
			case "sessionId", "methodId", "serverName", "mode":
			default:
				delete(params, key)
				changed = true
			}
		}
	}
	value, cleaned := s.sanitizeOwnedValue(value, tokens)
	if !changed && !cleaned {
		return raw, nil
	}
	return json.Marshal(value)
}

// ClearSource drops tails when a process generation or private staging ends.
func (s *OwnedSanitizer) ClearSource(source string) {
	s.clearSession(source, "")
}

func (s *OwnedSanitizer) clearSession(source, session string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session == "" {
		delete(s.saturated, source)
	}
	for key := range s.tails {
		if key.source == source && (session == "" || key.session == session) {
			delete(s.tails, key)
		}
	}
}

func (s *OwnedSanitizer) streamText(key ownedSecretStream, text string, tokens []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	state, tracked := s.tails[key]
	if !tracked && s.saturated[key.source] {
		return ownedRedaction
	}
	previous := state.raw
	// Retain original bytes for matching. A third or later chunk can
	// complete a token even when the previous output was already scrubbed.
	joined := previous + text
	tail := joined[max(0, len(joined)-leakWindowBytes):]
	skip := 0
	for _, token := range tokens {
		for n := min(len(previous), len(token)-1); n > 0; n-- {
			if strings.HasSuffix(previous, token[:n]) && strings.HasPrefix(text, token[n:]) {
				skip = max(skip, len(token)-n)
				break
			}
		}
	}
	// A marker allows historical replay to recognize the completion after
	// a helper restart, including a marker split over several chunks.
	start := strings.LastIndex(previous, ownedCallerTokenPrefix)
	if start >= 0 {
		suffix := previous[start+len(ownedCallerTokenPrefix):]
		if len(suffix) < ownedCallerTokenBytes && strings.Trim(suffix, ownedBase32) == "" {
			skip = max(skip, base32Prefix(text, ownedCallerTokenBytes-len(suffix)))
		}
	}
	for n := min(len(previous), len(ownedCallerTokenPrefix)-1); n > 0; n-- {
		if strings.HasSuffix(previous, ownedCallerTokenPrefix[:n]) && strings.HasPrefix(text, ownedCallerTokenPrefix[n:]) {
			rest := len(ownedCallerTokenPrefix) - n
			skip = max(skip, rest+base32Prefix(text[rest:], ownedCallerTokenBytes))
			break
		}
	}
	if skip > 0 {
		text = ownedRedaction + text[skip:]
	}
	// Remove unfinished marked credentials as well as whole ones.
	if at := strings.Index(text, ownedCallerTokenPrefix); at >= 0 {
		for at >= 0 {
			end := at + len(ownedCallerTokenPrefix)
			end += base32Prefix(text[end:], ownedCallerTokenBytes)
			text = text[:at] + ownedRedaction + text[end:]
			next := strings.Index(text[at+len(ownedRedaction):], ownedCallerTokenPrefix)
			if next < 0 {
				break
			}
			at += len(ownedRedaction) + next
		}
	}
	clean, contextEnd := stripOwnedStreamContext(previous, text, state.contextEnd)
	tail = ownedSensitiveSuffix(tail, contextEnd, tokens)
	if tail == "" && contextEnd == "" {
		delete(s.tails, key)
	} else if !tracked && len(s.tails) >= maxLeakWindows {
		// The next fragment may be private even if capacity becomes available.
		// Resume untracked streams only at a verified generation boundary.
		s.saturated[key.source] = true
		return ownedRedaction
	} else {
		s.tails[key] = ownedSecretTail{raw: strings.Clone(tail), contextEnd: contextEnd}
	}
	return clean
}

// Only a suffix that could continue into the next frame needs state.
func ownedSensitiveSuffix(tail, closing string, tokens []string) string {
	if closing != "" {
		return tail[max(0, len(tail)-len(closing)+1):]
	}
	for i := range len(tail) {
		suffix := tail[i:]
		if strings.HasPrefix(ownedCallerTokenPrefix, suffix) {
			return suffix
		}
		if body, ok := strings.CutPrefix(suffix, ownedCallerTokenPrefix); ok && len(body) < ownedCallerTokenBytes && strings.Trim(body, ownedBase32) == "" {
			return suffix
		}
		if suffix[0] == '<' && !strings.Contains(suffix, ">") &&
			(strings.HasPrefix("<context", suffix) || strings.HasPrefix(suffix, "<context") || strings.HasPrefix("<camber-system-instructions>", suffix) || strings.HasPrefix("<camber-handoff>", suffix)) {
			return suffix
		}
		for _, token := range tokens {
			if len(suffix) < len(token) && strings.HasPrefix(token, suffix) {
				return suffix
			}
		}
	}
	return ""
}

func stripOwnedStreamContext(previous, text, closing string) (string, string) {
	// Most streamed content contains no Camber protocol markup.
	if closing == "" && !strings.Contains(previous, "<") && !strings.Contains(text, "<") {
		return text, ""
	}
	var clean strings.Builder
	if closing == "" {
		chunkStart := strings.LastIndex(previous, "<")
		if chunkStart < 0 {
			previous = ""
		} else {
			previous = previous[chunkStart:]
		}
		if span := ownedContextStart.FindStringIndex(previous + text); span != nil && span[0] < len(previous) && span[1] > len(previous) {
			open := previous[span[0]:] + text[:span[1]-len(previous)]
			closing = contextEndForOwnedMarker(open)
			text = text[span[1]-len(previous):]
			previous = ""
		}
	}
	for {
		if closing != "" {
			previous = previous[max(0, len(previous)-len(closing)+1):]
			if at := strings.Index(previous+text, closing); at >= 0 && at+len(closing) > len(previous) {
				text = text[at+len(closing)-len(previous):]
			} else {
				return clean.String(), closing
			}
		}
		previous = ""
		span := ownedContextStart.FindStringIndex(text)
		if span == nil {
			clean.WriteString(text)
			return clean.String(), ""
		}
		prefix := text[:span[0]]
		prefix = strings.TrimSuffix(prefix, controlHostContextURI)
		clean.WriteString(prefix)
		closing = contextEndForOwnedMarker(text[span[0]:span[1]])
		text = text[span[1]:]
	}
}

func contextEndForOwnedMarker(open string) string {
	switch open {
	case "<camber-system-instructions>":
		return "</camber-system-instructions>"
	case "<camber-handoff>":
		return "</camber-handoff>"
	default:
		return "</context>"
	}
}

func base32Prefix(text string, limit int) int {
	for i := 0; i < min(limit, len(text)); i++ {
		if !strings.ContainsRune(ownedBase32, rune(text[i])) {
			return i
		}
	}
	return min(limit, len(text))
}

func (h *Handler) ownedTokenSnapshot() []string {
	t := &h.callers
	t.mu.Lock()
	defer t.mu.Unlock()
	tokens := make([]string, 0, len(t.byToken)+len(t.revoked))
	for token := range t.byToken {
		tokens = append(tokens, token)
	}
	return append(tokens, t.revoked...)
}

func ownedSensitiveReply(method string) bool {
	switch method {
	case "elicitation/create", "_poolside/elicitation", "session/request_permission":
		return true
	}
	return ownedCredentialMethod(method)
}

func ownedCredentialMethod(method string) bool {
	switch method {
	case "elicitation/create", "_poolside/elicitation", "_auth/status_update", "auth/status_update", "authenticate/update", "authenticate", "_poolside/mcp/authenticate", "_poolside/mcp/set_input_variable",
		"_poolside/mcp/settings", "_poolside/mcp/delete_secrets":
		return true
	}
	return false
}

var ownedURLPattern = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s<>"']+`)

func redactOwnedURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		if strings.ContainsAny(raw, "@?#") {
			return ownedRedaction
		}
		return raw
	}
	dirty := u.User != nil
	u.User = nil
	q := u.Query()
	for key := range q {
		if credentialKey(strings.ToLower(ownedCredentialKeyReplacer.Replace(key))) {
			q.Del(key)
			dirty = true
		}
	}
	fragment := strings.Split(u.EscapedFragment(), "&")
	kept := fragment[:0]
	for _, part := range fragment {
		key, _, param := strings.Cut(part, "=")
		key, _ = url.QueryUnescape(key)
		if param && credentialKey(strings.ToLower(ownedCredentialKeyReplacer.Replace(key))) {
			continue
		}
		kept = append(kept, part)
	}
	if len(kept) != len(fragment) {
		u.RawFragment = strings.Join(kept, "&")
		u.Fragment, _ = url.PathUnescape(u.RawFragment)
		dirty = true
	}
	if !dirty {
		return raw
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func credentialKey(canonical string) bool {
	return canonical == "auth" || canonical == "signature" || canonical == "sig" || canonical == "authorization" || canonical == "password" || canonical == "credentials" || strings.HasSuffix(canonical, "token") || strings.HasSuffix(canonical, "secret") || strings.HasSuffix(canonical, "key")
}

func (s *OwnedSanitizer) sanitizeOwnedValue(value any, tokens []string) (any, bool) {
	switch value := value.(type) {
	case string:
		clean := value
		if !strings.HasPrefix(clean, "camber://") || strings.ContainsAny(clean, " \r\n\t") {
			for _, pattern := range injectedTitlePatterns {
				clean = pattern.ReplaceAllString(clean, "")
			}
		}
		for _, token := range tokens {
			clean = strings.ReplaceAll(clean, token, ownedRedaction)
		}
		clean = ownedTokenPattern.ReplaceAllString(clean, ownedRedaction)
		if s.debug && strings.Contains(clean, "://") {
			clean = ownedURLPattern.ReplaceAllStringFunc(clean, redactOwnedURL)
		}
		return clean, clean != value
	case []any:
		changed := false
		for i, item := range value {
			next, dirty := s.sanitizeOwnedValue(item, tokens)
			value[i] = next
			changed = changed || dirty
		}
		return value, changed
	case map[string]any:
		changed := false
		if uri, ok := value["uri"].(string); ok && (uri == controlHostContextURI || strings.HasPrefix(uri, "camber://handoff/")) {
			for _, key := range []string{"text", "blob", "data"} {
				if original, ok := value[key].(string); ok && original != "" {
					value[key] = ""
					changed = true
				}
			}
		}
		secretField := value["format"] == "password" || value["writeOnly"] == true || value["secret"] == true
		for key, item := range value {
			safeKey, keyDirty := s.sanitizeOwnedValue(key, tokens)
			if keyDirty {
				delete(value, key)
				key = safeKey.(string)
				changed = true
			}
			if s.debug {
				canonical := strings.ToLower(ownedCredentialKeyReplacer.Replace(key))
				switch {
				case canonical == "headers" || canonical == "env":
					if entries, ok := item.(map[string]any); ok {
						for k := range entries {
							entries[k] = ownedRedaction
						}
						changed = true
					}
					// Resolved HTTP headers and stdio environment entries are ACP
					// name/value pairs. The name need not identify a secret.
					entries, _ := item.([]any)
					for _, entry := range entries {
						pair, _ := entry.(map[string]any)
						if _, named := pair["name"].(string); named {
							if _, exists := pair["value"]; exists {
								pair["value"] = ownedRedaction
								changed = true
							}
						}
					}
				case credentialKey(canonical) && (canonical != "secret" || item != true):
					if schema, ok := item.(map[string]any); ok && schema["type"] != nil {
						safe, _ := s.sanitizeOwnedValue(schema, tokens)
						value[key] = safe
						for _, attribute := range []string{"default", "value", "example", "examples", "enum"} {
							delete(schema, attribute)
						}
					} else {
						value[key] = ownedRedaction
					}
					changed = true
					continue
				case canonical == "default" || canonical == "value" || canonical == "examples" || canonical == "example" || canonical == "enum":
					if secretField {
						delete(value, key)
						changed = true
						continue
					}
				}
			}

			next, dirty := s.sanitizeOwnedValue(item, tokens)
			value[key] = next
			changed = changed || dirty || keyDirty
		}
		return value, changed
	}
	return value, false
}
