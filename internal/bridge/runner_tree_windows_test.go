//go:build windows

package bridge

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func readPIDFile(path string) (uint32, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 32)
	if err != nil {
		return 0, err
	}
	return uint32(n), nil
}

func waitPIDFiles(t *testing.T, dir string, names []string, timeout time.Duration) map[string]uint32 {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		out := map[string]uint32{}
		ready := true
		for _, name := range names {
			pid, err := readPIDFile(filepath.Join(dir, name))
			if err != nil || pid == 0 {
				ready = false
				break
			}
			out[name] = pid
		}
		if ready {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for helper pid files in %s: got %v", dir, out)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitAllExited(t *testing.T, pids map[string]uint32, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		allDead := true
		for name, pid := range pids {
			if processAlive(pid) {
				allDead = false
				break
			}
			_ = name
		}
		if allDead {
			return
		}
		if time.Now().After(deadline) {
			for name, pid := range pids {
				if processAlive(pid) {
					t.Logf("still alive: %s pid=%d", name, pid)
				}
			}
			t.Fatalf("process tree not fully reclaimed within %s", timeout)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func cleanupPIDs(pids map[string]uint32) {
	for _, pid := range pids {
		if processAlive(pid) {
			if p, err := os.FindProcess(int(pid)); err == nil {
				_ = p.Kill()
			}
		}
	}
}

// Assign failure must fail closed: the started process is terminated and
// exec_failed is returned instead of running an unmanaged process tree.
func TestJobObjectAssignFailureFailsClosed(t *testing.T) {
	oldAssign := assignJobObjectFn
	t.Cleanup(func() { assignJobObjectFn = oldAssign })

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid.txt")
	assignJobObjectFn = func(jo *jobObject, pid uint32) bool {
		// Wait until the child is running so the failure path is exercised on
		// a live process.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(pidFile); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return false
	}
	res := runCLIProcess(context.Background(), os.Args[0],
		[]string{"-test.run=^TestCLIHelperProcess$", "--", "pidfile", pidFile, "15000"},
		dir, func(byte, []byte) {})
	if res.ErrCode != ErrCodeExecFailed || !strings.Contains(res.ErrMsg, "job object") {
		t.Fatalf("assign failure must return exec_failed/job object: %+v", res)
	}
	pid, err := readPIDFile(pidFile)
	if err != nil {
		t.Fatalf("helper pid file missing: %v", err)
	}
	defer cleanupPIDs(map[string]uint32{"helper": pid})
	waitAllExited(t, map[string]uint32{"helper": pid}, 3*time.Second)
}

// Job object creation failure must refuse execution before starting anything.
func TestJobObjectCreationFailureRefusesExecution(t *testing.T) {
	oldNew := newJobObjectFn
	t.Cleanup(func() { newJobObjectFn = oldNew })
	newJobObjectFn = func() (*jobObject, error) { return nil, errors.New("simulated CreateJobObject failure") }

	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid.txt")
	res := runCLIProcess(context.Background(), os.Args[0],
		[]string{"-test.run=^TestCLIHelperProcess$", "--", "pidfile", pidFile, "5000"},
		dir, func(byte, []byte) {})
	if res.ErrCode != ErrCodeExecFailed || !strings.Contains(res.ErrMsg, "job object") {
		t.Fatalf("job object creation failure must return exec_failed: %+v", res)
	}
	if _, err := os.Stat(pidFile); err == nil {
		t.Fatalf("process must not start when the job object cannot be created")
	}
}

// Cancelling a job must reclaim the full three-level process tree
// (root -> child -> grandchild).
func TestJobObjectCancelReclaimsThreeLevelTree(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan RunResult, 1)
	go func() {
		done <- runCLIProcess(ctx, os.Args[0],
			[]string{"-test.run=^TestCLIHelperProcess$", "--", "tree", dir},
			dir, func(byte, []byte) {})
	}()
	pids := waitPIDFiles(t, dir, []string{"root.pid", "child1.pid", "child2.pid"}, 15*time.Second)
	defer cleanupPIDs(pids)
	for name, pid := range pids {
		if !processAlive(pid) {
			t.Fatalf("%s pid=%d exited before cancellation", name, pid)
		}
	}
	start := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(6 * time.Second):
		t.Fatal("runCLIProcess did not return after cancel")
	}
	if elapsed := time.Since(start); elapsed > 6*time.Second {
		t.Fatalf("cancel took too long: %s", elapsed)
	}
	waitAllExited(t, pids, 5*time.Second)
}

// Timeout must also reclaim the full three-level process tree.
func TestJobObjectTimeoutReclaimsThreeLevelTree(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan RunResult, 1)
	go func() {
		done <- runCLIProcess(ctx, os.Args[0],
			[]string{"-test.run=^TestCLIHelperProcess$", "--", "tree", dir},
			dir, func(byte, []byte) {})
	}()
	pids := waitPIDFiles(t, dir, []string{"root.pid", "child1.pid", "child2.pid"}, 4*time.Second)
	defer cleanupPIDs(pids)
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("runCLIProcess did not return after timeout")
	}
	if ctx.Err() == nil {
		t.Fatal("context was not timed out")
	}
	waitAllExited(t, pids, 5*time.Second)
}
