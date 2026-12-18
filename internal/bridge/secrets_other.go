//go:build !windows

package bridge

import (
	"errors"
	"fmt"
)

var errUnsupportedPlatformSecret = errors.New("Windows DPAPI secret store is only available on Windows")

func newPlatformSecretStore(dir string) SecretStore {
	return failingSecretStore{}
}

func dpapiProtect(plain []byte) ([]byte, error) {
	return nil, errUnsupportedPlatformSecret
}

func dpapiUnprotect(blob []byte) ([]byte, error) {
	return nil, errUnsupportedPlatformSecret
}

type failingSecretStore struct{}

func (failingSecretStore) Get(ref string) (string, error) {
	return "", errUnsupportedPlatformSecret
}
func (failingSecretStore) Set(ref, value string) error {
	return fmt.Errorf("%w", errUnsupportedPlatformSecret)
}
func (failingSecretStore) Delete(ref string) error {
	return fmt.Errorf("%w", errUnsupportedPlatformSecret)
}
func (failingSecretStore) Exists(ref string) bool { return false }
