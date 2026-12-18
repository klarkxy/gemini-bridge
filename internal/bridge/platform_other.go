//go:build !windows

package bridge

import (
	"errors"
	"os"
	"path/filepath"
)

// RealPath on non-Windows platforms uses EvalSymlinks.
func RealPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}

func osStat(name string) (os.FileInfo, error) { return os.Stat(name) }

func protectFileOwnerOnly(path string) error { return nil }

func setFileSDDL(path, sddl string) error { return errors.New("ACL SDDL is only supported on Windows") }

func getFileSDDL(path string) (string, error) {
	return "", errors.New("ACL SDDL is only supported on Windows")
}

func currentUserSID() (string, error) { return "", errors.New("user SID is only supported on Windows") }

func aclHasSID(path, sid string) (bool, error) {
	return false, errors.New("ACL verification is only supported on Windows")
}
