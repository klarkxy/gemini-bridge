package desktop

import (
	"bytes"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

// newTestService creates a real bridge.Service backed by a temp config dir.
// It never calls Start(), so no named pipes are bound and nothing outside the
// temp directory is touched.
func newTestService(t *testing.T) (*bridge.Service, string, string) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	installDir := filepath.Join(dir, "install")
	if err := bridge.SaveConfig(configPath, bridge.DefaultConfig()); err != nil {
		t.Fatalf("save test config: %v", err)
	}
	svc, err := bridge.Open(bridge.Options{ConfigPath: configPath, InstallDir: installDir})
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	t.Cleanup(func() { svc.Stop() })
	return svc, dir, configPath
}

func writeFakeExe(t *testing.T, dir, name string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("MZ-fake-desktop-test-binary"), 0o755); err != nil {
		t.Fatalf("write fake exe: %v", err)
	}
	return p
}

func waitFor(t *testing.T, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func renderApp(t *testing.T, app *App, name, outDir string) {
	t.Helper()
	img := ui.Render(app.view, 1360, 860, 1.0)
	if img == nil {
		t.Fatalf("ui.Render returned nil for %s", name)
	}
	if outDir == "" {
		return
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir snapshot dir: %v", err)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png %s: %v", name, err)
	}
	if err := os.WriteFile(filepath.Join(outDir, name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png %s: %v", name, err)
	}
}

func TestUIRenderSnapshotsAndRealWiring(t *testing.T) {
	svc, dir, _ := newTestService(t)
	app := New(svc)
	outDir := os.Getenv("UI_SNAPSHOT_DIR")

	// 1. Fresh state: onboarding guide + paused gateway.
	renderApp(t, app, "01_onboarding", outDir)

	// Real service wiring: workspace roots + default.
	if err := svc.AddWorkspaceRoot(dir); err != nil {
		t.Fatalf("add workspace root: %v", err)
	}
	if err := svc.SetDefaultWorkspace(dir); err != nil {
		t.Fatalf("set default workspace: %v", err)
	}
	fakeExe := writeFakeExe(t, dir, "fakecli.exe")

	// Tools: multi-command preset with hard-deny paths, single-command preset,
	// and a custom tool with manual leaf commands.
	if _, err := svc.AddTool(bridge.ToolAddRequest{ID: "glab", Executable: fakeExe, Preset: "glab"}); err != nil {
		t.Fatalf("add glab: %v", err)
	}
	if _, err := svc.AddTool(bridge.ToolAddRequest{ID: "rg", Executable: fakeExe, Preset: "rg"}); err != nil {
		t.Fatalf("add rg: %v", err)
	}
	if _, err := svc.AddTool(bridge.ToolAddRequest{
		ID:             "mytool",
		Executable:     fakeExe,
		ManualCommands: [][]string{{"status"}, {"check"}},
	}); err != nil {
		t.Fatalf("add mytool: %v", err)
	}
	if err := svc.SetToolPolicy("rg", []string{}, bridge.PolicyReview); err != nil {
		t.Fatalf("set rg policy: %v", err)
	}
	if err := svc.SetToolPolicy("mytool", []string{"status"}, bridge.PolicyAllow); err != nil {
		t.Fatalf("set mytool policy: %v", err)
	}
	if err := svc.SetToolEnabled("mytool", true); err != nil {
		t.Fatalf("enable mytool: %v", err)
	}
	if err := svc.SetArmed(true); err != nil {
		t.Fatalf("arm: %v", err)
	}

	// MCP server with a DPAPI-stored secret reference (no plaintext in snapshot).
	const mcpSecret = "mcp-super-secret-value-777"
	if err := svc.SetSecret("mcp-token", mcpSecret); err != nil {
		t.Fatalf("set secret: %v", err)
	}
	if _, err := svc.AddMCPServer(bridge.MCPAddRequest{
		ID:          "localmcp",
		Transport:   "stdio",
		Executable:  fakeExe,
		Args:        []string{"--stdio"},
		EnvRefs:     map[string]string{"API_TOKEN": "mcp-token"},
		HeadersRefs: map[string]string{"X-Api-Key": "mcp-token"},
	}); err != nil {
		t.Fatalf("add mcp server: %v", err)
	}

	snap := svc.Snapshot()
	if len(snap.Tools) != 3 || len(snap.MCPServers) != 1 || !snap.Armed || snap.Paused {
		t.Fatalf("unexpected snapshot wiring: tools=%d mcp=%d armed=%v paused=%v", len(snap.Tools), len(snap.MCPServers), snap.Armed, snap.Paused)
	}
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), mcpSecret) {
		t.Fatalf("snapshot leaked MCP secret value")
	}
	if !strings.Contains(string(raw), "mcp-token") {
		t.Fatalf("snapshot missing secret ref")
	}

	// 2. All six pages render with real service data.
	app.selectedToolID = "glab"
	app.page = pageTasks
	renderApp(t, app, "02_tasks", outDir)
	app.page = pageTools
	renderApp(t, app, "03_tools_glab", outDir)
	app.selectedToolID = "rg"
	renderApp(t, app, "04_tools_rg", outDir)
	app.selectedToolID = "mytool"
	renderApp(t, app, "05_tools_mytool", outDir)
	app.page = pageMCP
	renderApp(t, app, "06_mcp", outDir)
	app.page = pageWorkspace
	renderApp(t, app, "07_workspace", outDir)
	app.page = pageSecurity
	renderApp(t, app, "08_security", outDir)
	app.page = pageAudit
	renderApp(t, app, "09_audit", outDir)

	// 3. Paused state with the top bar + paused banner.
	if err := svc.SetArmed(false); err != nil {
		t.Fatalf("pause: %v", err)
	}
	app.page = pageTasks
	renderApp(t, app, "10_paused", outDir)

	// 4. Modals: tool add (preset catalog), manual command, MCP add, one-time token.
	app.openToolModal()
	renderApp(t, app, "11_tool_modal", outDir)
	app.toolModalOpen = false

	app.manualModalOpen = true
	app.manualToolID = "glab"
	app.manualPath = "mr list"
	renderApp(t, app, "12_manual_modal", outDir)
	app.manualModalOpen = false

	app.openMCPModal()
	app.mcpForm.ID = "formserver"
	app.mcpForm.Transport = "http"
	app.mcpForm.URL = "https://example.com/mcp"
	app.mcpForm.EnvRows = []mcpSecretRow{{Name: "API_TOKEN", Ref: "form-secret", Value: "inline-secret-value-123"}}
	renderApp(t, app, "13_mcp_modal", outDir)
	app.mcpModalOpen = false

	app.rotateToken()
	if app.oneTimeToken == "" {
		t.Fatalf("rotateToken did not produce a one-time token")
	}
	renderApp(t, app, "14_token_modal", outDir)
	app.closeTokenModal()
	if app.oneTimeToken != "" || app.tokenModalOpen {
		t.Fatalf("closeTokenModal did not clear one-time token")
	}

	// 5. Expanded group rendering (seeded lazily-expanded children).
	app.expandedGroups[groupKey("glab", []string{"mr"})] = true
	app.groupKids[groupKey("glab", []string{"mr"})] = []bridge.CommandInfo{{
		Path: []string{"mr", "list"}, Name: "list", IsLeaf: true, Policy: bridge.PolicyDeny, Source: "discovered",
	}}
	app.selectedToolID = "glab"
	app.page = pageTools
	renderApp(t, app, "15_tools_expanded", outDir)
}

