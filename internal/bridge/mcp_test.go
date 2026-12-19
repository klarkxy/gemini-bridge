package bridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func testSHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func mcpToolsByName(tools []MCPToolInfo) map[string]MCPToolInfo {
	out := make(map[string]MCPToolInfo, len(tools))
	for _, tool := range tools {
		out[tool.Name] = tool
	}
	return out
}

func countPrefixedFiles(dir, prefix string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), prefix) {
			n++
		}
	}
	return n
}

func waitPrefixedFileCount(t *testing.T, dir, prefix string, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := countPrefixedFiles(dir, prefix)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d %s* entries in %s, got %d", want, prefix, dir, got)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func startHTTPMCPTestServer(t *testing.T, get func() *mcp.Server, deletes *atomic.Int32) string {
	t.Helper()
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return get() }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && deletes != nil {
			deletes.Add(1)
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

type testEchoIn struct {
	Msg string `json:"msg"`
}

type testEchoV2In struct {
	Msg   string `json:"msg"`
	Extra string `json:"extra"`
}

type testEchoOut struct {
	Echo string `json:"echo"`
}

type testFailIn struct {
	Msg string `json:"msg,omitempty"`
}

type testSlowIn struct {
	Ms int `json:"ms"`
}

type testSlowOut struct {
	Done bool `json:"done"`
}

func newTestMCPServer(mode string) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "gb-test-mcp", Version: "1.0.0"}, nil)
	if mode == "v2" {
		mcp.AddTool(srv, &mcp.Tool{Name: "echo", Description: "Echo text v2"}, func(ctx context.Context, _ *mcp.CallToolRequest, in testEchoV2In) (*mcp.CallToolResult, testEchoOut, error) {
			return nil, testEchoOut{Echo: "echo2:" + in.Msg + in.Extra}, nil
		})
	} else {
		mcp.AddTool(srv, &mcp.Tool{Name: "echo", Description: "Echo text"}, func(ctx context.Context, _ *mcp.CallToolRequest, in testEchoIn) (*mcp.CallToolResult, testEchoOut, error) {
			return nil, testEchoOut{Echo: "echo:" + in.Msg}, nil
		})
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "fail", Description: "Always fails"}, func(ctx context.Context, _ *mcp.CallToolRequest, in testFailIn) (*mcp.CallToolResult, any, error) {
		return nil, nil, errors.New("boom")
	})
	mcp.AddTool(srv, &mcp.Tool{Name: "slow", Description: "Sleep for ms milliseconds"}, func(ctx context.Context, _ *mcp.CallToolRequest, in testSlowIn) (*mcp.CallToolResult, testSlowOut, error) {
		select {
		case <-time.After(time.Duration(in.Ms) * time.Millisecond):
		case <-ctx.Done():
			return nil, testSlowOut{}, ctx.Err()
		}
		return nil, testSlowOut{Done: true}, nil
	})
	if mode == "oversize" || mode == "oversize2" {
		addRawSchemaTools(srv, mode)
	}
	return srv
}

func addRawSchemaTools(srv *mcp.Server, variant string) {
	bigDesc := strings.Repeat("x", mcpMaxSchemaBytes+1024)
	if variant == "oversize2" {
		bigDesc = strings.Repeat("y", mcpMaxSchemaBytes+2048)
	}
	handler := func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "raw-called"}}}, nil
	}
	srv.AddTool(&mcp.Tool{
		Name:        "big",
		Description: "oversized schema",
		InputSchema: map[string]any{
			"type":        "object",
			"description": bigDesc,
			"properties":  map[string]any{"must": map[string]any{"type": "string"}},
			"required":    []any{"must"},
		},
	}, handler)
	badSchema := map[string]any{"type": "object", "required": "msg"}
	if variant == "oversize2" {
		badSchema = map[string]any{"type": "object", "required": []any{42}}
	}
	srv.AddTool(&mcp.Tool{
		Name:        "badschema",
		Description: "invalid schema",
		InputSchema: badSchema,
	}, handler)
}

// TestMCPHelperProcess is re-executed as a stdio MCP server by the tests.
func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("GB_TEST_MCP_HELPER") != "1" {
		return
	}
	piddir := os.Getenv("GB_TEST_MCP_PIDDIR")
	alive := ""
	if piddir != "" {
		_ = os.MkdirAll(piddir, 0o755)
		pid := os.Getpid()
		_ = os.WriteFile(filepath.Join(piddir, fmt.Sprintf("started-%d", pid)), []byte("1"), 0o644)
		alive = filepath.Join(piddir, fmt.Sprintf("alive-%d", pid))
		_ = os.WriteFile(alive, []byte("1"), 0o644)
	}
	if d := os.Getenv("GB_TEST_MCP_DELAY_MS"); d != "" {
		if ms, err := time.ParseDuration(d + "ms"); err == nil {
			time.Sleep(ms)
		}
	}
	err := newTestMCPServer(os.Getenv("GB_TEST_MCP_MODE")).Run(context.Background(), &mcp.StdioTransport{})
	if alive != "" {
		_ = os.Remove(alive)
	}
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func stdioMCPTarget(id, mode string) MCPServerTarget {
	return stdioMCPTargetWithEnv(id, mode, nil)
}

