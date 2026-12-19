package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// recordingRunner is a controllable fake runner that records every execution.
type recordingRunner struct {
	mu    sync.Mutex
	calls int
	specs []JobSpec
	fn    func(ctx context.Context, spec JobSpec, out func(byte, []byte)) (bool, RunResult)
}

func (r *recordingRunner) run(ctx context.Context, spec JobSpec, out func(byte, []byte)) RunResult {
	r.mu.Lock()
	r.calls++
	r.specs = append(r.specs, spec)
	fn := r.fn
	r.mu.Unlock()
	if fn != nil {
		if handled, res := fn(ctx, spec, out); handled {
			return res
		}
	}
	out('o', []byte("ok:"+spec.ID))
	z := 0
	return RunResult{ExitCode: &z}
}

func (r *recordingRunner) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *recordingRunner) Specs() []JobSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]JobSpec(nil), r.specs...)
}

// jobTestEnv is a real Service with a workspace root, default dir and fake
// runner wired for R8 / Issue #4 / #5 service-level tests.
type jobTestEnv struct {
	svc       *Service
	root      string
	dirA      string
	dirB      string
	otherRoot string
	runner    *recordingRunner
}

func newJobTestEnv(t *testing.T) *jobTestEnv {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "workspace")
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatalf("mkdir dirA: %v", err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatalf("mkdir dirB: %v", err)
	}
	otherRoot := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: dirA}
		c.Limits.ExecutionTimeoutSecs = 10
	})
	fv := &FakeVerifier{}
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: fv})
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	t.Cleanup(func() { svc.Stop() })
	rec := &recordingRunner{}
	svc.jobs.runner = rec.run
	return &jobTestEnv{svc: svc, root: root, dirA: dirA, dirB: dirB, otherRoot: otherRoot, runner: rec}
}

func (e *jobTestEnv) addCLITool(t *testing.T, id, policy string) {
	t.Helper()
	if _, err := e.svc.AddTool(ToolAddRequest{ID: id, Executable: os.Args[0], SingleCommand: true}); err != nil {
		t.Fatalf("add tool %s: %v", id, err)
	}
	if err := e.svc.SetToolPolicy(id, nil, policy); err != nil {
		t.Fatalf("set policy %s: %v", id, err)
	}
	if err := e.svc.SetToolEnabled(id, true); err != nil {
		t.Fatalf("enable tool %s: %v", id, err)
	}
}

func (e *jobTestEnv) addMCPForTest(t *testing.T, policy string) {
	t.Helper()
	if err := e.svc.SetSecret("mcp-helper", "1"); err != nil {
		t.Fatalf("set secret helper: %v", err)
	}
	if err := e.svc.SetSecret("mcp-mode", "v1"); err != nil {
		t.Fatalf("set secret mode: %v", err)
	}
	if _, err := e.svc.AddMCPServer(MCPAddRequest{
		ID:         "testsrv",
		Transport:  "stdio",
		Executable: os.Args[0],
		Args:       []string{"-test.run=^TestMCPHelperProcess$"},
		EnvRefs: map[string]string{
			"GB_TEST_MCP_HELPER": "mcp-helper",
			"GB_TEST_MCP_MODE":   "mcp-mode",
		},
	}); err != nil {
		t.Fatalf("add mcp server: %v", err)
	}
	dto, err := e.svc.SetMCPEnabled("testsrv", true)
	if err != nil || !dto.Connected {
		t.Fatalf("enable mcp: err=%v dto=%+v", err, dto)
	}
	if err := e.svc.SetMCPToolPolicy("testsrv", "echo", policy); err != nil {
		t.Fatalf("set mcp policy: %v", err)
	}
}

func (e *jobTestEnv) dataRequest(t *testing.T, payload map[string]any) *ProtocolResponse {
	t.Helper()
	payload["version"] = ProtocolVersion
	payload["api_key"] = e.svc.currentDataToken()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return e.svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, raw)
}

func (e *jobTestEnv) submitCLI(t *testing.T, id, tool, cwd string, argv []string) *ProtocolResponse {
	t.Helper()
	payload := map[string]any{
		"action":  "run",
		"job_id":  id,
		"tool":    tool,
		"argv":    argv,
		"session": "s",
	}
	if cwd != "" {
		payload["cwd"] = cwd
	}
	return e.dataRequest(t, payload)
}

func (e *jobTestEnv) submitMCP(t *testing.T, id, cwd string) *ProtocolResponse {
	t.Helper()
	payload := map[string]any{
		"action":    "call",
		"job_id":    id,
		"server":    "testsrv",
		"tool":      "echo",
		"arguments": map[string]any{"msg": "hi"},
		"session":   "m",
	}
	if cwd != "" {
		payload["cwd"] = cwd
	}
	return e.dataRequest(t, payload)
}

