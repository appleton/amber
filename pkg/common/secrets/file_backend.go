package secrets

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/zalando/go-keyring"
)

type encryptedFiles struct{ dir string }

// Named Amber secrets and opaque service credentials share one encrypted
// transaction, including the name and description metadata.
type fileSecrets struct {
	Named    map[string]namedValue
	Services map[string]map[string]string
}
type namedValue struct{ Value, Description string }

func ensurePrivateDirectory(dir string) error {
	if !filepath.IsAbs(dir) {
		return errors.New("secret store directory must be absolute")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !ownedByDaemon(info) || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("secret store requires a private 0700 directory")
	}
	return nil
}

func readPrivateFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !ownedByDaemon(info) || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("secret store requires private regular files")
	}
	return os.ReadFile(path)
}

// The caller holds the directory lock until both file and directory are synced.
func publishPrivateFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	err = os.Rename(tmp.Name(), path)
	if err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (f encryptedFiles) cipher(create bool) (cipher.AEAD, error) {
	path := filepath.Join(f.dir, "store.key")
	key, err := readPrivateFile(path)
	if errors.Is(err, os.ErrNotExist) && create {
		key = make([]byte, 32)
		rand.Read(key)
		err = publishPrivateFile(path, key)
	}
	if err != nil {
		return nil, fmt.Errorf("read secret store key: %w", err)
	}
	if len(key) != 32 {
		return nil, errors.New("invalid secret store key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// A read and its optional replacement of the entire encrypted file run under
// one cross-process lock. A failed mutation never publishes partial state.
func (f encryptedFiles) access(ctx context.Context, visit func(fileSecrets) (bool, error)) error {
	if err := ensurePrivateDirectory(f.dir); err != nil {
		return err
	}
	unlock, err := lockFileStore(ctx, f.dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	path := filepath.Join(f.dir, "credentials.enc")
	data, err := readPrivateFile(path)
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	state := fileSecrets{Named: make(map[string]namedValue), Services: make(map[string]map[string]string)}
	var aead cipher.AEAD
	aad := []byte("camber-secrets-v1")
	if !missing {
		aead, err = f.cipher(false)
		if err != nil {
			return err
		}
		if len(data) < aead.Overhead() {
			return errors.New("truncated encrypted credentials")
		}
		plain, err := aead.Open(nil, nil, data, aad)
		if err != nil {
			return err
		}
		if json.Unmarshal(plain, &state) != nil || state.Services == nil || state.Named == nil {
			return errors.New("invalid encrypted credential data")
		}
	}
	changed, err := visit(state)
	if err != nil || !changed {
		return err
	}
	if aead == nil {
		aead, err = f.cipher(true)
		if err != nil {
			return err
		}
	}
	plain, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return publishPrivateFile(path, aead.Seal(nil, nil, plain, aad))
}

func (f encryptedFiles) get(ctx context.Context, service, account string) (string, error) {
	var value string
	err := f.access(ctx, func(s fileSecrets) (bool, error) {
		var ok bool
		value, ok = s.Services[service][account]
		if !ok {
			return false, keyring.ErrNotFound
		}
		return false, nil
	})
	return value, err
}

func (f encryptedFiles) set(ctx context.Context, service, account, value string) error {
	return f.access(ctx, func(s fileSecrets) (bool, error) {
		if s.Services[service] == nil {
			s.Services[service] = map[string]string{}
		}
		s.Services[service][account] = value
		return true, nil
	})
}

func (f encryptedFiles) remove(ctx context.Context, service, account string) error {
	return f.access(ctx, func(s fileSecrets) (bool, error) {
		accounts := s.Services[service]
		if _, ok := accounts[account]; !ok {
			return false, keyring.ErrNotFound
		}
		delete(accounts, account)
		if len(accounts) == 0 {
			delete(s.Services, service)
		}
		return true, nil
	})
}

func (f encryptedFiles) Upsert(ctx context.Context, params UpsertSecretParams) error {
	if err := validateUpsertSecret(params); err != nil {
		return err
	}
	name := strings.TrimSpace(params.Name)
	previous := strings.TrimSpace(params.PreviousName)
	return f.access(ctx, func(s fileSecrets) (bool, error) {
		if _, renaming := s.Named[previous]; renaming && previous != name {
			if _, exists := s.Named[name]; exists {
				return false, fmt.Errorf("secret with name %q already exists", name)
			}
			delete(s.Named, previous)
		}
		s.Named[name] = namedValue{Value: params.Value, Description: params.Description}
		return true, nil
	})
}

func (f encryptedFiles) Delete(ctx context.Context, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("secret name is required")
	}
	return f.access(ctx, func(s fileSecrets) (bool, error) {
		_, exists := s.Named[name]
		delete(s.Named, name)
		return exists, nil
	})
}

func (f encryptedFiles) Get(ctx context.Context, name string) (*Secret, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, errors.New("secret name is required")
	}
	var secret *Secret
	err := f.access(ctx, func(s fileSecrets) (bool, error) {
		if item, exists := s.Named[name]; exists {
			secret = &Secret{Name: name, Value: NewSecretValue(item.Value), Description: item.Description, Source: SecretSourceLocal}
		}
		return false, nil
	})
	return secret, err
}

func (f encryptedFiles) List(ctx context.Context) ([]Secret, error) {
	var result []Secret
	err := f.access(ctx, func(s fileSecrets) (bool, error) {
		result = make([]Secret, 0, len(s.Named))
		for name, item := range s.Named {
			result = append(result, Secret{Name: name, Description: item.Description, Source: SecretSourceLocal})
		}
		return false, nil
	})
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, err
}

// Resolve and mutate service aliases in one encrypted-file transaction.
func (f encryptedFiles) getServices(ctx context.Context, services []string, account string) (string, error) {
	var value string
	err := f.access(ctx, func(state fileSecrets) (bool, error) {
		for _, service := range services {
			if v, ok := state.Services[service][account]; ok {
				value = v
				return false, nil
			}
		}
		return false, keyring.ErrNotFound
	})
	return value, err
}

func (f encryptedFiles) setServices(ctx context.Context, services []string, account, value string) error {
	return f.access(ctx, func(state fileSecrets) (bool, error) {
		for _, service := range services {
			if state.Services[service] == nil {
				state.Services[service] = map[string]string{}
			}
			state.Services[service][account] = value
		}
		return true, nil
	})
}

func (f encryptedFiles) removeServices(ctx context.Context, services []string, account string) error {
	return f.access(ctx, func(state fileSecrets) (bool, error) {
		changed := false
		for _, service := range services {
			accounts := state.Services[service]
			if _, ok := accounts[account]; ok {
				delete(accounts, account)
				changed = true
			}
			if len(accounts) == 0 {
				delete(state.Services, service)
			}
		}
		return changed, nil
	})
}
