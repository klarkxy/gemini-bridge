package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var dataActionFields = map[string]map[string]bool{
	"run":        setOf("version", "action", "api_key", "job_id", "tool", "argv", "cwd", "session"),
	"call":       setOf("version", "action", "api_key", "job_id", "server", "tool", "arguments", "cwd", "session"),
	"health":     setOf("version", "action", "api_key"),
	"list":       setOf("version", "action", "api_key"),
	"help":       setOf("version", "action", "api_key", "tool", "path"),
	"job.list":   setOf("version", "action", "api_key", "limit", "cwd", "tool", "status", "since"),
	"job.status": setOf("version", "action", "api_key", "job_id", "offset", "tail"),
	"job.wait":   setOf("version", "action", "api_key", "job_id", "wait_secs", "offset", "tail"),
	"job.cancel": setOf("version", "action", "api_key", "job_id"),
}

func setOf(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, it := range items {
		m[it] = true
	}
	return m
}

type parsedDataRequest struct {
	action    string
	apiKey    string
	jobID     string
	tool      string
	argv      []string
	cwd       string
	session   string
	server    string
	arguments json.RawMessage
	waitSecs  int
	offset    int64
	tail      int
	hasTail   bool
	path      []string
	limit     int

	// job.list filters
	filterCwd    string
	filterTool   string
	filterStatus string
	since        time.Time
}