func (e *jobTestEnv) waitJob(t *testing.T, id string) JobDTO {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		dto, err := e.svc.GetJob(id)
		if err == nil && dto.Terminal {
			return dto
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("job %s did not become terminal", id)
	return JobDTO{}
}

func jobRecoverySpec(id, principal, tool, cwdReq, cwd string, argv ...string) JobSpec {
	if len(argv) == 0 {
		argv = []string{"x"}
	}
	spec := JobSpec{
		ID:           id,
		Session:      "s",
		Kind:         "cli",
		Tool:         tool,
		Executable:   `C:\fake\tool.exe`,
		Argv:         append([]string{}, argv...),
		CwdRequested: cwdReq,
		Cwd:          cwd,
		Principal:    principal,
	}
	spec.Digest = ComputeJobDigest(spec)
	return spec
}

func TestR7PrincipalIsolationAndDigestContract(t *testing.T) {
	r := newControlRunner()
	jm := newTestJM(t, testLimits(), r.run)

	// Digest uses Principal and the trimmed original CwdRequested, never the
	// policy-resolved Cwd.
	specA := jobRecoverySpec(jid(1), "p1", "gh", "  C:\\work\\a  ", `C:\resolved\one`, "pr", "list")
	specB := jobRecoverySpec(jid(1), "p1", "gh", "C:\\work\\a", `C:\resolved\two`, "pr", "list")
	if specA.Digest != specB.Digest {
		t.Fatalf("digest changed with policy-resolved cwd or whitespace: %s vs %s", specA.Digest, specB.Digest)
	}
	if v, code := jm.Submit(specA, allowVerdict()); code != "" || v == nil {
		t.Fatalf("submit p1: code=%q", code)
	}
	waitTerminal(t, jm, jid(1), 2*time.Second)
	if r.Calls() != 1 {
		t.Fatalf("calls=%d want 1", r.Calls())
	}
	// Same principal, same normalized request: returns the original job.
	v, code := jm.Submit(specB, allowVerdict())
	if code != "" || v == nil || v.Job.ID != jid(1) {
		t.Fatalf("same-principal retry: code=%q view=%+v", code, v)
	}
	if r.Calls() != 1 {
		t.Fatalf("retry must not re-run: calls=%d", r.Calls())
	}
	// Bound Cwd is not modified by a differing policy-resolved Cwd on retry.
	if v.Job.Cwd != `C:\resolved\one` {
		t.Fatalf("bound cwd changed on retry: %q", v.Job.Cwd)
	}

	// Different principal with the exact same ID must be rejected as conflict
	// BEFORE any digest comparison, leaking no job content.
	specOther := specA
	specOther.Principal = "p2"
	specOther.Digest = specA.Digest // force digest equality to test principal-first ordering
	vOther, code := jm.Submit(specOther, allowVerdict())
	if code != ErrCodeJobConflict {
		t.Fatalf("different principal same id: code=%q want %q", code, ErrCodeJobConflict)
	}
	if vOther != nil {
		t.Fatalf("conflict must not leak existing job view: %+v", vOther)
	}
	if got := jm.List(10, "p2", false); len(got) != 0 {
		t.Fatalf("p2 must not see p1 jobs: %+v", got)
	}
	if got := jm.List(10, "p1", false); len(got) != 1 || got[0].ID != jid(1) {
		t.Fatalf("p1 list changed: %+v", got)
	}
	if r.Calls() != 1 {
		t.Fatalf("conflict must not execute: calls=%d", r.Calls())
	}

	// Same principal + same ID + different request is still a conflict.
	specDiff := specB
	specDiff.Argv = []string{"pr", "view"}
	specDiff.Digest = ComputeJobDigest(specDiff)
	if _, code := jm.Submit(specDiff, allowVerdict()); code != ErrCodeJobConflict {
		t.Fatalf("different argv same id: code=%q", code)
	}
	// Missing CwdRequested (empty) differs from an explicit cwd request.
	specNoReq := jobRecoverySpec(jid(2), "p1", "gh", "", `C:\resolved\one`, "pr", "list")
	if specNoReq.Digest == specA.Digest {
		t.Fatalf("digest must distinguish empty vs explicit CwdRequested")
	}
}

func TestR7ConcurrentRetrySingleExecutionAndCrossPrincipalConflict(t *testing.T) {
	var calls atomic.Int32
	runner := func(ctx context.Context, spec JobSpec, out func(byte, []byte)) RunResult {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		out('o', []byte("ok"))
		z := 0
		return RunResult{ExitCode: &z}
	}
	jm := newTestJM(t, testLimits(), runner)
	base := jobRecoverySpec(jid(1), "p1", "gh", "C:\\work", `C:\work`, "pr", "list")

	const n = 12
	var wg sync.WaitGroup
	errs := make(chan string, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, code := jm.Submit(base, allowVerdict())
			if code != "" || v == nil || v.Job.ID != jid(1) {
				errs <- fmt.Sprintf("code=%q view=%+v", code, v)
			}
		}()
	}
	// Cross-principal concurrent attempts with the same id/digest must all
	// return conflict and never observe the p1 view.
	other := base
	other.Principal = "p2"
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, code := jm.Submit(other, allowVerdict())
			if code != ErrCodeJobConflict || v != nil {
				errs <- fmt.Sprintf("cross principal: code=%q view=%+v", code, v)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatalf("concurrent submit error: %s", msg)
	}
	term := waitTerminal(t, jm, jid(1), 3*time.Second)
	if term.Job.Status != StatusCompleted {
		t.Fatalf("status=%s", term.Job.Status)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("same id concurrent retry executed %d times, want 1", got)
	}
	if got := jm.List(10, "p2", false); len(got) != 0 {
		t.Fatalf("p2 saw jobs: %+v", got)
	}
}

