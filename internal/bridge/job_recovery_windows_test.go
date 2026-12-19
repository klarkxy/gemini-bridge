//go:build windows

package bridge

import (
	"fmt"
	"os"
	"os/exec"
	"testing"
)

func mklinkJunction(t *testing.T, link, target string) {
	t.Helper()
	if _, err := os.Lstat(link); err == nil {
		t.Fatalf("junction path already exists: %s", link)
	}
	cmd := exec.Command("cmd", "/c", fmt.Sprintf(`mklink /J "%s" "%s"`, link, target))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("mklink /J unavailable: %v (%s)", err, out)
	}
}

func removeJunction(t *testing.T, link string) {
	t.Helper()
	cmd := exec.Command("cmd", "/c", fmt.Sprintf(`rmdir "%s"`, link))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("rmdir junction %s: %v (%s)", link, err, out)
	}
}

// R8 explicit-path drift for CLI: a junction is retargeted after submission;
// approval revalidation must deny with workspace_invalid and never execute.
func TestR8RevalidateCLIExplicitJunctionDrift(t *testing.T) {
	env := newJobTestEnv(t)
	env.addCLITool(t, "t", PolicyReview)
	link := env.root + string(os.PathSeparator) + "link-cli"
	mklinkJunction(t, link, env.dirA)
	defer func() {
		// Best effort cleanup; retargeted junction may already be removed.
		_ = exec.Command("cmd", "/c", fmt.Sprintf(`rmdir "%s"`, link)).Run()
	}()

	if resp := env.submitCLI(t, jid(1), "t", link, []string{"x"}); resp.Status != StatusPendingReview {
		t.Fatalf("submit CLI through junction: %+v", resp)
	}
	job1, err := env.svc.GetJob(jid(1))
	if err != nil {
		t.Fatalf("get job1: %v", err)
	}
	if canonicalLower(job1.Cwd) != canonicalLower(env.dirA) || job1.CwdRequested != link {
		t.Fatalf("job1 bound cwd=%q req=%q (want bound %q, req %q)", job1.Cwd, job1.CwdRequested, env.dirA, link)
	}
	// Retarget the junction to dirB (still inside an allowed root).
	removeJunction(t, link)
	mklinkJunction(t, link, env.dirB)

	dto, err := env.svc.ApproveJob(jid(1))
	if err != nil {
		t.Fatalf("approve drifted CLI job: %v", err)
	}
	if dto.Status != StatusRejected || dto.ErrorCode != ErrCodeWorkspaceInvalid {
		t.Fatalf("drifted CLI job: %+v (want rejected/%s)", dto, ErrCodeWorkspaceInvalid)
	}
	if dto.Error != "resolved workspace changed before execution" {
		t.Fatalf("drifted CLI reason=%q", dto.Error)
	}
	if got := env.runner.Calls(); got != 0 {
		t.Fatalf("drifted CLI job must not execute: calls=%d", got)
	}
}

// R8 explicit-path drift for MCP: same junction retarget must deny approval.
func TestR8RevalidateMCPExplicitJunctionDrift(t *testing.T) {
	env := newJobTestEnv(t)
	env.addMCPForTest(t, PolicyReview)
	link := env.root + string(os.PathSeparator) + "link-mcp"
	mklinkJunction(t, link, env.dirA)
	defer func() {
		_ = exec.Command("cmd", "/c", fmt.Sprintf(`rmdir "%s"`, link)).Run()
	}()

	if resp := env.submitMCP(t, jid(1), link); resp.Status != StatusPendingReview {
		t.Fatalf("submit MCP through junction: %+v", resp)
	}
	job1, err := env.svc.GetJob(jid(1))
	if err != nil {
		t.Fatalf("get job1: %v", err)
	}
	if canonicalLower(job1.Cwd) != canonicalLower(env.dirA) || job1.CwdRequested != link {
		t.Fatalf("job1 bound cwd=%q req=%q (want bound %q, req %q)", job1.Cwd, job1.CwdRequested, env.dirA, link)
	}
	removeJunction(t, link)
	mklinkJunction(t, link, env.dirB)

	dto, err := env.svc.ApproveJob(jid(1))
	if err != nil {
		t.Fatalf("approve drifted MCP job: %v", err)
	}
	if dto.Status != StatusRejected || dto.ErrorCode != ErrCodeWorkspaceInvalid {
		t.Fatalf("drifted MCP job: %+v (want rejected/%s)", dto, ErrCodeWorkspaceInvalid)
	}
	if dto.Error != "resolved workspace changed before execution" {
		t.Fatalf("drifted MCP reason=%q", dto.Error)
	}
	if got := env.runner.Calls(); got != 0 {
		t.Fatalf("drifted MCP job must not execute: calls=%d", got)
	}
}