func stdioMCPTargetWithEnv(id, mode string, extra map[string]string) MCPServerTarget {
	env := map[string]string{
		"GB_TEST_MCP_HELPER": "1",
		"GB_TEST_MCP_MODE":   mode,
	}
	for k, v := range extra {
		env[k] = v
	}
	return MCPServerTarget{
		ID:         id,
		Transport:  "stdio",
		Executable: os.Args[0],
		Args:       []string{"-test.run=^TestMCPHelperProcess$"},
		Env:        env,
	}
}

func TestMCPManagerStdio(t *testing.T) {
	mgr := NewMCPManager()
	defer mgr.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	res, err := mgr.Refresh(ctx, stdioMCPTarget("stdio", "v1"))
	if err != nil {
		t.Fatalf("refresh stdio: %v", err)
	}
	names := map[string]bool{}
	for _, tool := range res.Tools {
		names[tool.Name] = true
		if tool.SchemaHash == "" || len(tool.SchemaRaw) == 0 {
			t.Fatalf("tool %s missing schema/hash: %+v", tool.Name, tool)
		}
	}
	for _, want := range []string{"echo", "fail", "slow"} {
		if !names[want] {
			t.Fatalf("missing tool %s in %v", want, names)
		}
	}
	tools, connected, lastErr := mgr.Snapshot("stdio")
	if !connected || lastErr != "" || len(tools) != 3 {
		t.Fatalf("snapshot: connected=%v err=%q tools=%d", connected, lastErr, len(tools))
	}
	out := mgr.Call(ctx, "stdio", "echo", json.RawMessage(`{"msg":"hi"}`))
	if out.ErrorCode != "" || out.IsError {
		t.Fatalf("echo call: %+v", out)
	}
	if !strings.Contains(out.Text, "echo:hi") && !strings.Contains(string(out.Structured), "echo:hi") {
		t.Fatalf("echo result: %+v", out)
	}
	failOut := mgr.Call(ctx, "stdio", "fail", json.RawMessage(`{}`))
	if !failOut.IsError || failOut.ErrorCode != ErrCodeMCPToolError {
		t.Fatalf("fail call: %+v", failOut)
	}
	// Cancel/timeout a slow call via context.
	cctx, ccancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	slowOut := mgr.Call(cctx, "stdio", "slow", json.RawMessage(`{"ms":5000}`))
	ccancel()
	if slowOut.ErrorCode != ErrCodeExecutionTimeout {
		t.Fatalf("slow timeout: %+v", slowOut)
	}
	// Unknown tool / bad args never reach the wire.
	if o := mgr.Call(ctx, "stdio", "nope", json.RawMessage(`{}`)); o.ErrorCode != ErrCodeMCPToolNotFound {
		t.Fatalf("unknown tool: %+v", o)
	}
	if o := mgr.Call(ctx, "stdio", "echo", json.RawMessage(`[]`)); o.ErrorCode != ErrCodeInvalidArguments {
		t.Fatalf("non-object args: %+v", o)
	}
}