func validJobID(id string) bool {
	if len(id) != 32 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func validMCPToolName(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

func parseDataRequest(raw []byte) (*parsedDataRequest, string, string) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, ErrCodeInvalidRequest, "empty request"
	}
	if trimmed[0] != '{' {
		return nil, ErrCodeInvalidRequest, "request must be a JSON object"
	}
	if err := checkDuplicateJSONKeys(trimmed); err != nil {
		return nil, ErrCodeInvalidRequest, "invalid JSON: " + err.Error()
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &m); err != nil {
		return nil, ErrCodeInvalidRequest, "invalid JSON: " + err.Error()
	}
	req := &parsedDataRequest{session: "default", limit: 50}
	versionRaw, ok := m["version"]
	if !ok {
		return nil, ErrCodeUnsupportedVersion, "version 2 is required"
	}
	var version int
	if err := json.Unmarshal(versionRaw, &version); err != nil {
		return nil, ErrCodeInvalidRequest, "version must be an integer"
	}
	if version != ProtocolVersion {
		return nil, ErrCodeUnsupportedVersion, fmt.Sprintf("unsupported protocol version %d (expected %d)", version, ProtocolVersion)
	}
	action, present, err := fieldString(m, "action")
	if err != nil {
		return nil, ErrCodeInvalidRequest, err.Error()
	}
	if !present || action == "" {
		return nil, ErrCodeInvalidRequest, "action is required"
	}
	allowed, known := dataActionFields[action]
	if !known {
		if action == "exec" || action == "command" || action == "shell" {
			return nil, ErrCodeUnknownAction, fmt.Sprintf("legacy action %q is no longer supported; use run/call/job.* actions", action)
		}
		return nil, ErrCodeUnknownAction, "unknown action: " + action
	}
	for k := range m {
		if !allowed[k] {
			return nil, ErrCodeInvalidRequest, fmt.Sprintf("unknown field %q for action %q", k, action)
		}
	}
	req.action = action
	if v, ok, e := fieldString(m, "api_key"); e != nil {
		return nil, ErrCodeInvalidRequest, e.Error()
	} else if ok {
		req.apiKey = v
	}
	needJobID := action == "run" || action == "call" || action == "job.status" || action == "job.wait" || action == "job.cancel"
	if needJobID {
		id, ok, e := fieldString(m, "job_id")
		if e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		}
		if !ok || !validJobID(id) {
			return nil, ErrCodeInvalidRequest, "job_id must be a 32-character lowercase hex id"
		}
		req.jobID = id
	}
	switch action {
	case "run":
		tool, ok, e := fieldString(m, "tool")
		if e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		}
		if !ok || !ValidID(tool) {
			return nil, ErrCodeInvalidRequest, "tool must be a valid tool id"
		}
		req.tool = tool
		if v, ok, e := fieldString(m, "cwd"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			if len(v) > 4096 || strings.ContainsAny(v, "\x00") {
				return nil, ErrCodeInvalidRequest, "cwd is too long or contains invalid characters"
			}
			req.cwd = v
		}
		if v, ok, e := fieldString(m, "session"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			if !ValidSession(v) {
				return nil, ErrCodeInvalidRequest, "invalid session"
			}
			req.session = v
		}
		argv, ok, e := fieldStringSlice(m, "argv")
		if e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		}
		if ok {
			if len(argv) > 256 {
				return nil, ErrCodeInvalidRequest, "argv exceeds 256 arguments"
			}
			total := 0
			for _, a := range argv {
				if len(a) > 8192 {
					return nil, ErrCodeInvalidRequest, "argv element too long"
				}
				if strings.ContainsRune(a, 0) || !utf8.ValidString(a) {
					return nil, ErrCodeInvalidRequest, "argv contains invalid characters"
				}
				total += len(a)
			}
			if total > 128*1024 {
				return nil, ErrCodeInvalidRequest, "argv exceeds total length limit"
			}
			req.argv = argv
		}
	case "call":
		server, ok, e := fieldString(m, "server")
		if e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		}
		if !ok || !ValidID(server) {
			return nil, ErrCodeInvalidRequest, "server must be a valid MCP server id"
		}
		req.server = server
		tool, ok, e := fieldString(m, "tool")
		if e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		}
		if !ok || !validMCPToolName(tool) {
			return nil, ErrCodeInvalidRequest, "tool must be a valid MCP tool name"
		}
		req.tool = tool
		if v, ok, e := fieldString(m, "cwd"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			if len(v) > 4096 || strings.ContainsAny(v, "\x00") {
				return nil, ErrCodeInvalidRequest, "cwd is too long or contains invalid characters"
			}
			req.cwd = v
		}
		if v, ok, e := fieldString(m, "session"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			if !ValidSession(v) {
				return nil, ErrCodeInvalidRequest, "invalid session"
			}
			req.session = v
		}
		if rawArgs, ok := m["arguments"]; ok {
			trim := bytes.TrimSpace(rawArgs)
			if len(trim) == 0 || trim[0] != '{' {
				return nil, ErrCodeInvalidRequest, "arguments must be a JSON object"
			}
			if len(trim) > 64*1024 {
				return nil, ErrCodeInvalidRequest, "arguments exceeds 64 KiB"
			}
			if err := checkDuplicateJSONKeys(trim); err != nil {
				return nil, ErrCodeInvalidRequest, "invalid arguments JSON: " + err.Error()
			}
			var probe map[string]any
			if err := json.Unmarshal(trim, &probe); err != nil {
				return nil, ErrCodeInvalidRequest, "arguments must be a JSON object"
			}
			req.arguments = append(json.RawMessage(nil), trim...)
		} else {
			req.arguments = json.RawMessage("{}")
		}
	case "help":
		if tool, present, e := fieldString(m, "tool"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if present {
			if len(tool) > 200 || strings.ContainsAny(tool, " \t\r\n\x00") {
				return nil, ErrCodeInvalidRequest, "invalid tool argument"
			}
			req.tool = tool
		}
		path, ok, e := fieldStringSlice(m, "path")
		if e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		}
		if ok {
			if len(path) > 16 {
				return nil, ErrCodeInvalidRequest, "path is too deep"
			}
			for _, p := range path {
				if !ValidCommandToken(p) {
					return nil, ErrCodeInvalidRequest, "invalid path token"
				}
			}
			req.path = path
		}
	case "job.wait":
		if v, ok, e := fieldInt(m, "wait_secs"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			if v < 0 || v > 45 {
				return nil, ErrCodeInvalidRequest, "wait_secs must be between 0 and 45"
			}
			req.waitSecs = int(v)
		}
		fallthrough
	case "job.status":
		if v, ok, e := fieldInt(m, "offset"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			if v < 0 || v > 1<<40 {
				return nil, ErrCodeInvalidRequest, "offset out of range"
			}
			req.offset = v
		}
		if v, ok, e := fieldInt(m, "tail"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			if v < 1 || v > MaxTailBytes {
				return nil, ErrCodeInvalidRequest, fmt.Sprintf("tail must be between 1 and %d", MaxTailBytes)
			}
			if _, hasOffset := m["offset"]; hasOffset {
				return nil, ErrCodeInvalidRequest, "offset and tail are mutually exclusive"
			}
			req.tail = int(v)
			req.hasTail = true
		}
	case "job.list":
		if v, ok, e := fieldInt(m, "limit"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			if v < 1 || v > 200 {
				return nil, ErrCodeInvalidRequest, "limit must be between 1 and 200"
			}
			req.limit = int(v)
		}
		if v, ok, e := fieldString(m, "cwd"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			s := strings.TrimSpace(v)
			if len(s) > 4096 || strings.ContainsAny(s, "\x00\r\n") {
				return nil, ErrCodeInvalidRequest, "cwd filter is too long or contains invalid characters"
			}
			req.filterCwd = s
		}
		if v, ok, e := fieldString(m, "tool"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			s := strings.TrimSpace(v)
			if len(s) > 200 || strings.ContainsAny(s, "\x00\r\n\t ") {
				return nil, ErrCodeInvalidRequest, "tool filter contains invalid characters"
			}
			req.filterTool = s
		}
		if v, ok, e := fieldString(m, "status"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			s := strings.TrimSpace(v)
			if s != "" && !ValidJobStatus(s) {
				return nil, ErrCodeInvalidRequest, "unknown status filter: " + s
			}
			req.filterStatus = s
		}
		if v, ok, e := fieldString(m, "since"); e != nil {
			return nil, ErrCodeInvalidRequest, e.Error()
		} else if ok {
			t, perr := ParseJobSince(v, time.Now())
			if perr != nil {
				return nil, ErrCodeInvalidRequest, perr.Error()
			}
			req.since = t
		}
	}
	return req, "", ""
}

