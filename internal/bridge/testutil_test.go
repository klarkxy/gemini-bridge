package bridge

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func jid(n int) string { return fmt.Sprintf("%032x", n) }

func intPtr(v int) *int { return &v }

func uniquePipe() string { return fmt.Sprintf(`\\.\pipe\gb-test-%d`, time.Now().UnixNano()) }

func testConfigPath(t *testing.T, mutate func(*Config)) string {
	t.Helper()
	cfg := DefaultConfig()
	cfg.PipeName = uniquePipe()
	if mutate != nil {
		mutate(cfg)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfig(path, cfg); err != nil {
		t.Fatalf("save test config: %v", err)
	}
	return path
}

func openTestService(t *testing.T, mutate func(*Config)) (*Service, *FakeVerifier, string) {
	t.Helper()
	configPath := testConfigPath(t, mutate)
	fv := &FakeVerifier{}
	installDir := filepath.Join(filepath.Dir(configPath), "install")
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: installDir, verifier: fv})
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	t.Cleanup(func() { svc.Stop() })
	return svc, fv, configPath
}

func writeFakeExe(t *testing.T, name, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatalf("write fake exe: %v", err)
	}
	return p
}

// policyEnv is a service configured with one workspace root and a fake CLI exe.
type policyEnv struct {
	svc    *Service
	root   string
	exe    string
	config string
}

func newPolicyEnv(t *testing.T) *policyEnv {
	t.Helper()
	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
	})
	exe := writeFakeExe(t, "fakecli.exe", "fake-cli-binary")
	fv := &FakeVerifier{}
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: fv})
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	t.Cleanup(func() { svc.Stop() })
	return &policyEnv{svc: svc, root: root, exe: exe, config: configPath}
}

func (e *policyEnv) addTool(t *testing.T, id, preset string, single bool) {
	t.Helper()
	if _, err := e.svc.AddTool(ToolAddRequest{ID: id, Executable: e.exe, Preset: preset, SingleCommand: single}); err != nil {
		t.Fatalf("add tool %s: %v", id, err)
	}
}

func (e *policyEnv) enable(t *testing.T, id string) {
	t.Helper()
	if err := e.svc.SetToolEnabled(id, true); err != nil {
		t.Fatalf("enable tool %s: %v", id, err)
	}
}

func (e *policyEnv) policy(t *testing.T, id string, path []string, policy string) {
	t.Helper()
	if err := e.svc.SetToolPolicy(id, path, policy); err != nil {
		t.Fatalf("set policy %s %v=%s: %v", id, path, policy, err)
	}
}

func (e *policyEnv) eval(t *testing.T, tool string, argv []string, cwd string) Verdict {
	t.Helper()
	cfg := e.svc.currentConfig()
	v, _ := e.svc.evaluateCLIByID(cfg, tool, argv, cwd)
	return v
}

// controlRunner is a controllable fake JobRunner for job-center tests.
type controlRunner struct {
	mu      sync.Mutex
	calls   int
	started chan string
	release chan struct{}
	block   bool
	fn      func(ctx context.Context, spec JobSpec, out func(byte, []byte)) RunResult
}

func newControlRunner() *controlRunner {
	return &controlRunner{started: make(chan string, 32), release: make(chan struct{}, 32)}
}

func (r *controlRunner) run(ctx context.Context, spec JobSpec, out func(byte, []byte)) RunResult {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	if r.started != nil {
		select {
		case r.started <- spec.ID:
		case <-time.After(2 * time.Second):
		}
	}
	if r.block {
		select {
		case <-r.release:
		case <-ctx.Done():
			return RunResult{ErrCode: ErrCodeCancelled, ErrMsg: "cancelled by context"}
		}
	}
	if r.fn != nil {
		return r.fn(ctx, spec, out)
	}
	out('o', []byte("ok:"+spec.ID))
	z := 0
	return RunResult{ExitCode: &z}
}

func (r *controlRunner) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func testLimits() Limits {
	lim := DefaultLimits()
	lim.ExecutionTimeoutSecs = 10
	lim.ReviewTimeoutSecs = 60
	return lim
}

func newTestJM(t *testing.T, lim Limits, runner JobRunner) *JobManager {
	t.Helper()
	jm := NewJobManager(lim, runner, nil)
	t.Cleanup(func() { jm.Close() })
	return jm
}

func testSpec(id, session string, argv ...string) JobSpec {
	if session == "" {
		session = "default"
	}
	if len(argv) == 0 {
		argv = []string{"echo"}
	}
	spec := JobSpec{
		ID:         id,
		Session:    session,
		Kind:       "cli",
		Tool:       "t",
		Executable: `C:\fake\tool.exe`,
		Argv:       append([]string{}, argv...),
		Cwd:        `C:\work`,
		Principal:  "p1",
	}
	spec.Digest = ComputeJobDigest(spec)
	return spec
}

func allowVerdict() Verdict {
	return Verdict{Decision: PolicyAllow, Policy: PolicyAllow, Reason: "policy is allow", ResolvedCwd: `C:\work`}
}

func reviewVerdict() Verdict {
	return Verdict{Decision: PolicyReview, Policy: PolicyReview, Reason: "policy is review", ResolvedCwd: `C:\work`}
}

func waitTerminal(t *testing.T, jm *JobManager, id string, timeout time.Duration) JobView {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		v, err := jm.GetAt(id, 0, 0, "p1", true)
		if err == nil && v.Job.Terminal {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("job %s did not become terminal within %s", id, timeout)
	return JobView{}
}

// simpleRunner returns a runner that records calls and completes successfully.
type simpleRunner struct {
	mu    sync.Mutex
	calls int
}

func (r *simpleRunner) run(ctx context.Context, spec JobSpec, out func(byte, []byte)) RunResult {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	out('o', []byte("ok"))
	z := 0
	return RunResult{ExitCode: &z}
}

func (r *simpleRunner) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}
