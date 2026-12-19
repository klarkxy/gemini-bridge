package bridge

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestCLIHelperProcess is re-executed as a CLI child via `--` file args.
func TestCLIHelperProcess(t *testing.T) {
	idx := -1
	for i, a := range os.Args {
		if a == "--" {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(os.Args) {
		return
	}
	args := os.Args[idx+1:]
	switch args[0] {
	case "echo":
		t.Log("helper echo")
		writeOut(strings.Join(args[1:], " ") + "\n")
	case "args":
		writeOut(strings.Join(args[1:], "|") + "\n")
	case "stderr":
		_, _ = os.Stderr.WriteString(strings.Join(args[1:], " ") + "\n")
		writeOut("out\n")
	case "fail":
		writeOut("failing\n")
		os.Exit(3)
	case "sleep":
		ms, _ := strconv.Atoi(args[1])
		time.Sleep(time.Duration(ms) * time.Millisecond)
		writeOut("slept\n")
	case "big":
		n, _ := strconv.Atoi(args[1])
		tok := "x"
		if len(args) > 2 {
			tok = args[2]
		}
		writeOut(strings.Repeat(tok, n))
	case "env":
		writeOut("token=" + os.Getenv("GEMINI_BRIDGE_TOKEN") + "\n")
	case "envlist":
		for _, n := range args[1:] {
			writeOut(n + "=" + os.Getenv(n) + "\n")
		}
	case "probeenv":
		// Writes selected env values to a file, then emits valid --help text
		// so probeHelp can be exercised without a real external CLI.
		if len(args) >= 2 {
			var b strings.Builder
			for _, n := range []string{"HTTP_PROXY", "MY_EXTRA", "GIT_TERMINAL_PROMPT", "GH_PROMPT_DISABLED", "GB_PROBE", "GEMINI_BRIDGE_TOKEN", "GOCACHE"} {
				fmt.Fprintf(&b, "%s=%s\n", n, os.Getenv(n))
			}
			_ = os.WriteFile(args[1], []byte(b.String()), 0o600)
		}
		writeOut("Usage: probe\n")
	case "pidfile":
		if len(args) >= 3 {
			_ = os.WriteFile(args[1], []byte(strconv.Itoa(os.Getpid())), 0o600)
			ms, _ := strconv.Atoi(args[2])
			time.Sleep(time.Duration(ms) * time.Millisecond)
		}
	case "tree":
		// Root of a three-level process tree: root -> childtree 1 -> childtree 2.
		if len(args) >= 2 {
			dir := args[1]
			_ = os.WriteFile(filepath.Join(dir, "root.pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
			child := exec.Command(os.Args[0], "-test.run=^TestCLIHelperProcess$", "--", "childtree", dir, "1")
			_ = child.Start()
			time.Sleep(30 * time.Second)
		}
	case "childtree":
		if len(args) >= 3 {
			dir := args[1]
			depth, _ := strconv.Atoi(args[2])
			_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("child%d.pid", depth)), []byte(strconv.Itoa(os.Getpid())), 0o600)
			if depth < 2 {
				next := exec.Command(os.Args[0], "-test.run=^TestCLIHelperProcess$", "--", "childtree", dir, strconv.Itoa(depth+1))
				_ = next.Start()
			}
			time.Sleep(30 * time.Second)
		}
	default:
		writeOut("unknown\n")
	}
	os.Exit(0)
}

// writeOut is separated so testing package output buffering cannot interfere.
func writeOut(s string) {
	_, _ = os.Stdout.WriteString(s)
}

func TestRunCLIProcessArgsEnvAndExitCodes(t *testing.T) {
	cwd := t.TempDir()
	exe := os.Args[0]
	var outBuf, errBuf strings.Builder
	appendOut := func(stream byte, p []byte) {
		if stream == 'e' {
			errBuf.Write(p)
		} else {
			outBuf.Write(p)
		}
	}
	// Args passed verbatim (spaces, flags, unicode).
	argv := []string{"-test.run=^TestCLIHelperProcess$", "--", "args", "a b", "--flag=1", "你好"}
	res := runCLIProcess(context.Background(), exe, argv, cwd, appendOut)
	if res.ErrCode != "" || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("args run: %+v", res)
	}
	if outBuf.String() != "a b|--flag=1|你好\n" {
		t.Fatalf("argv not passed verbatim: %q", outBuf.String())
	}
	// Non-zero exit code preserved.
	outBuf.Reset()
	errBuf.Reset()
	res = runCLIProcess(context.Background(), exe, []string{"-test.run=^TestCLIHelperProcess$", "--", "fail"}, cwd, appendOut)
	if res.ErrCode != "" || res.ExitCode == nil || *res.ExitCode != 3 {
		t.Fatalf("fail run: %+v", res)
	}
	if !strings.Contains(outBuf.String(), "failing") {
		t.Fatalf("stdout=%q", outBuf.String())
	}
	// stderr stream separated.
	outBuf.Reset()
	errBuf.Reset()
	res = runCLIProcess(context.Background(), exe, []string{"-test.run=^TestCLIHelperProcess$", "--", "stderr", "oops"}, cwd, appendOut)
	if res.ErrCode != "" || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("stderr run: %+v", res)
	}
	if !strings.Contains(errBuf.String(), "oops") || !strings.Contains(outBuf.String(), "out") {
		t.Fatalf("streams: out=%q err=%q", outBuf.String(), errBuf.String())
	}
	// Bridge credential env variables are not inherited.
	t.Setenv("GEMINI_BRIDGE_TOKEN", "must-not-leak")
	outBuf.Reset()
	res = runCLIProcess(context.Background(), exe, []string{"-test.run=^TestCLIHelperProcess$", "--", "env"}, cwd, appendOut)
	if res.ErrCode != "" || outBuf.String() != "token=\n" {
		t.Fatalf("env leak: res=%+v out=%q", res, outBuf.String())
	}
	// Missing executable => exec_failed.
	outBuf.Reset()
	res = runCLIProcess(context.Background(), filepathJoinMissing(), nil, cwd, appendOut)
	if res.ErrCode != ErrCodeExecFailed || res.ExitCode != nil {
		t.Fatalf("missing exe: %+v", res)
	}
}

func filepathJoinMissing() string {
	return strings.Join([]string{os.TempDir(), "definitely-missing-gb-cli.exe"}, string(os.PathSeparator))
}

func TestRunCLIProcessTimeoutKillsProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := runCLIProcess(ctx, os.Args[0], []string{"-test.run=^TestCLIHelperProcess$", "--", "sleep", "10000"}, t.TempDir(), func(byte, []byte) {})
	elapsed := time.Since(start)
	if elapsed > 4*time.Second {
		t.Fatalf("timeout kill took too long: %s", elapsed)
	}
	if ctx.Err() == nil {
		t.Fatalf("context was not cancelled")
	}
	_ = res
}