func TestJobFilteringAndActions(t *testing.T) {
	statuses := []string{
		bridge.StatusPendingReview,
		bridge.StatusQueued,
		bridge.StatusRunning,
		bridge.StatusCompleted,
		bridge.StatusFailed,
		bridge.StatusTimeout,
		bridge.StatusRejected,
		bridge.StatusCancelled,
		bridge.StatusExpired,
	}
	jobs := make([]bridge.JobDTO, 0, len(statuses))
	for i, st := range statuses {
		jobs = append(jobs, bridge.JobDTO{
			ID:          strings.Repeat("a", 31) + string(rune('0'+i)),
			Status:      st,
			Terminal:    bridge.IsTerminalStatus(st),
			Approveable: st == bridge.StatusPendingReview,
			Cancellable: st == bridge.StatusPendingReview || st == bridge.StatusQueued || st == bridge.StatusRunning,
		})
	}
	pending := filterJobsByTab(jobs, taskTabPending)
	running := filterJobsByTab(jobs, taskTabRunning)
	history := filterJobsByTab(jobs, taskTabHistory)
	if len(pending) != 1 || pending[0].Status != bridge.StatusPendingReview {
		t.Fatalf("pending filter: %+v", pending)
	}
	if len(running) != 2 {
		t.Fatalf("running filter expected 2, got %d", len(running))
	}
	if len(history) != 6 {
		t.Fatalf("history filter expected 6, got %d", len(history))
	}
	for _, j := range jobs {
		approve, reject, cancel := jobActions(j)
		if approve != j.Approveable {
			t.Fatalf("approve mismatch for %s", j.Status)
		}
		if reject != (j.Status == bridge.StatusPendingReview) {
			t.Fatalf("reject mismatch for %s", j.Status)
		}
		if cancel != j.Cancellable {
			t.Fatalf("cancel mismatch for %s", j.Status)
		}
		if j.Terminal && (approve || reject || cancel) {
			t.Fatalf("terminal job %s exposed actions", j.Status)
		}
	}

	// Every status maps to one of the three tabs and has a non-empty label.
	for _, st := range statuses {
		tab := jobTabForStatus(st)
		if tab != taskTabPending && tab != taskTabRunning && tab != taskTabHistory {
			t.Fatalf("bad tab %d for %s", tab, st)
		}
		if jobStatusLabel(st) == "" {
			t.Fatalf("empty label for %s", st)
		}
	}
}

