//go:build windows

package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pipeBufferSize           = 64 * 1024
	pipeMaxInstances         = 64
	pipeRequestReadTimeout   = 10 * time.Second
	pipeResponseWriteTimeout = 10 * time.Second
	pipeResponseDrainTimeout = 5 * time.Second
	pipeDenyDrainTimeout     = 1 * time.Second
	errnoPipeBusy            = syscall.Errno(231)
	errnoPipeConnected       = syscall.Errno(535)
	errnoNoData              = syscall.Errno(232)
	errnoFileNotFound        = syscall.Errno(2)
)

var (
	modKernel32Pipe    = syscall.NewLazyDLL("kernel32.dll")
	procWaitNamedPipeW = modKernel32Pipe.NewProc("WaitNamedPipeW")
	procPeekNamedPipe  = modKernel32Pipe.NewProc("PeekNamedPipe")
)

// peekPipeAvail performs a non-blocking PeekNamedPipe call on the raw handle.
// It is safe to call concurrently with a pending WriteFile on the same handle
// (unlike a concurrent blocking os.File.Read, which would serialize on the
// poll.FD lock).
func peekPipeAvail(h windows.Handle) (uint32, error) {
	var avail uint32
	r1, _, e := procPeekNamedPipe.Call(uintptr(h), 0, 0, 0, uintptr(unsafe.Pointer(&avail)), 0)
	if r1 == 0 {
		return 0, e
	}
	return avail, nil
}

// watchDisconnect polls the pipe for peer closure and cancels waiters (for
// example job.wait long-polls) without touching the job itself.
func watchDisconnect(ctx context.Context, cancel context.CancelFunc, h windows.Handle) func() {
	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if _, err := peekPipeAvail(h); err != nil {
					cancel()
					return
				}
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(stop) }) }
}

type pipeServer struct {
	name                 string
	sddl                 string
	verify               func(handle uintptr) (PeerIdentity, error)
	handle               func(ctx context.Context, peer PeerIdentity, raw []byte) []byte
	denyLine             func(msg string) []byte
	requestReadTimeout   time.Duration
	responseWriteTimeout time.Duration
	responseDrainTimeout time.Duration
	stopFlag             atomic.Bool
	started              atomic.Bool
	done                 chan struct{}
}

func newPipeServer(name, sddl string, verify func(uintptr) (PeerIdentity, error), handler func(context.Context, PeerIdentity, []byte) []byte, denyLine func(msg string) []byte) *pipeServer {
	return &pipeServer{
		name:                 name,
		sddl:                 sddl,
		verify:               verify,
		handle:               handler,
		denyLine:             denyLine,
		requestReadTimeout:   pipeRequestReadTimeout,
		responseWriteTimeout: pipeResponseWriteTimeout,
		responseDrainTimeout: pipeResponseDrainTimeout,
		done:                 make(chan struct{}),
	}
}

func (p *pipeServer) Start() error {
	sd, err := windows.SecurityDescriptorFromString(p.sddl)
	if err != nil {
		return fmt.Errorf("parse pipe SDDL: %w", err)
	}
	sa := &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}
	first, err := p.createInstance(sa, true)
	if err != nil {
		return fmt.Errorf("create named pipe %s: %w", p.name, err)
	}
	p.started.Store(true)
	go p.serveLoop(first, sa)
	return nil
}

func (p *pipeServer) createInstance(sa *windows.SecurityAttributes, first bool) (windows.Handle, error) {
	namePtr, err := windows.UTF16PtrFromString(p.name)
	if err != nil {
		return 0, err
	}
	openMode := uint32(windows.PIPE_ACCESS_DUPLEX)
	if first {
		openMode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE
	}
	pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | windows.PIPE_REJECT_REMOTE_CLIENTS)
	return windows.CreateNamedPipe(namePtr, openMode, pipeMode, pipeMaxInstances, pipeBufferSize, pipeBufferSize, 0, sa)
}

func (p *pipeServer) serveLoop(first windows.Handle, sa *windows.SecurityAttributes) {
	defer close(p.done)
	h := first
	for {
		if p.stopFlag.Load() {
			_ = windows.CloseHandle(h)
			return
		}
		cerr := windows.ConnectNamedPipe(h, nil)
		if p.stopFlag.Load() {
			_ = windows.CloseHandle(h)
			return
		}
		connected := cerr == nil || errors.Is(cerr, errnoPipeConnected)
		if !connected && !errors.Is(cerr, errnoNoData) {
			_ = windows.CloseHandle(h)
			h = 0
			for h == 0 {
				if p.stopFlag.Load() {
					return
				}
				nh, err := p.createInstance(sa, false)
				if err == nil {
					h = nh
				} else {
					time.Sleep(20 * time.Millisecond)
				}
			}
			continue
		}
		client := h
		var next windows.Handle
		for next == 0 {
			if p.stopFlag.Load() {
				_ = windows.CloseHandle(client)
				return
			}
			nh, err := p.createInstance(sa, false)
			if err == nil {
				next = nh
			} else {
				time.Sleep(10 * time.Millisecond)
			}
		}
		go p.serveClient(client)
		h = next
	}
}

