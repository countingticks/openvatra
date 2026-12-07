package search

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/countingticks/openvatra/core/internal/host"
	"github.com/countingticks/openvatra/core/internal/secret"
)

const (
	secretsDir  = "secrets"
	maxKeyChars = 200
)

// keyPath is where a provider's key lives; Brave's keeps the name it had before there were others.
func (s *Service) keyPath(provider string) string {
	name := "search-" + provider + ".key"
	if provider == "brave" {
		name = "search.key"
	}
	return filepath.Join(s.cfg.Dir, secretsDir, name)
}

// SetKey saves a provider's key, DPAPI-encrypted and owner-only; a key that isn't 1–200 printable ASCII
// characters once trimmed is ErrBadKey, a provider that takes no key ErrKeyProvider.
func (s *Service) SetKey(provider, key string) error {
	if !NeedsKey(provider) {
		return ErrKeyProvider
	}
	key = strings.TrimSpace(key)
	if !validKey(key) {
		return ErrBadKey
	}
	blob, err := secret.Protect([]byte(key))
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(s.cfg.Dir, secretsDir), 0o700); err != nil {
		return err
	}
	if err := host.WritePrivate(s.keyPath(provider), blob); err != nil {
		return err
	}
	s.keys[provider] = key
	return nil
}

func validKey(key string) bool {
	if key == "" || len(key) > maxKeyChars {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

// DeleteKey removes a provider's saved key; none saved is not an error.
func (s *Service) DeleteKey(provider string) error {
	if !NeedsKey(provider) {
		return ErrKeyProvider
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.keyPath(provider)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	s.keys[provider] = ""
	return nil
}

// currentKey is a provider's saved key, read and decrypted once; a file that doesn't decrypt (another user or PC)
// reads as no key, and so does a provider that takes none.
func (s *Service) currentKey(provider string) string {
	if !NeedsKey(provider) {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if key, ok := s.keys[provider]; ok {
		return key
	}
	s.keys[provider] = ""
	blob, err := os.ReadFile(s.keyPath(provider))
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	var plain []byte
	if err == nil {
		plain, err = secret.Unprotect(blob)
	}
	if err != nil || !validKey(string(plain)) {
		s.log.Warn("search key unreadable; save it again")
		return ""
	}
	s.keys[provider] = string(plain)
	return s.keys[provider]
}
