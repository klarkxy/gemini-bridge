package bridge

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestGitWorktreeIntegrationMultiRoot exercises real host Git operations
// through the gateway policy/runner path using a throwaway main repo, a bare
// local remote and a separate worktree directory registered as a second
// workspace root. Nothing outside t.TempDir() is touched.
func TestGitWorktreeIntegrationMultiRoot(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git executable not found in PATH")
	}
	base := t.TempDir()
	remoteDir := filepath.Join(base, "remote.git")
	mainRepo := filepath.Join(base, "main")
	wtParent := filepath.Join(base, "worktrees")
	wtDir := filepath.Join(wtParent, "gw-wt")
	for _, d := range []string{mainRepo, wtParent} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	// Isolate git from the user's global configuration and credential prompts.
	gitEnv := append(os.Environ(),
		"USERPROFILE="+base,
		"HOME="+base,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
	)
	runGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = dir
		cmd.Env = gitEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit(base, "init", "--bare", remoteDir)
	runGit(mainRepo, "init")
	runGit(mainRepo, "config", "user.name", "Gateway Test")
	runGit(mainRepo, "config", "user.email", "gateway-test@example.invalid")
	runGit(mainRepo, "config", "commit.gpgsign", "false")
	runGit(mainRepo, "config", "core.autocrlf", "false")
	runGit(mainRepo, "checkout", "-B", "main")
	if err := os.WriteFile(filepath.Join(mainRepo, "README.md"), []byte("hello worktree\n"), 0o644); err != nil {
		t.Fatalf("write initial file: %v", err)
	}
	runGit(mainRepo, "add", "README.md")
	runGit(mainRepo, "commit", "-m", "initial commit")
	runGit(mainRepo, "remote", "add", "origin", remoteDir)
	runGit(mainRepo, "push", "-u", "origin", "main")

	// Global USERPROFILE isolation also applies to gateway CLI children so
	// git does not pick up the host user's global gitconfig.
	t.Setenv("USERPROFILE", base)
	t.Setenv("HOME", base)

	identity, err := FileIdentity(gitPath)
	if err != nil {
		t.Fatalf("git identity: %v", err)
	}
	rules := make([]RuleConfig, 0, 8)
	for _, p := range [][]string{
		{"status"}, {"rev-parse"}, {"worktree"}, {"fetch"}, {"merge"}, {"push"}, {"add"}, {"commit"},
	} {
		rules = append(rules, RuleConfig{Path: p, Policy: PolicyAllow})
	}
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{mainRepo, wtParent}, Default: mainRepo}
		c.Limits.ExecutionTimeoutSecs = 30
		c.Tools = []ToolConfig{{
			ID:              "git",
			Enabled:         true,
			Executable:      gitPath,
			Preset:          "git",
			ProgramIdentity: identity,
			Rules:           rules,
			DenyFlags:       []string{},
			ManualCommands:  [][]string{},
		}}
	})
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	defer svc.Stop()

	token := svc.currentDataToken()
	principal := PrincipalForToken(token)
	seq := 0
	runGatewayGit := func(cwd string, argv ...string) string {
		t.Helper()
		seq++
		id := jid(100 + seq)
		raw, merr := json.Marshal(map[string]any{
			"version": ProtocolVersion,
			"action":  "run",
			"api_key": token,
			"job_id":  id,
			"tool":    "git",
			"argv":    argv,
			"cwd":     cwd,
			"session": "gitwt",
		})
		if merr != nil {
			t.Fatalf("marshal run: %v", merr)
		}
		resp := svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, raw)
		if resp.ErrorCode != "" {
			t.Fatalf("gateway git %v rejected: %+v", argv, resp)
		}
		view, werr := svc.jobs.Wait(context.Background(), id, 0, 30, principal, false)
		if werr != nil {
			t.Fatalf("gateway git %v wait: %v", argv, werr)
		}
		if view.Job.Status != StatusCompleted || view.Job.ExitCode == nil || *view.Job.ExitCode != 0 {
			t.Fatalf("gateway git %v failed: status=%s exit=%v code=%s err=%s stderr=%q",
				argv, view.Job.Status, view.Job.ExitCode, view.Job.ErrorCode, view.Job.Error, string(view.Page.Stderr))
		}
		return strings.TrimSpace(string(view.Page.Stdout))
	}

	// 1. Create a worktree in the second allowed root.
	runGatewayGit(mainRepo, "worktree", "add", wtDir, "-b", "gw-branch")
	if _, err := os.Stat(filepath.Join(wtDir, "README.md")); err != nil {
		t.Fatalf("worktree checkout missing README: %v", err)
	}
	if got := runGatewayGit(wtDir, "rev-parse", "--abbrev-ref", "HEAD"); got != "gw-branch" {
		t.Fatalf("worktree HEAD=%q want gw-branch", got)
	}
	if got := runGatewayGit(wtDir, "status", "--porcelain"); got != "" {
		t.Fatalf("fresh worktree status not clean: %q", got)
	}

	// 2. Commit in the worktree and push the branch to the bare remote.
	if err := os.WriteFile(filepath.Join(wtDir, "wt.txt"), []byte("worktree change\n"), 0o644); err != nil {
		t.Fatalf("write worktree file: %v", err)
	}
	runGatewayGit(wtDir, "add", "wt.txt")
	runGatewayGit(wtDir, "commit", "-m", "worktree commit")
	runGatewayGit(wtDir, "push", "origin", "gw-branch")
	wtHead := runGatewayGit(wtDir, "rev-parse", "HEAD")
	remoteHead := runGit(base, "--git-dir", remoteDir, "rev-parse", "--verify", "refs/heads/gw-branch")
	if remoteHead != wtHead {
		t.Fatalf("remote branch sha=%q want %q", remoteHead, wtHead)
	}

	// 3. Fetch the pushed branch into the main repo and merge it there.
	runGatewayGit(mainRepo, "fetch", "origin")
	runGatewayGit(mainRepo, "merge", "origin/gw-branch")
	data, err := os.ReadFile(filepath.Join(mainRepo, "wt.txt"))
	if err != nil || string(data) != "worktree change\n" {
		t.Fatalf("merge did not bring worktree change into main repo: data=%q err=%v", data, err)
	}
	// Main repo sees the same commit; the worktree is still valid.
	if got := runGit(mainRepo, "rev-parse", "HEAD"); got != wtHead {
		t.Fatalf("main HEAD=%q want %q", got, wtHead)
	}

	// 4. Remove the worktree from the main repo (uses the first root as cwd).
	runGatewayGit(mainRepo, "worktree", "remove", wtDir)
	if _, err := os.Stat(wtDir); !os.IsNotExist(err) {
		t.Fatalf("worktree directory still exists after remove: %v", err)
	}
	// The branch commit remains reachable from the main repo.
	if got := runGit(mainRepo, "log", "-1", "--format=%s", "gw-branch"); got != "worktree commit" {
		t.Fatalf("branch lost after worktree remove: %q", got)
	}
}