func fieldString(m map[string]json.RawMessage, key string) (string, bool, error) {
	raw, ok := m[key]
	if !ok {
		return "", false, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false, fmt.Errorf("field %q must be a string", key)
	}
	return s, true, nil
}

func fieldInt(m map[string]json.RawMessage, key string) (int64, bool, error) {
	raw, ok := m[key]
	if !ok {
		return 0, false, nil
	}
	var n int64
	if err := json.Unmarshal(raw, &n); err != nil {
		return 0, false, fmt.Errorf("field %q must be an integer", key)
	}
	return n, true, nil
}

func fieldStringSlice(m map[string]json.RawMessage, key string) ([]string, bool, error) {
	raw, ok := m[key]
	if !ok {
		return nil, false, nil
	}
	var arr []string
	if err := json.Unmarshal(raw, &arr); err != nil {
		return nil, false, fmt.Errorf("field %q must be an array of strings", key)
	}
	return arr, true, nil
}

func checkJSONValueNoDup(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		seen := map[string]bool{}
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return err
			}
			key, ok := kt.(string)
			if !ok {
				return errors.New("invalid object key")
			}
			if seen[key] {
				return fmt.Errorf("duplicate field %q", key)
			}
			seen[key] = true
			if err := checkJSONValueNoDup(dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
	case '[':
		for dec.More() {
			if err := checkJSONValueNoDup(dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil {
			return err
		}
	}
	return nil
}

func checkDuplicateJSONKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := checkJSONValueNoDup(dec); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		if err == nil {
			return errors.New("trailing data after JSON value")
		}
		return err
	}
	return nil
}

func okForResponse(status string) bool {
	switch status {
	case StatusOK, StatusCompleted, StatusQueued, StatusRunning, StatusPendingReview:
		return true
	}
	return false
}

