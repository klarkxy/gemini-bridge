package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AdminRequest is the admin-plane request envelope.
type AdminRequest struct {
	Version int             `json:"version"`
	Action  string          `json:"action"`
	APIKey  string          `json:"api_key,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// AdminParams carries parameters for all admin actions. Unused fields are
// omitted by clients.
type AdminParams struct {
	ID             string            `json:"id,omitempty"`
	Executable     string            `json:"executable,omitempty"`
	Preset         string            `json:"preset,omitempty"`
	SingleCommand  bool              `json:"single_command,omitempty"`
	TimeoutSecs    int               `json:"timeout_secs,omitempty"`
	ManualCommands [][]string        `json:"manual_commands,omitempty"`
	DenyFlags      []string          `json:"deny_flags,omitempty"`
	Policy         string            `json:"policy,omitempty"`
	Path           []string          `json:"path,omitempty"`
	Transport      string            `json:"transport,omitempty"`
	Args           []string          `json:"args,omitempty"`
	URL            string            `json:"url,omitempty"`
	EnvRefs        map[string]string `json:"env_refs,omitempty"`
	HeadersRefs    map[string]string `json:"headers_refs,omitempty"`
	Tool           string            `json:"tool,omitempty"`
	Dir            string            `json:"dir,omitempty"`
	Strict         bool              `json:"strict,omitempty"`
	Ref            string            `json:"ref,omitempty"`
	Value          string            `json:"value,omitempty"`
	Limit          int               `json:"limit,omitempty"`
	Slot           string            `json:"slot,omitempty"`
}

// AdminResponse is the admin-plane response. It carries redacted DTOs; the
// only plaintext token ever returned is a freshly generated one from
// auth.rotate / auth.set-strict / install --strict, shown once to the caller.
type AdminResponse struct {
	Version       int            `json:"version"`
	OK            bool           `json:"ok"`
	ErrorCode     string         `json:"error_code,omitempty"`
	Error         string         `json:"error,omitempty"`
	Message       string         `json:"message,omitempty"`
	Status        *Snapshot      `json:"status,omitempty"`
	Tool          *ToolDTO       `json:"tool,omitempty"`
	Tools         []ToolDTO      `json:"tools,omitempty"`
	Server        *MCPServerDTO  `json:"server,omitempty"`
	Servers       []MCPServerDTO `json:"servers,omitempty"`
	Commands      []CommandInfo  `json:"commands,omitempty"`
	Workspace     *WorkspaceDTO  `json:"workspace,omitempty"`
	Auth          *AuthDTO       `json:"auth,omitempty"`
	Token         string         `json:"token,omitempty"`
	Job           *JobDTO        `json:"job,omitempty"`
	Jobs          []JobDTO       `json:"jobs,omitempty"`
	Audit         []AuditEntry   `json:"audit,omitempty"`
	Doctor        *DoctorDTO     `json:"doctor,omitempty"`
	InstalledPath string         `json:"installed_path,omitempty"`
	TokenPath     string         `json:"token_path,omitempty"`
}

var adminActionFields = map[string]bool{
	"status": true, "arm": true, "pause": true, "shutdown": true, "install": true,
	"tool.list": true, "tool.add": true, "tool.remove": true, "tool.enable": true, "tool.disable": true,
	"tool.scan": true, "tool.set-policy": true, "tool.manual-add": true, "tool.expand": true,
	"mcp.list": true, "mcp.add": true, "mcp.remove": true, "mcp.enable": true, "mcp.disable": true,
	"mcp.refresh": true, "mcp.set-policy": true, "secret.set": true,
	"workspace.list": true, "workspace.add": true, "workspace.remove": true, "workspace.set-default": true,
	"auth.status": true, "auth.rotate": true, "auth.set-strict": true, "doctor": true,
	"job.list": true, "job.cancel": true, "audit.list": true,
}

func adminError(code, msg string) *AdminResponse {
	return &AdminResponse{Version: ProtocolVersion, OK: false, ErrorCode: code, Error: msg}
}

func adminErrFrom(err error) *AdminResponse {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case errors.Is(err, ErrJobNotFound):
		return adminError(ErrCodeJobNotFound, msg)
	case errors.Is(err, ErrInvalidState):
		return adminError(ErrCodeInvalidState, msg)
	case errors.Is(err, ErrUnauthorized):
		return adminError(ErrCodeUnauthorized, msg)
	case errors.Is(err, ErrJobConflict):
		return adminError(ErrCodeJobConflict, msg)
	}
	for _, code := range []string{ErrCodeHardDeniedLocked, ErrCodeToolChanged, ErrCodeSecretNotFound, ErrCodeServerFault} {
		if strings.Contains(msg, code) {
			return adminError(code, msg)
		}
	}
	return adminError("operation_failed", msg)
}

func encodeAdminResponse(resp *AdminResponse) []byte {
	if resp.Version == 0 {
		resp.Version = ProtocolVersion
	}
	b, err := json.Marshal(resp)
	if err != nil {
		b = []byte(`{"version":2,"ok":false,"error_code":"operation_failed","error":"response marshal failed"}`)
	}
	if len(b) > MaxResponseBytes {
		b, _ = json.Marshal(adminError(ErrCodeInvalidRequest, "response exceeds maximum size"))
	}
	return append(b, '\n')
}

func parseAdminRequest(raw []byte) (*AdminRequest, string, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, ErrCodeInvalidRequest, "admin request must be a JSON object"
	}
	if err := checkDuplicateJSONKeys(trimmed); err != nil {
		return nil, ErrCodeInvalidRequest, "invalid JSON: " + err.Error()
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return nil, ErrCodeInvalidRequest, "invalid JSON: " + err.Error()
	}
	allowed := setOf("version", "action", "api_key", "params")
	for k := range m {
		if !allowed[k] {
			return nil, ErrCodeInvalidRequest, fmt.Sprintf("unknown field %q", k)
		}
	}
	req := &AdminRequest{}
	versionRaw, ok := m["version"]
	if !ok {
		return nil, ErrCodeUnsupportedVersion, "version 2 is required"
	}
	if err := json.Unmarshal(versionRaw, &req.Version); err != nil {
		return nil, ErrCodeInvalidRequest, "version must be an integer"
	}
	if req.Version != ProtocolVersion {
		return nil, ErrCodeUnsupportedVersion, fmt.Sprintf("unsupported admin protocol version %d", req.Version)
	}
	action, present, err := fieldString(m, "action")
	if err != nil {
		return nil, ErrCodeInvalidRequest, err.Error()
	}
	if !present || action == "" {
		return nil, ErrCodeInvalidRequest, "action is required"
	}
	if !adminActionFields[action] {
		return nil, ErrCodeUnknownAction, "unknown admin action: " + action
	}
	req.Action = action
	if v, ok, e := fieldString(m, "api_key"); e != nil {
		return nil, ErrCodeInvalidRequest, e.Error()
	} else if ok {
		req.APIKey = v
	}
	if rawParams, ok := m["params"]; ok {
		trim := bytes.TrimSpace(rawParams)
		if len(trim) == 0 || trim[0] != '{' {
			return nil, ErrCodeInvalidRequest, "params must be a JSON object"
		}
		if len(trim) > 128*1024 {
			return nil, ErrCodeInvalidRequest, "params exceeds 128 KiB"
		}
		if err := checkDuplicateJSONKeys(trim); err != nil {
			return nil, ErrCodeInvalidRequest, "invalid params: " + err.Error()
		}
		req.Params = append(json.RawMessage(nil), trim...)
	}
	return req, "", ""
}

func (s *Service) handleAdminPipeConn(ctx context.Context, peer PeerIdentity, raw []byte) []byte {
	return encodeAdminResponse(s.handleAdminRequest(ctx, raw))
}

func (s *Service) handleAdminRequest(ctx context.Context, raw []byte) *AdminResponse {
	_ = ctx
	req, code, msg := parseAdminRequest(raw)
	if code != "" {
		return adminError(code, msg)
	}
	if !s.verifyAdminToken(req.APIKey) {
		s.recordAuthFailure("ADMIN "+req.Action, "admin-pipe")
		return adminError(ErrCodeUnauthorized, "unauthorized: valid admin api_key is required")
	}
	// Fault-state policy is enforced centrally by ExecuteAdminAction so that
	// authenticated diagnostic reads (status / auth.status) stay reachable over
	// the admin pipe while mutating actions are still rejected.
	params := &AdminParams{}
	if len(req.Params) > 0 {
		dec := json.NewDecoder(bytes.NewReader(req.Params))
		dec.DisallowUnknownFields()
		if err := dec.Decode(params); err != nil {
			return adminError(ErrCodeInvalidRequest, "invalid params: "+err.Error())
		}
	}
	return s.ExecuteAdminAction(req.Action, params)
}

// ExecuteAdminAction runs one admin operation. It is shared by the admin pipe
// and by gbctl's offline mode.
func (s *Service) ExecuteAdminAction(action string, p *AdminParams) *AdminResponse {
	if p == nil {
		p = &AdminParams{}
	}
	if !adminActionFields[action] {
		return adminError(ErrCodeUnknownAction, "unknown admin action: "+action)
	}
	if s.Fault() != "" && action != "status" && action != "auth.status" {
		return adminError(ErrCodeServerFault, s.Fault())
	}
	ok := func() *AdminResponse {
		return &AdminResponse{Version: ProtocolVersion, OK: true}
	}
	switch action {
	case "status":
		snap := s.Snapshot()
		r := ok()
		r.Status = &snap
		return r
	case "arm":
		if err := s.SetArmed(true); err != nil {
			// Even on persist failure the in-memory armed state applies.
			r := adminErrFrom(err)
			snap := s.Snapshot()
			r.Status = &snap
			return r
		}
		r := ok()
		snap := s.Snapshot()
		r.Status = &snap
		return r
	case "pause":
		if err := s.SetArmed(false); err != nil {
			r := adminErrFrom(err)
			snap := s.Snapshot()
			r.Status = &snap
			return r
		}
		r := ok()
		snap := s.Snapshot()
		r.Status = &snap
		return r
	case "shutdown":
		s.RequestShutdown()
		r := ok()
		r.Message = "shutdown requested"
		return r
	case "install":
		dto, installedPath, err := s.InstallClientSlot(p.Strict, p.Slot)
		if err != nil {
			r := adminErrFrom(err)
			r.Auth = &dto
			return r
		}
		r := ok()
		r.Auth = &dto
		r.InstalledPath = installedPath
		r.TokenPath = TokenFilePath(filepath.Dir(installedPath))
		if p.Strict {
			// The new token is available to the caller via auth status/rotate;
			// install --strict rotates the token without printing it here.
			r.Message = "installed in strict mode; token rotated (use gbctl auth rotate if you need to display a new token)"
		}
		return r
	case "tool.list":
		r := ok()
		r.Tools = s.ListTools()
		return r
	case "tool.add":
		dto, err := s.AddTool(ToolAddRequest{
			ID: p.ID, Executable: p.Executable, Preset: p.Preset, SingleCommand: p.SingleCommand,
			TimeoutSecs: p.TimeoutSecs, ManualCommands: p.ManualCommands, DenyFlags: p.DenyFlags,
		})
		if err != nil {
			return adminErrFrom(err)
		}
		r := ok()
		r.Tool = &dto
		return r
	case "tool.remove":
		if err := s.RemoveTool(p.ID); err != nil {
			return adminErrFrom(err)
		}
		return ok()
	case "tool.enable":
		if err := s.SetToolEnabled(p.ID, true); err != nil {
			return adminErrFrom(err)
		}
		return s.adminToolResult(p.ID)
	case "tool.disable":
		if err := s.SetToolEnabled(p.ID, false); err != nil {
			return adminErrFrom(err)
		}
		return s.adminToolResult(p.ID)
	case "tool.scan":
		dto, err := s.ScanTool(p.ID)
		if err != nil {
			return adminErrFrom(err)
		}
		r := ok()
		r.Tool = &dto
		return r
	case "tool.set-policy":
		if err := s.SetToolPolicy(p.ID, p.Path, p.Policy); err != nil {
			return adminErrFrom(err)
		}
		return s.adminToolResult(p.ID)
	case "tool.manual-add":
		if err := s.AddManualCommand(p.ID, p.Path); err != nil {
			return adminErrFrom(err)
		}
		return s.adminToolResult(p.ID)
	case "tool.expand":
		cmds, err := s.ExpandToolGroup(p.ID, p.Path)
		if err != nil {
			return adminErrFrom(err)
		}
		r := ok()
		r.Commands = cmds
		return r
	case "mcp.list":
		r := ok()
		r.Servers = s.ListMCPServers()
		return r
	case "mcp.add":
		dto, err := s.AddMCPServer(MCPAddRequest{
			ID: p.ID, Transport: p.Transport, Executable: p.Executable, Args: p.Args, URL: p.URL,
			EnvRefs: p.EnvRefs, HeadersRefs: p.HeadersRefs,
		})
		if err != nil {
			return adminErrFrom(err)
		}
		r := ok()
		r.Server = &dto
		return r
	case "mcp.remove":
		if err := s.RemoveMCPServer(p.ID); err != nil {
			return adminErrFrom(err)
		}
		return ok()
	case "mcp.enable":
		dto, err := s.SetMCPEnabled(p.ID, true)
		if err != nil {
			r := adminErrFrom(err)
			if dto.ID != "" {
				r.Server = &dto
			}
			return r
		}
		r := ok()
		r.Server = &dto
		return r
	case "mcp.disable":
		dto, err := s.SetMCPEnabled(p.ID, false)
		if err != nil {
			return adminErrFrom(err)
		}
		r := ok()
		r.Server = &dto
		return r
	case "mcp.refresh":
		dto, err := s.RefreshMCP(p.ID)
		if err != nil {
			r := adminErrFrom(err)
			if dto.ID != "" {
				r.Server = &dto
			}
			return r
		}
		r := ok()
		r.Server = &dto
		return r
	case "mcp.set-policy":
		if err := s.SetMCPToolPolicy(p.ID, p.Tool, p.Policy); err != nil {
			return adminErrFrom(err)
		}
		return s.adminMCPServerResult(p.ID)
	case "secret.set":
		if err := s.SetSecret(p.Ref, p.Value); err != nil {
			return adminErrFrom(err)
		}
		r := ok()
		r.Message = "secret stored"
		return r
	case "workspace.list":
		r := ok()
		ws := s.workspaceDTO()
		r.Workspace = &ws
		return r
	case "workspace.add":
		if err := s.AddWorkspaceRoot(p.Dir); err != nil {
			return adminErrFrom(err)
		}
		return s.adminWorkspaceResult()
	case "workspace.remove":
		if err := s.RemoveWorkspaceRoot(p.Dir); err != nil {
			return adminErrFrom(err)
		}
		return s.adminWorkspaceResult()
	case "workspace.set-default":
		if err := s.SetDefaultWorkspace(p.Dir); err != nil {
			return adminErrFrom(err)
		}
		return s.adminWorkspaceResult()
	case "auth.status":
		r := ok()
		dto := s.AuthStatus()
		r.Auth = &dto
		return r
	case "auth.rotate":
		tok, dto, err := s.RotateToken()
		if err != nil {
			return adminErrFrom(err)
		}
		r := ok()
		r.Auth = &dto
		r.Token = tok
		r.Message = "new data token generated; it is displayed only once"
		return r
	case "auth.set-strict":
		tok, dto, err := s.SetStrict(p.Strict)
		if err != nil {
			r := adminErrFrom(err)
			r.Auth = &dto
			if tok != "" {
				r.Token = tok
			}
			return r
		}
		r := ok()
		r.Auth = &dto
		r.Token = tok
		return r
	case "doctor":
		report := s.Doctor()
		if !report.OK {
			r := adminError("doctor_failed", "one or more registered client slots failed checks")
			r.Doctor = &report
			return r
		}
		r := ok()
		r.Doctor = &report
		return r
	case "job.list":
		limit := p.Limit
		if limit <= 0 {
			limit = 50
		}
		r := ok()
		r.Jobs = s.ListJobs(limit)
		return r
	case "job.cancel":
		dto, err := s.CancelJob(p.ID)
		if err != nil {
			return adminErrFrom(err)
		}
		r := ok()
		r.Job = &dto
		return r
	case "audit.list":
		limit := p.Limit
		if limit <= 0 {
			limit = 100
		}
		r := ok()
		r.Audit = s.ListAudit(limit)
		return r
	}
	return adminError(ErrCodeUnknownAction, "unknown admin action: "+action)
}

func (s *Service) adminToolResult(id string) *AdminResponse {
	dto, err := s.InspectTool(id)
	if err != nil {
		return adminErrFrom(err)
	}
	r := &AdminResponse{Version: ProtocolVersion, OK: true}
	r.Tool = &dto
	return r
}

func (s *Service) adminMCPServerResult(id string) *AdminResponse {
	dto := s.mcpServerDTOByID(id)
	r := &AdminResponse{Version: ProtocolVersion, OK: true}
	r.Server = &dto
	return r
}

func (s *Service) workspaceDTO() WorkspaceDTO {
	cfg := s.currentConfig()
	if cfg == nil {
		return WorkspaceDTO{Roots: []string{}}
	}
	return WorkspaceDTO{Roots: append([]string{}, cfg.Workspace.Roots...), Default: cfg.Workspace.Default}
}

func (s *Service) adminWorkspaceResult() *AdminResponse {
	ws := s.workspaceDTO()
	r := &AdminResponse{Version: ProtocolVersion, OK: true}
	r.Workspace = &ws
	return r
}

// AdminClient talks to the admin pipe using the admin token from the secret
// store. gbctl uses it for online management and falls back to an offline
// Service when the pipe is unavailable.
type AdminClient struct {
	ConfigPath string
	AdminPipe  string
	Token      string
}

// NewAdminClient loads the admin pipe name and admin token for configPath.
func NewAdminClient(configPath string) (*AdminClient, error) {
	if configPath == "" {
		configPath = DefaultConfigPath()
	}
	if abs, err := filepath.Abs(configPath); err == nil {
		configPath = abs
	}
	c := &AdminClient{ConfigPath: configPath}
	pipeName := DefaultPipeName
	adminRef := DefaultAdminTokenRef
	if data, err := os.ReadFile(configPath); err == nil {
		var raw map[string]json.RawMessage
		if json.Unmarshal(data, &raw) == nil {
			if pr, ok := raw["pipe_name"]; ok {
				var s string
				if json.Unmarshal(pr, &s) == nil && ValidPipeName(s) {
					pipeName = s
				}
			}
			if ar, ok := raw["auth"]; ok {
				var a AuthConfig
				if json.Unmarshal(ar, &a) == nil && a.AdminTokenRef != "" {
					adminRef = a.AdminTokenRef
				}
			}
		}
	}
	c.AdminPipe = AdminPipeName(pipeName)
	store := NewSecretStore(filepath.Join(filepath.Dir(configPath), "secrets"))
	tok, err := store.Get(adminRef)
	if err != nil {
		return c, fmt.Errorf("load admin token: %w", err)
	}
	c.Token = tok
	return c, nil
}

// Call performs one admin request over the admin pipe.
func (c *AdminClient) Call(action string, params *AdminParams, timeout time.Duration) (*AdminResponse, error) {
	req := map[string]any{
		"version": ProtocolVersion,
		"action":  action,
		"api_key": c.Token,
	}
	if params != nil {
		req["params"] = params
	}
	raw, err := ExchangePipe(c.AdminPipe, req, timeout)
	if err != nil {
		return nil, err
	}
	var resp AdminResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode admin response: %w", err)
	}
	return &resp, nil
}
