package acpproxy

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Restoring the provider after a viewer has already read history must not
// stage a second copy, even if the provider emits replay frames on resume.
func TestRestoreKeepsImportedHistory(t *testing.T) {
	h, p, live, path := newOwnedLoadFixture(t)
	ctx := t.Context()
	g := newGlspContext(nil, nil)
	var history []string
	p.Stage = func(frame json.RawMessage) error { history = append(history, string(frame)); return nil }
	_, err := h.OwnedLoadSession(ctx, p, g)
	require.NoError(t, err)
	select {
	case frame := <-live:
		assert.Contains(t, frame, "after reply")
	case <-time.After(5 * time.Second):
		t.Fatal("missing live frame after import")
	}
	require.Len(t, history, 1)
	imported := history[0]
	p.Restore = true
	_, err = h.OwnedLoadSession(ctx, p, g)
	require.NoError(t, err)
	assert.Equal(t, []string{imported}, history)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, 1, strings.Count(string(raw), "session/load"))
	assert.Equal(t, 1, strings.Count(string(raw), "session/resume"))
}
