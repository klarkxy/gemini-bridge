package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreCommandFlagAndUnknownCommands(t *testing.T) {
	e := newPolicyEnv(t)
	e.addTool(t, "gh", "gh", false)
	e.policy(t, "gh", []string{"pr", "list"}, PolicyAllow)
	e.enable(t, "gh")

	if v := e.eval(t, "gh", []string{"--limit", "5", "pr", "list"}, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodePreCommandFlag {
		t.Fatalf("leading flag: %+v", v)
	}
	if v := e.eval(t, "gh", []string{"pr", "--limit", "5", "list"}, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodePreCommandFlag {
		t.Fatalf("flag before level-2 leaf: %+v", v)
	}
	v := e.eval(t, "gh", []string{"pr", "list", "--limit", "5"}, e.root)
	if v.Decision != PolicyAllow || v.Policy != PolicyAllow {
		t.Fatalf("allowed call: %+v", v)
	}
	if strings.Join(v.MatchedPath, " ") != "pr list" {
		t.Fatalf("matched path: %v", v.MatchedPath)
	}
	if v := e.eval(t, "gh", []string{"pr"}, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeUnknownCommand {
		t.Fatalf("group only: %+v", v)
	}
	if v := e.eval(t, "gh", []string{"pr", "nope"}, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeUnknownCommand {
		t.Fatalf("unknown subcommand: %+v", v)
	}
	if v := e.eval(t, "gh", nil, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeUnknownCommand {
		t.Fatalf("empty argv: %+v", v)
	}
	// A group path can never receive a policy (no broad prefix inheritance).
	if err := e.svc.SetToolPolicy("gh", []string{"pr"}, PolicyAllow); err == nil {
		t.Fatal("group policy must be rejected")
	}
	if err := e.svc.SetToolPolicy("gh", []string{"nope", "x"}, PolicyAllow); err == nil {
		t.Fatal("unknown path policy must be rejected")
	}
	// Candidate exists but is still default deny.
	if v := e.eval(t, "gh", []string{"pr", "view"}, e.root); v.Decision != PolicyDeny || (v.ErrorCode != ErrCodePolicyDenied && v.ErrorCode != ErrCodeCommandNotAllowed) {
		t.Fatalf("candidate default deny: %+v", v)
	}
}

func TestHardRejectNeverExecutesOrQueues(t *testing.T) {
	e := newPolicyEnv(t)
	r := &simpleRunner{}
	e.svc.jobs.runner = r.run
	e.addTool(t, "gh", "gh", false)
	e.policy(t, "gh", []string{"pr", "list"}, PolicyAllow)
	e.enable(t, "gh")
	token := e.svc.currentDataToken()
	raw := fmt.Sprintf(`{"version":2,"action":"run","api_key":%q,"job_id":%q,"tool":"gh","argv":["--limit","5","pr","list"],"cwd":%q,"session":"s"}`, token, jid(1), e.root)
	resp := e.svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, []byte(raw))
	if resp.Status != StatusRejected || resp.ErrorCode != ErrCodePreCommandFlag || !resp.Terminal {
		t.Fatalf("hard reject response: %+v", resp)
	}
	pr, q, run, _ := e.svc.jobs.Counts()
	if pr != 0 || q != 0 || run != 0 {
		t.Fatalf("hard reject must not queue: pending=%d queued=%d running=%d", pr, q, run)
	}
	if r.Calls() != 0 {
		t.Fatalf("runner must not be called: %d", r.Calls())
	}
	if _, err := e.svc.GetJob(jid(1)); err != nil {
		t.Fatalf("rejected job should be recorded: %v", err)
	}
	// workspace escape is hard rejected as well (exit 22, never pending).
	outside := t.TempDir()
	raw = fmt.Sprintf(`{"version":2,"action":"run","api_key":%q,"job_id":%q,"tool":"gh","argv":["pr","list"],"cwd":%q,"session":"s"}`, token, jid(2), outside)
	resp = e.svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, []byte(raw))
	if resp.Status != StatusRejected || resp.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("workspace escape response: %+v", resp)
	}
	if pr, q, run, _ := e.svc.jobs.Counts(); pr+q+run != 0 {
		t.Fatalf("workspace reject must not queue")
	}
	if r.Calls() != 0 {
		t.Fatalf("runner calls=%d", r.Calls())
	}
}

func TestPresetHardDenyPathsFlagsAndLock(t *testing.T) {
	e := newPolicyEnv(t)
	e.addTool(t, "gh", "gh", false)
	e.enable(t, "gh")
	if v := e.eval(t, "gh", []string{"auth", "token"}, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeHardDenied || !v.HardDenied {
		t.Fatalf("auth token: %+v", v)
	}
	if v := e.eval(t, "gh", []string{"extension", "list"}, e.root); v.ErrorCode != ErrCodeHardDenied {
		t.Fatalf("extension: %+v", v)
	}
	e.policy(t, "gh", []string{"pr", "list"}, PolicyAllow)
	for _, argv := range [][]string{
		{"pr", "list", "--show-token"},
		{"pr", "list", "--with-token=abc"},
		{"pr", "list", "--hostname", "github.com"},
	} {
		if v := e.eval(t, "gh", argv, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeDenyFlag {
			t.Fatalf("argv=%v verdict=%+v", argv, v)
		}
	}
	// Hard-denied paths cannot be unlocked by configuration.
	if err := e.svc.SetToolPolicy("gh", []string{"auth", "token"}, PolicyAllow); err == nil || !strings.Contains(err.Error(), ErrCodeHardDeniedLocked) {
		t.Fatalf("locked path must be rejected: %v", err)
	}
}

func TestGitDockerKubectlPresetRules(t *testing.T) {
	e := newPolicyEnv(t)
	outside := t.TempDir()
	e.addTool(t, "git", "git", false)
	e.policy(t, "git", []string{"fetch"}, PolicyAllow)
	e.policy(t, "git", []string{"log"}, PolicyAllow)
	e.enable(t, "git")

	if v := e.eval(t, "git", []string{"fetch", "--upload-pack=evil"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("git --upload-pack: %+v", v)
	}
	if v := e.eval(t, "git", []string{"fetch", "-c", "core.sshCommand=evil"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("git -c: %+v", v)
	}
	if v := e.eval(t, "git", []string{"log", "--config-env=x=y"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("git --config-env: %+v", v)
	}
	if v := e.eval(t, "git", []string{"credential", "fill"}, e.root); v.ErrorCode != ErrCodeHardDenied {
		t.Fatalf("git credential: %+v", v)
	}
	if v := e.eval(t, "git", []string{"log", "-C", outside}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("git -C outside: %+v", v)
	}
	if v := e.eval(t, "git", []string{"log", "-C", e.root}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("git -C inside: %+v", v)
	}

	e.addTool(t, "docker", "docker", false)
	e.policy(t, "docker", []string{"run"}, PolicyAllow)
	e.enable(t, "docker")
	if v := e.eval(t, "docker", []string{"run", "--privileged", "img"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("docker --privileged: %+v", v)
	}
	for _, argv := range [][]string{
		{"run", "-v", "/:/host", "img"},
		{"run", "--volume=/etc:/etc", "img"},
		{"run", "--mount", "type=bind,source=/etc,target=/x", "img"},
		{"run", "--volume", `C:\:/host`, "img"},
	} {
		if v := e.eval(t, "docker", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("docker %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "docker", []string{"run", "-v", outside + ":/data", "img"}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("mount outside workspace: %+v", v)
	}
	if v := e.eval(t, "docker", []string{"run", "-v", e.root + ":/data", "img"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("mount inside workspace: %+v", v)
	}
	if v := e.eval(t, "docker", []string{"run", "--volume", "namedvol:/data", "img"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("named volume: %+v", v)
	}
	if v := e.eval(t, "docker", []string{"run", "--network=host", "img"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("docker --network=host: %+v", v)
	}

	e.addTool(t, "kubectl", "kubectl", false)
	e.policy(t, "kubectl", []string{"get"}, PolicyAllow)
	e.enable(t, "kubectl")
	if v := e.eval(t, "kubectl", []string{"exec", "pods/x", "--", "ls"}, e.root); v.ErrorCode != ErrCodeHardDenied {
		t.Fatalf("kubectl exec: %+v", v)
	}
	if v := e.eval(t, "kubectl", []string{"get", "pods", "--kubeconfig=x"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("kubectl --kubeconfig: %+v", v)
	}
	if v := e.eval(t, "kubectl", []string{"get", "pods", "-f", filepath.Join(outside, "x.yaml")}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("kubectl -f outside: %+v", v)
	}
	if v := e.eval(t, "kubectl", []string{"get", "pods", "-n", "default"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("kubectl get: %+v", v)
	}
}

func TestSingleCommandModeAndDenyFlags(t *testing.T) {
	e := newPolicyEnv(t)
	e.addTool(t, "single", "", true)
	e.policy(t, "single", nil, PolicyAllow)
	e.enable(t, "single")
	if v := e.eval(t, "single", []string{"--version"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("single command allow: %+v", v)
	}
	if v := e.eval(t, "single", []string{"-x", "y"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("single command flags are args: %+v", v)
	}
	if err := e.svc.SetToolPolicy("single", []string{"sub"}, PolicyAllow); err == nil {
		t.Fatal("single-command tool must reject a non-empty path")
	}
	if _, err := e.svc.AddTool(ToolAddRequest{ID: "single2", Executable: e.exe, SingleCommand: true, DenyFlags: []string{"--evil"}}); err != nil {
		t.Fatal(err)
	}
	e.policy(t, "single2", nil, PolicyAllow)
	e.enable(t, "single2")
	if v := e.eval(t, "single2", []string{"--evil", "1"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("custom deny flag: %+v", v)
	}
	if v := e.eval(t, "single2", []string{"--ok"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("non-blocked arg: %+v", v)
	}
}

func TestWorkspaceEscapeAndIdentityChange(t *testing.T) {
	e := newPolicyEnv(t)
	e.addTool(t, "single", "", true)
	e.policy(t, "single", nil, PolicyAllow)
	e.enable(t, "single")
	outside := t.TempDir()
	if v := e.eval(t, "single", []string{"x"}, outside); v.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("outside cwd: %+v", v)
	}
	if v := e.eval(t, "single", []string{"x"}, filepath.Join(e.root, "missing-sub")); v.ErrorCode != ErrCodeWorkspaceInvalid {
		t.Fatalf("missing cwd: %+v", v)
	}
	if v := e.eval(t, "single", []string{"x"}, "relative-dir"); v.ErrorCode != ErrCodeWorkspaceInvalid {
		t.Fatalf("relative cwd: %+v", v)
	}
	if v := e.eval(t, "single", []string{"x"}, ""); v.Decision != PolicyAllow {
		t.Fatalf("default cwd: %+v", v)
	}
	// No workspace configured => rejected (never pending).
	cfgPath := testConfigPath(t, func(c *Config) { c.Armed = true })
	svc2, err := Open(Options{ConfigPath: cfgPath, InstallDir: filepath.Join(filepath.Dir(cfgPath), "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Stop()
	if _, err := svc2.AddTool(ToolAddRequest{ID: "single", Executable: e.exe, SingleCommand: true}); err != nil {
		t.Fatal(err)
	}
	_ = svc2.SetToolPolicy("single", nil, PolicyAllow)
	_ = svc2.SetToolEnabled("single", true)
	if v, _ := svc2.evaluateCLIByID(svc2.currentConfig(), "single", []string{"x"}, outside); v.ErrorCode != ErrCodeWorkspaceNotConfigured {
		t.Fatalf("no workspace configured: %+v", v)
	}

	// Program identity change rejects until scan reconfirms.
	f, oerr := os.OpenFile(e.exe, os.O_APPEND|os.O_WRONLY, 0)
	if oerr != nil {
		t.Fatal(oerr)
	}
	_, _ = f.WriteString("-mutated")
	_ = f.Close()
	if v := e.eval(t, "single", []string{"x"}, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeToolChanged {
		t.Fatalf("identity change: %+v", v)
	}
	if _, err := e.svc.ScanTool("single"); err != nil {
		t.Fatalf("scan: %v", err)
	}
	if v := e.eval(t, "single", []string{"x"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("after rescan: %+v", v)
	}
	// Symlink/junction escape (when the environment permits creating links).
	link := filepath.Join(e.root, "escape-link")
	if lerr := os.Symlink(outside, link); lerr == nil {
		if v := e.eval(t, "single", []string{"x"}, link); v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("symlink escape: %+v", v)
		}
	} else {
		t.Logf("symlink could not be created; skipping link escape check: %v", lerr)
	}
	if err := e.svc.SetToolEnabled("single", false); err != nil {
		t.Fatal(err)
	}
	if v := e.eval(t, "single", []string{"x"}, e.root); v.ErrorCode != ErrCodeToolDisabled {
		t.Fatalf("disabled tool: %+v", v)
	}
	if v := e.eval(t, "unknown", []string{"x"}, e.root); v.ErrorCode != ErrCodeToolNotFound {
		t.Fatalf("unknown tool: %+v", v)
	}
}

func TestMCPPolicyDefaultsAndArgumentValidation(t *testing.T) {
	e := newPolicyEnv(t)
	if _, err := e.svc.AddMCPServer(MCPAddRequest{ID: "magpie", Transport: "stdio", Executable: e.exe}); err != nil {
		t.Fatal(err)
	}
	// Enabling triggers a refresh (which fails on the fake exe); the server is
	// still marked enabled, and a connected runtime is injected below.
	if _, _ = e.svc.SetMCPEnabled("magpie", true); !e.svc.currentConfig().MCPServers[0].Enabled {
		t.Fatal("server should be enabled")
	}
	schema := map[string]any{
		"type":       "object",
		"properties": map[string]any{"q": map[string]any{"type": "string"}},
		"required":   []any{"q"},
	}
	e.svc.mcp.mu.Lock()
	e.svc.mcp.servers["magpie"] = &mcpRuntime{
		connected: true,
		tools: map[string]MCPToolInfo{
			"web-search": {Name: "web-search", Description: "Search", InputSchema: schema, SchemaHash: "h1", SchemaRaw: json.RawMessage(`{"type":"object"}`)},
		},
		order: []string{"web-search"},
	}
	e.svc.mcp.mu.Unlock()

	cfg := e.svc.currentConfig()
	if v := e.svc.evaluateMCP(cfg, "magpie", "web-search", json.RawMessage(`{"q":"x"}`), e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeMCPToolDenied {
		t.Fatalf("MCP default deny: %+v", v)
	}
	if err := e.svc.SetMCPToolPolicy("magpie", "web-search", PolicyAllow); err != nil {
		t.Fatal(err)
	}
	cfg = e.svc.currentConfig()
	if v := e.svc.evaluateMCP(cfg, "magpie", "web-search", json.RawMessage(`{}`), e.root); v.ErrorCode != ErrCodeInvalidArguments {
		t.Fatalf("missing required argument: %+v", v)
	}
	if v := e.svc.evaluateMCP(cfg, "magpie", "web-search", json.RawMessage(`{"q":123}`), e.root); v.ErrorCode != ErrCodeInvalidArguments {
		t.Fatalf("argument type mismatch: %+v", v)
	}
	if v := e.svc.evaluateMCP(cfg, "magpie", "web-search", json.RawMessage(`{"q":"go"}`), e.root); v.Decision != PolicyAllow || len(v.MatchedPath) != 2 || v.MatchedPath[0] != "magpie" {
		t.Fatalf("allowed MCP call: %+v", v)
	}
	if v := e.svc.evaluateMCP(cfg, "magpie", "unknown", json.RawMessage(`{}`), e.root); v.ErrorCode != ErrCodeMCPToolNotFound {
		t.Fatalf("unknown MCP tool: %+v", v)
	}
	e.svc.mcp.mu.Lock()
	e.svc.mcp.servers["magpie"].connected = false
	e.svc.mcp.mu.Unlock()
	if v := e.svc.evaluateMCP(cfg, "magpie", "web-search", json.RawMessage(`{"q":"go"}`), e.root); v.ErrorCode != ErrCodeMCPServerNotConnected {
		t.Fatalf("disconnected server: %+v", v)
	}
	e.svc.mcp.mu.Lock()
	e.svc.mcp.servers["magpie"].connected = true
	e.svc.mcp.mu.Unlock()
	if _, err := e.svc.SetMCPEnabled("magpie", false); err != nil {
		t.Fatal(err)
	}
	if v := e.svc.evaluateMCP(e.svc.currentConfig(), "magpie", "web-search", json.RawMessage(`{"q":"go"}`), e.root); v.ErrorCode != ErrCodeMCPServerDisabled {
		t.Fatalf("disabled server: %+v", v)
	}
}
