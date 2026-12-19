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
	"sort"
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
	// SchemaInvalid marks a tool whose input schema exceeds the 64 KiB limit
	// or cannot be parsed/validated as a JSON Schema object. Such tools keep
	// their real schema hash but are quarantined and never callable.
	SchemaInvalid bool
	SchemaError   string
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
	closeOnce   sync.Once
}

func (rt *mcpRuntime) close() {
	if rt == nil {
		return
	}
	rt.closeOnce.Do(func() {
		if rt.session != nil {
			_ = rt.session.Close()
		}
	})
}

type mcpGeneration struct {
	epoch  uint64
	server uint64
}

type mcpPending struct {
	gen mcpGeneration
	rt  *mcpRuntime
}

// MCPManager owns persistent MCP client sessions for all configured servers.
type MCPManager struct {
	mu             sync.Mutex
	servers        map[string]*mcpRuntime
	pending        map[string]*mcpPending
	refreshLocks   map[string]*sync.Mutex
	gen            map[string]uint64
	epoch          uint64
	onToolsChanged func(serverID string)
}

// NewMCPManager creates an empty MCP manager.
func NewMCPManager() *MCPManager {
	return &MCPManager{
		servers:      map[string]*mcpRuntime{},
		pending:      map[string]*mcpPending{},
		refreshLocks: map[string]*sync.Mutex{},
		gen:          map[string]uint64{},
	}
}

// SetOnToolsChanged installs a callback fired on MCP tools/list_changed.
func (m *MCPManager) SetOnToolsChanged(fn func(serverID string)) {
	m.mu.Lock()
	m.onToolsChanged = fn
	m.mu.Unlock()
}

func (m *MCPManager) serverRefreshLock(serverID string) *sync.Mutex {
	m.mu.Lock()
	mu := m.refreshLocks[serverID]
	if mu == nil {
		mu = &sync.Mutex{}
		m.refreshLocks[serverID] = mu
	}
	m.mu.Unlock()
	return mu
}

func (m *MCPManager) currentGenLocked(serverID string) mcpGeneration {
	return mcpGeneration{epoch: m.epoch, server: m.gen[serverID]}
}

