package bridge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	mcpConnectTimeout = 15 * time.Second
	mcpMaxTools       = 1000
	mcpMaxSchemaBytes = 64 * 1024
)

// MCPToolInfo is a discovered MCP tool definition.
type MCPToolInfo struct {
	Name          string
	Title         string
	Description   string
	SchemaRaw     json.RawMessage
	SchemaHash    string
	InputSchema   map[string]any
	SchemaChanged bool
}

// MCPServerTarget is the resolved connection target for one MCP server.
type MCPServerTarget struct {
	ID         string
	Transport  string
	Executable string
	Args       []string
	URL        string
	Env        map[string]string
	Headers    map[string]string
}

// MCPRefreshResult reports discovery outcome and schema deltas.
type MCPRefreshResult struct {
	Tools         []MCPToolInfo
	Added         []string
	SchemaChanged []string
	Removed       []string
}

// MCPCallOutput is the outcome of one MCP tool call.
type MCPCallOutput struct {
	Text       string
	Structured json.RawMessage
	IsError    bool
	ErrorCode  string
	Error      string
}

type mcpRuntime struct {
	connected   bool
	lastErr     string
	session     *mcp.ClientSession
	tools       map[string]MCPToolInfo
	order       []string
	lastRefresh time.Time
}

// MCPManager owns persistent MCP client sessions for all configured servers.
type MCPManager struct {
	mu             sync.Mutex
	servers        map[string]*mcpRuntime
	onToolsChanged func(serverID string)
}

// NewMCPManager creates an empty MCP manager.
func NewMCPManager() *MCPManager {
	return &MCPManager{servers: map[string]*mcpRuntime{}}
}

// SetOnToolsChanged installs a callback fired on MCP tools/list_changed.
func (m *MCPManager) SetOnToolsChanged(fn func(serverID string)) {
	m.mu.Lock()
	m.onToolsChanged = fn
	m.mu.Unlock()
}

// ResolveMCPServerTarget resolves env/header secret refs from the store.
func ResolveMCPServerTarget(cfg MCPServerConfig, store SecretStore) (MCPServerTarget, error) {
	t := MCPServerTarget{
		ID:         cfg.ID,
		Transport:  cfg.Transport,
		Executable: cfg.Executable,
		Args:       append([]string(nil), cfg.Args...),
		URL:        cfg.URL,
		Env:        map[string]string{},
		Headers:    map[string]string{},
	}
	for name, ref := range cfg.EnvRefs {
		if store == nil {
			return t, errors.New("secret store unavailable")
		}
		v, err := store.Get(ref)
		if err != nil {
			return t, fmt.Errorf("resolve env %s secret ref %q: %w", name, ref, err)
		}
		t.Env[name] = v
	}
	for name, ref := range cfg.HeadersRefs {
		if store == nil {
			return t, errors.New("secret store unavailable")
		}
		v, err := store.Get(ref)
		if err != nil {
			return t, fmt.Errorf("resolve header %s secret ref %q: %w", name, ref, err)
		}
		t.Headers[name] = v
	}
	return t, nil
}

type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	for k, v := range h.headers {
		clone.Header.Set(k, v)
	}
	return h.base.RoundTrip(clone)
}

func buildMCPTransport(target MCPServerTarget, onToolsChanged func()) (mcp.Transport, error) {
	switch target.Transport {
	case "stdio":
		if target.Executable == "" || IsShellWrapperExt(target.Executable) {
			return nil, fmt.Errorf("stdio MCP server requires a native absolute executable")
		}
		cmd := exec.Command(target.Executable, target.Args...)
		env := minimalChildEnv()
		for k, v := range target.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
		hideWindow(cmd)
		return &mcp.CommandTransport{Command: cmd, TerminateDuration: 2 * time.Second, MaxLineLength: 8 << 20}, nil
	case "http":
		if !ValidHTTPServerURL(target.URL) {
			return nil, fmt.Errorf("invalid MCP HTTP endpoint (https required; http only for loopback)")
		}
		base := &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			TLSHandshakeTimeout: 10 * time.Second,
			ForceAttemptHTTP2:   true,
			IdleConnTimeout:     90 * time.Second,
		}
		var rt http.RoundTripper = base
		if len(target.Headers) > 0 {
			rt = &headerRoundTripper{base: base, headers: target.Headers}
		}
		hc := &http.Client{
			Transport: rt,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		return &mcp.StreamableClientTransport{Endpoint: target.URL, HTTPClient: hc, MaxRetries: 1}, nil
	}
	return nil, fmt.Errorf("unsupported MCP transport %q", target.Transport)
}

