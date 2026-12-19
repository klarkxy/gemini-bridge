//go:build windows

package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gemini-bridge/internal/bridge"
	"golang.org/x/sys/windows"
)

func TestCallOfflineFallbackWhenPipeUnavailable(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	g := &globals{configPath: cfgPath, installDir: filepath.Join(dir, "install")}
	resp, err := g.call("arm", nil)
	if err != nil {
		t.Fatalf("offline fallback: %v", err)
	}
	if !resp.OK || resp.Status == nil || !resp.Status.Armed {
		t.Fatalf("offline arm: %+v", resp)
	}
}

func TestCallDoesNotFallbackAfterRequestWritten(t *testing.T) {
	dir := t.TempDir()
	cfg := bridge.DefaultConfig()
	pipeName := fmt.Sprintf(`\\.\pipe\gbctl-test-%d`, time.Now().UnixNano())
	cfg.PipeName = pipeName
	cfgPath := filepath.Join(dir, "config.json")
	if err := bridge.SaveConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	store := bridge.NewSecretStore(filepath.Join(dir, "secrets"))
	if err := store.Set(bridge.DefaultAdminTokenRef, "0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatal(err)
	}
	adminPipe := bridge.AdminPipeName(pipeName)
	namePtr, err := windows.UTF16PtrFromString(adminPipe)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateNamedPipe(namePtr,
		windows.PIPE_ACCESS_DUPLEX,
		windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		4, 64*1024, 64*1024, 0, nil)
	if err != nil {
		t.Fatalf("create fake admin pipe: %v", err)
	}
	var closeOnce sync.Once
	closePipe := func() { closeOnce.Do(func() { _ = windows.CloseHandle(h) }) }
	t.Cleanup(closePipe)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer closePipe()
		_ = windows.ConnectNamedPipe(h, nil)
		buf := make([]byte, 4096)
		var n uint32
		_ = windows.ReadFile(h, buf, &n, nil)
		// Close without writing any response: the client has already written
		// its request, so the read failure is an uncertain transport outcome.
	}()

	g := &globals{configPath: cfgPath, installDir: filepath.Join(dir, "install")}
	resp, err := g.call("arm", nil)
	if err == nil || resp != nil {
		t.Fatalf("expected communication error, got resp=%+v err=%v", resp, err)
	}
	if !strings.Contains(err.Error(), "communication error") {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(err.Error(), "offline fallback") {
		t.Fatalf("must not attempt offline fallback after request was written: %v", err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("fake admin pipe server did not finish")
	}
	// The config must not have been mutated by an offline replay.
	loaded, _, lerr := bridge.LoadConfigFile(cfgPath, store)
	if lerr != nil {
		t.Fatal(lerr)
	}
	if loaded.Armed {
		t.Fatal("offline fallback must not mutate config after an uncertain pipe error")
	}
}

func TestDoctorCommandOfflineReportsMissingSlots(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	g := &globals{configPath: cfgPath, installDir: filepath.Join(dir, "install")}
	resp, err := g.call("doctor", nil)
	if err != nil {
		t.Fatalf("offline doctor: %v", err)
	}
	if resp.OK || resp.ErrorCode != "doctor_failed" {
		t.Fatalf("doctor with no registered slots must fail explicitly: %+v", resp)
	}
	if resp.Doctor == nil || resp.Doctor.OK || len(resp.Doctor.Clients) != 0 || len(resp.Doctor.Issues) == 0 {
		t.Fatalf("doctor report must explain the missing slot registration: %+v", resp.Doctor)
	}
}
