package bridge

import (
	"errors"
	"sync"
)

// PeerIdentity describes the verified connecting process of a pipe client.
type PeerIdentity struct {
	PID            uint32 `json:"pid"`
	ImagePath      string `json:"image_path"`
	UserSID        string `json:"user_sid"`
	IsAppContainer bool   `json:"is_app_container"`
}

// ErrPeerRejected is wrapped by all peer verification failures.
var ErrPeerRejected = errors.New("peer rejected")

// PeerVerifier verifies the connecting process of a named pipe handle.
type PeerVerifier interface {
	VerifyData(handle uintptr) (PeerIdentity, error)
	VerifyAdmin(handle uintptr) (PeerIdentity, error)
}

// FakeVerifier is a test double. Production always uses the platform verifier.
type FakeVerifier struct {
	mu         sync.Mutex
	DataErr    error
	DataPeer   PeerIdentity
	AdminErr   error
	AdminPeer  PeerIdentity
	DataCalls  int
	AdminCalls int
}

func (f *FakeVerifier) VerifyData(handle uintptr) (PeerIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.DataCalls++
	return f.DataPeer, f.DataErr
}

func (f *FakeVerifier) VerifyAdmin(handle uintptr) (PeerIdentity, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.AdminCalls++
	return f.AdminPeer, f.AdminErr
}
