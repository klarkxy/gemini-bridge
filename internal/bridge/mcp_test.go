package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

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
	return srv
}

// TestMCPHelperProcess is re-executed as a stdio MCP server by the tests.
func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("GB_TEST_MCP_HELPER") != "1" {
		return
	}
	srv := newTestMCPServer(os.Getenv("GB_TEST_MCP_MODE"))
	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func stdioMCPTarget(id, mode string) MCPServerTarget {
	return MCPServerTarget{
		ID:         id,
		Transport:  "stdio",
		Executable: os.Args[0],
		Args:       []string{"-test.run=^TestMCPHelperProcess$"},
		Env: map[string]string{
			"GB_TEST_MCP_HELPER": "1",
			"GB_TEST_MCP_MODE":   mode,
		},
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