func TestHardDeniedLockCannotBeOverridden(t *testing.T) {
	svc, dir, _ := newTestService(t)
	app := New(svc)
	fakeExe := writeFakeExe(t, dir, "glab.exe")
	if _, err := svc.AddTool(bridge.ToolAddRequest{ID: "glab", Executable: fakeExe, Preset: "glab"}); err != nil {
		t.Fatalf("add glab: %v", err)
	}
	tool, err := svc.InspectTool("glab")
	if err != nil {
		t.Fatalf("inspect glab: %v", err)
	}
	foundHard := false
	for _, cmd := range tool.Commands {
		if len(cmd.Path) == 1 && cmd.Path[0] == "auth" && cmd.HardDenied {
			foundHard = true
			if cmd.HardReason == "" {
				t.Fatalf("hard denied command missing reason")
			}
		}
	}
	if !foundHard {
		t.Fatalf("expected hard-denied auth command in glab tool commands")
	}

	// UI action path must not override a hard-deny path.
	app.setToolPolicy("glab", []string{"auth"}, bridge.PolicyAllow)
	toasts := app.takeToasts()
	joined := strings.Join(toasts, "\n")
	if !strings.Contains(joined, "永久锁定") {
		t.Fatalf("expected hard-lock toast, got %q", joined)
	}
	after, err := svc.InspectTool("glab")
	if err != nil {
		t.Fatalf("inspect after: %v", err)
	}
	for _, r := range after.Rules {
		if len(r.Path) == 1 && r.Path[0] == "auth" && r.Policy == bridge.PolicyAllow {
			t.Fatalf("hard-denied path was overridden: %+v", r)
		}
	}
	// Non-leaf group policy changes are rejected by the service too.
	app.setToolPolicy("glab", []string{"mr"}, bridge.PolicyAllow)
	if !strings.Contains(strings.Join(app.takeToasts(), "\n"), "失败") {
		t.Fatalf("expected group policy rejection toast")
	}
}