func TestMCPManagerHTTPAndNoReplay(t *testing.T) {
	var count atomic.Int32
	srv := mcp.NewServer(&mcp.Implementation{Name: "gb-http-mcp", Version: "1.0.0"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "echo", Description: "Echo text"}, func(ctx context.Context, _ *mcp.CallToolRequest, in testEchoIn) (*mcp.CallToolResult, testEchoOut, error) {
		return nil, testEchoOut{Echo: "http:" + in.Msg}, nil
	})
	mcp.AddTool(srv, &mcp.Tool{Name: "count", Description: "Counts invocations"}, func(ctx context.Context, _ *mcp.CallToolRequest, in testSlowIn) (*mcp.CallToolResult, testSlowOut, error) {
		count.Add(1)
		select {
		case <-time.After(time.Duration(in.Ms) * time.Millisecond):
		case <-ctx.Done():
			return nil, testSlowOut{}, ctx.Err()
		}
		return nil, testSlowOut{Done: true}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	mgr := NewMCPManager()
	defer mgr.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	res, err := mgr.Refresh(ctx, MCPServerTarget{ID: "http", Transport: "http", URL: ts.URL})
	if err != nil {
		t.Fatalf("http refresh: %v", err)
	}
	if len(res.Tools) != 2 {
		t.Fatalf("http tools: %+v", res.Tools)
	}
	out := mgr.Call(ctx, "http", "echo", json.RawMessage(`{"msg":"yo"}`))
	if out.ErrorCode != "" || out.IsError {
		t.Fatalf("http echo: %+v", out)
	}
	if !strings.Contains(out.Text, "http:yo") && !strings.Contains(string(out.Structured), "http:yo") {
		t.Fatalf("http echo result: %+v", out)
	}
	// Timeout on a slow call; the server-side tool must be invoked exactly once
	// (no automatic replay).
	cctx, ccancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	out = mgr.Call(cctx, "http", "count", json.RawMessage(`{"ms":5000}`))
	ccancel()
	if out.ErrorCode != ErrCodeExecutionTimeout {
		t.Fatalf("http slow timeout: %+v", out)
	}
	time.Sleep(300 * time.Millisecond)
	if got := count.Load(); got != 1 {
		t.Fatalf("tool call was replayed: count=%d", got)
	}
	out2 := mgr.Call(ctx, "http", "echo", json.RawMessage(`{"msg":"again"}`))
	if out2.ErrorCode != "" || !strings.Contains(out2.Text, "http:again") && !strings.Contains(string(out2.Structured), "http:again") {
		t.Fatalf("second http call: %+v", out2)
	}
}

func TestServiceMCPExecutionPolicyAndSchemaChange(t *testing.T) {
	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
		c.Limits.ExecutionTimeoutSecs = 10
	})
	fv := &FakeVerifier{}
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: fv})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	if err := svc.SetSecret("mcp-helper", "1"); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetSecret("mcp-mode", "v1"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddMCPServer(MCPAddRequest{
		ID: "testsrv", Transport: "stdio", Executable: os.Args[0],
		Args:    []string{"-test.run=^TestMCPHelperProcess$"},
		EnvRefs: map[string]string{"GB_TEST_MCP_HELPER": "mcp-helper", "GB_TEST_MCP_MODE": "mcp-mode"},
	}); err != nil {
		t.Fatalf("add mcp: %v", err)
	}
	dto, err := svc.SetMCPEnabled("testsrv", true)
	if err != nil {
		t.Fatalf("enable mcp: %v (dto=%+v)", err, dto)
	}
	if !dto.Connected || len(dto.Tools) != 3 {
		t.Fatalf("enabled mcp dto: %+v", dto)
	}
	hasRequired := false
	for _, tool := range dto.Tools {
		if tool.Name == "echo" && strings.Contains(string(tool.Schema), `"required"`) {
			hasRequired = true
		}
	}
	if err := svc.SetMCPToolPolicy("testsrv", "echo", PolicyAllow); err != nil {
		t.Fatal(err)
	}
	// Other tools stay default deny.
	if err := svc.SetMCPToolPolicy("testsrv", "fail", PolicyDeny); err != nil {
		t.Fatal(err)
	}

	token := svc.currentDataToken()
	principal := PrincipalForToken(token)
	callRaw := func(id int, tool, args string) *ProtocolResponse {
		payload := fmt.Sprintf(`{"version":2,"action":"call","api_key":%q,"job_id":%q,"server":"testsrv","tool":%q,"arguments":%s,"cwd":%q,"session":"mcp"}`, token, jid(id), tool, args, root)
		return svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, []byte(payload))
	}
	// Allowed call completes and streams text/structured output.
	resp := callRaw(1, "echo", `{"msg":"hi"}`)
	if resp.Status == StatusRejected {
		t.Fatalf("echo call unexpectedly rejected: %+v", resp)
	}
	view, err := svc.jobs.Wait(context.Background(), jid(1), 0, 15, principal, false)
	if err != nil {
		t.Fatalf("wait echo job: %v", err)
	}
	if view.Job.Status != StatusCompleted {
		t.Fatalf("echo job: status=%s code=%s err=%s", view.Job.Status, view.Job.ErrorCode, view.Job.Error)
	}
	if !strings.Contains(string(view.Page.Stdout)+string(view.Job.Structured), "echo:hi") {
		t.Fatalf("echo output missing: stdout=%q structured=%s", view.Page.Stdout, view.Job.Structured)
	}

	// Missing required argument (when the SDK inferred one).
	if hasRequired {
		if resp := callRaw(4, "echo", `{}`); resp.Status != StatusRejected || resp.ErrorCode != ErrCodeInvalidArguments {
			t.Fatalf("missing required arg: %+v", resp)
		}
	}

	// Fail tool -> failed with mcp_tool_error.
	if err := svc.SetMCPToolPolicy("testsrv", "fail", PolicyAllow); err != nil {
		t.Fatal(err)
	}
	if resp := callRaw(3, "fail", `{}`); resp.Status == StatusRejected {
		t.Fatalf("fail call unexpectedly rejected: %+v", resp)
	}
	view, err = svc.jobs.Wait(context.Background(), jid(3), 0, 15, principal, false)
	if err != nil {
		t.Fatal(err)
	}
	if view.Job.Status != StatusFailed || view.Job.ErrorCode != ErrCodeMCPToolError {
		t.Fatalf("fail job: %+v", view.Job)
	}

	// Schema change: switch helper mode -> refresh -> echo policy reset to deny.
	if err := svc.SetSecret("mcp-mode", "v2"); err != nil {
		t.Fatal(err)
	}
	dto, err = svc.RefreshMCP("testsrv")
	if err != nil {
		t.Fatalf("refresh v2: %v", err)
	}
	foundEcho := false
	hasRequiredV2 := false
	for _, tool := range dto.Tools {
		if tool.Name == "echo" {
			foundEcho = true
			if tool.Policy != PolicyDeny {
				t.Fatalf("schema-changed tool must be reset to deny: %+v", tool)
			}
			if strings.Contains(string(tool.Schema), `"extra"`) && strings.Contains(string(tool.Schema), `"required"`) {
				hasRequiredV2 = true
			}
		}
	}
	if !foundEcho {
		t.Fatalf("echo tool missing after v2 refresh: %+v", dto.Tools)
	}
	if resp := callRaw(5, "echo", `{"msg":"hi","extra":"!"}`); resp.Status != StatusRejected || resp.ErrorCode != ErrCodeMCPToolDenied {
		t.Fatalf("revoked echo must be denied: %+v", resp)
	}
	// Re-authorize with the new schema.
	if err := svc.SetMCPToolPolicy("testsrv", "echo", PolicyAllow); err != nil {
		t.Fatal(err)
	}
	if hasRequiredV2 {
		if resp := callRaw(6, "echo", `{"msg":"hi"}`); resp.Status != StatusRejected || resp.ErrorCode != ErrCodeInvalidArguments {
			t.Fatalf("v2 missing extra: %+v", resp)
		}
	}
	if resp := callRaw(7, "echo", `{"msg":"hi","extra":"!"}`); resp.Status == StatusRejected {
		t.Fatalf("v2 call rejected: %+v", resp)
	}
	view, err = svc.jobs.Wait(context.Background(), jid(7), 0, 15, principal, false)
	if err != nil || view.Job.Status != StatusCompleted {
		t.Fatalf("v2 job: err=%v job=%+v", err, view.Job)
	}
	if !strings.Contains(string(view.Page.Stdout)+string(view.Job.Structured), "echo2:hi!") {
		t.Fatalf("v2 output missing: stdout=%q structured=%s", view.Page.Stdout, view.Job.Structured)
	}

	// Disconnected server -> rejected mcp_not_connected (no queued job).
	svc.mcp.Close("testsrv")
	if resp := callRaw(8, "echo", `{"msg":"hi","extra":"!"}`); resp.Status != StatusRejected || resp.ErrorCode != ErrCodeMCPServerNotConnected {
		t.Fatalf("disconnected call: %+v", resp)
	}
}

