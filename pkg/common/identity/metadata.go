package identity

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
)

// AgentWriter includes read aliases in reserved ACP metadata for external
// adapters built before the rename. Amber remains authoritative on conflicts.
// Like the SDK writer it wraps, each Write contains one complete JSON frame.
func AgentWriter(output io.Writer) io.Writer { return agentWriter{output} }

type agentWriter struct{ io.Writer }

func (w agentWriter) Write(frame []byte) (int, error) {
	if !bytes.Contains(frame, []byte(`"amber/`)) {
		return w.Writer.Write(frame)
	}
	decoder := json.NewDecoder(bytes.NewReader(frame))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return w.Writer.Write(frame)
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
			}
			if meta, ok := value["_meta"].(map[string]any); ok {
				for key, item := range meta {
					if strings.HasPrefix(key, "amber/") {
						meta[LegacyMethod(key)] = item
						changed = true
					}
				}
			}
		}
	}
	visit(value)
	if !changed {
		return w.Writer.Write(frame)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return 0, err
	}
	if bytes.HasSuffix(frame, []byte{'\n'}) {
		raw = append(raw, '\n')
	}
	n, err := w.Writer.Write(raw)
	if err != nil {
		return 0, err
	}
	if n != len(raw) {
		return 0, io.ErrShortWrite
	}
	return len(frame), nil
}