func encodeProtocolResponse(resp *ProtocolResponse) []byte {
	if resp.Version == 0 {
		resp.Version = ProtocolVersion
	}
	b, err := json.Marshal(resp)
	if err != nil {
		b = []byte(`{"version":2,"ok":false,"status":"invalid","error_code":"invalid_request","error":"response marshal failed"}`)
	}
	if len(b) > MaxResponseBytes {
		b, _ = json.Marshal(&ProtocolResponse{
			Version:   ProtocolVersion,
			OK:        false,
			Status:    StatusInvalid,
			Terminal:  true,
			ErrorCode: ErrCodeInvalidRequest,
			Error:     "response exceeds maximum size",
		})
	}
	return append(b, '\n')
}

func peerString(p PeerIdentity) string {
	if p.PID == 0 && p.ImagePath == "" {
		return "unknown"
	}
	return fmt.Sprintf("pid=%d image=%s", p.PID, p.ImagePath)
}

// handleDataPipeConn is the pipe server handler for the data plane.
func (s *Service) handleDataPipeConn(ctx context.Context, peer PeerIdentity, raw []byte) []byte {
	return encodeProtocolResponse(s.handleDataRequest(ctx, peer, raw))
}

func (s *Service) handleDataRequest(ctx context.Context, peer PeerIdentity, raw []byte) *ProtocolResponse {
	req, code, msg := parseDataRequest(raw)
	if code != "" {
		status := StatusInvalid
		if code == ErrCodeUnknownAction || code == ErrCodeUnsupportedVersion {
			status = StatusInvalid
		}
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, Status: status, Terminal: true, ErrorCode: code, Error: msg}
	}
	if s.Fault() != "" {
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, Status: StatusRejected, Terminal: true, ErrorCode: ErrCodeServerFault, Error: s.Fault()}
	}
	if !s.verifyDataToken(req.apiKey) {
		s.recordAuthFailure("PIPE "+req.action, peerString(peer))
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, Status: StatusUnauthorized, Terminal: true, ErrorCode: ErrCodeUnauthorized, Error: "unauthorized: valid api_key is required"}
	}
	cfg := s.currentConfig()
	if cfg == nil {
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, Status: StatusRejected, Terminal: true, ErrorCode: ErrCodeServerFault, Error: "service is faulted"}
	}
	if !cfg.Armed {
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, Status: StatusRejected, Terminal: true, ErrorCode: ErrCodePaused, Error: "gateway is paused (armed=false); ask the host to arm it"}
	}
	principal := PrincipalForToken(req.apiKey)
	switch req.action {
	case "health":
		return s.handleHealth(cfg)
	case "list":
		return &ProtocolResponse{
			Version:  ProtocolVersion,
			OK:       true,
			Status:   StatusOK,
			Terminal: true,
			Tools:    s.listedTools(cfg),
			Servers:  s.listedServers(cfg),
		}
	case "help":
		info, errResp := s.buildHelp(cfg, req.tool, req.path)
		if errResp != nil {
			return errResp
		}
		return &ProtocolResponse{Version: ProtocolVersion, OK: true, Status: StatusOK, Terminal: true, Help: info}
	case "run":
		return s.handleRunSubmit(cfg, req, principal)
	case "call":
		return s.handleCallSubmit(cfg, req, principal)
	case "job.list":
		jobs := s.jobs.ListFiltered(JobListFilter{
			Limit:  req.limit,
			Cwd:    req.filterCwd,
			Tool:   req.filterTool,
			Status: req.filterStatus,
			Since:  req.since,
		}, principal, false)
		return &ProtocolResponse{Version: ProtocolVersion, OK: true, Status: StatusOK, Terminal: true, Jobs: jobs}
	case "job.status":
		var v JobView
		var err error
		if req.hasTail {
			v, err = s.jobs.GetTail(req.jobID, req.tail, principal, false)
		} else {
			v, err = s.jobs.GetAt(req.jobID, req.offset, 0, principal, false)
		}
		if err != nil {
			return jobLookupErrorResponse(req.jobID, err)
		}
		return jobResponse("job.status", v)
	case "job.wait":
		var v JobView
		var err error
		if req.hasTail {
			v, err = s.jobs.WaitTail(ctx, req.jobID, req.tail, req.waitSecs, principal, false)
		} else {
			v, err = s.jobs.Wait(ctx, req.jobID, req.offset, req.waitSecs, principal, false)
		}
		if err != nil {
			return jobLookupErrorResponse(req.jobID, err)
		}
		return jobResponse("job.wait", v)
	case "job.cancel":
		if _, err := s.jobs.Cancel(req.jobID, principal, false); err != nil {
			return jobLookupErrorResponse(req.jobID, err)
		}
		v, err := s.jobs.GetAt(req.jobID, 0, 0, principal, false)
		if err != nil {
			return jobLookupErrorResponse(req.jobID, err)
		}
		resp := jobResponse("job.cancel", v)
		resp.OK = true
		resp.Next = nil
		return resp
	}
	return &ProtocolResponse{Version: ProtocolVersion, OK: false, Status: StatusInvalid, Terminal: true, ErrorCode: ErrCodeUnknownAction, Error: "unknown action"}
}

