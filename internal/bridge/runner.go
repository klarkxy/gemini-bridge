package bridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type streamSink struct {
	stream    byte
	appendOut func(stream byte, p []byte)
}

func (w *streamSink) Write(p []byte) (int, error) {
	if len(p) > 0 && w.appendOut != nil {
		w.appendOut(w.stream, p)
	}
	return len(p), nil
}

// minimalChildEnv builds a minimal environment for child processes. It is a
// whitelist, so bridge credentials (GEMINI_BRIDGE_*) are never inherited.
func minimalChildEnv() []string {
	keep := map[string]bool{
		"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "PATH": true, "PATHEXT": true,
		"TEMP": true, "TMP": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true,
		"PROGRAMW6432": true, "PROGRAMDATA": true, "OS": true, "PROCESSOR_ARCHITECTURE": true,
		"NUMBER_OF_PROCESSORS": true, "COMSPEC": true,
	}
	out := make([]string, 0, 20)
	seen := map[string]bool{}
	for _, kv := range os.Environ() {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		upper := strings.ToUpper(kv[:idx])
		if !keep[upper] || seen[upper] {
			continue
		}
		seen[upper] = true
		out = append(out, kv)
	}
	return out
}

// runCLIProcess executes exe with argv verbatim (no shell) and streams its
// stdout/stderr into appendOut.
func runCLIProcess(ctx context.Context, exe string, argv []string, cwd string, appendOut func(byte, []byte)) RunResult {
	cmd := exec.CommandContext(ctx, exe, argv...)
	cmd.Dir = cwd
	cmd.Env = minimalChildEnv()
	cmd.Stdin = nil
	cmd.Stdout = &streamSink{stream: 'o', appendOut: appendOut}
	cmd.Stderr = &streamSink{stream: 'e', appendOut: appendOut}
	hideWindow(cmd)
	jo := newJobObject()
	if jo != nil {
		cmd.Cancel = func() error {
			jo.terminate(1)
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			return nil
		}
		cmd.WaitDelay = 3 * time.Second
	}
	if err := cmd.Start(); err != nil {
		if jo != nil {
			jo.Close()
		}
		return RunResult{ErrCode: ErrCodeExecFailed, ErrMsg: fmt.Sprintf("failed to start %s: %v", filepath.Base(exe), err)}
	}
	if jo != nil {
		jo.assign(uint32(cmd.Process.Pid))
	}
	waitErr := cmd.Wait()
	if jo != nil {
		jo.Close()
	}
	if waitErr == nil {
		z := 0
		return RunResult{ExitCode: &z}
	}
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		code := ee.ExitCode()
		if code < 0 {
			code = 1
		}
		return RunResult{ExitCode: &code}
	}
	if ctx.Err() != nil {
		return RunResult{}
	}
	return RunResult{ErrCode: ErrCodeExecFailed, ErrMsg: fmt.Sprintf("run failed: %v", waitErr)}
}