func TestIssue4JobListFilteredAndSince(t *testing.T) {
	r := newControlRunner()
	jm := newTestJM(t, testLimits(), r.run)
	base := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(base.UnixNano())
	jm.now = func() time.Time { return time.Unix(0, clock.Load()) }

	submit := func(id, principal, tool, cwd string, verdict Verdict, at time.Time) {
		t.Helper()
		clock.Store(at.UnixNano())
		spec := jobRecoverySpec(id, principal, tool, cwd, cwd, "x")
		if _, code := jm.Submit(spec, verdict); code != "" {
			t.Fatalf("submit %s: %s", id, code)
		}
	}
	// Order of insertion: id1, id2, id4, id3 (list is newest-insertion first).
	submit(jid(1), "p1", "gh", `C:\work\a`, allowVerdict(), base)
	waitTerminal(t, jm, jid(1), 2*time.Second)
	submit(jid(2), "p1", "git", `C:\work\a`, reviewVerdict(), base.Add(time.Minute))
	submit(jid(4), "p2", "gh", `C:\work\a`, allowVerdict(), base.Add(3*time.Minute))
	waitTerminal(t, jm, jid(4), 2*time.Second)
	r.mu.Lock()
	r.block = true
	r.mu.Unlock()
	submit(jid(3), "p1", "gh", `C:\work\b`, allowVerdict(), base.Add(2*time.Minute))
	select {
	case <-r.started:
	case <-time.After(2 * time.Second):
		t.Fatal("id3 did not start")
	}
	// Make sure id3 is observable as running.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if v, err := jm.GetAt(jid(3), 0, 0, "p1", false); err == nil && v.Job.Status == StatusRunning {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	ids := func(jobs []JobDTO) string {
		out := make([]string, 0, len(jobs))
		for _, j := range jobs {
			out = append(out, j.ID)
		}
		return strings.Join(out, ",")
	}
	check := func(name string, filter JobListFilter, principal string, admin bool, want string) {
		t.Helper()
		got := ids(jm.ListFiltered(filter, principal, admin))
		if got != want {
			t.Fatalf("%s: got [%s] want [%s]", name, got, want)
		}
	}
	check("p1 all", JobListFilter{}, "p1", false, jid(3)+","+jid(2)+","+jid(1))
	check("p2 isolated", JobListFilter{}, "p2", false, jid(4))
	// Limit applies after principal isolation and filters: p2's newer job must
	// not consume p1's limit slot.
	check("p1 limit 1 hides p2", JobListFilter{Limit: 1}, "p1", false, jid(3))
	check("admin limit 2", JobListFilter{Limit: 2}, "", true, jid(3)+","+jid(4))
	check("tool gh p1", JobListFilter{Tool: "gh"}, "p1", false, jid(3)+","+jid(1))
	check("status completed p1", JobListFilter{Status: StatusCompleted}, "p1", false, jid(1))
	check("status pending p1", JobListFilter{Status: StatusPendingReview}, "p1", false, jid(2))
	check("cwd a p1", JobListFilter{Cwd: `C:\work\a`}, "p1", false, jid(2)+","+jid(1))
	check("cwd case-insensitive", JobListFilter{Cwd: `c:\WORK\A`}, "p1", false, jid(2)+","+jid(1))
	check("combined", JobListFilter{Tool: "gh", Status: StatusCompleted, Cwd: `C:\work\a`}, "p1", false, jid(1))
	check("since 30s p1", JobListFilter{Since: base.Add(30 * time.Second)}, "p1", false, jid(3)+","+jid(2))
	check("since 90s p1", JobListFilter{Since: base.Add(90 * time.Second)}, "p1", false, jid(3))
	check("since + pending", JobListFilter{Since: base.Add(30 * time.Second), Status: StatusPendingReview}, "p1", false, jid(2))
	check("since future", JobListFilter{Since: base.Add(24 * time.Hour)}, "p1", false, "")
	check("tool mcp server match", JobListFilter{Tool: "gh", Status: StatusRunning}, "p1", false, jid(3))

	// ParseJobSince accepts RFC3339, date, Unix seconds and durations.
	now := base.Add(2 * time.Hour)
	for _, raw := range []string{"", "2026-03-04T05:06:07Z", "2026-03-04", fmt.Sprint(base.Unix())} {
		if _, err := ParseJobSince(raw, now); err != nil {
			t.Fatalf("ParseJobSince(%q): %v", raw, err)
		}
	}
	if got, err := ParseJobSince("30m", now); err != nil || !got.Equal(now.Add(-30*time.Minute)) {
		t.Fatalf("ParseJobSince(30m)=%v err=%v", got, err)
	}
	if got, err := ParseJobSince("2h", now); err != nil || !got.Equal(now.Add(-2*time.Hour)) {
		t.Fatalf("ParseJobSince(2h)=%v err=%v", got, err)
	}
	if got, err := ParseJobSince("1d", now); err != nil || !got.Equal(now.Add(-24*time.Hour)) {
		t.Fatalf("ParseJobSince(1d)=%v err=%v", got, err)
	}
	for _, bad := range []string{"not-a-time", "-5m", "-1d", "1w"} {
		if _, err := ParseJobSince(bad, now); err == nil {
			t.Fatalf("ParseJobSince(%q) should fail", bad)
		}
	}
	if !ValidJobStatus(StatusPendingReview) || !ValidJobStatus(StatusExpired) || ValidJobStatus("bogus") || ValidJobStatus("ok") {
		t.Fatal("ValidJobStatus mismatch")
	}
}