func TestServiceMCPTimeoutAndCancel(t *testing.T) {
	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
		c.Limits.ExecutionTimeoutSecs = 30
	})
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	_ = svc.SetSecret("mcp-helper", "1")
	_ = svc.SetSecret("mcp-mode", "v1")
	if _, err := svc.AddMCPServer(MCPAddRequest{
		ID: "testsrv", Transport: "stdio", Executable: os.Args[0],
		Args:    []string{"-test.run=^TestMCPHelperProcess$"},
		EnvRefs: map[string]string{"GB_TEST_MCP_HELPER": "mcp-helper", "GB_TEST_MCP_MODE": "mcp-mode"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetMCPEnabled("testsrv", true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if err := svc.SetMCPToolPolicy("testsrv", "slow", PolicyAllow); err != nil {
		t.Fatal(err)
	}
	token := svc.currentDataToken()
	principal := PrincipalForToken(token)
	callRaw := func(id int, args string) *ProtocolResponse {
		payload := fmt.Sprintf(`{"version":2,"action":"call","api_key":%q,"job_id":%q,"server":"testsrv","tool":"slow","arguments":%s,"cwd":%q,"session":"mcp"}`, token, jid(id), args, root)
		return svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, []byte(payload))
	}
	// Cancel a running MCP call.
	if resp := callRaw(1, `{"ms":15000}`); resp.Status == StatusRejected {
		t.Fatalf("slow call rejected: %+v", resp)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		j, jerr := svc.GetJob(jid(1))
		if jerr == nil && j.Status == StatusRunning {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancelStart := time.Now()
	dto, err := svc.CancelJob(jid(1))
	if err != nil || dto.Status != StatusCancelled || !dto.Terminal {
		t.Fatalf("cancel MCP job: err=%v dto=%+v", err, dto)
	}
	if time.Since(cancelStart) > 5*time.Second {
		t.Fatalf("cancel took too long: %s", time.Since(cancelStart))
	}
	// Shorten execution timeout and verify a slow MCP call becomes timeout.
	lim := svc.currentConfig().Limits
	lim.ExecutionTimeoutSecs = 1
	svc.jobs.UpdateLimits(lim)
	if resp := callRaw(2, `{"ms":10000}`); resp.Status == StatusRejected {
		t.Fatalf("slow call 2 rejected: %+v", resp)
	}
	view, err := svc.jobs.Wait(context.Background(), jid(2), 0, 10, principal, false)
	if err != nil {
		t.Fatal(err)
	}
	if view.Job.Status != StatusTimeout || view.Job.ErrorCode != ErrCodeExecutionTimeout {
		t.Fatalf("MCP timeout job: %+v", view.Job)
	}
}

func TestR5OversizedAndInvalidSchemasQuarantined(t *testing.T) {
	emptyHash := testSHA256Hex([]byte("{}"))
	for _, tr := range []string{"stdio", "http"} {
		t.Run(tr, func(t *testing.T) {
			mgr := NewMCPManager()
			defer mgr.CloseAll()
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			var target1, target2 MCPServerTarget
			var setHTTP func(*mcp.Server)
			if tr == "stdio" {
				target1 = stdioMCPTarget("srv", "oversize")
				target2 = stdioMCPTarget("srv", "oversize2")
			} else {
				var mu sync.Mutex
				cur := newTestMCPServer("oversize")
				get := func() *mcp.Server {
					mu.Lock()
					defer mu.Unlock()
					return cur
				}
				setHTTP = func(s *mcp.Server) {
					mu.Lock()
					cur = s
					mu.Unlock()
				}
				url := startHTTPMCPTestServer(t, get, nil)
				target1 = MCPServerTarget{ID: "srv", Transport: "http", URL: url}
				target2 = target1
			}
			res1, err := mgr.Refresh(ctx, target1)
			if err != nil {
				t.Fatalf("refresh oversize: %v", err)
			}
			if len(res1.Tools) != 5 {
				t.Fatalf("expected 5 tools, got %d: %+v", len(res1.Tools), res1.Tools)
			}
			tools1 := mcpToolsByName(res1.Tools)
			echo1 := tools1["echo"]
			if echo1.SchemaInvalid || echo1.SchemaChanged || len(echo1.InputSchema) == 0 {
				t.Fatalf("valid echo tool must remain usable: %+v", echo1)
			}
			if echo1.SchemaHash != testSHA256Hex(echo1.SchemaRaw) {
				t.Fatal("echo schema hash mismatch")
			}
			big1 := tools1["big"]
			if !big1.SchemaInvalid || !big1.SchemaChanged || big1.SchemaError == "" || big1.InputSchema != nil {
				t.Fatalf("oversized schema must be quarantined: %+v", big1)
			}
			if len(big1.SchemaRaw) <= mcpMaxSchemaBytes {
				t.Fatalf("oversized raw schema was truncated: %d bytes", len(big1.SchemaRaw))
			}
			if big1.SchemaHash != testSHA256Hex(big1.SchemaRaw) || big1.SchemaHash == emptyHash {
				t.Fatalf("oversized schema hash must cover real bytes: hash=%s raw=%d", big1.SchemaHash, len(big1.SchemaRaw))
			}
			bad1 := tools1["badschema"]
			if !bad1.SchemaInvalid || !bad1.SchemaChanged || bad1.SchemaError == "" || bad1.InputSchema != nil {
				t.Fatalf("invalid schema must be quarantined: %+v", bad1)
			}
			if bad1.SchemaHash != testSHA256Hex(bad1.SchemaRaw) || bad1.SchemaHash == emptyHash {
				t.Fatalf("invalid schema hash must cover real bytes: %+v", bad1)
			}
			// Snapshot reflects both quarantined tools alongside valid ones.
			snap, connected, _ := mgr.Snapshot("srv")
			if !connected || len(snap) != 5 {
				t.Fatalf("snapshot after oversize refresh: connected=%v tools=%d", connected, len(snap))
			}
			// Quarantined tools are not callable even through the manager.
			for _, name := range []string{"big", "badschema"} {
				out := mgr.Call(ctx, "srv", name, json.RawMessage(`{"must":"x"}`))
				if out.ErrorCode != ErrCodeMCPSchemaChanged || !strings.Contains(out.Error, "quarantined") {
					t.Fatalf("%s call must be rejected as quarantined: %+v", name, out)
				}
			}
			// Valid sibling tool remains callable.
			out := mgr.Call(ctx, "srv", "echo", json.RawMessage(`{"msg":"hi"}`))
			if out.ErrorCode != "" || out.IsError {
				t.Fatalf("echo call after quarantine: %+v", out)
			}

			// Second refresh with mutated oversized/invalid schemas: both hashes
			// change and SchemaChanged is reported; echo is unaffected.
			if tr == "http" {
				setHTTP(newTestMCPServer("oversize2"))
			}
			res2, err := mgr.Refresh(ctx, target2)
			if err != nil {
				t.Fatalf("refresh oversize2: %v", err)
			}
			changed := map[string]bool{}
			for _, n := range res2.SchemaChanged {
				changed[n] = true
			}
			if !changed["big"] || !changed["badschema"] || changed["echo"] {
				t.Fatalf("schema delta after second change: %v", res2.SchemaChanged)
			}
			tools2 := mcpToolsByName(res2.Tools)
			big2 := tools2["big"]
			bad2 := tools2["badschema"]
			if big2.SchemaHash == big1.SchemaHash || !big2.SchemaInvalid || !big2.SchemaChanged {
				t.Fatalf("big second change not detected/quarantined: %+v", big2)
			}
			if bad2.SchemaHash == bad1.SchemaHash || !bad2.SchemaInvalid || !bad2.SchemaChanged {
				t.Fatalf("badschema second change not detected/quarantined: %+v", bad2)
			}
			if big2.SchemaHash == emptyHash || bad2.SchemaHash == emptyHash {
				t.Fatal("quarantined schema hash collapsed to sha256({})")
			}
			if tools2["echo"].SchemaHash != echo1.SchemaHash || tools2["echo"].SchemaChanged {
				t.Fatalf("echo schema changed unexpectedly: %+v", tools2["echo"])
			}
			if out := mgr.Call(ctx, "srv", "echo", json.RawMessage(`{"msg":"again"}`)); out.ErrorCode != "" || out.IsError {
				t.Fatalf("echo call after second refresh: %+v", out)
			}
			if out := mgr.Call(ctx, "srv", "big", json.RawMessage(`{"must":"x"}`)); out.ErrorCode != ErrCodeMCPSchemaChanged {
				t.Fatalf("big call after second refresh must stay quarantined: %+v", out)
			}
		})
	}
}

func TestR5ServiceQuarantineAndSchemaChangeRevocation(t *testing.T) {
	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
		c.Limits.ExecutionTimeoutSecs = 15
	})
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	_ = svc.SetSecret("mcp-helper", "1")
	_ = svc.SetSecret("mcp-mode", "oversize")
	if _, err := svc.AddMCPServer(MCPAddRequest{
		ID: "testsrv", Transport: "stdio", Executable: os.Args[0],
		Args:    []string{"-test.run=^TestMCPHelperProcess$"},
		EnvRefs: map[string]string{"GB_TEST_MCP_HELPER": "mcp-helper", "GB_TEST_MCP_MODE": "mcp-mode"},
	}); err != nil {
		t.Fatal(err)
	}
	dto, err := svc.SetMCPEnabled("testsrv", true)
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	findDTO := func(d MCPServerDTO, name string) *MCPToolDTO {
		for i := range d.Tools {
			if d.Tools[i].Name == name {
				return &d.Tools[i]
			}
		}
		return nil
	}
	bigDTO := findDTO(dto, "big")
	badDTO := findDTO(dto, "badschema")
	if bigDTO == nil || badDTO == nil {
		t.Fatalf("oversized/invalid tools missing from DTO: %+v", dto.Tools)
	}
	for _, d := range []*MCPToolDTO{bigDTO, badDTO} {
		if !d.SchemaChanged || d.Policy != PolicyDeny {
			t.Fatalf("quarantined tool must be denied and flagged: %+v", d)
		}
		if string(d.Schema) == "{}" || string(d.Schema) == "null" || len(d.Schema) == 0 {
			t.Fatalf("quarantined tool schema must keep real bytes: %q", string(d.Schema))
		}
		if d.SchemaHash != testSHA256Hex(d.Schema) {
			t.Fatalf("DTO schema hash mismatch: %+v", d)
		}
	}
	if len(bigDTO.Schema) <= mcpMaxSchemaBytes || bigDTO.SchemaHash == testSHA256Hex([]byte("{}")) {
		t.Fatalf("oversized DTO schema/hash collapsed: len=%d hash=%s", len(bigDTO.Schema), bigDTO.SchemaHash)
	}
	for _, name := range []string{"echo", "big", "badschema"} {
		if err := svc.SetMCPToolPolicy("testsrv", name, PolicyAllow); err != nil {
			t.Fatal(err)
		}
	}
	token := svc.currentDataToken()
	principal := PrincipalForToken(token)
	callRaw := func(id int, tool, args string) *ProtocolResponse {
		payload := fmt.Sprintf(`{"version":2,"action":"call","api_key":%q,"job_id":%q,"server":"testsrv","tool":%q,"arguments":%s,"cwd":%q,"session":"mcp"}`, token, jid(id), tool, args, root)
		return svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, []byte(payload))
	}
	if resp := callRaw(1, "big", `{"must":"x"}`); resp.Status != StatusRejected || resp.ErrorCode != ErrCodeMCPSchemaChanged {
		t.Fatalf("oversized tool must stay denied even with allow policy: %+v", resp)
	}
	if resp := callRaw(2, "badschema", `{}`); resp.Status != StatusRejected || resp.ErrorCode != ErrCodeMCPSchemaChanged {
		t.Fatalf("invalid-schema tool must stay denied even with allow policy: %+v", resp)
	}
	if resp := callRaw(3, "echo", `{"msg":"hi"}`); resp.Status == StatusRejected {
		t.Fatalf("valid sibling tool rejected: %+v", resp)
	}
	view, err := svc.jobs.Wait(context.Background(), jid(3), 0, 15, principal, false)
	if err != nil || view.Job.Status != StatusCompleted {
		t.Fatalf("echo job: err=%v job=%+v", err, view.Job)
	}

	// Second schema change: hashes change, quarantine persists, echo policy is
	// untouched and still works.
	_ = svc.SetSecret("mcp-mode", "oversize2")
	dto2, err := svc.RefreshMCP("testsrv")
	if err != nil {
		t.Fatalf("refresh oversize2: %v", err)
	}
	big2 := findDTO(dto2, "big")
	bad2 := findDTO(dto2, "badschema")
	echo2 := findDTO(dto2, "echo")
	if big2 == nil || bad2 == nil || echo2 == nil {
		t.Fatalf("tools missing after refresh: %+v", dto2.Tools)
	}
	if big2.SchemaHash == bigDTO.SchemaHash || !big2.SchemaChanged || big2.Policy != PolicyDeny {
		t.Fatalf("big schema change not detected: %+v", big2)
	}
	if bad2.SchemaHash == badDTO.SchemaHash || !bad2.SchemaChanged || bad2.Policy != PolicyDeny {
		t.Fatalf("badschema change not detected: %+v", bad2)
	}
	if echo2.Policy != PolicyAllow || echo2.SchemaChanged {
		t.Fatalf("valid sibling policy must be preserved: %+v", echo2)
	}
	if resp := callRaw(4, "big", `{"must":"x"}`); resp.Status != StatusRejected || resp.ErrorCode != ErrCodeMCPSchemaChanged {
		t.Fatalf("big must remain denied after second refresh: %+v", resp)
	}
	if resp := callRaw(5, "echo", `{"msg":"again"}`); resp.Status == StatusRejected {
		t.Fatalf("echo rejected after second refresh: %+v", resp)
	}
	view, err = svc.jobs.Wait(context.Background(), jid(5), 0, 15, principal, false)
	if err != nil || view.Job.Status != StatusCompleted {
		t.Fatalf("echo second job: err=%v job=%+v", err, view.Job)
	}
}

func TestR6ConcurrentRefreshClosesReplacedSessionsStdio(t *testing.T) {
	piddir := t.TempDir()
	mgr := NewMCPManager()
	defer mgr.CloseAll()
	target := stdioMCPTargetWithEnv("stdio-conc", "v1", map[string]string{"GB_TEST_MCP_PIDDIR": piddir})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const n = 3
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = mgr.Refresh(ctx, target)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent refresh %d: %v", i, err)
		}
	}
	// Only the newest session may remain alive; older sessions must be closed.
	waitPrefixedFileCount(t, piddir, "alive-", 1, 15*time.Second)
	if started := countPrefixedFiles(piddir, "started-"); started < n {
		t.Fatalf("expected at least %d helper sessions, got %d", n, started)
	}
	tools, connected, lastErr := mgr.Snapshot("stdio-conc")
	if !connected || lastErr != "" || len(tools) != 3 {
		t.Fatalf("snapshot after concurrent refresh: connected=%v err=%q tools=%d", connected, lastErr, len(tools))
	}
	mgr.mu.Lock()
	pending := len(mgr.pending)
	mgr.mu.Unlock()
	if pending != 0 {
		t.Fatalf("pending candidates leaked: %d", pending)
	}
	mgr.CloseAll()
	waitPrefixedFileCount(t, piddir, "alive-", 0, 15*time.Second)
}