func (m *MCPManager) isCurrentGenLocked(serverID string, gen mcpGeneration) bool {
	return m.epoch == gen.epoch && m.gen[serverID] == gen.server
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

// canonicalSchema preserves the original helper signature for callers that
// only need the normalized schema and hash. Invalid/oversized schemas still
// carry their real bytes and hash; use canonicalSchemaInfo to detect them.
func canonicalSchema(raw any) (json.RawMessage, map[string]any, string) {
	rawJSON, schemaMap, hash, _ := canonicalSchemaInfo(raw)
	return rawJSON, schemaMap, hash
}

// canonicalSchemaInfo embeds the real marshaled schema bytes in the hash before
// applying the 64 KiB limit. Oversized, null, non-object or structurally
// invalid schemas are reported through invalidErr and keep their real hash so
// mutations still count as schema changes; callers quarantine such tools
// instead of substituting "{}".
func canonicalSchemaInfo(raw any) (rawJSON json.RawMessage, schemaMap map[string]any, hash, invalidErr string) {
	b, err := json.Marshal(raw)
	if err != nil {
		// The %#v fallback is only used to derive a stable change-detection
		// hash. It is NOT valid JSON, so it must never be returned as
		// json.RawMessage: encoding/json would then fail to marshal the whole
		// snapshot / DTO / gb help response.
		b = []byte(fmt.Sprintf("%#v", raw))
		if len(b) == 0 {
			b = []byte("null")
		}
		sum := sha256.Sum256(b)
		return nil, nil, hex.EncodeToString(sum[:]), "cannot marshal input schema: " + err.Error()
	}
	if len(b) == 0 {
		b = []byte("null")
	}
	sum := sha256.Sum256(b)
	hash = hex.EncodeToString(sum[:])
	if len(b) > mcpMaxSchemaBytes {
		// Keep the real-byte hash for change detection and quarantine, but do
		// not expose oversized raw bytes through DTOs/help responses: a >1 MiB
		// schema would otherwise exceed MaxResponseBytes and break
		// status / mcp.list / gb help entirely.
		return nil, nil, hash, fmt.Sprintf("input schema exceeds %d bytes", mcpMaxSchemaBytes)
	}
	rawJSON = append(json.RawMessage(nil), b...)
	if string(b) == "null" {
		return rawJSON, nil, hash, "input schema is null or missing"
	}
	var m map[string]any
	if uerr := json.Unmarshal(b, &m); uerr != nil || m == nil {
		return rawJSON, nil, hash, "input schema is not a valid JSON object"
	}
	if verr := validateMCPSchemaShape(m); verr != "" {
		return rawJSON, nil, hash, verr
	}
	return rawJSON, m, hash, ""
}

// mcpToolInfoFromSDK converts one discovered SDK tool into the internal
// MCPToolInfo. It returns ok=false for unnamed/oversized-name tools. Invalid or
// oversized schemas are quarantined (SchemaInvalid + SchemaChanged, no
// InputSchema) and never expose non-JSON bytes.
func mcpToolInfoFromSDK(t *mcp.Tool) (MCPToolInfo, bool) {
	if t == nil || t.Name == "" || len(t.Name) > 128 {
		return MCPToolInfo{}, false
	}
	raw, schemaMap, hash, invalidErr := canonicalSchemaInfo(t.InputSchema)
	info := MCPToolInfo{
		Name:        t.Name,
		Title:       t.Title,
		Description: t.Description,
		SchemaRaw:   raw,
		SchemaHash:  hash,
		InputSchema: schemaMap,
	}
	if invalidErr != "" {
		info.SchemaInvalid = true
		info.SchemaError = invalidErr
		info.SchemaChanged = true // permanent quarantine; policy guard denies
		info.InputSchema = nil
	}
	return info, true
}

func validateMCPSchemaShape(m map[string]any) string {
	if v, ok := m["type"]; ok {
		switch t := v.(type) {
		case string:
		case []any:
			for _, x := range t {
				if _, ok := x.(string); !ok {
					return "invalid JSON schema: type array must contain strings"
				}
			}
		default:
			return "invalid JSON schema: type must be a string or array of strings"
		}
	}
	if v, ok := m["required"]; ok {
		arr, ok := v.([]any)
		if !ok {
			return "invalid JSON schema: required must be an array of strings"
		}
		for _, x := range arr {
			if _, ok := x.(string); !ok {
				return "invalid JSON schema: required must be an array of strings"
			}
		}
	}
	if v, ok := m["properties"]; ok {
		props, ok := v.(map[string]any)
		if !ok {
			return "invalid JSON schema: properties must be an object"
		}
		for _, ps := range props {
			switch ps.(type) {
			case map[string]any, bool:
			default:
				return "invalid JSON schema: property schemas must be objects or booleans"
			}
		}
	}
	return ""
}

// MCPRefreshPrepare runs after discovery and before a new snapshot is
// published. Service.RefreshMCP uses it to revoke policies (tighten=true) for
// added/changed tools before any caller can see the new session. Returning an
// error aborts publication and closes the candidate session.
type MCPRefreshPrepare func(res MCPRefreshResult) (extraChanged []string, err error)

var errMCPRefreshStale = errors.New("MCP refresh superseded or server closed")

// Refresh connects to the target, lists all tools (with pagination) and
// reports schema deltas relative to the previous in-memory snapshot.
func (m *MCPManager) Refresh(ctx context.Context, target MCPServerTarget) (MCPRefreshResult, error) {
	return m.refresh(ctx, target, nil)
}

// RefreshWithPrepare is Refresh with a pre-publish hook (see MCPRefreshPrepare).
func (m *MCPManager) RefreshWithPrepare(ctx context.Context, target MCPServerTarget, prepare MCPRefreshPrepare) (MCPRefreshResult, error) {
	return m.refresh(ctx, target, prepare)
}

func (m *MCPManager) refresh(ctx context.Context, target MCPServerTarget, prepare MCPRefreshPrepare) (MCPRefreshResult, error) {
	var result MCPRefreshResult
	refreshMu := m.serverRefreshLock(target.ID)
	refreshMu.Lock()
	defer refreshMu.Unlock()

	m.mu.Lock()
	gen := m.currentGenLocked(target.ID)
	old := m.servers[target.ID]
	m.mu.Unlock()

	rt := &mcpRuntime{tools: map[string]MCPToolInfo{}}

	removePending := func() {
		m.mu.Lock()
		if p := m.pending[target.ID]; p != nil && p.rt == rt {
			delete(m.pending, target.ID)
		}
		m.mu.Unlock()
	}
	// fail closes the candidate and, unless the refresh was superseded by
	// Close/CloseAll, publishes a disconnected runtime (fail closed).
	fail := func(err error) (MCPRefreshResult, error) {
		removePending()
		m.mu.Lock()
		if !m.isCurrentGenLocked(target.ID, gen) {
			m.mu.Unlock()
			rt.close()
			return result, err
		}
		failed := &mcpRuntime{connected: false, lastErr: err.Error(), tools: map[string]MCPToolInfo{}}
		oldPub := m.servers[target.ID]
		m.servers[target.ID] = failed
		m.mu.Unlock()
		rt.close()
		if oldPub != nil && oldPub != rt && oldPub != failed {
			oldPub.close()
		}
		return result, err
	}
	onChanged := func() {
		m.mu.Lock()
		ok := m.isCurrentGenLocked(target.ID, gen)
		cb := m.onToolsChanged
		m.mu.Unlock()
		if ok && cb != nil {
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
	rt.session = session
	// Register the candidate before ListTools so Close/CloseAll can reap it
	// immediately while discovery is in flight.
	m.mu.Lock()
	if !m.isCurrentGenLocked(target.ID, gen) {
		m.mu.Unlock()
		rt.close()
		return result, errMCPRefreshStale
	}
	prevPending := m.pending[target.ID]
	m.pending[target.ID] = &mcpPending{gen: gen, rt: rt}
	m.mu.Unlock()
	if prevPending != nil && prevPending.rt != rt {
		prevPending.rt.close()
	}

	var all []*mcp.Tool
	cursor := ""
	for page := 0; page < 50; page++ {
		res, lerr := session.ListTools(connectCtx, &mcp.ListToolsParams{Cursor: cursor})
		if lerr != nil {
			return fail(fmt.Errorf("list tools for %s: %w", target.ID, lerr))
		}
		all = append(all, res.Tools...)
		if len(all) >= mcpMaxTools || res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	for _, t := range all {
		info, ok := mcpToolInfoFromSDK(t)
		if !ok {
			continue
		}
		if _, dup := rt.tools[info.Name]; dup {
			continue
		}
		rt.tools[info.Name] = info
		rt.order = append(rt.order, info.Name)
	}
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
	changedSet := map[string]bool{}
	for _, n := range result.SchemaChanged {
		changedSet[n] = true
		if info, ok := rt.tools[n]; ok && !info.SchemaInvalid {
			info.SchemaChanged = true
			rt.tools[n] = info
		}
	}
	// Mark changed tools in the currently published snapshot too, so calls
	// racing the prepare/revocation window are denied by the SchemaChanged
	// guard in policy.go instead of using the old allow policy.
	if len(changedSet) > 0 {
		m.mu.Lock()
		if old != nil && m.servers[target.ID] == old && m.isCurrentGenLocked(target.ID, gen) {
			for name := range changedSet {
				if info, ok := old.tools[name]; ok && !info.SchemaInvalid {
					info.SchemaChanged = true
					old.tools[name] = info
				}
			}
		}
		m.mu.Unlock()
	}
	result.Tools = m.toolsSlice(rt)
	if prepare != nil {
		extra, perr := prepare(result)
		if perr != nil {
			removePending()
			rt.close()
			return result, perr
		}
		for _, n := range extra {
			if n == "" || changedSet[n] {
				continue
			}
			changedSet[n] = true
			result.SchemaChanged = append(result.SchemaChanged, n)
			if info, ok := rt.tools[n]; ok && !info.SchemaInvalid {
				info.SchemaChanged = true
				rt.tools[n] = info
			}
		}
		sort.Strings(result.SchemaChanged)
	}
	// Publish atomically only if no Close/CloseAll happened in the meantime.
	m.mu.Lock()
	if !m.isCurrentGenLocked(target.ID, gen) {
		m.mu.Unlock()
		removePending()
		rt.close()
		return result, errMCPRefreshStale
	}
	p := m.pending[target.ID]
	if p == nil || p.rt != rt {
		m.mu.Unlock()
		rt.close()
		return result, errMCPRefreshStale
	}
	delete(m.pending, target.ID)
	if prepare != nil {
		// Policy revocation for added/changed tools completed inside prepare
		// (tighten=true); valid changed tools now rely on the revoked policy.
		// Only quarantined invalid-schema tools keep SchemaChanged=true.
		for n := range changedSet {
			if info, ok := rt.tools[n]; ok && !info.SchemaInvalid {
				info.SchemaChanged = false
				rt.tools[n] = info
			}
		}
	}
	oldPub := m.servers[target.ID]
	m.servers[target.ID] = rt
	m.mu.Unlock()
	if oldPub != nil && oldPub != rt {
		oldPub.close()
	}
	result.Tools = m.toolsSlice(rt)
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

// Close disconnects one server session. It increments the server's lifecycle
// generation so any in-flight refresh cannot publish afterwards, and closes
// both the published session and any pending candidate session.
func (m *MCPManager) Close(serverID string) {
	m.mu.Lock()
	m.gen[serverID]++
	old := m.servers[serverID]
	delete(m.servers, serverID)
	pend := m.pending[serverID]
	delete(m.pending, serverID)
	m.mu.Unlock()
	if old != nil {
		old.close()
	}
	if pend != nil && pend.rt != nil && pend.rt != old {
		pend.rt.close()
	}
}

// CloseAll disconnects all sessions and invalidates every in-flight refresh via
// the global lifecycle epoch.
func (m *MCPManager) CloseAll() {
	m.mu.Lock()
	m.epoch++
	all := m.servers
	m.servers = map[string]*mcpRuntime{}
	pend := m.pending
	m.pending = map[string]*mcpPending{}
	m.mu.Unlock()
	for _, rt := range all {
		rt.close()
	}
	for _, p := range pend {
		if p != nil && p.rt != nil {
			p.rt.close()
		}
	}
}

func (m *MCPManager) markDisconnected(serverID string, session *mcp.ClientSession, err error) {
	m.mu.Lock()
	if rt := m.servers[serverID]; rt != nil && rt.session == session {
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
	connected := false
	var toolInfo MCPToolInfo
	if rt != nil && rt.connected && rt.session != nil {
		session = rt.session
		connected = true
		toolInfo, toolKnown = rt.tools[toolName]
	}
	m.mu.Unlock()
	if !connected || session == nil {
		return MCPCallOutput{ErrorCode: ErrCodeMCPServerNotConnected, Error: "MCP server is not connected: " + serverID}
	}
	if !toolKnown {
		return MCPCallOutput{ErrorCode: ErrCodeMCPToolNotFound, Error: "MCP tool not found: " + toolName}
	}
	if toolInfo.SchemaInvalid {
		msg := "MCP tool input schema is invalid and quarantined"
		if toolInfo.SchemaError != "" {
			msg += ": " + toolInfo.SchemaError
		}
		return MCPCallOutput{ErrorCode: ErrCodeMCPSchemaChanged, Error: msg}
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
			m.markDisconnected(serverID, session, err)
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