func TestIssue4IdempotencyKeyMapping(t *testing.T) {
	id1, err := JobIDFromIdempotencyKey("order-123")
	if err != nil {
		t.Fatalf("map key: %v", err)
	}
	if !validJobID(id1) {
		t.Fatalf("mapped id is not a valid 32-hex job id: %q", id1)
	}
	id2, _ := JobIDFromIdempotencyKey("  order-123  ")
	if id1 != id2 {
		t.Fatalf("key mapping not stable: %q vs %q", id1, id2)
	}
	id3, _ := JobIDFromIdempotencyKey("order-124")
	if id3 == id1 {
		t.Fatalf("different keys mapped to same id")
	}
	if _, err := JobIDFromIdempotencyKey(""); err == nil {
		t.Fatal("empty key must be rejected")
	}
	if _, err := JobIDFromIdempotencyKey(strings.Repeat("k", 257)); err == nil {
		t.Fatal("overlong key must be rejected")
	}
}

func TestIssue4ProtocolIdempotencyRetryAndReplay(t *testing.T) {
	env := newJobTestEnv(t)
	env.addCLITool(t, "t", PolicyReview)
	// Switch to Allow for immediate execution.
	if err := env.svc.SetToolPolicy("t", nil, PolicyAllow); err != nil {
		t.Fatal(err)
	}
	idemID, _ := JobIDFromIdempotencyKey("retry-key-1")
	first := env.submitCLI(t, idemID, "t", "", []string{"-c", "v"})
	if first.JobID != idemID || first.ErrorCode != "" {
		t.Fatalf("first submit: %+v", first)
	}
	env.waitJob(t, idemID)
	if env.runner.Calls() != 1 {
		t.Fatalf("calls=%d want 1", env.runner.Calls())
	}
	// Retry with the same id/idempotency key and same request returns the
	// original job without executing again.
	second := env.submitCLI(t, idemID, "t", "", []string{"-c", "v"})
	if second.JobID != idemID || second.ErrorCode != "" {
		t.Fatalf("retry submit: %+v", second)
	}
	if env.runner.Calls() != 1 {
		t.Fatalf("retry re-executed: calls=%d", env.runner.Calls())
	}
	// Same id with a different request conflicts.
	conflict := env.submitCLI(t, idemID, "t", "", []string{"-c", "other"})
	if conflict.ErrorCode != ErrCodeJobConflict || conflict.Status != StatusConflict {
		t.Fatalf("conflicting retry: %+v", conflict)
	}
	// A different key with identical argv is NOT merged: it gets a new job id
	// and executes independently.
	otherID, _ := JobIDFromIdempotencyKey("retry-key-2")
	if otherID == idemID {
		t.Fatal("distinct keys must map to distinct ids")
	}
	other := env.submitCLI(t, otherID, "t", "", []string{"-c", "v"})
	if other.ErrorCode != "" || other.JobID != otherID {
		t.Fatalf("second key submit: %+v", other)
	}
	env.waitJob(t, otherID)
	if env.runner.Calls() != 2 {
		t.Fatalf("distinct idempotency key must run independently: calls=%d", env.runner.Calls())
	}
}