func TestApprovalNotReentrant(t *testing.T) {
	svc, _, _ := newTestService(t)
	app := New(svc)

	// Missing job is rejected without triggering approval.
	app.approveJob("missing-job")
	msgs := strings.Join(app.takeToasts(), "\n")
	if !strings.Contains(msgs, "批准失败") || strings.Contains(msgs, "已批准") {
		t.Fatalf("unexpected toast for missing job: %q", msgs)
	}

	// While an approval for the same job is in flight, repeated calls are ignored.
	app.setBusy("job:approve:same", true)
	app.approveJob("same")
	if got := app.takeToasts(); len(got) != 0 {
		t.Fatalf("re-entrant approve should be ignored while busy, got %q", got)
	}
	app.setBusy("job:approve:same", false)
}

func TestNoSecretLeakAndOneTimeToken(t *testing.T) {
	svc, dir, configPath := newTestService(t)
	app := New(svc)
	fakeExe := writeFakeExe(t, dir, "srv.exe")

	// MCP secret stored via service.
	const secretVal = "mcp-secret-value-abc123"
	if err := svc.SetSecret("mcp-ref", secretVal); err != nil {
		t.Fatalf("set secret: %v", err)
	}
	if _, err := svc.AddMCPServer(bridge.MCPAddRequest{
		ID:          "leakcheck",
		Transport:   "stdio",
		Executable:  fakeExe,
		EnvRefs:     map[string]string{"TOKEN": "mcp-ref"},
		HeadersRefs: map[string]string{"X-Key": "mcp-ref"},
	}); err != nil {
		t.Fatalf("add mcp: %v", err)
	}

	// Rotate via UI: token lives only in the one-time modal state.
	app.rotateToken()
	tok := app.oneTimeToken
	if tok == "" {
		t.Fatalf("expected one-time token")
	}
	if tos := strings.Join(app.takeToasts(), "\n"); !strings.Contains(tos, "轮换") {
		t.Fatalf("expected rotation toast, got %q", tos)
	}
	snap := svc.Snapshot()
	if snap.Auth.TokenMasked == tok {
		t.Fatalf("masked token equals plaintext token")
	}
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), tok) {
		t.Fatalf("snapshot leaked plaintext token")
	}
	if strings.Contains(string(raw), secretVal) {
		t.Fatalf("snapshot leaked MCP secret")
	}
	if !strings.Contains(snap.Auth.TokenMasked, "…") && !strings.Contains(snap.Auth.TokenMasked, "*") {
		t.Logf("token mask format: %q", snap.Auth.TokenMasked)
	}
	app.closeTokenModal()
	if app.oneTimeToken != "" || app.tokenModalOpen || app.tokenModalTitle != "" {
		t.Fatalf("one-time token state not cleared on modal close")
	}

	// Submit MCP form through UI: secret values must be scrubbed before the
	// async work starts and never appear in config/audit.
	const formSecret = "form-inline-secret-999"
	const formHeader = "header-inline-secret-888"
	app.mcpForm = mcpAddForm{
		ID:         "formmcp",
		Transport:  "stdio",
		Executable: fakeExe,
		ArgsText:   "--stdio\n--flag",
		EnvRows:    []mcpSecretRow{{Name: "API_TOKEN", Ref: "form-token", Value: formSecret}},
		HeaderRows: []mcpSecretRow{{Name: "Authorization", Ref: "form-header", Value: formHeader}},
	}
	app.mcpModalOpen = true
	app.submitMCPForm()
	if len(app.mcpForm.EnvRows) != 1 || app.mcpForm.EnvRows[0].Value != "" {
		t.Fatalf("env secret value not scrubbed from form immediately")
	}
	if len(app.mcpForm.HeaderRows) != 1 || app.mcpForm.HeaderRows[0].Value != "" {
		t.Fatalf("header secret value not scrubbed from form immediately")
	}
	waitFor(t, "mcp form submission", 5*time.Second, func() bool {
		return !app.isBusy("mcp:add")
	})
	if app.mcpForm.Err != "" {
		t.Fatalf("mcp form submission failed: %s", app.mcpForm.Err)
	}
	if app.mcpModalOpen {
		t.Fatalf("mcp modal should close after successful add")
	}

	if err := svc.SetArmed(true); err != nil {
		t.Fatalf("arm: %v", err)
	}
	app.setToolPolicy("nonexistent-tool", []string{"x"}, bridge.PolicyAllow)

	// Scan every file under the temp dir (config, audit cache, secret blobs) for
	// plaintext secrets; gb.token is an intentional deployment artifact and is
	// excluded by only checking the config file + secret dir + snapshot.
	cfgBytes, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	for _, secret := range []string{secretVal, formSecret, formHeader, tok} {
		if strings.Contains(string(cfgBytes), secret) {
			t.Fatalf("config.json leaked secret %q", secret)
		}
	}
	secretsDir := filepath.Join(filepath.Dir(configPath), "secrets")
	if entries, err := os.ReadDir(secretsDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			b, rerr := os.ReadFile(filepath.Join(secretsDir, e.Name()))
			if rerr != nil {
				continue
			}
			for _, secret := range []string{secretVal, formSecret, formHeader} {
				if bytes.Contains(b, []byte(secret)) {
					t.Fatalf("secret store file %s leaked plaintext %q", e.Name(), secret)
				}
			}
		}
	}
	finalSnap := svc.Snapshot()
	finalRaw, _ := json.Marshal(finalSnap)
	for _, secret := range []string{secretVal, formSecret, formHeader, tok} {
		if strings.Contains(string(finalRaw), secret) {
			t.Fatalf("final snapshot leaked secret %q", secret)
		}
	}
	// Audit entries never contain secret values.
	for _, e := range finalSnap.Audit {
		for _, secret := range []string{secretVal, formSecret, formHeader, tok} {
			if strings.Contains(e.Detail+e.Reason+e.Action, secret) {
				t.Fatalf("audit entry leaked secret %q: %+v", secret, e)
			}
		}
	}
	if strings.Contains(app.workspaceInput, formSecret) {
		t.Fatalf("app state contains secret")
	}
}

