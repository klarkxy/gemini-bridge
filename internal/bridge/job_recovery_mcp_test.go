package bridge

import (
	"strings"
	"testing"
)

// R8 for MCP jobs: default-directory switch must keep the bound cwd, root
// revocation must reject, and a changed explicit workspace must be denied.
func TestR8RevalidateMCPDefaultSwitchAndRootRevoke(t *testing.T) {
	env := newJobTestEnv(t)
	env.addMCPForTest(t, PolicyReview)

	// 1) Default directory switches from dirA to dirB after submission; the
	// pending job stays bound to dirA and still executes there.
	if resp := env.submitMCP(t, jid(1), ""); resp.Status != StatusPendingReview {
		t.Fatalf("submit MCP default: %+v", resp)
	}
	job1, err := env.svc.GetJob(jid(1))
	if err != nil {
		t.Fatalf("get job1: %v", err)
	}
	if canonicalLower(job1.Cwd) != canonicalLower(env.dirA) || job1.CwdRequested != "" {
		t.Fatalf("job1 bound cwd=%q req=%q want %q", job1.Cwd, job1.CwdRequested, env.dirA)
	}
	if err := env.svc.SetDefaultWorkspace(env.dirB); err != nil {
		t.Fatalf("switch default: %v", err)
	}
	dto, err := env.svc.ApproveJob(jid(1))
	if err != nil {
		t.Fatalf("approve job1: %v", err)
	}
	if dto.Status == StatusRejected {
		t.Fatalf("approve refused after default switch: %+v", dto)
	}
	final1 := env.waitJob(t, jid(1))
	if final1.Status != StatusCompleted {
		t.Fatalf("job1 final: %+v", final1)
	}
	specs := env.runner.Specs()
	if len(specs) != 1 || canonicalLower(specs[0].Cwd) != canonicalLower(env.dirA) {
		t.Fatalf("MCP job executed with wrong cwd: %+v (want %s)", specs, env.dirA)
	}

	// 2) Original root revoked: pending job must be rejected at approval.
	if err := env.svc.SetDefaultWorkspace(env.dirA); err != nil {
		t.Fatalf("restore default: %v", err)
	}
	if resp := env.submitMCP(t, jid(2), ""); resp.Status != StatusPendingReview {
		t.Fatalf("submit MCP revoke: %+v", resp)
	}
	if err := env.svc.AddWorkspaceRoot(env.otherRoot); err != nil {
		t.Fatalf("add other root: %v", err)
	}
	if err := env.svc.SetDefaultWorkspace(env.otherRoot); err != nil {
		t.Fatalf("set other default: %v", err)
	}
	if err := env.svc.RemoveWorkspaceRoot(env.root); err != nil {
		t.Fatalf("remove root: %v", err)
	}
	dto, err = env.svc.ApproveJob(jid(2))
	if err != nil {
		t.Fatalf("approve job2: %v", err)
	}
	if dto.Status != StatusRejected || dto.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("MCP job after root revoke: %+v", dto)
	}
	if !strings.Contains(dto.Error, ErrCodeWorkspaceOutside) && !strings.Contains(strings.ToLower(dto.Error), "workspace") {
		t.Fatalf("unexpected rejection reason: %q", dto.Error)
	}
	if got := env.runner.Calls(); got != 1 {
		t.Fatalf("revoked MCP job must not execute: calls=%d", got)
	}
}

// R8 for CLI jobs: default-directory switch keeps the bound cwd; root
// revocation rejects; error is reported on approval without running.
func TestR8RevalidateCLIDefaultSwitchAndRootRevoke(t *testing.T) {
	env := newJobTestEnv(t)
	env.addCLITool(t, "t", PolicyReview)

	// 1) default switch keeps bound dirA
	if resp := env.submitCLI(t, jid(1), "t", "", []string{"x"}); resp.Status != StatusPendingReview {
		t.Fatalf("submit CLI default: %+v", resp)
	}
	job1, err := env.svc.GetJob(jid(1))
	if err != nil {
		t.Fatalf("get job1: %v", err)
	}
	if canonicalLower(job1.Cwd) != canonicalLower(env.dirA) || job1.CwdRequested != "" {
		t.Fatalf("job1 bound cwd=%q req=%q want %q", job1.Cwd, job1.CwdRequested, env.dirA)
	}
	if err := env.svc.SetDefaultWorkspace(env.dirB); err != nil {
		t.Fatalf("switch default: %v", err)
	}
	dto, err := env.svc.ApproveJob(jid(1))
	if err != nil {
		t.Fatalf("approve job1: %v", err)
	}
	if dto.Status == StatusRejected {
		t.Fatalf("approve refused after default switch: %+v", dto)
	}
	final1 := env.waitJob(t, jid(1))
	if final1.Status != StatusCompleted || canonicalLower(final1.Cwd) != canonicalLower(env.dirA) {
		t.Fatalf("job1 final: %+v", final1)
	}
	specs := env.runner.Specs()
	if len(specs) != 1 || canonicalLower(specs[0].Cwd) != canonicalLower(env.dirA) {
		t.Fatalf("CLI job executed with wrong cwd: %+v (want %s)", specs, env.dirA)
	}

	// 2) original root revoked
	if err := env.svc.SetDefaultWorkspace(env.dirA); err != nil {
		t.Fatalf("restore default: %v", err)
	}
	if resp := env.submitCLI(t, jid(2), "t", "", []string{"x"}); resp.Status != StatusPendingReview {
		t.Fatalf("submit CLI revoke: %+v", resp)
	}
	if err := env.svc.AddWorkspaceRoot(env.otherRoot); err != nil {
		t.Fatalf("add other root: %v", err)
	}
	if err := env.svc.SetDefaultWorkspace(env.otherRoot); err != nil {
		t.Fatalf("set other default: %v", err)
	}
	if err := env.svc.RemoveWorkspaceRoot(env.root); err != nil {
		t.Fatalf("remove root: %v", err)
	}
	dto, err = env.svc.ApproveJob(jid(2))
	if err != nil {
		t.Fatalf("approve job2: %v", err)
	}
	if dto.Status != StatusRejected || dto.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("CLI job after root revoke: %+v", dto)
	}
	if got := env.runner.Calls(); got != 1 {
		t.Fatalf("revoked CLI job must not execute: calls=%d", got)
	}
}