func marshalJSONLine(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"version":2,"ok":false,"status":"invalid","error_code":"invalid_request","error":"marshal failed"}` + "\n")
	}
	return append(b, '\n')
}

// writeResponseAndDrain writes the full response and then waits (bounded)
// until the client has drained it from the pipe. DisconnectNamedPipe discards
// any unread pipe data, so disconnecting right after WriteFile truncates
// responses larger than the client's read buffer. Both waits are bounded so a
// slow or malicious client cannot pin a server goroutine forever.
func (p *pipeServer) writeResponseAndDrain(conn *os.File, h windows.Handle, data []byte, writeTimeout, drainTimeout time.Duration) {
	if writeTimeout <= 0 {
		writeTimeout = pipeResponseWriteTimeout
	}
	if drainTimeout <= 0 {
		drainTimeout = pipeResponseDrainTimeout
	}
	written := make(chan error, 1)
	go func() {
		_, err := conn.Write(data)
		written <- err
	}()
	wt := time.NewTimer(writeTimeout)
	var werr error
	select {
	case werr = <-written:
	case <-wt.C:
		werr = errors.New("pipe write timed out")
		_ = windows.DisconnectNamedPipe(h)
		select {
		case <-written:
		case <-time.After(2 * time.Second):
		}
	}
	wt.Stop()
	if werr != nil {
		return
	}
	// FlushFileBuffers on the server end of a named pipe does not return until
	// the client has read all written data.
	drained := make(chan struct{}, 1)
	go func() {
		_ = windows.FlushFileBuffers(h)
		drained <- struct{}{}
	}()
	dt := time.NewTimer(drainTimeout)
	select {
	case <-drained:
	case <-dt.C:
		_ = windows.DisconnectNamedPipe(h)
		select {
		case <-drained:
		case <-time.After(time.Second):
		}
	}
	dt.Stop()
}

func (p *pipeServer) serveClient(h windows.Handle) {
	conn := os.NewFile(uintptr(h), p.name)
	if conn == nil {
		_ = windows.CloseHandle(h)
		return
	}
	defer conn.Close()
	peer, err := p.verify(uintptr(h))
	if err != nil {
		var line []byte
		if p.denyLine != nil {
			line = p.denyLine(err.Error())
		} else {
			line = marshalJSONLine(map[string]any{"version": ProtocolVersion, "ok": false, "error_code": ErrCodeUnauthorized, "error": "peer verification failed: " + err.Error()})
		}
		p.writeResponseAndDrain(conn, h, line, 2*time.Second, pipeDenyDrainTimeout)
		_ = windows.DisconnectNamedPipe(h)
		return
	}
	raw, rerr := readLineLimited(conn, MaxRequestBytes, p.requestReadTimeout)
	if rerr != nil {
		// The reader goroutine may still be blocked on conn.Read; do not write
		// (os.File serializes concurrent Read/Write on non-pollable handles).
		_ = windows.DisconnectNamedPipe(h)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopWatch := watchDisconnect(ctx, cancel, h)
	defer stopWatch()
	resp := p.handle(ctx, peer, raw)
	if len(resp) == 0 || resp[len(resp)-1] != '\n' {
		resp = append(resp, '\n')
	}
	p.writeResponseAndDrain(conn, h, resp, p.responseWriteTimeout, p.responseDrainTimeout)
	_ = windows.DisconnectNamedPipe(h)
}

// Stop stops the pipe listener and waits briefly for the accept loop to exit.
func (p *pipeServer) Stop() {
	if p == nil || !p.started.Load() {
		return
	}
	if !p.stopFlag.CompareAndSwap(false, true) {
		return
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-p.done:
			return
		default:
		}
		if conn, err := DialPipe(p.name, 100*time.Millisecond); err == nil {
			_ = conn.Close()
		}
		time.Sleep(20 * time.Millisecond)
	}
	select {
	case <-p.done:
	case <-time.After(500 * time.Millisecond):
	}
}

// DialPipe opens a duplex connection to a Windows Named Pipe with retry on
// ERROR_PIPE_BUSY.
func DialPipe(pipeName string, timeout time.Duration) (io.ReadWriteCloser, error) {
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)
	namePtr, err := windows.UTF16PtrFromString(pipeName)
	if err != nil {
		return nil, err
	}
	for {
		h, oerr := windows.CreateFile(
			namePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if oerr == nil {
			return os.NewFile(uintptr(h), pipeName), nil
		}
		if errors.Is(oerr, errnoFileNotFound) {
			return nil, fmt.Errorf("pipe not found: %s", pipeName)
		}
		if !errors.Is(oerr, errnoPipeBusy) {
			return nil, fmt.Errorf("open pipe %s: %w", pipeName, oerr)
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, fmt.Errorf("pipe busy timeout: %s", pipeName)
		}
		waitMs := uint32(rem / time.Millisecond)
		if waitMs < 10 {
			waitMs = 10
		}
		_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(namePtr)), uintptr(waitMs))
	}
}