func TestN3JobAuditUsesRealJobID(t *testing.T) {
	env := newJobTestEnv(t)
	env.addCLITool(t, "t", PolicyReview)

	findAudit := func(action, jobID string) *AuditEntry {
		t.Helper()
		for _, e := range env.svc.ListAudit(200) {
			if e.Kind == "job" && e.Action == action && e.JobID == jobID {
				ec := e
				return &ec
			}
		}
		return nil
	}

	// reject
	if resp := env.submitCLI(t, jid(1), "t", "", []string{"x"}); resp.Status != StatusPendingReview {
		t.Fatalf("reject setup: %+v", resp)
	}
	if _, err := env.svc.RejectJob(jid(1)); err != nil {
		t.Fatalf("reject: %v", err)
	}
	entry := findAudit("reject", jid(1))
	if entry == nil {
		t.Fatalf("reject audit entry not keyed by real job id; audit=%+v", env.svc.ListAudit(20))
	}
	if entry.Reason == "" || !strings.Contains(entry.Reason, "status=rejected") || entry.Detail != jid(1) {
		t.Fatalf("unexpected reject audit entry: %+v", entry)
	}

	// cancel
	if resp := env.submitCLI(t, jid(2), "t", "", []string{"x"}); resp.Status != StatusPendingReview {
		t.Fatalf("cancel setup: %+v", resp)
	}
	if _, err := env.svc.CancelJob(jid(2)); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	entry = findAudit("cancel", jid(2))
	if entry == nil || !strings.Contains(entry.Reason, "status=cancelled") {
		t.Fatalf("cancel audit entry: %+v", entry)
	}

	// approve (success)
	if resp := env.submitCLI(t, jid(3), "t", "", []string{"x"}); resp.Status != StatusPendingReview {
		t.Fatalf("approve setup: %+v", resp)
	}
	if _, err := env.svc.ApproveJob(jid(3)); err != nil {
		t.Fatalf("approve: %v", err)
	}
	entry = findAudit("approve", jid(3))
	if entry == nil || !strings.Contains(entry.Reason, "status=") {
		t.Fatalf("approve audit entry: %+v", entry)
	}

	// approve refused by revalidation: error code belongs in reason only, never
	// in the audit job id field.
	if resp := env.submitCLI(t, jid(4), "t", "", []string{"x"}); resp.Status != StatusPendingReview {
		t.Fatalf("approve-fail setup: %+v", resp)
	}
	if err := env.svc.RemoveWorkspaceRoot(env.root); err != nil {
		t.Fatalf("remove root: %v", err)
	}
	dto, err := env.svc.ApproveJob(jid(4))
	if err != nil {
		t.Fatalf("approve refused: err=%v", err)
	}
	if dto.Status != StatusRejected || dto.ErrorCode == "" || dto.ErrorCode == jid(4) {
		t.Fatalf("expected revalidation rejection with error code: %+v", dto)
	}
	entry = findAudit("approve", jid(4))
	if entry == nil {
		t.Fatalf("approve rejection audit not keyed by real job id: %+v", env.svc.ListAudit(20))
	}
	if !strings.Contains(entry.Reason, dto.ErrorCode) || !strings.Contains(entry.Reason, "error_code=") {
		t.Fatalf("error code missing from reason: %+v (code=%s)", entry, dto.ErrorCode)
	}
	for _, e := range env.svc.ListAudit(200) {
		if e.Kind == "job" && e.JobID != "" && e.JobID != jid(1) && e.JobID != jid(2) && e.JobID != jid(3) && e.JobID != jid(4) {
			t.Fatalf("job audit entry has non-job-id key: %+v", e)
		}
	}
}

