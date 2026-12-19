//go:build windows

package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func startRawPipe(t *testing.T, handler func(ctx context.Context, peer PeerIdentity, raw []byte) []byte) (*pipeServer, string) {
	t.Helper()
	sid, err := currentUserSID()
	if err != nil {
		t.Fatalf("current user SID: %v", err)
	}
	name := uniquePipe()
	ps := newPipeServer(name, DataPipeSDDL(sid),
		func(uintptr) (PeerIdentity, error) { return PeerIdentity{PID: uint32(os.Getpid())}, nil },
		handler,
		func(msg string) []byte {
			return []byte(`{"version":2,"ok":false,"error_code":"unauthorized","error":"denied"}` + "\n")
		})
	if err := ps.Start(); err != nil {
		t.Fatalf("start raw pipe: %v", err)
	}
	t.Cleanup(ps.Stop)
	return ps, name
}

func TestPipeLargeResponsesComplete(t *testing.T) {
	handler := func(ctx context.Context, peer PeerIdentity, raw []byte) []byte {
		s := strings.TrimSpace(string(raw))
		switch {
		case strings.HasPrefix(s, "N:"):
			n, _ := strconv.Atoi(strings.TrimPrefix(s, "N:"))
			return []byte(strings.Repeat("A", n))
		case strings.HasPrefix(s, "C:"):
			n, _ := strconv.Atoi(strings.TrimPrefix(s, "C:"))
			return []byte(strings.Repeat("中文🚀", n))
		case s == "big":
			return []byte(strings.Repeat("B", 512*1024))
		case s == "mid":
			return []byte(strings.Repeat("M", 256*1024))
		case s == "small":
			return []byte("ok")
		}
		return []byte("unknown")
	}
	_, name := startRawPipe(t, handler)

	// The P0 case: responses above the client's former 16 KiB read buffer used
	// to be truncated by DisconnectNamedPipe. Cover several sizes up to the
	// 1 MiB protocol response limit.
	for _, n := range []int{24 * 1024, 64*1024 + 123, 256 * 1024, MaxResponseBytes} {
		raw, err := ExchangePipeRaw(name, []byte(fmt.Sprintf("N:%d", n)), 20*time.Second)
		if err != nil {
			t.Fatalf("response %d bytes: %v", n, err)
		}
		if len(raw) != n {
			t.Fatalf("response %d bytes: got %d bytes", n, len(raw))
		}
		if raw[0] != 'A' || raw[n-1] != 'A' {
			t.Fatalf("response %d bytes: corrupted boundaries", n)
		}
	}
	// Multibyte UTF-8 payload above 16 KiB and 64 KiB.
	repeats := 8000 // 10 bytes per "中文🚀" => 80,000 bytes
	want := strings.Repeat("中文🚀", repeats)
	raw, err := ExchangePipeRaw(name, []byte(fmt.Sprintf("C:%d", repeats)), 20*time.Second)
	if err != nil {
		t.Fatalf("utf8 response: %v", err)
	}
	if string(raw) != want {
		t.Fatalf("utf8 response mismatch: got %d bytes want %d bytes", len(raw), len(want))
	}
}

func TestAdminToolListLargeResponse(t *testing.T) {
	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
	})
	exe := writeFakeExe(t, "fakecli.exe", "fake-cli-binary")
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	presets := []string{"gh", "glab", "git", "docker", "wrangler", "cf", "kubectl", "helm", "cargo", "go", "terraform", "ruff"}
	for _, id := range presets {
		if _, err := svc.AddTool(ToolAddRequest{ID: id, Executable: exe, Preset: id}); err != nil {
			t.Fatalf("add tool %s: %v", id, err)
		}
	}
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	ac, err := NewAdminClient(configPath)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ac.Call("tool.list", nil, 20*time.Second)
	if err != nil {
		t.Fatalf("admin tool.list: %v", err)
	}
	if !resp.OK || len(resp.Tools) != len(presets) {
		t.Fatalf("admin tool.list: ok=%v tools=%d", resp.OK, len(resp.Tools))
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) <= 64*1024 {
		t.Fatalf("expected a large tool.list response (>64 KiB), got %d bytes", len(raw))
	}
	if resp.Tools[len(presets)-1].ID != "ruff" || len(resp.Tools[0].Commands) == 0 {
		t.Fatalf("large tool.list payload truncated or incomplete: last=%q commands=%d", resp.Tools[len(presets)-1].ID, len(resp.Tools[0].Commands))
	}
}