func TestR6ConcurrentRefreshClosesReplacedSessionsHTTP(t *testing.T) {
	var deletes atomic.Int32
	srv := newTestMCPServer("v1")
	url := startHTTPMCPTestServer(t, func() *mcp.Server { return srv }, &deletes)
	mgr := NewMCPManager()
	defer mgr.CloseAll()
	target := MCPServerTarget{ID: "http-conc", Transport: "http", URL: url}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const n = 3
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = mgr.Refresh(ctx, target)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("concurrent refresh %d: %v", i, err)
		}
	}
	tools, connected, lastErr := mgr.Snapshot("http-conc")
	if !connected || lastErr != "" || len(tools) != 3 {
		t.Fatalf("snapshot after concurrent refresh: connected=%v err=%q tools=%d", connected, lastErr, len(tools))
	}
	mgr.mu.Lock()
	pending := len(mgr.pending)
	mgr.mu.Unlock()
	if pending != 0 {
		t.Fatalf("pending candidates leaked: %d", pending)
	}
	mgr.CloseAll()
	deadline := time.Now().Add(15 * time.Second)
	for deletes.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("expected %d session DELETE requests, got %d", n, deletes.Load())
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestR6CloseOrCloseAllDuringPrepareAbortsPublish(t *testing.T) {
	for _, tr := range []string{"stdio", "http"} {
		for _, action := range []string{"close", "closeall"} {
			t.Run(tr+"_"+action, func(t *testing.T) {
				mgr := NewMCPManager()
				defer mgr.CloseAll()
				piddir := t.TempDir()
				var deletes atomic.Int32
				var target MCPServerTarget
				if tr == "stdio" {
					target = stdioMCPTargetWithEnv("srv", "v1", map[string]string{"GB_TEST_MCP_PIDDIR": piddir})
				} else {
					srv := newTestMCPServer("v1")
					url := startHTTPMCPTestServer(t, func() *mcp.Server { return srv }, &deletes)
					target = MCPServerTarget{ID: "srv", Transport: "http", URL: url}
				}
				ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
				defer cancel()
				entered := make(chan struct{})
				release := make(chan struct{})
				var once sync.Once
				done := make(chan error, 1)
				go func() {
					_, err := mgr.RefreshWithPrepare(ctx, target, func(res MCPRefreshResult) ([]string, error) {
						once.Do(func() { close(entered) })
						<-release
						return nil, nil
					})
					done <- err
				}()
				select {
				case <-entered:
				case <-time.After(15 * time.Second):
					t.Fatal("prepare hook not reached")
				}
				if action == "close" {
					mgr.Close("srv")
				} else {
					mgr.CloseAll()
				}
				close(release)
				select {
				case err := <-done:
					if err == nil {
						t.Fatalf("refresh must abort after %s during prepare", action)
					}
				case <-time.After(15 * time.Second):
					t.Fatal("refresh did not finish after prepare release")
				}
				// Superseded refresh must not publish anything or leave sessions.
				tools, connected, _ := mgr.Snapshot("srv")
				if connected || len(tools) != 0 {
					t.Fatalf("stale refresh published runtime: connected=%v tools=%d", connected, len(tools))
				}
				mgr.mu.Lock()
				pending, servers := len(mgr.pending), len(mgr.servers)
				mgr.mu.Unlock()
				if pending != 0 || servers != 0 {
					t.Fatalf("stale refresh left state: pending=%d servers=%d", pending, servers)
				}
				if tr == "stdio" {
					waitPrefixedFileCount(t, piddir, "alive-", 0, 15*time.Second)
					if started := countPrefixedFiles(piddir, "started-"); started < 1 {
						t.Fatal("stdio helper never started")
					}
				} else {
					deadline := time.Now().Add(15 * time.Second)
					for deletes.Load() < 1 {
						if time.Now().After(deadline) {
							t.Fatal("HTTP session was not closed")
						}
						time.Sleep(25 * time.Millisecond)
					}
				}
			})
		}
	}
}