func TestIssue5OutputTailPage(t *testing.T) {
	b := newOutputBuffer(1000)
	b.append('o', []byte("你好world"))
	cases := []struct {
		n    int
		want string
	}{
		{5, "world"},
		{8, "好world"},
		{9, "你好world"},
		{1, "d"},
		{500, "你好world"},
	}
	for _, tc := range cases {
		p := b.tailPage(tc.n)
		if !utf8Valid(p.Stdout) {
			t.Fatalf("tail(%d) invalid UTF-8: %x", tc.n, p.Stdout)
		}
		if string(p.Stdout) != tc.want {
			t.Fatalf("tail(%d)=%q want %q", tc.n, p.Stdout, tc.want)
		}
		if p.HasMore || p.NextOffset != b.endOffset || p.Offset+int64(len(p.Stdout)) != p.NextOffset {
			t.Fatalf("tail(%d) page offsets: %+v", tc.n, p)
		}
	}
	// Never split the final multi-byte rune even when n < rune width.
	b2 := newOutputBuffer(100)
	b2.append('o', []byte("ab中"))
	for _, n := range []int{1, 2, 3} {
		p := b2.tailPage(n)
		if string(p.Stdout) != "中" || !utf8Valid(p.Stdout) {
			t.Fatalf("tail(%d) rune boundary: %q", n, p.Stdout)
		}
	}
	// Truncated head: tail reports truncated and stays UTF-8 aligned.
	b3 := newOutputBuffer(100)
	b3.append('o', []byte(strings.Repeat("a", 150)+"中"))
	p := b3.tailPage(10)
	if !p.Truncated || !utf8Valid(p.Stdout) || p.NextOffset != b3.endOffset {
		t.Fatalf("truncated tail page: %+v", p)
	}
	if !strings.HasSuffix(string(p.Stdout), "中") {
		t.Fatalf("truncated tail missing final rune: %q", p.Stdout)
	}
	if p.Offset+int64(len(p.Stdout)) != p.NextOffset || p.HasMore {
		t.Fatalf("truncated tail offsets: %+v", p)
	}
	// Tail larger than MaxTailBytes is clamped to one page.
	b4 := newOutputBuffer(50000)
	b4.append('o', []byte(strings.Repeat("x", 40000)))
	p = b4.tailPage(99999)
	if len(p.Stdout) > MaxTailBytes || len(p.Stdout) == 0 || p.HasMore || p.NextOffset != b4.endOffset {
		t.Fatalf("clamped tail: len=%d page=%+v", len(p.Stdout), p)
	}
	if p.Offset+int64(len(p.Stdout)) != p.NextOffset {
		t.Fatalf("clamped tail offsets: %+v", p)
	}
	// Merged stdout/stderr tail preserves stream split.
	b5 := newOutputBuffer(1000)
	b5.append('o', []byte("out-"))
	b5.append('e', []byte("err-"))
	b5.append('o', []byte("tail"))
	p = b5.tailPage(8)
	if string(p.Stdout) != "tail" || string(p.Stderr) != "err-" {
		t.Fatalf("merged tail streams: stdout=%q stderr=%q", p.Stdout, p.Stderr)
	}
	// Empty buffer tail is empty and positioned at end.
	empty := newOutputBuffer(10).tailPage(10)
	if len(empty.Stdout) != 0 || empty.HasMore || empty.NextOffset != 0 {
		t.Fatalf("empty tail: %+v", empty)
	}
	// Head-trimmed buffer starting with orphan UTF-8 continuation bytes:
	// maxBytes=4 keeps the tail bytes of "a中xy" (orphan b8 ad + "xy");
	// tailPage(3) backs up onto the orphan continuations and must snap
	// forward to the first rune start instead of returning invalid UTF-8.
	b6 := newOutputBuffer(4)
	b6.append('o', []byte("a中xy"))
	if got := string(b6.data); got != "\xb8\xadxy" {
		t.Fatalf("head-trimmed buffer setup: %x", b6.data)
	}
	p = b6.tailPage(3)
	if !utf8Valid(p.Stdout) {
		t.Fatalf("orphan-continuation tail invalid UTF-8: %x", p.Stdout)
	}
	if string(p.Stdout) != "xy" {
		t.Fatalf("orphan-continuation tail=%q want %q", p.Stdout, "xy")
	}
	if p.HasMore || p.NextOffset != b6.endOffset || p.Offset+int64(len(p.Stdout)) != p.NextOffset {
		t.Fatalf("orphan-continuation tail page offsets: %+v", p)
	}
	if stdout, _, enc := encodeOutput(p.Stdout, nil); enc != "" || stdout != "xy" {
		t.Fatalf("orphan-continuation tail fell back to base64: stdout=%q enc=%q", stdout, enc)
	}
	// Buffer consisting only of orphan continuation bytes: safe empty page
	// anchored at the end, never invalid UTF-8.
	b7 := newOutputBuffer(2)
	b7.append('o', []byte{0xb8, 0xad})
	for _, n := range []int{1, 2, 10} {
		p = b7.tailPage(n)
		if len(p.Stdout) != 0 || len(p.Stderr) != 0 || !utf8Valid(p.Stdout) {
			t.Fatalf("all-continuation tail(%d): %+v", n, p)
		}
		if p.Offset != b7.endOffset || p.NextOffset != b7.endOffset || p.HasMore {
			t.Fatalf("all-continuation tail(%d) offsets: %+v", n, p)
		}
	}
}

