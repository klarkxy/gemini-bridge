//go:build windows

package bridge

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

type peerQueryFunc func(handle uintptr) (pid uint32, imagePath string, userSID string, isAppContainer bool, err error)

type windowsPeerVerifier struct {
	mu                 sync.RWMutex
	expectedGBPath     string
	expectedGBIdentity string
	expectedUserSID    string
	query              peerQueryFunc
	identityFn         func(path string) (string, error)
}

func newWindowsPeerVerifier(expectedGBPath, expectedGBIdentity string) PeerVerifier {
	sid, _ := currentUserSID()
	return &windowsPeerVerifier{
		expectedGBPath:     normalizePeerPath(expectedGBPath),
		expectedGBIdentity: expectedGBIdentity,
		expectedUserSID:    sid,
		query:              queryPeerProcess,
		identityFn:         FileIdentity,
	}
}

func normalizePeerPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(stripWinDevicePrefix(p))
}

func (v *windowsPeerVerifier) setExpectedGB(path, identity string) {
	v.mu.Lock()
	v.expectedGBPath = normalizePeerPath(path)
	v.expectedGBIdentity = identity
	v.mu.Unlock()
}

// VerifyData requires the connector to be the installed gb.exe image with an
// unchanged program identity.
func (v *windowsPeerVerifier) VerifyData(handle uintptr) (PeerIdentity, error) {
	pid, img, sid, isAC, err := v.query(handle)
	if err != nil {
		return PeerIdentity{}, fmt.Errorf("%w: query peer process: %v", ErrPeerRejected, err)
	}
	peer := PeerIdentity{PID: pid, ImagePath: normalizePeerPath(img), UserSID: sid, IsAppContainer: isAC}
	v.mu.RLock()
	expPath, expIdent := v.expectedGBPath, v.expectedGBIdentity
	v.mu.RUnlock()
	if expPath == "" {
		return peer, fmt.Errorf("%w: gb client is not installed (auth.client_path is empty)", ErrPeerRejected)
	}
	if !strings.EqualFold(peer.ImagePath, expPath) {
		return peer, fmt.Errorf("%w: unexpected client image %q (expected %q)", ErrPeerRejected, peer.ImagePath, expPath)
	}
	if expIdent != "" {
		current, ierr := v.identityFn(peer.ImagePath)
		if ierr != nil {
			return peer, fmt.Errorf("%w: cannot identify client image: %v", ErrPeerRejected, ierr)
		}
		if current != expIdent {
			return peer, fmt.Errorf("%w: installed client identity changed; reinstall gb.exe", ErrPeerRejected)
		}
	}
	return peer, nil
}

// VerifyAdmin requires a non-AppContainer process running as the current user.
func (v *windowsPeerVerifier) VerifyAdmin(handle uintptr) (PeerIdentity, error) {
	pid, img, sid, isAC, err := v.query(handle)
	if err != nil {
		return PeerIdentity{}, fmt.Errorf("%w: query peer process: %v", ErrPeerRejected, err)
	}
	peer := PeerIdentity{PID: pid, ImagePath: normalizePeerPath(img), UserSID: sid, IsAppContainer: isAC}
	if isAC {
		return peer, fmt.Errorf("%w: AppContainer processes may not use the admin pipe", ErrPeerRejected)
	}
	v.mu.RLock()
	exp := v.expectedUserSID
	v.mu.RUnlock()
	if exp == "" || sid != exp {
		return peer, fmt.Errorf("%w: admin client user mismatch", ErrPeerRejected)
	}
	return peer, nil
}

func queryPeerProcess(handle uintptr) (pid uint32, imagePath string, userSID string, isAppContainer bool, err error) {
	if err := windows.GetNamedPipeClientProcessId(windows.Handle(handle), &pid); err != nil {
		return 0, "", "", false, err
	}
	ph, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return pid, "", "", false, err
	}
	defer windows.CloseHandle(ph)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if qerr := windows.QueryFullProcessImageName(ph, 0, &buf[0], &size); qerr != nil {
		buf = make([]uint16, 4096)
		size = uint32(len(buf))
		if qerr2 := windows.QueryFullProcessImageName(ph, 0, &buf[0], &size); qerr2 != nil {
			return pid, "", "", false, qerr2
		}
	}
	imagePath = windows.UTF16ToString(buf[:size])
	var tok windows.Token
	if err := windows.OpenProcessToken(ph, windows.TOKEN_QUERY, &tok); err != nil {
		return pid, imagePath, "", false, err
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil || u.User.Sid == nil {
		return pid, imagePath, "", false, fmt.Errorf("get peer token user: %v", err)
	}
	userSID = u.User.Sid.String()
	ac, err := tokenIsAppContainer(tok)
	if err != nil {
		return pid, imagePath, userSID, false, err
	}
	return pid, imagePath, userSID, ac, nil
}

const tokenIsAppContainerClass = 29

func tokenIsAppContainer(tok windows.Token) (bool, error) {
	var val uint32
	var ret uint32
	if err := windows.GetTokenInformation(tok, tokenIsAppContainerClass, (*byte)(unsafe.Pointer(&val)), 4, &ret); err != nil {
		return false, err
	}
	return val != 0, nil
}