func TestGracefulShutdown(t *testing.T) {
	svc, _, _ := newTestService(t)
	app := New(svc)
	var qcalls int32
	done := make(chan struct{}, 1)
	app.quitApp = func() {
		atomic.AddInt32(&qcalls, 1)
		select {
		case done <- struct{}{}:
		default:
		}
	}
	go app.watchShutdown()
	svc.RequestShutdown()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("shutdown request did not reach the app")
	}
	if !app.quitting {
		t.Fatalf("app.quitting not set")
	}
	if svc.Snapshot().ServiceRunning {
		t.Fatalf("service should be stopped after shutdown")
	}
	// Idempotent: repeated shutdown requests must not double-quit.
	app.handleShutdownRequest()
	app.requestQuit()
	if got := atomic.LoadInt32(&qcalls); got != 1 {
		t.Fatalf("quit callback called %d times, want 1", got)
	}
}

func TestOnboardingAndNavigation(t *testing.T) {
	svc, dir, _ := newTestService(t)
	app := New(svc)
	steps := app.onboardingSteps(svc.Snapshot())
	if len(steps) != 5 {
		t.Fatalf("expected 5 onboarding steps, got %d", len(steps))
	}
	for i, s := range steps {
		if s.Done {
			t.Fatalf("step %d should start incomplete", i)
		}
	}
	// Action navigation follows the step.
	steps[0].Action()
	if app.page != pageSecurity {
		t.Fatalf("step 0 action page=%q", app.page)
	}
	steps[1].Action()
	if app.page != pageWorkspace {
		t.Fatalf("step 1 action page=%q", app.page)
	}
	steps[2].Action()
	if app.page != pageTools {
		t.Fatalf("step 2 action page=%q", app.page)
	}
	app.goPage(pageTasks)
	steps[4].Action()
	if snap := svc.Snapshot(); !snap.Armed {
		t.Fatalf("step 4 action should arm the gateway")
	}

	// Drive real service configuration and re-check step completion.
	if err := svc.AddWorkspaceRoot(dir); err != nil {
		t.Fatalf("add root: %v", err)
	}
	if err := svc.SetDefaultWorkspace(dir); err != nil {
		t.Fatalf("set default: %v", err)
	}
	fakeExe := writeFakeExe(t, dir, "rg.exe")
	if _, err := svc.AddTool(bridge.ToolAddRequest{ID: "rg", Executable: fakeExe, Preset: "rg"}); err != nil {
		t.Fatalf("add rg: %v", err)
	}
	if err := svc.SetToolPolicy("rg", []string{}, bridge.PolicyAllow); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	steps = app.onboardingSteps(svc.Snapshot())
	if !steps[1].Done || !steps[2].Done || !steps[3].Done || !steps[4].Done {
		t.Fatalf("steps not marked done: %+v", steps)
	}
	if steps[0].Done {
		t.Fatalf("install step should still be incomplete without InstallClient")
	}
}

