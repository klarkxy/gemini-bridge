//go:build windows

package bridge

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
)

// currentUserSID returns the SID of the current process user.
func currentUserSID() (string, error) {
	tok := windows.GetCurrentProcessToken()
	u, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("get token user: %w", err)
	}
	if u.User.Sid == nil {
		return "", fmt.Errorf("token has no user SID")
	}
	return u.User.Sid.String(), nil
}

// setFileSDDL applies a protected DACL from an SDDL string to a file.
func setFileSDDL(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse SDDL: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract DACL: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil); err != nil {
		return fmt.Errorf("set file ACL: %w", err)
	}
	return nil
}

// getFileSDDL returns the SDDL representation of a file's DACL.
func getFileSDDL(path string) (string, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return "", fmt.Errorf("get file ACL: %w", err)
	}
	return sd.String(), nil
}

// sddlAliases maps well-known SIDs that ConvertSecurityDescriptorToString may
// emit as two-letter SDDL aliases (for example S-1-15-2-1 -> AC).
var sddlAliases = map[string][]string{
	"S-1-15-2-1":   {"AC"},
	"S-1-5-18":     {"SY"},
	"S-1-5-32-544": {"BA"},
	"S-1-5-11":     {"AU"},
	"S-1-1-0":      {"WD"},
}

// aclHasSID reports whether the file DACL contains the given SID string.
func aclHasSID(path, sid string) (bool, error) {
	sddl, err := getFileSDDL(path)
	if err != nil {
		return false, err
	}
	return sddlHasSID(sddl, sid), nil
}

func sddlHasSID(sddl, sid string) bool {
	upper := strings.ToUpper(sddl)
	target := strings.ToUpper(sid)
	if strings.Contains(upper, ";"+target+")") {
		return true
	}
	for _, alias := range sddlAliases[target] {
		if strings.Contains(upper, ";"+alias+")") {
			return true
		}
	}
	return false
}

// protectFileOwnerOnly restricts a file to the current user and SYSTEM.
func protectFileOwnerOnly(path string) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	return setFileSDDL(path, fmt.Sprintf("D:P(A;;FA;;;SY)(A;;FA;;;%s)", sid))
}