func jobLookupErrorResponse(jobID string, err error) *ProtocolResponse {
	switch {
	case errors.Is(err, ErrJobNotFound):
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, JobID: jobID, Status: StatusExpired, Terminal: true, ErrorCode: ErrCodeJobNotFound, Error: "job not found or expired (results are retained only while the host service is alive)"}
	case errors.Is(err, ErrUnauthorized):
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, JobID: jobID, Status: StatusUnauthorized, Terminal: true, ErrorCode: ErrCodeUnauthorized, Error: "unauthorized: job belongs to another caller principal"}
	default:
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, JobID: jobID, Status: StatusInvalid, Terminal: true, ErrorCode: ErrCodeInvalidState, Error: err.Error()}
	}
}

func (s *Service) handleHealth(cfg *Config) *ProtocolResponse {
	pr, q, r := 0, 0, 0
	if s.jobs != nil {
		pr, q, r, _ = s.jobs.Counts()
	}
	return &ProtocolResponse{
		Version:  ProtocolVersion,
		OK:       true,
		Status:   StatusOK,
		Terminal: true,
		Health: &HealthInfo{
			Status:        "ok",
			Armed:         cfg.Armed,
			PipeName:      cfg.PipeName,
			PendingReview: pr,
			Queued:        q,
			Running:       r,
			Tools:         len(cfg.Tools),
			MCPServers:    len(cfg.MCPServers),
			Version:       ProtocolVersion,
		},
	}
}

func (s *Service) handleRunSubmit(cfg *Config, req *parsedDataRequest, principal string) *ProtocolResponse {
	verdict, tool := s.evaluateCLIByID(cfg, req.tool, req.argv, req.cwd)
	spec := JobSpec{
		ID:           req.jobID,
		Session:      req.session,
		Kind:         "cli",
		Tool:         req.tool,
		Argv:         append([]string{}, req.argv...),
		CwdRequested: req.cwd,
		Cwd:          verdict.ResolvedCwd,
		Principal:    principal,
		MatchedPath:  append([]string{}, verdict.MatchedPath...),
		Reason:       verdict.Reason,
	}
	if tool != nil {
		spec.Executable = tool.Executable
		spec.TimeoutSecs = tool.TimeoutSecs
	}
	spec.Digest = ComputeJobDigest(spec)
	view, subErr := s.jobs.Submit(spec, verdict)
	if subErr != "" {
		return submitErrorResponse(req.jobID, subErr)
	}
	if view.Job.Status == StatusRejected {
		s.auditAdd("policy", "reject", req.tool, view.Job.ErrorCode+": "+view.Job.Error, req.jobID, req.tool)
	}
	return jobResponse("run", *view)
}

func (s *Service) handleCallSubmit(cfg *Config, req *parsedDataRequest, principal string) *ProtocolResponse {
	verdict := s.evaluateMCP(cfg, req.server, req.tool, req.arguments, req.cwd)
	spec := JobSpec{
		ID:           req.jobID,
		Session:      req.session,
		Kind:         "mcp",
		Tool:         req.server + "." + req.tool,
		Server:       req.server,
		MCPTool:      req.tool,
		Arguments:    append(json.RawMessage(nil), req.arguments...),
		CwdRequested: req.cwd,
		Cwd:          verdict.ResolvedCwd,
		Principal:    principal,
		MatchedPath:  append([]string{}, verdict.MatchedPath...),
		Reason:       verdict.Reason,
	}
	spec.Digest = ComputeJobDigest(spec)
	view, subErr := s.jobs.Submit(spec, verdict)
	if subErr != "" {
		return submitErrorResponse(req.jobID, subErr)
	}
	if view.Job.Status == StatusRejected {
		s.auditAdd("policy", "reject", spec.Tool, view.Job.ErrorCode+": "+view.Job.Error, req.jobID, spec.Tool)
	}
	return jobResponse("call", *view)
}

