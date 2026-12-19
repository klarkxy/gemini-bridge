package desktop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gemini-bridge/internal/bridge"

	"github.com/egoist/mygo/ui"
)

// shotSize is one viewport in the B3 layout matrix. Scale is device pixels
// per DIP, so a 1.5/2.0 entry exercises high-DPI rasterisation.
type shotSize struct {
	name  string
	w, h  int
	scale float32
}

var b3Sizes = []shotSize{
	{"960x600", 960, 600, 1},
	{"1320x820", 1320, 820, 1},
	{"960x600@2x", 960, 600, 2},
	{"1320x820@1.5x", 1320, 820, 1.5},
}

// renderShot renders the whole window from an explicit snapshot. Files are
// only written when UI_SNAPSHOT_DIR is set, so the normal test run stays
// side-effect free while still checking every state for render panics.
func renderShot(t *testing.T, app *App, snap bridge.Snapshot, name string, sz shotSize, outDir string) {
	t.Helper()
	img := ui.Render(func(c *ui.Context) {
		app.renderRoot(c, snap)
	}, sz.w, sz.h, sz.scale)
	if img == nil {
		t.Fatalf("ui.Render returned nil for %s @ %s", name, sz.name)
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
	if err := os.WriteFile(filepath.Join(outDir, name+"__"+sz.name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write png %s: %v", name, err)
	}
}

// wireB3App builds an app on a real service with tools, an MCP server and a
// workspace, mirroring the production wiring used by the other tests.
func wireB3App(t *testing.T) (*App, *bridge.Service, string) {
	t.Helper()
	svc, dir, _ := newTestService(t)
	app := New(svc)
	if err := svc.AddWorkspaceRoot(dir); err != nil {
		t.Fatalf("add workspace root: %v", err)
	}
	if err := svc.SetDefaultWorkspace(dir); err != nil {
		t.Fatalf("set default workspace: %v", err)
	}
	fakeExe := writeFakeExe(t, dir, "fakecli.exe")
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
	if err := svc.SetSecret("mcp-token", "mcp-b3-secret-value"); err != nil {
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
	if err := svc.SetArmed(true); err != nil {
		t.Fatalf("arm: %v", err)
	}
	return app, svc, dir
}

// seedOutput pre-loads the incremental output cache for a synthetic job so
// the detail view renders without touching the service.
func seedOutput(a *App, jobID, status, stdout, stderr string, truncated, gap bool, availableFrom int64) {
	cache := &jobOutputCache{
		ID:            jobID,
		Loaded:        true,
		Status:        status,
		Terminal:      bridge.IsTerminalStatus(status),
		NextOffset:    int64(len(stdout) + len(stderr)),
		AvailableFrom: availableFrom,
		Truncated:     truncated,
		GapReset:      gap,
	}
	cache.Stdout.WriteString(stdout)
	cache.Stderr.WriteString(stderr)
	a.jobOutputs[jobID] = cache
}

func syntheticJob(id, status string) bridge.JobDTO {
	now := time.Now()
	job := bridge.JobDTO{
		ID:          id,
		Kind:        "cli",
		Session:     "agent-7f3a",
		Tool:        "glab",
		Argv:        []string{"mr", "list", "--state", "opened", "--per-page", "50"},
		Cwd:         `C:\Users\dev\projects\gemini-bridge`,
		Status:      status,
		Terminal:    bridge.IsTerminalStatus(status),
		Policy:      bridge.PolicyReview,
		Reason:      "matched review rule: mr list",
		MatchedPath: []string{"mr", "list"},
		CreatedAt:   now.Add(-4 * time.Minute).Format(time.RFC3339Nano),
		Approveable: status == bridge.StatusPendingReview,
		Cancellable: status == bridge.StatusPendingReview || status == bridge.StatusQueued || status == bridge.StatusRunning,
	}
	switch status {
	case bridge.StatusPendingReview:
		job.ReviewDeadline = now.Add(6 * time.Minute).Format(time.RFC3339Nano)
	case bridge.StatusQueued:
		job.StartedAt = ""
	case bridge.StatusRunning:
		job.StartedAt = now.Add(-3 * time.Minute).Format(time.RFC3339Nano)
		job.DurationMs = 183000
	default:
		job.StartedAt = now.Add(-3 * time.Minute).Format(time.RFC3339Nano)
		job.FinishedAt = now.Add(-1 * time.Minute).Format(time.RFC3339Nano)
		job.DurationMs = 142000
	}
	return job
}

// TestB3StateMatrix renders the ten core UI states across the minimum and
// comfortable window sizes plus high-DPI scales.
func TestB3StateMatrix(t *testing.T) {
	outDir := os.Getenv("UI_SNAPSHOT_DIR")

	type state struct {
		name  string
		build func(t *testing.T) (*App, bridge.Snapshot)
	}

	states := []state{
		{"01_onboarding", func(t *testing.T) (*App, bridge.Snapshot) {
			svc, _, _ := newTestService(t)
			app := New(svc)
			app.page = pageTasks
			return app, svc.Snapshot()
		}},
		{"02_paused_running", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			if err := svc.SetArmed(false); err != nil {
				t.Fatalf("pause: %v", err)
			}
			snap := svc.Snapshot()
			running := syntheticJob("job-running-0001", bridge.StatusRunning)
			queued := syntheticJob("job-queued-0002", bridge.StatusQueued)
			snap.Jobs = []bridge.JobDTO{running, queued}
			snap.Running = 1
			snap.Queued = 1
			snap.TotalJobs = 2
			app.page = pageTasks
			app.taskTab = taskTabRunning
			app.selectedJobID = running.ID
			seedOutput(app, running.ID, bridge.StatusRunning,
				"Enumerating merge requests…\n[1/50] !412  feat: tool gateway  draft\n[2/50] !409  fix: pipe handshake  opened\n",
				"warning: slow upstream response\n", false, false, 0)
			app.svc = nil
			return app, snap
		}},
		{"03_tools_tree_expanded", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			mrKey := groupKey("glab", []string{"mr"})
			app.expandedGroups[mrKey] = true
			app.groupKids[mrKey] = []bridge.CommandInfo{
				{Path: []string{"mr", "list"}, Name: "list", IsLeaf: true, Policy: bridge.PolicyDeny, Source: "discovered", Description: "List merge requests"},
				{Path: []string{"mr", "view"}, Name: "view", IsLeaf: true, Policy: bridge.PolicyDeny, Source: "discovered", Description: "Show one merge request"},
				{Path: []string{"mr", "merge"}, Name: "merge", IsLeaf: true, Policy: bridge.PolicyDeny, Source: "discovered", Description: "Merge a merge request"},
				{Path: []string{"mr", "auth"}, Name: "auth", IsLeaf: true, HardDenied: true, HardReason: "command path is permanently blocked: mr auth", Source: "preset"},
			}
			// A group near the top of the tree, so the nested level is visible
			// without scrolling the detail pane.
			ciKey := groupKey("glab", []string{"ci"})
			app.expandedGroups[ciKey] = true
			app.groupKids[ciKey] = []bridge.CommandInfo{
				{Path: []string{"ci", "status"}, Name: "status", IsLeaf: true, Policy: bridge.PolicyDeny, Source: "discovered", Description: "Show pipeline status for a commit"},
				{Path: []string{"ci", "lint"}, Name: "lint", IsLeaf: true, Policy: bridge.PolicyDeny, Source: "discovered", Description: "Run a CI lint check"},
				{Path: []string{"ci", "token"}, Name: "token", IsLeaf: true, HardDenied: true, HardReason: "command path is permanently blocked: ci token", Source: "preset"},
			}
			if err := svc.SetToolPolicy("glab", []string{"mr", "list"}, bridge.PolicyAllow); err != nil {
				t.Fatalf("set mr list policy: %v", err)
			}
			if err := svc.SetToolPolicy("glab", []string{"ci", "status"}, bridge.PolicyReview); err != nil {
				t.Fatalf("set ci status policy: %v", err)
			}
			app.page = pageTools
			app.selectedToolID = "glab"
			return app, svc.Snapshot()
		}},
		{"04_tools_hard_locked", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			app.page = pageTools
			app.selectedToolID = "glab"
			return app, svc.Snapshot()
		}},
		{"05_mcp_schema_preview", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			snap := svc.Snapshot()
			schema := json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Search query"},"limit":{"type":"integer","minimum":1,"maximum":100,"default":20},"state":{"type":"string","enum":["opened","closed","merged"]}},"required":["query"],"additionalProperties":false}`)
			snap.MCPServers[0].Enabled = true
			snap.MCPServers[0].Connected = true
			snap.MCPServers[0].Tools = []bridge.MCPToolDTO{
				{Name: "search_issues", Title: "Search issues", Description: "Search issues by query with pagination and state filter.", Policy: bridge.PolicyAllow, Schema: schema, SchemaHash: "9f2c41ab77e0d3c5b6a1"},
				{Name: "create_comment", Description: "Post a comment on an issue or merge request.", Policy: bridge.PolicyReview, Schema: schema, SchemaHash: "31aa0c7be5d94f2a10bc", SchemaChanged: true},
				{Name: "delete_repository", Description: "Permanently delete a repository. Destructive.", Policy: bridge.PolicyDeny, SchemaHash: "77c0de11aa9340bfe2"},
			}
			app.page = pageMCP
			app.selectedMCPID = "localmcp"
			app.schemaPreview = "localmcp|search_issues"
			app.svc = nil
			return app, snap
		}},
		{"06_job_pending_review", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			snap := svc.Snapshot()
			job := syntheticJob("job-review-0001", bridge.StatusPendingReview)
			job.Arguments = nil
			snap.Jobs = []bridge.JobDTO{job}
			snap.PendingReview = 1
			snap.TotalJobs = 1
			app.page = pageTasks
			app.taskTab = taskTabPending
			app.selectedJobID = job.ID
			seedOutput(app, job.ID, bridge.StatusPendingReview, "", "", false, false, 0)
			app.svc = nil
			return app, snap
		}},
		{"07_job_running_long", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			snap := svc.Snapshot()
			job := syntheticJob("job-running-0003", bridge.StatusRunning)
			job.OutputStart = 0
			job.OutputEnd = 4096
			snap.Jobs = []bridge.JobDTO{job}
			snap.Running = 1
			snap.TotalJobs = 1
			app.page = pageTasks
			app.taskTab = taskTabRunning
			app.selectedJobID = job.ID
			var sb strings.Builder
			for i := 1; i <= 24; i++ {
				fmt.Fprintf(&sb, "[%02d/50] !%d  chore: rebase branch %d onto main  (running)\n", i, 400+i, i)
			}
			seedOutput(app, job.ID, bridge.StatusRunning, sb.String(), "", false, false, 0)
			app.svc = nil
			return app, snap
		}},
		{"08_job_output_truncated", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			snap := svc.Snapshot()
			job := syntheticJob("job-done-0004", bridge.StatusCompleted)
			job.Truncated = true
			job.OutputStart = 262144
			job.OutputEnd = 1048576
			exit := 0
			job.ExitCode = &exit
			snap.Jobs = []bridge.JobDTO{job}
			snap.TotalJobs = 1
			app.page = pageTasks
			app.taskTab = taskTabHistory
			app.selectedJobID = job.ID
			seedOutput(app, job.ID, bridge.StatusCompleted,
				"… earlier 256 KB evicted from the ring buffer …\nbuild step 41/48 ok\nbuild step 42/48 ok\nbuild step 43/48 ok\n",
				"", true, true, 262144)
			app.svc = nil
			return app, snap
		}},
		{"09a_job_failed", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			snap := svc.Snapshot()
			job := syntheticJob("job-failed-0005", bridge.StatusFailed)
			exit := 2
			job.ExitCode = &exit
			job.Error = "exit status 2: command failed"
			job.ErrorCode = "exit_nonzero"
			snap.Jobs = []bridge.JobDTO{job}
			snap.TotalJobs = 1
			app.page = pageTasks
			app.taskTab = taskTabHistory
			app.selectedJobID = job.ID
			seedOutput(app, job.ID, bridge.StatusFailed, "checking out branch…\n", "fatal: could not read from remote repository\n", false, false, 0)
			app.svc = nil
			return app, snap
		}},
		{"09b_job_timeout", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			snap := svc.Snapshot()
			job := syntheticJob("job-timeout-0006", bridge.StatusTimeout)
			job.Error = "execution timed out after 120s; process tree terminated"
			job.ErrorCode = "timeout"
			snap.Jobs = []bridge.JobDTO{job}
			snap.TotalJobs = 1
			app.page = pageTasks
			app.taskTab = taskTabHistory
			app.selectedJobID = job.ID
			seedOutput(app, job.ID, bridge.StatusTimeout, "waiting for upstream…\n", "", false, false, 0)
			app.svc = nil
			return app, snap
		}},
		{"09c_job_cancelled", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			snap := svc.Snapshot()
			job := syntheticJob("job-cancelled-0007", bridge.StatusCancelled)
			job.Error = "cancelled by operator"
			job.ErrorCode = "cancelled"
			snap.Jobs = []bridge.JobDTO{job}
			snap.TotalJobs = 1
			app.page = pageTasks
			app.taskTab = taskTabHistory
			app.selectedJobID = job.ID
			seedOutput(app, job.ID, bridge.StatusCancelled, "partial output before cancel\n", "", false, false, 0)
			app.svc = nil
			return app, snap
		}},
		{"10a_security_strict", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			if _, _, err := svc.SetStrict(true); err != nil {
				t.Fatalf("set strict: %v", err)
			}
			app.page = pageSecurity
			return app, svc.Snapshot()
		}},
		{"10b_security_token_modal", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			app.page = pageSecurity
			app.rotateToken()
			if app.oneTimeToken == "" {
				t.Fatalf("rotateToken did not produce a one-time token")
			}
			snap := svc.Snapshot()
			if strings.Contains(fmt.Sprint(snap), app.oneTimeToken) {
				t.Fatalf("snapshot leaked one-time token")
			}
			return app, snap
		}},
		{"11_tool_modal", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			app.page = pageTools
			app.openToolModal()
			return app, svc.Snapshot()
		}},
		{"12_mcp_modal", func(t *testing.T) (*App, bridge.Snapshot) {
			app, svc, _ := wireB3App(t)
			app.page = pageMCP
			app.openMCPModal()
			app.mcpForm.ID = "formserver"
			app.mcpForm.Transport = "http"
			app.mcpForm.URL = "https://example.com/mcp"
			app.mcpForm.EnvRows = []mcpSecretRow{{Name: "API_TOKEN", Ref: "form-secret", Value: "inline-secret-value-123"}}
			app.mcpForm.HeaderRows = []mcpSecretRow{{Name: "Authorization", Ref: "form-header", Value: "inline-header-value-456"}}
			return app, svc.Snapshot()
		}},
	}

	for _, st := range states {
		st := st
		t.Run(st.name, func(t *testing.T) {
			app, snap := st.build(t)
			for _, sz := range b3Sizes {
				renderShot(t, app, snap, st.name, sz, outDir)
			}
			// The one-time token must never survive the render pass.
			app.closeTokenModal()
			if app.oneTimeToken != "" {
				t.Fatalf("one-time token still held after close")
			}
		})
	}
}
