package bridge

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// NewSecretStore returns the platform secret store rooted at dir.
func NewSecretStore(dir string) SecretStore {
	return newPlatformSecretStore(dir)
}

const secretFileMagic = "GBSEC1\n"

// fileSecretStore stores DPAPI-protected blobs as files with owner-only ACLs.
type fileSecretStore struct {
	dir string
	mu  sync.Mutex
}

func (f *fileSecretStore) secretPath(ref string) (string, error) {
	if !ValidSecretRef(ref) {
		return "", fmt.Errorf("invalid secret ref %q", ref)
	}
	return filepath.Join(f.dir, ref+".sec"), nil
}

func (f *fileSecretStore) Get(ref string) (string, error) {
	p, err := f.secretPath(ref)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", ErrSecretNotFound
		}
		return "", fmt.Errorf("read secret %s: %w", ref, err)
	}
	if !strings.HasPrefix(string(data), secretFileMagic) {
		return "", fmt.Errorf("secret %s has invalid format", ref)
	}
	blob := data[len(secretFileMagic):]
	plain, err := dpapiUnprotect(blob)
	if err != nil {
		return "", fmt.Errorf("decrypt secret %s: %w", ref, err)
	}
	return string(plain), nil
}

func (f *fileSecretStore) Set(ref, value string) error {
	p, err := f.secretPath(ref)
	if err != nil {
		return err
	}
	if value == "" {
		return fmt.Errorf("secret %s value is empty", ref)
	}
	blob, err := dpapiProtect([]byte(value))
	if err != nil {
		return fmt.Errorf("encrypt secret %s: %w", ref, err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return fmt.Errorf("create secret dir: %w", err)
	}
	payload := append([]byte(secretFileMagic), blob...)
	tmp, err := os.CreateTemp(f.dir, ".secret-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp secret: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp secret: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp secret: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp secret: %w", err)
	}
	if err := protectFileOwnerOnly(tmpName); err != nil {
		return fmt.Errorf("protect secret ACL: %w", err)
	}
	if err := os.Rename(tmpName, p); err != nil {
		return fmt.Errorf("store secret %s: %w", ref, err)
	}
	cleanup = false
	_ = os.Chmod(p, 0o600)
	return nil
}

func (f *fileSecretStore) Delete(ref string) error {
	p, err := f.secretPath(ref)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (f *fileSecretStore) Exists(ref string) bool {
	p, err := f.secretPath(ref)
	if err != nil {
		return false
	}
	_, err = os.Stat(p)
	return err == nil
}

// GenerateToken creates a cryptographically random data-plane token. Failure
// is reported as an error; there is no time-based fallback.
func GenerateToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return "gbt_" + hex.EncodeToString(b[:]), nil
}

// GenerateJobID creates a 128-bit hex job id.
func GenerateJobID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate job id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// PrincipalForToken derives the stable caller principal for a token.
func PrincipalForToken(token string) string {
	sum := sha256.Sum256([]byte("gemini-bridge-principal:" + token))
	return hex.EncodeToString(sum[:8])
}

// MaskToken returns a display-safe masked form of a token.
func MaskToken(token string) string {
	t := strings.TrimSpace(token)
	if t == "" {
		return "(not set)"
	}
	runes := []rune(t)
	if len(runes) <= 8 {
		return strings.Repeat("•", len(runes))
	}
	return string(runes[:4]) + "••••••••" + string(runes[len(runes)-4:])
}

// ValidateCustomToken validates a user-supplied token.
func ValidateCustomToken(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "", errors.New("token must not be empty")
	}
	if len(t) < MinTokenLength {
		return "", fmt.Errorf("token length must be at least %d characters", MinTokenLength)
	}
	if strings.ContainsAny(t, " \t\r\n") {
		return "", errors.New("token must not contain whitespace")
	}
	return t, nil
}

// EnsureSecret creates a random token secret if it does not exist and returns
// its value plus whether it was newly created.
func EnsureSecret(store SecretStore, ref string) (value string, created bool, err error) {
	if store == nil {
		return "", false, errors.New("secret store is nil")
	}
	existing, gerr := store.Get(ref)
	if gerr == nil {
		return existing, false, nil
	}
	if !errors.Is(gerr, ErrSecretNotFound) {
		return "", false, gerr
	}
	tok, terr := GenerateToken()
	if terr != nil {
		return "", false, terr
	}
	if serr := store.Set(ref, tok); serr != nil {
		return "", false, serr
	}
	return tok, true, nil
}