func TestR6CloseDuringConnectDoesNotPublish(t *testing.T) {
	piddir := t.TempDir()
	mgr := NewMCPManager()
	defer mgr.CloseAll()
	target := stdioMCPTargetWithEnv("slow", "v1", map[string]string{
		"GB_TEST_MCP_PIDDIR":   piddir,
		"GB_TEST_MCP_DELAY_MS": "500",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := mgr.Refresh(ctx, target)
		done <- err
	}()
	waitPrefixedFileCount(t, piddir, "started-", 1, 10*time.Second)
	mgr.Close("slow")
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("refresh must fail after Close during connect")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("refresh did not finish after Close during connect")
	}
	tools, connected, _ := mgr.Snapshot("slow")
	if connected || len(tools) != 0 {
		t.Fatalf("stale refresh published runtime: connected=%v tools=%d", connected, len(tools))
	}
	waitPrefixedFileCount(t, piddir, "alive-", 0, 15*time.Second)
	mgr.mu.Lock()
	pending, servers := len(mgr.pending), len(mgr.servers)
	mgr.mu.Unlock()
	if pending != 0 || servers != 0 {
		t.Fatalf("stale refresh left state: pending=%d servers=%d", pending, servers)
	}
}

func TestR6RefreshMCPRevocationSaveFailureFailsClosed(t *testing.T) {
	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
		c.Limits.ExecutionTimeoutSecs = 15
	})
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	_ = svc.SetSecret("mcp-helper", "1")
	_ = svc.SetSecret("mcp-mode", "v1")
	if _, err := svc.AddMCPServer(MCPAddRequest{
		ID: "testsrv", Transport: "stdio", Executable: os.Args[0],
		Args:    []string{"-test.run=^TestMCPHelperProcess$"},
		EnvRefs: map[string]string{"GB_TEST_MCP_HELPER": "mcp-helper", "GB_TEST_MCP_MODE": "mcp-mode"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetMCPEnabled("testsrv", true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if err := svc.SetMCPToolPolicy("testsrv", "echo", PolicyAllow); err != nil {
		t.Fatal(err)
	}
	// Switch to v2 schema, then force SaveConfig to fail deterministically by
	// pointing configPath at a directory.
	_ = svc.SetSecret("mcp-mode", "v2")
	bad := filepath.Join(t.TempDir(), "config-as-dir")
	if err := os.Mkdir(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.configPath = bad
	svc.mu.Unlock()
	if _, err := svc.RefreshMCP("testsrv"); err == nil {
		t.Fatal("expected save failure from RefreshMCP")
	}
	// Tightening must have applied in memory despite the save failure.
	cfg := svc.currentConfig()
	echoPolicy := ""
	for _, srv := range cfg.MCPServers {
		if srv.ID != "testsrv" {
			continue
		}
		for _, rule := range srv.Tools {
			if rule.Name == "echo" {
				echoPolicy = rule.Policy
			}
		}
	}
	if echoPolicy != PolicyDeny {
		t.Fatalf("schema-changed tool policy must be revoked in memory on save failure, got %q", echoPolicy)
	}
	// No candidate session may remain pending or published.
	svc.mcp.mu.Lock()
	pending := len(svc.mcp.pending)
	svc.mcp.mu.Unlock()
	if pending != 0 {
		t.Fatalf("failed refresh left pending candidate: %d", pending)
	}
	// The old allow policy must not be used for the new schema.
	token := svc.currentDataToken()
	payload := fmt.Sprintf(`{"version":2,"action":"call","api_key":%q,"job_id":%q,"server":"testsrv","tool":"echo","arguments":{"msg":"hi","extra":"!"},"cwd":%q,"session":"mcp"}`, token, jid(1), root)
	resp := svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, []byte(payload))
	if resp.Status != StatusRejected || resp.ErrorCode == "" {
		t.Fatalf("new schema must not be callable via old allow after save failure: %+v", resp)
	}
	if resp.ErrorCode != ErrCodeMCPSchemaChanged && resp.ErrorCode != ErrCodeMCPToolDenied {
		t.Fatalf("unexpected denial code after save failure: %+v", resp)
	}
}