func TestDataPlaneLargeOutputThroughPipe(t *testing.T) {
	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
	})
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Stop)
	if _, err := svc.AddTool(ToolAddRequest{ID: "testbin", Executable: os.Args[0], SingleCommand: true}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetToolPolicy("testbin", nil, PolicyAllow); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetToolEnabled("testbin", true); err != nil {
		t.Fatal(err)
	}
	if err := svc.Start(); err != nil {
		t.Fatal(err)
	}
	pipeName := svc.PipeName()
	token := svc.currentDataToken()
	exchange := func(req ClientRequest) *ProtocolResponse {
		t.Helper()
		raw, xerr := ExchangePipe(pipeName, req, 30*time.Second)
		if xerr != nil {
			t.Fatalf("exchange %s: %v", req.Action, xerr)
		}
		resp, derr := DecodeProtocolResponse(raw)
		if derr != nil {
			t.Fatalf("decode %s: %v", req.Action, derr)
		}
		return resp
	}
	runBig := func(id string, args ...string) string {
		t.Helper()
		argv := append([]string{"-test.run=^TestCLIHelperProcess$", "--", "big"}, args...)
		submit := exchange(ClientRequest{Version: ProtocolVersion, Action: "run", APIKey: token, JobID: id, Tool: "testbin", Argv: argv, Cwd: root, Session: "s"})
		if submit.JobID != id {
			t.Fatalf("submit %s: %+v", id, submit)
		}
		var out strings.Builder
		offset := int64(0)
		deadline := time.Now().Add(30 * time.Second)
		for {
			resp := exchange(ClientRequest{Version: ProtocolVersion, Action: "job.wait", APIKey: token, JobID: id, Offset: offset, WaitSecs: 5})
			if !resp.OK && !resp.Terminal {
				t.Fatalf("job.wait %s: %+v", id, resp)
			}
			out.WriteString(resp.Stdout)
			offset = resp.NextOffset
			if resp.Terminal && !resp.HasMore {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("job %s did not finish paginating", id)
			}
		}
		return out.String()
	}
	// 70,000 bytes of ASCII output; each 32 KiB page response exceeds 16 KiB.
	if got := runBig(jid(1), "70000", "x"); got != strings.Repeat("x", 70000) {
		t.Fatalf("ascii large output mismatch: got %d bytes", len(got))
	}
	// 36,000 bytes of Chinese output exercising UTF-8 page boundaries.
	if got := runBig(jid(2), "12000", "中"); got != strings.Repeat("中", 12000) {
		t.Fatalf("utf8 large output mismatch: got %d bytes", len(got))
	}
}

