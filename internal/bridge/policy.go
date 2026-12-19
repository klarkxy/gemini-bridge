package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Verdict is the outcome of the unified policy engine.
type Verdict struct {
	Decision    string // allow | review | deny
	ErrorCode   string
	Reason      string
	MatchedPath []string
	Policy      string
	ResolvedCwd string
	HardDenied  bool
}

func denyVerdict(code, reason string) Verdict {
	return Verdict{Decision: PolicyDeny, ErrorCode: code, Reason: reason}
}

type toolUniverse struct {
	leaves map[string]bool
	groups map[string]bool
}

func (u *toolUniverse) addPath(path []string) {
	if len(path) == 0 {
		return
	}
	key := joinPathKey(path)
	u.leaves[key] = true
	for i := 1; i < len(path); i++ {
		u.groups[joinPathKey(path[:i])] = true
	}
}

// buildToolUniverse merges preset candidates, configured rules, manual
// commands and (identity-verified) help cache entries into a command tree.
func buildToolUniverse(tool *ToolConfig, cache *ToolHelpCache) *toolUniverse {
	u := &toolUniverse{leaves: map[string]bool{}, groups: map[string]bool{}}
	if tool == nil || tool.SingleCommand {
		return u
	}
	explicit := map[string]bool{}
	addExplicit := func(path []string) {
		if len(path) == 0 {
			return
		}
		u.addPath(path)
		explicit[joinPathKey(path)] = true
	}
	if p, ok := GetPreset(tool.Preset); ok {
		for _, c := range p.Commands {
			addExplicit(c)
		}
		for _, h := range p.HardDenyPaths {
			addExplicit(h)
		}
	}
	for _, r := range tool.Rules {
		addExplicit(r.Path)
	}
	for _, m := range tool.ManualCommands {
		addExplicit(m)
	}
	if cache != nil && cache.Identity != "" && cache.Identity == tool.ProgramIdentity {
		for _, e := range cache.Level1 {
			u.addPath([]string{e.Name})
		}
		for key, entries := range cache.Groups {
			base := PathFromKey(key)
			for _, e := range entries {
				p := append(append([]string{}, base...), e.Name)
				u.addPath(p)
			}
		}
		// Cached level-1 entries that turned out to be groups are not leaves.
		for _, e := range cache.Level1 {
			k := joinPathKey([]string{e.Name})
			if u.groups[k] && !explicit[k] {
				delete(u.leaves, k)
			}
		}
	}
	return u
}

// matchCommand implements the strict subcommand matcher with the pre-command
// flag hard block: any token starting with "-" before a full leaf match is
// rejected with pre_command_flag.
func matchCommand(u *toolUniverse, argv []string) (matched, args []string, errCode, reason string) {
	if len(argv) == 0 {
		return nil, nil, ErrCodeUnknownCommand, "missing subcommand; put the subcommand first (see gb help <tool>)"
	}
	path := []string{}
	bestKey := ""
	bestStart := -1
	firstFlagIdx := -1
	for i, tok := range argv {
		if strings.HasPrefix(tok, "-") {
			firstFlagIdx = i
			break
		}
		cand := append(append([]string{}, path...), tok)
		key := joinPathKey(cand)
		isLeaf := u.leaves[key]
		isGroup := u.groups[key]
		if isLeaf {
			bestKey = key
			bestStart = i + 1
		}
		if isGroup {
			path = cand
			continue
		}
		break
	}
	if bestKey == "" {
		if firstFlagIdx >= 0 {
			return nil, nil, ErrCodePreCommandFlag, "put the subcommand first, then pass flags after it (e.g. gb run <tool> -- <subcommand> [args...])"
		}
		return nil, nil, ErrCodeUnknownCommand, "unknown or incomplete subcommand; run gb help <tool> (put the subcommand first)"
	}
	return PathFromKey(bestKey), argv[bestStart:], "", ""
}

func findRule(rules []RuleConfig, matched []string) (string, bool) {
	key := joinPathKey(matched)
	for _, r := range rules {
		if joinPathKey(r.Path) == key {
			return r.Policy, true
		}
	}
	return "", false
}

