package secrets

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/appleton/amber/pkg/common/userconfig"
)

const (
	amberSecretsIndexVersion = 1
	amberIndexDirectoryMode  = 0o700
	amberIndexFileMode       = 0o600
)

type amberSecretsIndex struct {
	Version       int                             `json:"version"`
	SecretsByName map[string]amberSecretIndexItem `json:"secretsByName"`
}

type amberSecretIndexItem struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	UpdatedAt   string `json:"updatedAt"`
}

type amberSecretsIndexStore struct {
	path string
}

func newAmberSecretsIndexStore() *amberSecretsIndexStore {
	return &amberSecretsIndexStore{
		path: filepath.Join(userconfig.StateDirectory(), "helper", "secrets-index.json"),
	}
}

func (s *amberSecretsIndexStore) load() (*amberSecretsIndex, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return newAmberSecretsIndex(), nil
		}
		return nil, fmt.Errorf("%s: failed to read secrets index: %w", errorCodeReadingIndex, err)
	}

	index := &amberSecretsIndex{}
	if err := json.Unmarshal(data, index); err != nil {
		return nil, fmt.Errorf("%s: failed to parse secrets index: %w", errorCodeParsingIndex, err)
	}

	if err := validateAmberSecretsIndex(index); err != nil {
		return nil, err
	}

	return index, nil
}

func (s *amberSecretsIndexStore) save(index *amberSecretsIndex) error {
	if err := validateAmberSecretsIndex(index); err != nil {
		return err
	}

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, amberIndexDirectoryMode); err != nil {
		return fmt.Errorf("failed to create secrets index directory: %w", err)
	}

	if err := os.Chmod(dir, amberIndexDirectoryMode); err != nil {
		return fmt.Errorf("failed to set secrets index directory permissions: %w", err)
	}

	data, err := json.Marshal(index)
	if err != nil {
		return fmt.Errorf("failed to serialize secrets index: %w", err)
	}

	tempFile, err := os.CreateTemp(dir, ".secrets-index-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temporary secrets index file: %w", err)
	}

	tempPath := tempFile.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tempPath)
		}
	}()

	if err := tempFile.Chmod(amberIndexFileMode); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("failed to set temporary secrets index permissions: %w", err)
	}

	if _, err := tempFile.Write(data); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("failed to write temporary secrets index: %w", err)
	}

	if err := tempFile.Sync(); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("failed to sync temporary secrets index: %w", err)
	}

	if err := tempFile.Close(); err != nil {
		return fmt.Errorf("failed to close temporary secrets index: %w", err)
	}

	if err := os.Rename(tempPath, s.path); err != nil {
		return fmt.Errorf("failed to replace secrets index: %w", err)
	}

	if err := os.Chmod(s.path, amberIndexFileMode); err != nil {
		return fmt.Errorf("failed to set secrets index permissions: %w", err)
	}

	success = true
	return nil
}

func newAmberSecretsIndex() *amberSecretsIndex {
	return &amberSecretsIndex{
		Version:       amberSecretsIndexVersion,
		SecretsByName: map[string]amberSecretIndexItem{},
	}
}

func validateAmberSecretsIndex(index *amberSecretsIndex) error {
	if index == nil {
		return fmt.Errorf("%s: secrets index is nil", errorCodeParsingIndex)
	}

	if index.Version != amberSecretsIndexVersion {
		return fmt.Errorf("%s: unsupported secrets index version %d", errorCodeParsingIndex, index.Version)
	}

	if index.SecretsByName == nil {
		index.SecretsByName = map[string]amberSecretIndexItem{}
	}

	return nil
}