func TestPipeClientEarlyDisconnectDoesNotBlockServer(t *testing.T) {
	handler := func(ctx context.Context, peer PeerIdentity, raw []byte) []byte {
		s := strings.TrimSpace(string(raw))
		if s == "small" {
			return []byte("ok")
		}
		return []byte(strings.Repeat("B", 512*1024))
	}
	_, name := startRawPipe(t, handler)

	// Client sends a request and closes without reading the large response.
	conn, err := DialPipe(name, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, werr := conn.Write([]byte("big\n")); werr != nil {
		t.Fatalf("write request: %v", werr)
	}
	_ = conn.Close()

	// The server must remain responsive and a normal large response still works.
	start := time.Now()
	raw, err := ExchangePipeRaw(name, []byte("small"), 5*time.Second)
	if err != nil || string(raw) != "ok" {
		t.Fatalf("server after early disconnect: raw=%q err=%v", string(raw), err)
	}
	raw, err = ExchangePipeRaw(name, []byte("big"), 10*time.Second)
	if err != nil {
		t.Fatalf("large response after early disconnect: %v", err)
	}
	if len(raw) != 512*1024 {
		t.Fatalf("large response truncated: got %d bytes", len(raw))
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("server cleanup after early disconnect was slow: %s", elapsed)
	}
}

func TestPipeSlowClientIsBounded(t *testing.T) {
	ps, name := startRawPipe(t, func(ctx context.Context, peer PeerIdentity, raw []byte) []byte {
		return []byte(strings.Repeat("M", 256*1024))
	})
	ps.responseWriteTimeout = 200 * time.Millisecond
	ps.responseDrainTimeout = 200 * time.Millisecond

	// Connect, send a request, and never read the response.
	slow, err := DialPipe(name, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, werr := slow.Write([]byte("mid\n")); werr != nil {
		t.Fatalf("write slow request: %v", werr)
	}
	start := time.Now()
	// Wait past the bounded write/drain timeouts; the server must disconnect the
	// slow client and still serve a normal client promptly.
	time.Sleep(800 * time.Millisecond)
	raw, err := ExchangePipeRaw(name, []byte("mid"), 5*time.Second)
	if err != nil {
		t.Fatalf("request after slow client: %v", err)
	}
	if len(raw) != 256*1024 {
		t.Fatalf("response after slow client truncated: got %d bytes", len(raw))
	}
	if elapsed := time.Since(start); elapsed > 4*time.Second {
		t.Fatalf("slow client blocked server too long: %s", elapsed)
	}
	_ = slow.Close()
}

func TestPipeOverLimitResponseRejectedAndDialClassification(t *testing.T) {
	handler := func(ctx context.Context, peer PeerIdentity, raw []byte) []byte {
		if strings.TrimSpace(string(raw)) == "small" {
			return []byte("ok")
		}
		return []byte(strings.Repeat("C", MaxResponseBytes+128*1024))
	}
	_, name := startRawPipe(t, handler)

	start := time.Now()
	_, err := ExchangePipeRaw(name, []byte("huge"), 10*time.Second)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("over-limit response must be rejected, got err=%v", err)
	}
	if IsPipeUnavailable(err) {
		t.Fatalf("post-connect read error must not be classified as pipe unavailable: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 8*time.Second {
		t.Fatalf("over-limit rejection took too long: %s", elapsed)
	}
	raw, err := ExchangePipeRaw(name, []byte("small"), 5*time.Second)
	if err != nil || string(raw) != "ok" {
		t.Fatalf("server after over-limit response: raw=%q err=%v", string(raw), err)
	}

	// Dial failure (no listener) is the only class eligible for offline fallback.
	_, derr := ExchangePipeRaw(uniquePipe(), []byte("x"), time.Second)
	if derr == nil || !IsPipeUnavailable(derr) {
		t.Fatalf("missing pipe must be classified as unavailable: %v", derr)
	}

	// Direct boundary checks for the line reader.
	if line, lerr := readLineLimited(strings.NewReader(strings.Repeat("a", 100)+"\n"), 100, time.Second); lerr != nil || len(line) != 100 {
		t.Fatalf("line at limit: len=%d err=%v", len(line), lerr)
	}
	if _, lerr := readLineLimited(strings.NewReader(strings.Repeat("a", 300)+"\n"), 100, time.Second); lerr == nil {
		t.Fatal("line over limit must be rejected")
	}
}

// TestNamedPipeClientCloseUnblocksReadWrite is the N1 regression test: a real
// named pipe client whose read or write is blocked must be released promptly by
// Close (Go 1.27.3 cancels pending pipe I/O inside poll.FD.Close), and the
// helper goroutines spawned by readLineLimited / writeWithTimeout must exit.
func TestNamedPipeClientCloseUnblocksReadWrite(t *testing.T) {
	handlerStarted := make(chan struct{}, 8)
	_, name := startRawPipe(t, func(ctx context.Context, peer PeerIdentity, raw []byte) []byte {
		select {
		case handlerStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return []byte(`{"version":2,"ok":true}`)
	})

	// Blocked read.
	conn, err := DialPipe(name, 2*time.Second)
	if err != nil {
		t.Fatalf("dial for read test: %v", err)
	}
	readDone := make(chan error, 1)
	go func() {
		_, rerr := readLineLimited(conn, 64*1024, 30*time.Second)
		readDone <- rerr
	}()
	time.Sleep(100 * time.Millisecond)
	closeStart := time.Now()
	if err := conn.Close(); err != nil {
		t.Fatalf("close after blocked read: %v", err)
	}
	if d := time.Since(closeStart); d > 2*time.Second {
		t.Fatalf("Close blocked %v with a pending read", d)
	}
	select {
	case rerr := <-readDone:
		if rerr == nil {
			t.Fatal("blocked read must fail after close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readLineLimited goroutine did not exit after Close")
	}

	// Blocked write: start the handler (which stops reading), then write far
	// more than the 64 KiB pipe buffer.
	conn2, err := DialPipe(name, 2*time.Second)
	if err != nil {
		t.Fatalf("dial for write test: %v", err)
	}
	if werr := writeWithTimeout(conn2, []byte("hello\n"), 2*time.Second); werr != nil {
		t.Fatalf("small write: %v", werr)
	}
	select {
	case <-handlerStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("server handler did not start")
	}
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- writeWithTimeout(conn2, make([]byte, 1024*1024), 30*time.Second)
	}()
	time.Sleep(100 * time.Millisecond)
	closeStart = time.Now()
	if err := conn2.Close(); err != nil {
		t.Fatalf("close after blocked write: %v", err)
	}
	if d := time.Since(closeStart); d > 2*time.Second {
		t.Fatalf("Close blocked %v with a pending write", d)
	}
	select {
	case werr := <-writeDone:
		if werr == nil {
			t.Fatal("blocked write must fail after close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("writeWithTimeout goroutine did not exit after Close")
	}
}
