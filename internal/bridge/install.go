package bridge

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	GBExeName   = "gb.exe"
	GBTokenName = "gb.token"
)

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ResolveGBSource locates gb.exe next to the current executable only (no CWD
// search, no arbitrary directory lookup).
func ResolveGBSource() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve executable: %w", err)
	}
	src := filepath.Join(filepath.Dir(exe), GBExeName)
	info, err := os.Stat(src)
	if err != nil || info.IsDir() {
		return "", fmt.Errorf("%s not found next to the host executable (%s)", GBExeName, src)
	}
	return src, nil
}

// InstallGBCLIFromTo atomically copies src to dst and applies/verifies the
// AppContainer-readable ACL. It returns the installed identity.
func InstallGBCLIFromTo(src, dst string) (string, error) {
	srcInfo, err := os.Stat(src)
	if err != nil || srcInfo.IsDir() {
		return "", fmt.Errorf("gb source is missing: %s", src)
	}
	if IsShellWrapperExt(src) || IsShellWrapperExt(dst) {
		return "", fmt.Errorf("gb client must be a native executable, not a shell wrapper")
	}
	sid, err := currentUserSID()
	if err != nil {
		return "", fmt.Errorf("resolve current user SID: %w", err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", src, err)
	}
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create install dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".gb-install-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp client: %w", err)
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := setFileSDDL(name, ClientExeSDDL(sid)); err != nil {
		return "", fmt.Errorf("set client ACL: %w", err)
	}
	if err := os.Rename(name, dst); err != nil {
		return "", fmt.Errorf("install client %s: %w", dst, err)
	}
	cleanup = false
	_ = os.Chmod(dst, 0o755)
	hasPkg, err := aclHasSID(dst, AppContainerPackagesSID)
	if err != nil {
		return "", fmt.Errorf("verify client ACL: %w", err)
	}
	if !hasPkg {
		return "", fmt.Errorf("verify client ACL failed: AppContainer SID missing from %s", dst)
	}
	ident, err := FileIdentity(dst)
	if err != nil {
		return "", fmt.Errorf("identify installed client: %w", err)
	}
	srcIdent, err := FileIdentity(src)
	if err != nil {
		return "", fmt.Errorf("identify source client: %w", err)
	}
	if ident != srcIdent {
		return "", fmt.Errorf("installed client identity mismatch")
	}
	return ident, nil
}

// TokenFilePath returns the deployed token path inside the install dir.
func TokenFilePath(installDir string) string {
	return filepath.Join(installDir, GBTokenName)
}

// WriteTokenFile atomically writes the data-plane token readable by the
// current user and the AppContainer package, then verifies content and ACL.
func WriteTokenFile(path, token string) error {
	if strings.TrimSpace(token) == "" {
		return errors.New("refusing to write empty token")
	}
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gb-token-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write([]byte(token + "\n")); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	if err := setFileSDDL(name, TokenFileSDDL(sid)); err != nil {
		return fmt.Errorf("set token ACL: %w", err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("write token file: %w", err)
	}
	cleanup = false
	_ = os.Chmod(path, 0o600)
	got, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("verify token file: %w", err)
	}
	if strings.TrimSpace(string(got)) != token {
		return errors.New("token file content verification failed")
	}
	hasPkg, err := aclHasSID(path, AppContainerPackagesSID)
	if err != nil {
		return fmt.Errorf("verify token ACL: %w", err)
	}
	if !hasPkg {
		return errors.New("token file ACL verification failed: AppContainer SID missing")
	}
	return nil
}

// RemoveTokenFile deletes the deployed token file and verifies it is gone.
func RemoveTokenFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove token file: %w", err)
	}
	if _, err := os.Stat(path); err == nil {
		return errors.New("token file still exists after removal")
	}
	return nil
}

// FindExecutableName returns the base name of an executable path.
func FindExecutableName(path string) string {
	return filepath.Base(path)
}
