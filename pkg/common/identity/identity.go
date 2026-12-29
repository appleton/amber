// Package identity translates reserved Amber identifiers at compatibility
// boundaries. It never rewrites user text, paths, or arbitrary string values.
package identity

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
)

func Method(method string) string {
	if suffix, ok := strings.CutPrefix(method, "_camber/"); ok {
		return "_amber/" + suffix
	}
	if suffix, ok := strings.CutPrefix(method, "camber/"); ok {
		return "amber/" + suffix
	}
	return method
}

func LegacyMethod(method string) string {
	if suffix, ok := strings.CutPrefix(method, "_amber/"); ok {
		return "_camber/" + suffix
	}
	if suffix, ok := strings.CutPrefix(method, "amber/"); ok {
		return "camber/" + suffix
	}
	return method
}

// LookupEnv gives the explicit Amber value priority, even when it is empty.
func LookupEnv(key string) (string, bool) {
	if value, ok := os.LookupEnv(key); ok {
		return value, true
	}
	if strings.HasPrefix(key, "AMBER_") || strings.HasPrefix(key, "AMBERQA_") {
		return os.LookupEnv("CAMBER" + strings.TrimPrefix(key, "AMBER"))
	}
	return "", false
}

func Getenv(key string) string {
	value, _ := LookupEnv(key)
	return value
}

// JSON accepts old method names and reserved metadata keys in saved events and
// cross-version requests. Numbers stay json.Number to preserve sequence IDs.
func JSON(raw json.RawMessage) json.RawMessage { return translateJSON(raw, false) }

func LegacyJSON(raw json.RawMessage) json.RawMessage { return translateJSON(raw, true) }

func ForPeer(value any, legacy bool) any {
	if value == nil {
		return value
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return value
	}
	result := JSON(raw)
	if legacy {
		result = LegacyJSON(result)
	}
	if bytes.Equal(raw, result) {
		return value
	}
	return result
}

func translateJSON(raw json.RawMessage, legacy bool) json.RawMessage {
	marker := []byte("camber")
	if legacy {
		marker = []byte("amber")
	}
	if !bytes.Contains(raw, marker) {
		return raw
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return raw
	}
	method := Method
	if legacy {
		method = LegacyMethod
	}
	changed := false
	var visit func(any)
	visit = func(value any) {
		switch value := value.(type) {
		case []any:
			for _, item := range value {
				visit(item)
			}
		case map[string]any:
			for key, item := range value {
				if key == "rawInput" || key == "rawOutput" {
					continue
				}
				visit(item)
				if key == "method" {
					if name, ok := item.(string); ok {
						if next := method(name); next != name {
							value[key] = next
							changed = true
						}
					}
				}
				_, named := value["name"]
				if key == "methodId" || (key == "id" && named) {
					from, to := "camber-", "amber-"
					if legacy {
						from, to = to, from
					}
					if name, ok := item.(string); ok {
						for _, suffix := range []string{"claude-account", "codex-account", "codex-device"} {
							if name == from+suffix {
								value[key] = to + suffix
								changed = true
							}
						}
					}
				}
				if next := method(key); next != key {
					if _, exists := value[next]; legacy || !exists {
						value[next] = item
					}
					delete(value, key)
					changed = true
				}
			}
		}
	}
	visit(value)
	if !changed {
		return raw
	}
	result, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return result
}