// evaluateCLIByID is the full CLI admission evaluation.
func (s *Service) evaluateCLIByID(cfg *Config, toolID string, argv []string, rawCwd string) (Verdict, *ToolConfig) {
	var tool *ToolConfig
	for i := range cfg.Tools {
		if cfg.Tools[i].ID == toolID {
			tool = &cfg.Tools[i]
			break
		}
	}
	if tool == nil {
		return denyVerdict(ErrCodeToolNotFound, "tool is not configured: "+toolID), nil
	}
	return s.evaluateCLI(cfg, tool, argv, rawCwd), tool
}

// evaluateCLI evaluates a single CLI invocation against config and cache.
func (s *Service) evaluateCLI(cfg *Config, tool *ToolConfig, argv []string, rawCwd string) Verdict {
	if tool == nil {
		return denyVerdict(ErrCodeToolNotFound, "tool is not configured")
	}
	if !tool.Enabled {
		return denyVerdict(ErrCodeToolDisabled, "tool is disabled: "+tool.ID)
	}
	if !strings.HasPrefix(strings.ToLower(tool.Executable), `\\`) && IsShellWrapperExt(tool.Executable) {
		return denyVerdict(ErrCodeToolChanged, "shell wrapper executables are not supported")
	}
	identity, err := FileIdentity(tool.Executable)
	if err != nil {
		return denyVerdict(ErrCodeToolMissing, "tool executable is missing or unreadable: "+tool.Executable)
	}
	if tool.ProgramIdentity == "" || identity != tool.ProgramIdentity {
		return denyVerdict(ErrCodeToolChanged, "tool executable identity changed; run gbctl tool scan to reconfirm")
	}
	resolved, code, msg := ResolveWorkspaceCwd(cfg.Workspace, rawCwd)
	if code != "" {
		return denyVerdict(code, msg)
	}

	var matched, args []string
	if tool.SingleCommand {
		matched = nil
		args = argv
	} else {
		u := buildToolUniverse(tool, s.helpSnapshot(tool.ID))
		var mc, mr string
		matched, args, mc, mr = matchCommand(u, argv)
		if mc != "" {
			return denyVerdict(mc, mr)
		}
	}

	preset, hasPreset := GetPreset(tool.Preset)
	if hasPreset {
		if reason, hit := preset.HardDenyPathReason(matched); hit {
			v := denyVerdict(ErrCodeHardDenied, reason)
			v.HardDenied = true
			v.MatchedPath = matched
			return v
		}
	}

	denyFlags := make([]string, 0, len(tool.DenyFlags)+8)
	var shortValue func(byte) bool
	if hasPreset {
		denyFlags = append(denyFlags, preset.HardDenyFlags...)
		shortValue = preset.shortValue
	}
	denyFlags = append(denyFlags, tool.DenyFlags...)
	if arg, _, hit := matchDenyFlags(args, denyFlags, shortValue); hit {
		v := denyVerdict(ErrCodeDenyFlag, fmt.Sprintf("flag %q is permanently blocked (deny flag list)", arg))
		v.HardDenied = true
		v.MatchedPath = matched
		return v
	}

	if hasPreset && preset.ValidateArgs != nil {
		if vc, vm := preset.ValidateArgs(args, resolved, cfg.Workspace.Roots); vc != "" {
			v := denyVerdict(vc, vm)
			v.HardDenied = vc == ErrCodeHardDenied
			v.MatchedPath = matched
			return v
		}
	}

	policy, found := findRule(tool.Rules, matched)
	if !found {
		v := denyVerdict(ErrCodeCommandNotAllowed, "subcommand is not authorized (default deny): "+displayPath(matched))
		v.MatchedPath = matched
		return v
	}
	if policy == PolicyDeny {
		v := denyVerdict(ErrCodePolicyDenied, "policy is deny: "+displayPath(matched))
		v.MatchedPath = matched
		return v
	}
	return Verdict{
		Decision:    policy,
		Reason:      "policy is " + policy,
		MatchedPath: matched,
		Policy:      policy,
		ResolvedCwd: resolved,
	}
}

func displayPath(path []string) string {
	if len(path) == 0 {
		return "(single command)"
	}
	return strings.Join(path, " ")
}

// findMCPServerConfig returns the server config by id.
func findMCPServerConfig(cfg *Config, id string) *MCPServerConfig {
	for i := range cfg.MCPServers {
		if cfg.MCPServers[i].ID == id {
			return &cfg.MCPServers[i]
		}
	}
	return nil
}

