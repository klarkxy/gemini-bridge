//go:build !windows

package bridge

import "errors"

type rejectingVerifier struct{}

func newWindowsPeerVerifier(clients []AuthClient) PeerVerifier {
	return rejectingVerifier{}
}

func (rejectingVerifier) VerifyData(handle uintptr) (PeerIdentity, error) {
	return PeerIdentity{}, errors.New("peer verification is only supported on Windows")
}

func (rejectingVerifier) VerifyAdmin(handle uintptr) (PeerIdentity, error) {
	return PeerIdentity{}, errors.New("peer verification is only supported on Windows")
}
