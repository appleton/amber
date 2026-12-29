package identity

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProtocolAliasesPreserveUserTextAndNumbers(t *testing.T) {
	raw := json.RawMessage(`{"method":"camber/conversation/didAppend","params":{"seq":9007199254740993,"_meta":{"camber/step_id":"old","amber/step_id":"new"},"text":"camber/turnId and camber://host-context.md"}}`)
	canonical := JSON(raw)
	assert.JSONEq(t, `{"method":"amber/conversation/didAppend","params":{"seq":9007199254740993,"_meta":{"amber/step_id":"new"},"text":"camber/turnId and camber://host-context.md"}}`, string(canonical))
	legacy := LegacyJSON(canonical)
	assert.Contains(t, string(legacy), `"method":"camber/conversation/didAppend"`)
	assert.Contains(t, string(legacy), `"camber/step_id":"new"`)
	assert.Contains(t, string(legacy), `9007199254740993`)
	read, err := io.ReadAll(Reader(strings.NewReader(string(raw) + "\n{}\n")))
	require.NoError(t, err)
	assert.Equal(t, string(canonical)+"\n{}\n", string(read))
}

func TestEnvironmentAliasPrecedence(t *testing.T) {
	// Use a unique key so this test never depends on the invoking app's profile.
	t.Setenv("CAMBER_IDENTITY_TEST", "legacy")
	assert.Equal(t, "legacy", Getenv("AMBER_IDENTITY_TEST"))
	t.Setenv("AMBER_IDENTITY_TEST", "new")
	assert.Equal(t, "new", Getenv("AMBER_IDENTITY_TEST"))
	t.Setenv("AMBER_IDENTITY_TEST", "")
	value, ok := LookupEnv("AMBER_IDENTITY_TEST")
	assert.True(t, ok)
	assert.Empty(t, value)
}