func TestHiddenHooksDoNotEmitDesktopNotifications(t *testing.T) {
	// User feedback: the bottom-right OS notification popup is too noisy.
	// Guard the source: the desktop package must not reference MyGo's
	// notification APIs at all.
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read desktop package dir: %v", err)
	}
	forbidden := []string{"NewNotification", "NotificationsSupported", "OnNotificationClick", "notifyDesktop", "desktopNotify"}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, rerr := os.ReadFile(name)
		if rerr != nil {
			t.Fatalf("read %s: %v", name, rerr)
		}
		for _, bad := range forbidden {
			if strings.Contains(string(src), bad) {
				t.Fatalf("%s still references OS notification API %q", name, bad)
			}
		}
	}

	svc, _, _ := newTestService(t)
	app := New(svc)
	// In headless tests the window is absent (hidden); hooks must only refresh
	// the quiet chrome (title/tray/tooltip) and in-window toasts.
	if app.win != nil {
		t.Fatalf("expected hidden/headless app without a window")
	}
	if snap := svc.Snapshot(); snap.PendingReview != 0 || snap.Running != 0 {
		t.Fatalf("unexpected job counts in fresh service")
	}

	app.handleReview(bridge.JobDTO{ID: "job-review", Status: bridge.StatusPendingReview})
	app.handleJobDone(bridge.JobDTO{ID: "job-done", Status: bridge.StatusCompleted})
	if got := app.takeToasts(); len(got) != 0 {
		t.Fatalf("review/done hooks should not queue noisy toasts, got %q", got)
	}
	if !strings.HasPrefix(app.chrome.Title, "gemini-bridge · ") {
		t.Fatalf("chrome title not refreshed after hidden hooks: %q", app.chrome.Title)
	}
	if app.chrome.PendingLabel != "待审批 (0)" || app.chrome.RunningLabel != "运行中任务 (0)" || app.chrome.Tooltip == "" {
		t.Fatalf("tray chrome not refreshed: %+v", app.chrome)
	}

	// Peer rejection stays in-window (toast) and never pops an OS notification.
	app.handlePeerRejected("unexpected client image")
	toasts := app.takeToasts()
	if len(toasts) != 1 || !strings.Contains(toasts[0], "已拦截未授权连接") {
		t.Fatalf("expected in-window peer rejection toast, got %q", toasts)
	}
	// Fault also stays in-window.
	app.handleFault("pipe listener failed")
	if got := app.takeToasts(); len(got) != 1 || !strings.Contains(got[0], "服务故障") {
		t.Fatalf("expected in-window fault toast, got %q", got)
	}
}

