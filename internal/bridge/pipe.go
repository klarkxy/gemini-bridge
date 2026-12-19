package bridge

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// ErrPipeUnavailable marks a failure to connect to a pipe before any request
// bytes were written (for example, the service is not running). Errors after a
// connection was established are deliberately not wrapped with it: the request
// may have reached the service and must not be replayed offline.
var ErrPipeUnavailable = errors.New("pipe unavailable")

// IsPipeUnavailable reports whether err happened while dialing the pipe, before
// any request bytes were sent.
func IsPipeUnavailable(err error) bool {
	return errors.Is(err, ErrPipeUnavailable)
}

// readLineLimited reads one newline-terminated line up to max bytes with a
// timeout, without consuming more than max+2 bytes from the stream.
func readLineLimited(r io.Reader, max int, timeout time.Duration) ([]byte, error) {
	type res struct {
		line []byte
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		// Read in bounded chunks aligned with the pipe buffer; the accumulated
		// line is still strictly capped by max+2 below.
		bufSize := max + 2
		if bufSize > 64*1024 {
			bufSize = 64 * 1024
		}
		if bufSize < 16*1024 {
			bufSize = 16 * 1024
		}
		br := bufio.NewReaderSize(r, bufSize)
		var buf []byte
		for {
			chunk, err := br.ReadSlice('\n')
			if len(buf)+len(chunk) > max+2 {
				ch <- res{nil, fmt.Errorf("line exceeds %d bytes", max)}
				return
			}
			buf = append(buf, chunk...)
			if err == nil {
				break
			}
			if errors.Is(err, bufio.ErrBufferFull) {
				continue
			}
			if errors.Is(err, io.EOF) {
				break
			}
			ch <- res{nil, err}
			return
		}
		ch <- res{bytes.TrimRight(buf, "\r\n"), nil}
	}()
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case rr := <-ch:
		return rr.line, rr.err
	case <-timer.C:
		return nil, errors.New("pipe read timed out")
	}
}

func writeWithTimeout(w io.Writer, data []byte, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	done := make(chan error, 1)
	go func() {
		_, err := w.Write(data)
		done <- err
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return errors.New("pipe write timed out")
	}
}

// ExchangePipeRaw sends one JSON line to a Named Pipe and returns the response
// line. readTimeout bounds the wait for the full response (use wait + slack for
// long-poll job.wait calls).
func ExchangePipeRaw(pipeName string, payload []byte, readTimeout time.Duration) ([]byte, error) {
	if readTimeout <= 0 {
		readTimeout = 5 * time.Second
	}
	conn, err := DialPipe(pipeName, 2*time.Second)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrPipeUnavailable, err)
	}
	defer conn.Close()
	line := append(append([]byte(nil), payload...), '\n')
	if err := writeWithTimeout(conn, line, 5*time.Second); err != nil {
		return nil, fmt.Errorf("write pipe: %w", err)
	}
	resp, err := readLineLimited(conn, MaxResponseBytes+64*1024, readTimeout)
	if err != nil {
		return nil, fmt.Errorf("read pipe: %w", err)
	}
	return resp, nil
}

// ExchangePipe marshals req as JSON and performs a single request/response.
func ExchangePipe(pipeName string, req any, readTimeout time.Duration) ([]byte, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	return ExchangePipeRaw(pipeName, payload, readTimeout)
}

// DecodeProtocolResponse parses a response line into ProtocolResponse.
func DecodeProtocolResponse(raw []byte) (*ProtocolResponse, error) {
	var resp ProtocolResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	return &resp, nil
}