func canonicalSchema(raw any) (json.RawMessage, map[string]any, string) {
	b, err := json.Marshal(raw)
	if err != nil || len(b) == 0 || string(b) == "null" {
		b = []byte("{}")
	}
	if len(b) > mcpMaxSchemaBytes {
		b = []byte("{}")
	}
	sum := sha256.Sum256(b)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return json.RawMessage(b), m, hex.EncodeToString(sum[:])
}

// Refresh connects to the target, lists all tools (with pagination) and
// reports schema deltas relative to the previous in-memory snapshot.
func (m *MCPManager) Refresh(ctx context.Context, target MCPServerTarget) (MCPRefreshResult, error) {
	var result MCPRefreshResult
	m.mu.Lock()
	old := m.servers[target.ID]
	cb := m.onToolsChanged
	m.mu.Unlock()
	if old != nil && old.session != nil {
		_ = old.session.Close()
	}
	rt := &mcpRuntime{tools: map[string]MCPToolInfo{}}
	fail := func(err error) (MCPRefreshResult, error) {
		rt.lastErr = err.Error()
		m.mu.Lock()
		m.servers[target.ID] = rt
		m.mu.Unlock()
		return result, err
	}
	onChanged := func() {
		if cb != nil {
			go cb(target.ID)
		}
	}
	transport, err := buildMCPTransport(target, onChanged)
	if err != nil {
		return fail(err)
	}
	connectCtx, cancel := context.WithTimeout(ctx, mcpConnectTimeout)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "gemini-bridge", Version: "2.0.0"}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{},
		ToolListChangedHandler: func(_ context.Context, _ *mcp.ToolListChangedRequest) {
			onChanged()
		},
	})
	session, err := client.Connect(connectCtx, transport, nil)
	if err != nil {
		return fail(fmt.Errorf("connect MCP server %s: %w", target.ID, err))
	}
	var all []*mcp.Tool
	cursor := ""
	for page := 0; page < 50; page++ {
		res, lerr := session.ListTools(connectCtx, &mcp.ListToolsParams{Cursor: cursor})
		if lerr != nil {
			_ = session.Close()
			return fail(fmt.Errorf("list tools for %s: %w", target.ID, lerr))
		}
		all = append(all, res.Tools...)
		if len(all) >= mcpMaxTools || res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	for _, t := range all {
		if t == nil || t.Name == "" || len(t.Name) > 128 {
			continue
		}
		if _, dup := rt.tools[t.Name]; dup {
			continue
		}
		raw, schemaMap, hash := canonicalSchema(t.InputSchema)
		rt.tools[t.Name] = MCPToolInfo{
			Name:        t.Name,
			Title:       t.Title,
			Description: t.Description,
			SchemaRaw:   raw,
			SchemaHash:  hash,
			InputSchema: schemaMap,
		}
		rt.order = append(rt.order, t.Name)
	}
	rt.session = session
	rt.connected = true
	rt.lastRefresh = time.Now()
	if old != nil {
		for _, name := range rt.order {
			prev, ok := old.tools[name]
			if !ok {
				result.Added = append(result.Added, name)
			} else if prev.SchemaHash != rt.tools[name].SchemaHash {
				result.SchemaChanged = append(result.SchemaChanged, name)
			}
		}
		for name := range old.tools {
			if _, ok := rt.tools[name]; !ok {
				result.Removed = append(result.Removed, name)
			}
		}
	}
	result.Tools = m.toolsSlice(rt)
	m.mu.Lock()
	m.servers[target.ID] = rt
	m.mu.Unlock()
	return result, nil
}

func (m *MCPManager) toolsSlice(rt *mcpRuntime) []MCPToolInfo {
	out := make([]MCPToolInfo, 0, len(rt.order))
	for _, name := range rt.order {
		out = append(out, rt.tools[name])
	}
	return out
}

