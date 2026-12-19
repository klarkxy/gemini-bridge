package bridge

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tamperSameSizeAndMtime(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	repl := bytes.Repeat([]byte("Z"), len(data))
	if bytes.Equal(repl, data) {
		repl = bytes.Repeat([]byte("Y"), len(data))
	}
	if err := os.WriteFile(path, repl, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	info2, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info2.Size() != info.Size() || !info2.ModTime().Equal(info.ModTime()) {
		t.Fatalf("tamper helper did not preserve size/mtime: size %d->%d mtime %v->%v",
			info.Size(), info2.Size(), info.ModTime(), info2.ModTime())
	}
}

func TestR4FreshFileIdentityBlocksCachedStaleHash(t *testing.T) {
	e := newPolicyEnv(t)
	e.addTool(t, "single", "", true)
	e.policy(t, "single", nil, PolicyAllow)
	e.enable(t, "single")

	// Admission and execution-time revalidation: content changes with identical
	// size and mtime; the stat-keyed cache would still return the old digest.
	tamperSameSizeAndMtime(t, e.exe)
	if v := e.eval(t, "single", []string{"x"}, e.root); v.ErrorCode != ErrCodeToolChanged {
		t.Fatalf("admission must reject stale cached identity: %+v", v)
	}

	// SetToolEnabled must use the uncached identity as well.
	exe2 := writeFakeExe(t, "tool2.exe", "fake-cli-binary")
	if _, err := e.svc.AddTool(ToolAddRequest{ID: "tool2", Executable: exe2, SingleCommand: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetToolEnabled("tool2", true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetToolEnabled("tool2", false); err != nil {
		t.Fatal(err)
	}
	tamperSameSizeAndMtime(t, exe2)
	if err := e.svc.SetToolEnabled("tool2", true); err == nil || !strings.Contains(err.Error(), ErrCodeToolChanged) {
		t.Fatalf("enable must reject changed executable identity: %v", err)
	}

	// Level-2 help expansion must verify the uncached identity before probing.
	exe3 := writeFakeExe(t, "tool3.exe", "fake-cli-binary")
	if _, err := e.svc.AddTool(ToolAddRequest{ID: "multi", Executable: exe3}); err != nil {
		t.Fatal(err)
	}
	tamperSameSizeAndMtime(t, exe3)
	if _, err := e.svc.ExpandToolGroup("multi", []string{"deploy"}); err == nil || !strings.Contains(err.Error(), ErrCodeToolChanged) {
		t.Fatalf("expand must reject changed executable identity: %v", err)
	}
}

func TestR2ShortFlagClustersRespectOptionSemantics(t *testing.T) {
	e := newPolicyEnv(t)
	// fd: -x/-X are hard denied, but value-taking short options must not be
	// misclassified as flag clusters.
	e.addTool(t, "fd", "fd", false)
	e.policy(t, "fd", nil, PolicyAllow)
	e.enable(t, "fd")
	for _, argv := range [][]string{
		{"-1x", "calc.exe"},
		{"-Ix=calc.exe"},
		{"-Ixcalc.exe"},
		{"-HIpLsuvx", "calc.exe"},
		{"-sx"},
		{"-ux"},
		{"-x", "calc.exe"},
		{"-X"},
		{"-HIuX"},
	} {
		v := e.eval(t, "fd", argv, e.root)
		if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeDenyFlag || !v.HardDenied {
			t.Fatalf("fd cluster bypass %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"-tx"},        // -t type value "x" (executable filter)
		{"-t", "x"},    // separate value
		{"-1"},         // numeric boolean
		{"-HI"},        // long boolean cluster
		{"-o", "user"}, // owner value
		{"-e", "txt", "pattern"},
		{"-t", "f", "pattern", "."},
	} {
		if v := e.eval(t, "fd", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("fd legitimate args %v must not be blocked: %+v", argv, v)
		}
	}

	// curl: -L/--location redirect following is blocked; attached values that
	// merely contain L remain legal.
	e.addTool(t, "curl", "curl", false)
	e.policy(t, "curl", nil, PolicyAllow)
	e.enable(t, "curl")
	for _, argv := range [][]string{
		{"-L", "https://example.com"},
		{"--location", "https://example.com"},
		{"--location=1", "https://example.com"},
		{"--location-trusted", "https://example.com"},
		{"-sSL", "https://example.com"},
		{"-sL", "https://example.com"},
	} {
		v := e.eval(t, "curl", argv, e.root)
		if v.Decision != PolicyDeny || (v.ErrorCode != ErrCodeDenyFlag && v.ErrorCode != ErrCodeHardDenied) {
			t.Fatalf("curl redirect flag %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"-oL", "https://example.com"},
		{"-dL", "https://example.com"},
		{"-sS", "https://example.com"},
	} {
		if v := e.eval(t, "curl", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("curl legitimate args %v must not be blocked: %+v", argv, v)
		}
	}

	// git: -c is hard denied, but -mc means -m "c".
	e.addTool(t, "git", "git", false)
	e.policy(t, "git", []string{"log"}, PolicyAllow)
	e.policy(t, "git", []string{"commit"}, PolicyAllow)
	e.enable(t, "git")
	if v := e.eval(t, "git", []string{"commit", "-mc"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("git -mc is -m value c: %+v", v)
	}
	if v := e.eval(t, "git", []string{"log", "-sc"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("git -sc cluster must hit -c: %+v", v)
	}
	// "-amc" is -a plus -m with message value "c": -c is not an option here.
	if v := e.eval(t, "git", []string{"commit", "-amc"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("git commit -amc is -m value c: %+v", v)
	}

	// kubectl: -s (server) is hard denied, -oyaml is an output value.
	e.addTool(t, "kubectl", "kubectl", false)
	e.policy(t, "kubectl", []string{"get"}, PolicyAllow)
	e.enable(t, "kubectl")
	for _, argv := range [][]string{
		{"get", "pods", "-oyaml"},
		{"get", "pods", "-o", "yaml"},
		{"get", "pods", "-n", "s"},
	} {
		if v := e.eval(t, "kubectl", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("kubectl legitimate args %v must not be blocked: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"get", "pods", "-s", "https://evil"},
		{"get", "pods", "-so"},
	} {
		if v := e.eval(t, "kubectl", argv, e.root); v.ErrorCode != ErrCodeDenyFlag {
			t.Fatalf("kubectl denied cluster %v: %+v", argv, v)
		}
	}
}

func TestR9GoAndTerraformDoubleDashPathOptions(t *testing.T) {
	e := newPolicyEnv(t)
	outside := t.TempDir()
	e.addTool(t, "go", "go", false)
	e.policy(t, "go", []string{"test"}, PolicyAllow)
	e.policy(t, "go", []string{"build"}, PolicyAllow)
	e.enable(t, "go")
	for _, argv := range [][]string{
		{"build", "--o", filepath.Join(outside, "out.exe")},
		{"build", "--o=" + filepath.Join(outside, "out.exe")},
		{"test", "--C", outside},
		{"test", "--C=" + outside},
		{"test", "--coverprofile=" + filepath.Join(outside, "cov.out")},
	} {
		if v := e.eval(t, "go", argv, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("go double-dash escape %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"build", "--o", filepath.Join(e.root, "out.exe")},
		{"build", "--o=" + filepath.Join(e.root, "out.exe")},
		{"test", "--C=" + e.root},
		{"test", "--coverprofile=" + filepath.Join(e.root, "cov.out")},
	} {
		if v := e.eval(t, "go", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("go double-dash inside %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "go", []string{"build", "--o"}, e.root); v.ErrorCode != ErrCodeInvalidArguments {
		t.Fatalf("go --o missing value: %+v", v)
	}

	for _, id := range []string{"terraform", "tofu"} {
		e.addTool(t, id, id, false)
		e.policy(t, id, []string{"plan"}, PolicyAllow)
		e.enable(t, id)
		for _, argv := range [][]string{
			{"plan", "--chdir=" + outside},
			{"plan", "--chdir", outside},
			{"plan", "--var-file=" + filepath.Join(outside, "x.tfvars")},
			{"plan", "--var-file", filepath.Join(outside, "x.tfvars")},
			{"plan", "--out=" + filepath.Join(outside, "plan.bin")},
		} {
			if v := e.eval(t, id, argv, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
				t.Fatalf("%s double-dash escape %v: %+v", id, argv, v)
			}
		}
		for _, argv := range [][]string{
			{"plan", "--chdir=" + e.root},
			{"plan", "--var-file", filepath.Join(e.root, "x.tfvars")},
		} {
			if v := e.eval(t, id, argv, e.root); v.Decision != PolicyAllow {
				t.Fatalf("%s double-dash inside %v: %+v", id, argv, v)
			}
		}
	}
}

func TestN4SqliteDotCommandsAndSearchPathValidation(t *testing.T) {
	e := newPolicyEnv(t)
	outside := t.TempDir()

	// sqlite3: additional dangerous dot commands; ordinary queries and the
	// ".log"-containing file name must remain usable.
	e.addTool(t, "sqlite3", "sqlite3", false)
	e.policy(t, "sqlite3", nil, PolicyAllow)
	e.enable(t, "sqlite3")
	for _, argv := range [][]string{
		{"db.sqlite", ".once out.txt"},
		{"db.sqlite", ".save copy.db"},
		{"db.sqlite", ".log trace.txt"},
		{"db.sqlite", ".clone other.db"},
		{"db.sqlite", ".excel"},
		{"db.sqlite", "SELECT 1; .once x"},
	} {
		v := e.eval(t, "sqlite3", argv, e.root)
		if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeHardDenied || !v.HardDenied {
			t.Fatalf("sqlite3 dot command %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"db.sqlite", "SELECT 1"},
		{"app.log", "SELECT 1"},
		{"db.sqlite", "SELECT 'x.log'"},
	} {
		if v := e.eval(t, "sqlite3", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("sqlite3 legitimate %v: %+v", argv, v)
		}
	}

	// rg: search paths (positional after pattern, after explicit pattern
	// options, and in --files mode) must stay inside the workspace.
	e.addTool(t, "rg", "rg", false)
	e.policy(t, "rg", nil, PolicyAllow)
	e.enable(t, "rg")
	for _, argv := range [][]string{
		{"pattern", outside},
		{"pattern", `..\outside`},
		{"--files", outside},
		{"-e", "pattern", outside},
		{"-f", filepath.Join(outside, "patterns.txt")},
		{"--file=" + filepath.Join(outside, "patterns.txt")},
		{"--ignore-file", filepath.Join(outside, "ignore"), "pattern", "."},
	} {
		if v := e.eval(t, "rg", argv, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("rg outside %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"pattern"},
		{"pattern", "."},
		{"pattern", e.root},
		{"-t", "go", "pattern"},
		{"-e", `\d+`, "pattern", e.root},
		{"--files", e.root},
		{"-g", "*.go", "pattern", "."},
		// --ignore-file supplies ignore rules, not the pattern: the first
		// positional argument stays the regex (even when it looks like a
		// path) and must not be validated as a workspace path.
		{"--ignore-file", ".rgignore", `/api/v1`, "."},
		{"--ignore-file=.rgignore", `..\.go`, "."},
	} {
		if v := e.eval(t, "rg", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("rg legitimate %v: %+v", argv, v)
		}
	}

	// fd: only positional arguments after the pattern are paths.
	e.addTool(t, "fd", "fd", false)
	e.policy(t, "fd", nil, PolicyAllow)
	e.enable(t, "fd")
	for _, argv := range [][]string{
		{"pattern", outside},
		{"pattern", `..\outside`},
		{"-t", "f", "pattern", outside},
		{"--base-directory", outside, "pattern"},
		{"-C", outside, "pattern"},
		{"--ignore-file", filepath.Join(outside, "ignore"), "pattern", "."},
	} {
		if v := e.eval(t, "fd", argv, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("fd outside %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"pattern"},
		{"pattern", "."},
		{"pattern", e.root},
		{"-t", "f", "pattern", "."},
		{"-tx", "pattern"},
		{"-e", "txt", "pattern", "."},
		{"--base-directory", e.root, "pattern", "."},
	} {
		if v := e.eval(t, "fd", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("fd legitimate %v: %+v", argv, v)
		}
	}
}