func submitErrorResponse(jobID, code string) *ProtocolResponse {
	switch code {
	case ErrCodeJobConflict:
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, JobID: jobID, Status: StatusConflict, Terminal: true, ErrorCode: ErrCodeJobConflict, Error: "job_id was already used with a different request"}
	case ErrCodeCapacityExceeded:
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, JobID: jobID, Status: StatusConflict, Terminal: true, ErrorCode: ErrCodeCapacityExceeded, Error: "waiting job capacity exceeded; retry later"}
	default:
		return &ProtocolResponse{Version: ProtocolVersion, OK: false, JobID: jobID, Status: StatusInvalid, Terminal: true, ErrorCode: code, Error: "submit failed: " + code}
	}
}

func jobResponse(action string, v JobView) *ProtocolResponse {
	sout, serr, enc := encodeOutput(v.Page.Stdout, v.Page.Stderr)
	resp := &ProtocolResponse{
		Version:       ProtocolVersion,
		OK:            okForResponse(v.Job.Status),
		JobID:         v.Job.ID,
		Status:        v.Job.Status,
		Terminal:      v.Job.Terminal,
		ExitCode:      copyIntPtr(v.Job.ExitCode),
		Stdout:        sout,
		Stderr:        serr,
		Offset:        v.Page.Offset,
		NextOffset:    v.Page.NextOffset,
		AvailableFrom: v.Page.AvailableFrom,
		Truncated:     v.Page.Truncated,
		HasMore:       v.Page.HasMore,
		Encoding:      enc,
		ErrorCode:     v.Job.ErrorCode,
		Error:         v.Job.Error,
	}
	if len(v.Job.Structured) > 0 {
		resp.Structured = append(json.RawMessage(nil), v.Job.Structured...)
	}
	if !v.Job.Terminal {
		resp.Next = []string{
			fmt.Sprintf("gb job wait %s", v.Job.ID),
			fmt.Sprintf("gb job status %s --offset %d", v.Job.ID, v.Page.NextOffset),
			fmt.Sprintf("gb job cancel %s", v.Job.ID),
		}
	}
	return resp
}

// ---------------------------------------------------------------------------
// Discovery payloads for gb list / gb help
// ---------------------------------------------------------------------------

func (s *Service) listedTools(cfg *Config) []ListedTool {
	out := []ListedTool{}
	for i := range cfg.Tools {
		tool := cfg.Tools[i]
		if !tool.Enabled {
			continue
		}
		cache := s.helpCache.Snapshot(tool.ID)
		if cache != nil && cache.Identity != tool.ProgramIdentity {
			cache = nil
		}
		u := buildToolUniverse(&tool, cache)
		paths := []ListedPath{}
		if tool.SingleCommand {
			if pol, found := findRule(tool.Rules, nil); found && (pol == PolicyAllow || pol == PolicyReview) {
				paths = append(paths, ListedPath{Path: []string{}, Policy: pol})
			}
		} else {
			keys := make([]string, 0, len(u.leaves))
			for k := range u.leaves {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				p := PathFromKey(k)
				if hard, _ := IsHardDeniedCommand(tool.Preset, p); hard {
					continue
				}
				pol, found := findRule(tool.Rules, p)
				if !found || (pol != PolicyAllow && pol != PolicyReview) {
					continue
				}
				paths = append(paths, ListedPath{Path: p, Policy: pol})
			}
		}
		if len(paths) == 0 {
			continue
		}
		out = append(out, ListedTool{ID: tool.ID, Kind: "cli", Preset: tool.Preset, SingleCommand: tool.SingleCommand, Paths: paths})
	}
	return out
}