func utf8Valid(b []byte) bool {
	return strings.ToValidUTF8(string(b), "\uFFFD") == string(b)
}

func TestIssue5JobManagerTailAndWaitTail(t *testing.T) {
	// Job emitting >256 KiB with a marker at the very end.
	r := &recordingRunner{}
	r.fn = func(ctx context.Context, spec JobSpec, out func(byte, []byte)) (bool, RunResult) {
		out('o', []byte(strings.Repeat("x", 300*1024)))
		out('o', []byte("TAIL-END-标记"))
		z := 0
		return true, RunResult{ExitCode: &z}
	}
	jm := newTestJM(t, DefaultLimits(), r.run)
	spec := jobRecoverySpec(jid(1), "p1", "t", "C:\\work", `C:\work`)
	if _, code := jm.Submit(spec, allowVerdict()); code != "" {
		t.Fatal(code)
	}
	term := waitTerminal(t, jm, jid(1), 3*time.Second)
	if term.Job.Status != StatusCompleted || !term.Job.Truncated {
		t.Fatalf("terminal job: %+v", term.Job)
	}
	end := term.Job.OutputEnd
	v, err := jm.GetTail(jid(1), 64, "p1", false)
	if err != nil {
		t.Fatalf("GetTail: %v", err)
	}
	p := v.Page
	got := string(p.Stdout)
	if !utf8Valid(p.Stdout) || !strings.Contains(got, "TAIL-END-标记") {
		t.Fatalf("tail marker missing/invalid: %q", got)
	}
	if !p.Truncated || p.HasMore || p.NextOffset != end || p.Offset+int64(len(p.Stdout)) != end {
		t.Fatalf("tail page metadata: %+v (end=%d)", p, end)
	}
	if v.Job.ID != jid(1) || v.Job.Terminal != true {
		t.Fatalf("tail job view: %+v", v.Job)
	}
	// Principal isolation for tail read.
	if _, err := jm.GetTail(jid(1), 64, "other", false); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("tail cross-principal read: %v", err)
	}
	if _, err := jm.GetTail(jid(99), 64, "p1", false); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("tail missing job: %v", err)
	}

	// WaitTail waits for terminal and returns the latest UTF-8 aligned tail.
	r2 := newControlRunner()
	r2.block = true
	r2.fn = func(ctx context.Context, spec JobSpec, out func(byte, []byte)) RunResult {
		out('o', []byte("早期输出"))
		out('o', []byte("END-中文"))
		z := 0
		return RunResult{ExitCode: &z}
	}
	jm2 := newTestJM(t, testLimits(), r2.run)
	spec2 := jobRecoverySpec(jid(2), "p1", "t", "C:\\work", `C:\work`)
	if _, code := jm2.Submit(spec2, allowVerdict()); code != "" {
		t.Fatal(code)
	}
	select {
	case <-r2.started:
	case <-time.After(2 * time.Second):
		t.Fatal("job did not start")
	}
	done := make(chan JobView, 1)
	errCh := make(chan error, 1)
	go func() {
		v, err := jm2.WaitTail(context.Background(), jid(2), 32, 5, "p1", false)
		if err != nil {
			errCh <- err
			return
		}
		done <- v
	}()
	time.Sleep(30 * time.Millisecond)
	r2.release <- struct{}{}
	select {
	case err := <-errCh:
		t.Fatalf("WaitTail: %v", err)
	case v = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("WaitTail did not return")
	}
	if v.Job.Status != StatusCompleted || v.Page.HasMore {
		t.Fatalf("WaitTail view: status=%s page=%+v", v.Job.Status, v.Page)
	}
	if !utf8Valid(v.Page.Stdout) || !strings.Contains(string(v.Page.Stdout), "END-中文") {
		t.Fatalf("WaitTail output: %q", v.Page.Stdout)
	}
	if v.Page.NextOffset != v.Job.OutputEnd || v.Page.Offset+int64(len(v.Page.Stdout)) != v.Job.OutputEnd {
		t.Fatalf("WaitTail offsets: page=%+v end=%d", v.Page, v.Job.OutputEnd)
	}
}