func findMCPToolRule(server *MCPServerConfig, tool string) (string, bool) {
	for _, r := range server.Tools {
		if r.Name == tool {
			return r.Policy, true
		}
	}
	return "", false
}

// evaluateMCP evaluates an MCP tool invocation.
func (s *Service) evaluateMCP(cfg *Config, serverID, toolName string, args json.RawMessage, rawCwd string) Verdict {
	server := findMCPServerConfig(cfg, serverID)
	if server == nil {
		return denyVerdict(ErrCodeMCPServerNotFound, "MCP server is not configured: "+serverID)
	}
	if !server.Enabled {
		return denyVerdict(ErrCodeMCPServerDisabled, "MCP server is disabled: "+serverID)
	}
	resolved, code, msg := ResolveWorkspaceCwd(cfg.Workspace, rawCwd)
	if code != "" {
		return denyVerdict(code, msg)
	}
	tools, connected, lastErr := s.mcp.Snapshot(serverID)
	if !connected {
		r := "MCP server is not connected: " + serverID
		if lastErr != "" {
			r += " (" + lastErr + ")"
		}
		return denyVerdict(ErrCodeMCPServerNotConnected, r)
	}
	var tool *MCPToolInfo
	for i := range tools {
		if tools[i].Name == toolName {
			tool = &tools[i]
			break
		}
	}
	if tool == nil {
		return denyVerdict(ErrCodeMCPToolNotFound, "MCP tool not found: "+serverID+"."+toolName)
	}
	if tool.SchemaChanged {
		return denyVerdict(ErrCodeMCPSchemaChanged, "MCP tool input schema changed; re-confirm its policy")
	}
	policy, found := findMCPToolRule(server, toolName)
	if !found {
		return denyVerdict(ErrCodeMCPToolDenied, "MCP tool is not authorized (default deny): "+serverID+"."+toolName)
	}
	if policy == PolicyDeny {
		return denyVerdict(ErrCodeMCPToolDenied, "policy is deny: "+serverID+"."+toolName)
	}
	if msg := validateMCPArguments(tool.InputSchema, args); msg != "" {
		return denyVerdict(ErrCodeInvalidArguments, msg)
	}
	return Verdict{
		Decision:    policy,
		Reason:      "policy is " + policy,
		MatchedPath: []string{serverID, toolName},
		Policy:      policy,
		ResolvedCwd: resolved,
	}
}

// validateMCPArguments performs lightweight JSON object + schema checks. It
// rejects non-object payloads, missing required properties and obvious
// top-level type mismatches.
func validateMCPArguments(schema map[string]any, args json.RawMessage) string {
	trimmed := bytes.TrimSpace(args)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	if trimmed[0] != '{' {
		return "arguments must be a JSON object"
	}
	var obj map[string]any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		return "arguments must be a valid JSON object: " + err.Error()
	}
	if schema == nil {
		return ""
	}
	if req, ok := schema["required"].([]any); ok {
		for _, r := range req {
			name, ok := r.(string)
			if !ok {
				continue
			}
			if _, present := obj[name]; !present {
				return fmt.Sprintf("missing required argument %q", name)
			}
		}
	}
	props, _ := schema["properties"].(map[string]any)
	for k, v := range obj {
		ps, ok := props[k].(map[string]any)
		if !ok {
			continue
		}
		if msg := checkJSONType(v, ps); msg != "" {
			return fmt.Sprintf("argument %q: %s", k, msg)
		}
	}
	return ""
}

func checkJSONType(v any, schema map[string]any) string {
	switch schema["type"] {
	case "string":
		if _, ok := v.(string); !ok {
			return "expected string"
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return "expected boolean"
		}
	case "number":
		switch v.(type) {
		case json.Number, float64, int, int64:
		default:
			return "expected number"
		}
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			if f, ok2 := v.(float64); ok2 && f == float64(int64(f)) {
				return ""
			}
			return "expected integer"
		}
		if _, err := n.Int64(); err != nil {
			return "expected integer"
		}
	case "array":
		if _, ok := v.([]any); !ok {
			return "expected array"
		}
	case "object":
		if _, ok := v.(map[string]any); !ok {
			return "expected object"
		}
	}
	return ""
}

// FileIdentity computes a stable program identity (sha256 + size).
func FileIdentity(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("not a regular file: %s", path)
	}
	sum, err := sha256File(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("sha256:%s:%d", sum, info.Size()), nil
}
