//go:build !windows

package bridge

import (
	"context"
	"errors"
	"io"
	"time"
)

type pipeServer struct{}

func newPipeServer(name, sddl string, verify func(uintptr) (PeerIdentity, error), handler func(context.Context, PeerIdentity, []byte) []byte, denyLine func(msg string) []byte) *pipeServer {
	return &pipeServer{}
}

func (p *pipeServer) Start() error {
	return errors.New("named pipes are only supported on Windows")
}

func (p *pipeServer) Stop() {}

// DialPipe is unsupported outside Windows.
func DialPipe(pipeName string, timeout time.Duration) (io.ReadWriteCloser, error) {
	return nil, errors.New("named pipes are only supported on Windows")
}