// Snapshot returns the last known tool list and connection status.
func (m *MCPManager) Snapshot(serverID string) (tools []MCPToolInfo, connected bool, lastErr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt := m.servers[serverID]
	if rt == nil {
		return nil, false, ""
	}
	return m.toolsSlice(rt), rt.connected, rt.lastErr
}

// Close disconnects one server session.
func (m *MCPManager) Close(serverID string) {
	m.mu.Lock()
	rt := m.servers[serverID]
	delete(m.servers, serverID)
	m.mu.Unlock()
	if rt != nil && rt.session != nil {
		_ = rt.session.Close()
	}
}

// CloseAll disconnects all sessions.
func (m *MCPManager) CloseAll() {
	m.mu.Lock()
	all := m.servers
	m.servers = map[string]*mcpRuntime{}
	m.mu.Unlock()
	for _, rt := range all {
		if rt != nil && rt.session != nil {
			_ = rt.session.Close()
		}
	}
}

func (m *MCPManager) markDisconnected(serverID string, err error) {
	m.mu.Lock()
	if rt := m.servers[serverID]; rt != nil {
		rt.connected = false
		rt.lastErr = err.Error()
	}
	m.mu.Unlock()
}

func looksLikeTransportErr(msg string) bool {
	l := strings.ToLower(msg)
	for _, frag := range []string{"connection", "eof", "closed", "broken pipe", "reset by peer", "transport"} {
		if strings.Contains(l, frag) {
			return true
		}
	}
	return false
}

// Call invokes an MCP tool. It never retries or replays a failed call.
func (m *MCPManager) Call(ctx context.Context, serverID, toolName string, args json.RawMessage) MCPCallOutput {
	m.mu.Lock()
	rt := m.servers[serverID]
	var session *mcp.ClientSession
	toolKnown := false
	if rt != nil && rt.connected && rt.session != nil {
		session = rt.session
		_, toolKnown = rt.tools[toolName]
	}
	m.mu.Unlock()
	if rt == nil || !rt.connected || session == nil {
		return MCPCallOutput{ErrorCode: ErrCodeMCPServerNotConnected, Error: "MCP server is not connected: " + serverID}
	}
	if !toolKnown {
		return MCPCallOutput{ErrorCode: ErrCodeMCPToolNotFound, Error: "MCP tool not found: " + toolName}
	}
	var argObj any
	if trimmed := bytes.TrimSpace(args); len(trimmed) > 0 {
		if err := json.Unmarshal(trimmed, &argObj); err != nil {
			return MCPCallOutput{ErrorCode: ErrCodeInvalidArguments, Error: "arguments must be a JSON object"}
		}
		if _, ok := argObj.(map[string]any); !ok {
			return MCPCallOutput{ErrorCode: ErrCodeInvalidArguments, Error: "arguments must be a JSON object"}
		}
	} else {
		argObj = map[string]any{}
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: toolName, Arguments: argObj})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return MCPCallOutput{ErrorCode: ErrCodeExecutionTimeout, Error: "MCP call timed out"}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return MCPCallOutput{ErrorCode: ErrCodeCancelled, Error: "MCP call cancelled"}
		}
		msg := err.Error()
		code := ErrCodeMCPProtocolError
		if looksLikeTransportErr(msg) {
			code = ErrCodeMCPTransportError
			m.markDisconnected(serverID, err)
		}
		return MCPCallOutput{ErrorCode: code, Error: msg}
	}
	if res == nil {
		return MCPCallOutput{ErrorCode: ErrCodeMCPProtocolError, Error: "MCP server returned an empty result"}
	}
	out := MCPCallOutput{}
	var sb strings.Builder
	for _, c := range res.Content {
		switch v := c.(type) {
		case *mcp.TextContent:
			sb.WriteString(v.Text)
		default:
			if b, merr := json.Marshal(c); merr == nil {
				sb.Write(b)
			}
		}
	}
	out.Text = sb.String()
	if res.StructuredContent != nil {
		if b, merr := json.Marshal(res.StructuredContent); merr == nil {
			out.Structured = b
		}
	}
	if res.IsError {
		out.IsError = true
		out.ErrorCode = ErrCodeMCPToolError
		out.Error = "MCP tool returned an error"
		if out.Text == "" {
			out.Text = "MCP tool returned an error"
		}
	}
	return out
}

var _ = io.Discard