func TestChromeTitleAndTrayCounts(t *testing.T) {
	base := bridge.Snapshot{
		Auth: bridge.AuthDTO{Strict: true},
	}
	cases := []struct {
		name       string
		mutate     func(*bridge.Snapshot)
		title      string
		tooltip    string
		pending    string
		running    string
		armLabel   string
		runEnabled bool
	}{
		{
			name: "paused with pending and active",
			mutate: func(s *bridge.Snapshot) {
				s.Armed = false
				s.Paused = true
				s.PendingReview = 2
				s.Running = 1
				s.Queued = 1
			},
			title:      "gemini-bridge · Paused · 2 待批",
			tooltip:    "gemini-bridge · Paused · 2 待批 · 2 运行中",
			pending:    "待审批 (2)",
			running:    "运行中任务 (2)",
			armLabel:   "Paused（已暂停）",
			runEnabled: true,
		},
		{
			name: "armed running",
			mutate: func(s *bridge.Snapshot) {
				s.Armed = true
				s.Running = 1
			},
			title:      "gemini-bridge · Armed · 1 运行中",
			tooltip:    "gemini-bridge · Armed · 0 待批 · 1 运行中",
			pending:    "待审批 (0)",
			running:    "运行中任务 (1)",
			armLabel:   "Armed（已启用）",
			runEnabled: true,
		},
		{
			name: "armed idle",
			mutate: func(s *bridge.Snapshot) {
				s.Armed = true
			},
			title:      "gemini-bridge · Armed",
			tooltip:    "gemini-bridge · Armed · 0 待批 · 0 运行中",
			pending:    "待审批 (0)",
			running:    "运行中任务 (0)",
			armLabel:   "Armed（已启用）",
			runEnabled: false,
		},
		{
			name: "fault",
			mutate: func(s *bridge.Snapshot) {
				s.Armed = true
				s.Fault = "listener failed"
				s.PendingReview = 1
			},
			title:      "gemini-bridge · 故障",
			tooltip:    "gemini-bridge · 故障 · 1 待批 · 0 运行中",
			pending:    "待审批 (1)",
			running:    "运行中任务 (0)",
			armLabel:   "Armed（已启用）",
			runEnabled: false,
		},
	}
	for _, tc := range cases {
		snap := base
		tc.mutate(&snap)
		chrome := computeChrome(snap)
		if chrome.Title != tc.title {
			t.Fatalf("%s: title=%q want %q", tc.name, chrome.Title, tc.title)
		}
		if chrome.Tooltip != tc.tooltip {
			t.Fatalf("%s: tooltip=%q want %q", tc.name, chrome.Tooltip, tc.tooltip)
		}
		if chrome.PendingLabel != tc.pending || chrome.RunningLabel != tc.running {
			t.Fatalf("%s: labels pending=%q running=%q", tc.name, chrome.PendingLabel, chrome.RunningLabel)
		}
		if chrome.ArmLabel != tc.armLabel || chrome.RunningEnabled != tc.runEnabled {
			t.Fatalf("%s: arm=%q runEnabled=%v", tc.name, chrome.ArmLabel, chrome.RunningEnabled)
		}
		if !chrome.StrictChecked {
			t.Fatalf("%s: strict state not reflected in tray chrome", tc.name)
		}
		if chrome.Armed != snap.Armed {
			t.Fatalf("%s: armed mismatch", tc.name)
		}
	}

	// syncChrome applies the same computation on the real service snapshot.
	svc, _, _ := newTestService(t)
	app := New(svc)
	if err := svc.SetArmed(true); err != nil {
		t.Fatalf("arm: %v", err)
	}
	app.syncChrome()
	if app.chrome.Title != "gemini-bridge · Armed" || app.chrome.PendingLabel != "待审批 (0)" || app.chrome.RunningLabel != "运行中任务 (0)" {
		t.Fatalf("syncChrome chrome mismatch: %+v", app.chrome)
	}
	if app.chrome.Tooltip != "gemini-bridge · Armed · 0 待批 · 0 运行中" {
		t.Fatalf("syncChrome tooltip mismatch: %q", app.chrome.Tooltip)
	}
	if jobDisplayName(bridge.JobDTO{Kind: "mcp", Server: "s", MCPTool: "t"}) == "" {
		t.Fatalf("jobDisplayName returned empty")
	}
}

