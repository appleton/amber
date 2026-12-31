package secrets

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newAmberSecretsIndexStoreAtPath(path string) *amberSecretsIndexStore {
	return &amberSecretsIndexStore{path: path}
}

func TestAmberSecretsIndexStore_LoadMissingFile(t *testing.T) {
	store := newAmberSecretsIndexStoreAtPath(filepath.Join(t.TempDir(), "helper", "secrets-index.json"))

	index, err := store.load()
	require.NoError(t, err)
	require.NotNil(t, index)

	assert.Equal(t, amberSecretsIndexVersion, index.Version)
	assert.Empty(t, index.SecretsByName)
}

func TestAmberSecretsIndexStore_SaveAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper", "secrets-index.json")
	store := newAmberSecretsIndexStoreAtPath(path)

	expected := newAmberSecretsIndex()
	expected.SecretsByName["API_KEY"] = amberSecretIndexItem{
		ID:          "f4af8ecf-69ac-4a0b-ae81-c5f4057e3ab4",
		Description: "Primary API key",
		UpdatedAt:   "2026-01-02T03:04:05.000000000Z",
	}

	require.NoError(t, store.save(expected))

	fileInfo, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(amberIndexFileMode), fileInfo.Mode().Perm())

	dirInfo, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(amberIndexDirectoryMode), dirInfo.Mode().Perm())

	actual, err := store.load()
	require.NoError(t, err)
	assert.Equal(t, expected, actual)
}

func TestAmberSecretsIndexStore_LoadInvalidVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper", "secrets-index.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), amberIndexDirectoryMode))

	raw, err := json.Marshal(amberSecretsIndex{
		Version:       99,
		SecretsByName: map[string]amberSecretIndexItem{},
	})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, amberIndexFileMode))

	store := newAmberSecretsIndexStoreAtPath(path)

	_, err = store.load()
	require.Error(t, err)
	assert.ErrorContains(t, err, errorCodeParsingIndex)
	assert.ErrorContains(t, err, "unsupported secrets index version")
}

func TestAmberSecretsIndexStore_LoadReadError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper", "secrets-index.json")
	require.NoError(t, os.MkdirAll(path, amberIndexDirectoryMode))

	store := newAmberSecretsIndexStoreAtPath(path)
	_, err := store.load()
	require.Error(t, err)
	assert.ErrorContains(t, err, errorCodeReadingIndex)
}

func TestAmberSecretsIndexStore_LoadMalformedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "helper", "secrets-index.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), amberIndexDirectoryMode))
	require.NoError(t, os.WriteFile(path, []byte("{not-json"), amberIndexFileMode))

	store := newAmberSecretsIndexStoreAtPath(path)
	_, err := store.load()
	require.Error(t, err)
	assert.ErrorContains(t, err, errorCodeParsingIndex)
}
