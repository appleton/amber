package secrets

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadsLegacyEncryptedCredentialsAndWritesAmberFormat(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "credentials")
	t.Setenv(fileStoreDirEnv, dir)
	store := NewRawStringKeyringStore[string]("fixture")
	value := "isolated test credential"
	require.NoError(t, store.Save(t.Context(), "account", &value))
	files := encryptedFiles{dir: dir}
	aead, err := files.cipher(false)
	require.NoError(t, err)
	path := filepath.Join(dir, "credentials.enc")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	plain, err := aead.Open(nil, nil, data, []byte("amber-secrets-v1"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, aead.Seal(nil, nil, plain, []byte("camber-secrets-v1")), 0600))
	got, err := store.Load(t.Context(), "account")
	require.NoError(t, err)
	assert.Equal(t, &value, got)
	value = "updated test credential"
	require.NoError(t, store.Save(t.Context(), "account", &value))
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	_, err = aead.Open(nil, nil, data, []byte("amber-secrets-v1"))
	assert.NoError(t, err)
}