func TestIssue5ProtocolTailAndListValidation(t *testing.T) {
	env := newJobTestEnv(t)
	env.addCLITool(t, "t", PolicyAllow)
	env.runner.fn = func(ctx context.Context, spec JobSpec, out func(byte, []byte)) (bool, RunResult) {
		if strings.Contains(strings.Join(spec.Argv, " "), "big") {
			out('o', []byte(strings.Repeat("a", 280*1024)))
			out('e', []byte("ERR-END"))
			out('o', []byte("中文尾标"))
		} else {
			out('o', []byte("small:"+spec.ID))
		}
		z := 0
		return true, RunResult{ExitCode: &z}
	}
	bigID := jid(10)
	if resp := env.submitCLI(t, bigID, "t", "", []string{"big"}); resp.ErrorCode != "" {
		t.Fatalf("submit big: %+v", resp)
	}
	env.waitJob(t, bigID)
	// Cold tail via job.status.
	st := env.dataRequest(t, map[string]any{"action": "job.status", "job_id": bigID, "tail": 64})
	if !st.OK || st.Status != StatusCompleted || !st.Terminal {
		t.Fatalf("tail status: %+v", st)
	}
	stdout, stderr := DecodeOutput(st.Stdout, st.Stderr, st.Encoding)
	if !utf8Valid(stdout) || !strings.HasSuffix(string(stdout), "中文尾标") {
		t.Fatalf("tail stdout=%q", stdout)
	}
	if string(stderr) != "ERR-END" {
		t.Fatalf("tail stderr=%q", stderr)
	}
	if st.HasMore || st.Truncated == false || st.Offset+int64(len(stdout)) > st.NextOffset {
		t.Fatalf("tail metadata: %+v", st)
	}
	// Tail bounds & mutual exclusion.
	for name, payload := range map[string]map[string]any{
		"tail zero":      {"action": "job.status", "job_id": bigID, "tail": 0},
		"tail too large": {"action": "job.status", "job_id": bigID, "tail": MaxTailBytes + 1},
		"tail negative":  {"action": "job.status", "job_id": bigID, "tail": -5},
		"tail+offset":    {"action": "job.status", "job_id": bigID, "tail": 10, "offset": 0},
		"wait tail+off":  {"action": "job.wait", "job_id": bigID, "tail": 10, "offset": 5, "wait_secs": 0},
		"bad status":     {"action": "job.list", "status": "bogus"},
		"bad since":      {"action": "job.list", "since": "notatime"},
	} {
		resp := env.dataRequest(t, payload)
		if resp.ErrorCode != ErrCodeInvalidRequest || resp.Status != StatusInvalid {
			t.Fatalf("%s: expected invalid_request, got %+v", name, resp)
		}
	}
	// job.wait with tail works and accepts valid filter list combinations.
	wt := env.dataRequest(t, map[string]any{"action": "job.wait", "job_id": bigID, "tail": 32, "wait_secs": 0})
	if !wt.OK || wt.Status != StatusCompleted || wt.HasMore {
		t.Fatalf("job.wait tail: %+v", wt)
	}
	wstdout, _ := DecodeOutput(wt.Stdout, wt.Stderr, wt.Encoding)
	if !strings.HasSuffix(string(wstdout), "中文尾标") {
		t.Fatalf("job.wait tail stdout=%q", wstdout)
	}
	lst := env.dataRequest(t, map[string]any{"action": "job.list", "status": StatusCompleted, "tool": "t", "since": "1h", "limit": 5})
	if !lst.OK || len(lst.Jobs) != 1 || lst.Jobs[0].ID != bigID {
		t.Fatalf("job.list filters: %+v", lst)
	}
	// job.list with cwd filter matching the bound default dir.
	lst = env.dataRequest(t, map[string]any{"action": "job.list", "cwd": env.dirA})
	if !lst.OK || len(lst.Jobs) != 1 || lst.Jobs[0].ID != bigID {
		t.Fatalf("job.list cwd filter: %+v", lst)
	}
	lst = env.dataRequest(t, map[string]any{"action": "job.list", "tool": "nope"})
	if !lst.OK || len(lst.Jobs) != 0 {
		t.Fatalf("job.list tool filter: %+v", lst)
	}
}
