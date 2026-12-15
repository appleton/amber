package mcp

import (
	"testing"

	"github.com/appleton/camber/pkg/common/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestKeyringSecretsUpgradeDowngradeSharesCredentials(t *testing.T) {
	t.Setenv("CAMBER_SECRET_STORE_DIR", "")
	keyring.MockInit()
	legacy := secrets.NewKeyringStore[ServerKey, ServerSecrets]("ai.poolside.agent.mcp")
	current := NewKeyringSecretsServerStore()
	ctx := t.Context()
	key := ServerKey("mcp-server:fixture")
	for _, step := range []struct {
		writer, reader SecretsServerStore
		value          string
	}{
		{legacy, current, "saved before upgrade"},
		{current, legacy, "updated in Amber"},
		{legacy, current, "updated after downgrade"},
	} {
		value := ServerSecrets{OAuth: &OAuthData{AccessToken: step.value}}
		require.NoError(t, step.writer.Save(ctx, key, &value))
		got, err := step.reader.Load(ctx, key)
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, value, *got)
	}
	require.NoError(t, legacy.Delete(ctx, key))
	got, err := current.Load(ctx, key)
	require.NoError(t, err)
	assert.Nil(t, got, "re-upgrading must not resurrect deleted OAuth tokens")

	value := ServerSecrets{OAuth: &OAuthData{AccessToken: "created in Amber"}}
	require.NoError(t, current.Save(ctx, key, &value))
	require.NoError(t, current.Delete(ctx, key))
	got, err = legacy.Load(ctx, key)
	require.NoError(t, err)
	assert.Nil(t, got)
}