func TestJobStatusesRenderWithoutPanic(t *testing.T) {
	svc, _, _ := newTestService(t)
	app := New(svc)
	snap := svc.Snapshot()
	statuses := []string{
		bridge.StatusPendingReview,
		bridge.StatusQueued,
		bridge.StatusRunning,
		bridge.StatusCompleted,
		bridge.StatusFailed,
		bridge.StatusTimeout,
		bridge.StatusRejected,
		bridge.StatusCancelled,
		bridge.StatusExpired,
	}
	for _, st := range statuses {
		st := st
		job := bridge.JobDTO{
			ID:          "job-" + st,
			Kind:        "cli",
			Session:     "sess",
			Tool:        "rg",
			Argv:        []string{"pattern", "."},
			Cwd:         `C:\work`,
			Status:      st,
			Terminal:    bridge.IsTerminalStatus(st),
			Policy:      bridge.PolicyReview,
			Reason:      "matched review rule",
			MatchedPath: []string{"pattern"},
			CreatedAt:   time.Now().Format(time.RFC3339),
			Approveable: st == bridge.StatusPendingReview,
			Cancellable: st == bridge.StatusPendingReview || st == bridge.StatusQueued || st == bridge.StatusRunning,
		}
		if st == bridge.StatusCompleted || st == bridge.StatusFailed {
			job.FinishedAt = time.Now().Format(time.RFC3339)
			exit := 0
			if st == bridge.StatusFailed {
				exit = 2
				job.Error = "exit status 2"
				job.ErrorCode = "exit_nonzero"
			}
			job.ExitCode = &exit
		}
		app.selectedJobID = job.ID
		app.outputTab = 0
		img := ui.Render(func(c *ui.Context) {
			c.SetTheme(app.theme)
			ui.Column(c).Fill().Padding(12).Children(func() {
				a := app
				a.renderJobCard(c, job)
				a.renderJobDetail(c, snap, job)
			})
		}, 1080, 900, 1.0)
		if img == nil {
			t.Fatalf("render failed for status %s", st)
		}
	}
	// Drop stale output cache entries created for synthetic jobs.
	app.jobOutputs = map[string]*jobOutputCache{}
}

func TestInitialOpenFaultShownInBanner(t *testing.T) {
	// bridge.Open failure: even without a live service the open error must be
	// surfaced in the top fault banner and chrome title.
	app := NewWithFault(nil, "config is corrupt: invalid JSON")
	app.page = pageTasks
	snap := app.snapshot()
	if snap.Fault != "config is corrupt: invalid JSON" {
		t.Fatalf("initial open fault missing from snapshot: %q", snap.Fault)
	}
	if chrome := computeChrome(snap); chrome.Title != "gemini-bridge · 故障" {
		t.Fatalf("fault title = %q", chrome.Title)
	}
	renderApp(t, app, "initial_open_fault", "")

	// A healthy service plus an open error still surfaces the fallback fault.
	svc, _, _ := newTestService(t)
	appFallback := NewWithFault(svc, "open failed: permission denied")
	if appFallback.snapshot().Fault != "open failed: permission denied" {
		t.Fatalf("fallback fault missing: %q", appFallback.snapshot().Fault)
	}

	// A runtime service fault takes precedence over the initial open error.
	svc.SetFault("pipe listener failed")
	appContract := NewWithFault(svc, "open failed")
	if got := appContract.snapshot().Fault; got != "pipe listener failed" {
		t.Fatalf("service fault should take precedence, got %q", got)
	}
}

func TestSecurityPageRendersRegisteredSlots(t *testing.T) {
	svc, _, _ := newTestService(t)
	app := New(svc)
	app.page = pageSecurity
	base := svc.Snapshot()
	base.Auth.Clients = []bridge.AuthClientDTO{
		{
			Path:          `C:\Users\dev\.gemini\users\user1\gb.exe`,
			Identity:      "sha256:aaaaaaaaaaaaaaaa:1234",
			Installed:     true,
			IdentityState: "ok",
			TokenPath:     `C:\Users\dev\.gemini\users\user1\gb.token`,
			TokenDeployed: true,
		},
		{
			Path:          `C:\Users\dev\.gemini\users\user2\gb.exe`,
			Installed:     false,
			IdentityState: "missing",
			TokenPath:     `C:\Users\dev\.gemini\users\user2\gb.token`,
			TokenDeployed: false,
		},
	}
	base.Auth.ClientPath = base.Auth.Clients[0].Path
	base.Auth.ClientInstalled = true
	base.Auth.ClientIdentityState = "ok"
	base.Auth.TokenDeployed = false
	for _, sz := range b3Sizes {
		renderShot(t, app, base, "security_slots", sz, "")
	}
}