func (s *Service) listedServers(cfg *Config) []ListedServer {
	out := []ListedServer{}
	for i := range cfg.MCPServers {
		srv := cfg.MCPServers[i]
		if !srv.Enabled {
			continue
		}
		tools, connected, lastErr := s.mcp.Snapshot(srv.ID)
		pol := map[string]string{}
		for _, r := range srv.Tools {
			pol[r.Name] = r.Policy
		}
		listed := []ListedMCPTool{}
		for _, t := range tools {
			p := pol[t.Name]
			if p != PolicyAllow && p != PolicyReview {
				continue
			}
			listed = append(listed, ListedMCPTool{Name: t.Name, Description: t.Description, Policy: p})
		}
		if len(listed) == 0 {
			continue
		}
		out = append(out, ListedServer{ID: srv.ID, Connected: connected, Error: lastErr, Tools: listed})
	}
	return out
}

// helpErrorResponse builds a help failure response.
func helpErrorResponse(code, msg string) *ProtocolResponse {
	return &ProtocolResponse{Version: ProtocolVersion, OK: false, Status: StatusInvalid, Terminal: true, ErrorCode: code, Error: msg}
}

// buildHelp produces governed help for gb help. It never exposes denied paths
// as invocation entries.
func (s *Service) buildHelp(cfg *Config, toolArg string, path []string) (*HelpInfo, *ProtocolResponse) {
	if strings.TrimSpace(toolArg) == "" {
		tools := s.listedTools(cfg)
		for _, srv := range s.listedServers(cfg) {
			for _, t := range srv.Tools {
				tools = append(tools, ListedTool{ID: srv.ID + "." + t.Name, Kind: "mcp", Paths: []ListedPath{{Path: []string{}, Policy: t.Policy}}})
			}
		}
		return &HelpInfo{
			Kind:  "overview",
			Usage: "gb run <tool> -- <subcommand> [args...]\ngb call <server>.<tool> --json '<object>'\ngb list\ngb help <tool> [subcommand...]\ngb job list|status|wait|cancel",
			Tools: tools,
		}, nil
	}
	// MCP: server or server.tool
	if idx := strings.IndexByte(toolArg, '.'); idx > 0 {
		serverID := toolArg[:idx]
		toolName := toolArg[idx+1:]
		srv := findMCPServerConfig(cfg, serverID)
		if srv == nil {
			return nil, helpErrorResponse(ErrCodeMCPServerNotFound, "MCP server not found: "+serverID)
		}
		tools, connected, lastErr := s.mcp.Snapshot(serverID)
		pol := map[string]string{}
		for _, r := range srv.Tools {
			pol[r.Name] = r.Policy
		}
		if toolName == "" {
			info := &HelpInfo{Kind: "mcp", Tool: serverID, Server: serverID, Policy: "deny", Reason: "MCP server overview"}
			if !srv.Enabled {
				info.Reason = "MCP server is disabled"
			} else if !connected {
				info.Reason = "MCP server is not connected"
				if lastErr != "" {
					info.Reason += ": " + lastErr
				}
			} else {
				info.Policy = ""
				info.Reason = ""
			}
			for _, t := range tools {
				p := pol[t.Name]
				if !ValidPolicy(p) {
					p = PolicyDeny
				}
				ruleInfo := &HelpInfo{Kind: "mcp", Server: serverID, MCPTool: t.Name, Tool: serverID + "." + t.Name, Description: t.Description, Policy: p, Schema: append(json.RawMessage(nil), t.SchemaRaw...)}
				if p == PolicyAllow || p == PolicyReview {
					ruleInfo.Usage = fmt.Sprintf("gb call %s.%s --json '<object>'", serverID, t.Name)
					ruleInfo.Reason = "policy is " + p
				} else {
					ruleInfo.Reason = "not authorized (default deny)"
				}
				info.Tools = append(info.Tools, ListedTool{ID: ruleInfo.Tool, Kind: "mcp", Paths: []ListedPath{{Path: []string{}, Policy: p}}})
			}
			return info, nil
		}
		var found *MCPToolInfo
		for i := range tools {
			if tools[i].Name == toolName {
				found = &tools[i]
				break
			}
		}
		if found == nil {
			if !connected {
				return nil, helpErrorResponse(ErrCodeMCPServerNotConnected, "MCP server is not connected; cannot inspect tool: "+serverID)
			}
			return nil, helpErrorResponse(ErrCodeMCPToolNotFound, "MCP tool not found: "+toolArg)
		}
		p := pol[toolName]
		info := &HelpInfo{Kind: "mcp", Server: serverID, MCPTool: toolName, Tool: toolArg, Description: found.Description, Schema: append(json.RawMessage(nil), found.SchemaRaw...), Policy: p}
		if !ValidPolicy(p) {
			info.Policy = PolicyDeny
		}
		if info.Policy == PolicyAllow || info.Policy == PolicyReview {
			info.Usage = fmt.Sprintf("gb call %s --json '<object>'", toolArg)
			info.Reason = "policy is " + info.Policy
		} else {
			info.Reason = "not authorized (default deny)"
			info.Policy = PolicyDeny
		}
		return info, nil
	}
	// CLI tool
	var tool *ToolConfig
	for i := range cfg.Tools {
		if cfg.Tools[i].ID == toolArg {
			c := cfg.Tools[i]
			tool = &c
			break
		}
	}
	if tool == nil {
		return nil, helpErrorResponse(ErrCodeToolNotFound, "tool not found: "+toolArg)
	}
	cache := s.helpCache.Snapshot(tool.ID)
	if cache != nil && cache.Identity != tool.ProgramIdentity {
		cache = nil
	}
	all := buildCommandInfos(tool, cache)
	if !tool.Enabled {
		return &HelpInfo{
			Kind:     "cli",
			Tool:     tool.ID,
			Policy:   PolicyDeny,
			Reason:   "tool is disabled",
			Commands: filterDepth(all, 1),
		}, nil
	}
	if len(path) == 0 {
		return &HelpInfo{
			Kind:     "cli",
			Tool:     tool.ID,
			Usage:    fmt.Sprintf("gb run %s -- <subcommand> [args...]", tool.ID),
			Commands: filterDepth(all, 1),
		}, nil
	}
	u := buildToolUniverse(tool, cache)
	key := joinPathKey(path)
	if u.groups[key] {
		children, err := s.ExpandToolGroup(tool.ID, path)
		if err != nil {
			return nil, helpErrorResponse("help_failed", err.Error())
		}
		return &HelpInfo{
			Kind:     "cli",
			Tool:     tool.ID,
			Path:     append([]string{}, path...),
			Usage:    fmt.Sprintf("gb run %s -- %s <subcommand> [args...]", tool.ID, strings.Join(path, " ")),
			Commands: children,
		}, nil
	}
	if !u.leaves[key] {
		return nil, helpErrorResponse(ErrCodeUnknownCommand, "unknown subcommand path: "+strings.Join(path, " "))
	}
	info := &HelpInfo{
		Kind:        "cli",
		Tool:        tool.ID,
		Path:        append([]string{}, path...),
		Description: lookupHelpDescription(cache, path),
		Policy:      PolicyDeny,
	}
	if hard, reason := IsHardDeniedCommand(tool.Preset, path); hard {
		info.HardDenied = true
		info.Reason = reason
		return info, nil
	}
	pol, found := findRule(tool.Rules, path)
	if !found {
		info.Reason = "not authorized (default deny)"
		return info, nil
	}
	info.Policy = pol
	if pol == PolicyAllow || pol == PolicyReview {
		info.Usage = fmt.Sprintf("gb run %s -- %s [args...]", tool.ID, strings.Join(path, " "))
		info.Reason = "policy is " + pol
	} else {
		info.Reason = "policy is deny"
	}
	return info, nil
}

func filterDepth(nodes []CommandInfo, depth int) []CommandInfo {
	out := make([]CommandInfo, 0, len(nodes))
	for _, n := range nodes {
		if len(n.Path) == depth {
			out = append(out, n)
		}
	}
	return out
}
