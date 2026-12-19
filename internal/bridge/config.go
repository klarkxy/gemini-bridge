package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	ConfigVersion           = 2
	DefaultPipeName         = `\\.\pipe\gemini-bridge`
	DefaultAdminPipeSuffix  = "-admin"
	DefaultTokenRef         = "bridge-token"
	DefaultAdminTokenRef    = "admin-token"
	MinTokenLength          = 16
	DefaultExecutionTimeout = 600
	DefaultReviewTimeout    = 1800
	DefaultMaxRunning       = 4
	DefaultMaxWaiting       = 128
	DefaultHistoryCount     = 200
	DefaultHistoryTTL       = 86400
	DefaultOutputPerJob     = 262144
	DefaultOutputTotal      = 33554432
)

// Policy values for CLI subcommands and MCP tools.
const (
	PolicyAllow  = "allow"
	PolicyReview = "review"
	PolicyDeny   = "deny"
)

// ValidPolicy reports whether p is one of allow/review/deny.
func ValidPolicy(p string) bool {
	return p == PolicyAllow || p == PolicyReview || p == PolicyDeny
}

type Config struct {
	Version     int               `json:"version"`
	Revision    int64             `json:"revision"`
	StartHidden bool              `json:"start_hidden"`
	Armed       bool              `json:"armed"`
	PipeName    string            `json:"pipe_name"`
	Auth        AuthConfig        `json:"auth"`
	Workspace   WorkspaceConfig   `json:"workspace"`
	Limits      Limits            `json:"limits"`
	Env         EnvConfig         `json:"env,omitempty"`
	Tools       []ToolConfig      `json:"tools"`
	MCPServers  []MCPServerConfig `json:"mcp_servers"`
}

// EnvConfig controls the extra host environment variables forwarded to CLI
// child processes. The minimal base environment and the built-in safe
// allowlist (proxy and toolchain cache variables) are always applied;
// GEMINI_BRIDGE_*, command-injection variables and the base system variables
// can never be forwarded or overridden. Help probing and MCP stdio do not use
// this configuration (they keep the minimal environment).
type EnvConfig struct {
	// Allow adds host environment variable names to the global CLI allowlist
	// (case-insensitive, additive to the built-in safe defaults).
	Allow []string `json:"allow,omitempty"`
	// ToolAllow adds per-tool or per-preset allowlist entries. Keys may be a
	// tool id or a preset id; entries are additive with the global allowlist.
	ToolAllow map[string][]string `json:"tool_allow,omitempty"`
	// Overrides sets literal environment values for CLI children (for example
	// to tune the non-interactive defaults or point a cache variable at a
	// custom directory). Credential-like names and protected variables are
	// rejected; forward host credentials with Allow/ToolAllow instead.
	Overrides map[string]string `json:"overrides,omitempty"`
}

type AuthConfig struct {
	Strict         bool   `json:"strict"`
	TokenRef       string `json:"token_ref"`
	AdminTokenRef  string `json:"admin_token_ref,omitempty"`
	ClientPath     string `json:"client_path"`
	ClientIdentity string `json:"client_identity,omitempty"`
}

type WorkspaceConfig struct {
	Roots   []string `json:"roots"`
	Default string   `json:"default"`
}

type Limits struct {
	ExecutionTimeoutSecs int `json:"execution_timeout_secs"`
	ReviewTimeoutSecs    int `json:"review_timeout_secs"`
	MaxRunning           int `json:"max_running"`
	MaxWaiting           int `json:"max_waiting"`
	HistoryCount         int `json:"history_count"`
	HistoryTTLSecs       int `json:"history_ttl_secs"`
	OutputBytesPerJob    int `json:"output_bytes_per_job"`
	OutputBytesTotal     int `json:"output_bytes_total"`
}

type ToolConfig struct {
	ID              string       `json:"id"`
	Enabled         bool         `json:"enabled"`
	Executable      string       `json:"executable"`
	Preset          string       `json:"preset,omitempty"`
	SingleCommand   bool         `json:"single_command"`
	TimeoutSecs     int          `json:"timeout_secs"`
	Rules           []RuleConfig `json:"rules"`
	DenyFlags       []string     `json:"deny_flags"`
	ManualCommands  [][]string   `json:"manual_commands,omitempty"`
	ProgramIdentity string       `json:"program_identity,omitempty"`
}

type RuleConfig struct {
	Path   []string `json:"path"`
	Policy string   `json:"policy"`
}

type MCPServerConfig struct {
	ID          string            `json:"id"`
	Enabled     bool              `json:"enabled"`
	Transport   string            `json:"transport"`
	Executable  string            `json:"executable,omitempty"`
	Args        []string          `json:"args,omitempty"`
	URL         string            `json:"url,omitempty"`
	EnvRefs     map[string]string `json:"env_refs,omitempty"`
	HeadersRefs map[string]string `json:"headers_refs,omitempty"`
	Tools       []MCPToolConfig   `json:"tools"`
}

type MCPToolConfig struct {
	Name   string `json:"name"`
	Policy string `json:"policy"`
}

// DefaultLimits returns the frozen Stage A defaults.
func DefaultLimits() Limits {
	return Limits{
		ExecutionTimeoutSecs: DefaultExecutionTimeout,
		ReviewTimeoutSecs:    DefaultReviewTimeout,
		MaxRunning:           DefaultMaxRunning,
		MaxWaiting:           DefaultMaxWaiting,
		HistoryCount:         DefaultHistoryCount,
		HistoryTTLSecs:       DefaultHistoryTTL,
		OutputBytesPerJob:    DefaultOutputPerJob,
		OutputBytesTotal:     DefaultOutputTotal,
	}
}

// DefaultConfig returns a fresh v2 configuration: Paused, no tools, no workspace.
func DefaultConfig() *Config {
	return &Config{
		Version:     ConfigVersion,
		Revision:    1,
		StartHidden: true,
		Armed:       false,
		PipeName:    DefaultPipeName,
		Auth: AuthConfig{
			Strict:        false,
			TokenRef:      DefaultTokenRef,
			AdminTokenRef: DefaultAdminTokenRef,
		},
		Workspace:  WorkspaceConfig{Roots: []string{}, Default: ""},
		Limits:     DefaultLimits(),
		Tools:      []ToolConfig{},
		MCPServers: []MCPServerConfig{},
	}
}

// ApplyConfigDefaults fills zero values with safe defaults.
func ApplyConfigDefaults(cfg *Config) {
	if cfg.PipeName == "" {
		cfg.PipeName = DefaultPipeName
	}
	if cfg.Auth.TokenRef == "" {
		cfg.Auth.TokenRef = DefaultTokenRef
	}
	if cfg.Auth.AdminTokenRef == "" {
		cfg.Auth.AdminTokenRef = DefaultAdminTokenRef
	}
	d := DefaultLimits()
	if cfg.Limits.ExecutionTimeoutSecs <= 0 {
		cfg.Limits.ExecutionTimeoutSecs = d.ExecutionTimeoutSecs
	}
	if cfg.Limits.ReviewTimeoutSecs <= 0 {
		cfg.Limits.ReviewTimeoutSecs = d.ReviewTimeoutSecs
	}
	if cfg.Limits.MaxRunning <= 0 {
		cfg.Limits.MaxRunning = d.MaxRunning
	}
	if cfg.Limits.MaxWaiting <= 0 {
		cfg.Limits.MaxWaiting = d.MaxWaiting
	}
	if cfg.Limits.HistoryCount <= 0 {
		cfg.Limits.HistoryCount = d.HistoryCount
	}
	if cfg.Limits.HistoryTTLSecs <= 0 {
		cfg.Limits.HistoryTTLSecs = d.HistoryTTLSecs
	}
	if cfg.Limits.OutputBytesPerJob <= 0 {
		cfg.Limits.OutputBytesPerJob = d.OutputBytesPerJob
	}
	if cfg.Limits.OutputBytesTotal <= 0 {
		cfg.Limits.OutputBytesTotal = d.OutputBytesTotal
	}
	if cfg.Tools == nil {
		cfg.Tools = []ToolConfig{}
	}
	if cfg.MCPServers == nil {
		cfg.MCPServers = []MCPServerConfig{}
	}
	if cfg.Workspace.Roots == nil {
		cfg.Workspace.Roots = []string{}
	}
	if cfg.Revision <= 0 {
		cfg.Revision = 1
	}
}

// CloneConfig deep-copies a configuration snapshot.
func CloneConfig(cfg *Config) *Config {
	if cfg == nil {
		return nil
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		// Config only holds marshalable primitives; this cannot happen.
		panic(fmt.Sprintf("clone config: %v", err))
	}
	var out Config
	if err := json.Unmarshal(data, &out); err != nil {
		panic(fmt.Sprintf("clone config unmarshal: %v", err))
	}
	ApplyConfigDefaults(&out)
	return &out
}

// ValidID checks a tool or MCP server id (lowercase letters, digits, _ and -).
func ValidID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// ValidSession checks a session identifier.
func ValidSession(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// ValidPipeName validates a local Windows named pipe path.
func ValidPipeName(name string) bool {
	if !strings.HasPrefix(name, `\\.\pipe\`) || len(name) < len(`\\.\pipe\`)+1 || len(name) > 200 {
		return false
	}
	rest := name[len(`\\.\pipe\`):]
	if strings.Contains(rest, "..") || strings.ContainsAny(rest, "\x00\r\n") {
		return false
	}
	return true
}

// ValidCommandToken validates a single command path element.
func ValidCommandToken(tok string) bool {
	if len(tok) == 0 || len(tok) > 64 {
		return false
	}
	if strings.HasPrefix(tok, "-") {
		return false
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c <= 0x20 || c == 0x7f || c == '/' || c == '\\' || c == ':' || c == '"' {
			return false
		}
	}
	return true
}

func validCommandPath(path []string, allowEmpty bool) bool {
	if len(path) == 0 {
		return allowEmpty
	}
	if len(path) > 8 {
		return false
	}
	for _, p := range path {
		if !ValidCommandToken(p) {
			return false
		}
	}
	return true
}

// IsShellWrapperExt reports whether path requires a shell to execute.
func IsShellWrapperExt(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat", ".ps1", ".vbs", ".vbe", ".js", ".jse", ".wsf", ".wsh":
		return true
	}
	return false
}

// ValidHTTPServerURL validates an MCP Streamable HTTP endpoint. HTTPS is
// required except for explicit loopback HTTP endpoints.
func ValidHTTPServerURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		host := strings.ToLower(u.Hostname())
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	}
	return false
}

// ValidSecretRef checks a secret store reference name.
func ValidSecretRef(ref string) bool {
	if len(ref) == 0 || len(ref) > 64 || strings.Contains(ref, "..") {
		return false
	}
	for i := 0; i < len(ref); i++ {
		c := ref[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// envBaseNames are the variables always provided from the host's minimal
// environment; configuration may not re-allow or override them.
var envBaseNames = map[string]bool{
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "PATH": true, "PATHEXT": true,
	"TEMP": true, "TMP": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
	"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true,
	"PROGRAMW6432": true, "PROGRAMDATA": true, "OS": true, "PROCESSOR_ARCHITECTURE": true,
	"NUMBER_OF_PROCESSORS": true, "COMSPEC": true,
}

// envForbiddenNames are command-injection or shell-hook variables that are
// never forwarded to CLI children, even when configured.
var envForbiddenNames = map[string]bool{
	// Dynamic loader / runtime hook injection.
	"LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true, "LD_DEBUG": true,
	"DYLD_INSERT_LIBRARIES": true, "DYLD_LIBRARY_PATH": true, "DYLD_FRAMEWORK_PATH": true,
	// Git / SSH command hooks and config injection.
	"GIT_SSH": true, "GIT_SSH_COMMAND": true, "GIT_ASKPASS": true, "SSH_ASKPASS": true,
	"GIT_EXEC_PATH": true, "GIT_PROXY_COMMAND": true, "GIT_CONFIG": true,
	"GIT_CONFIG_GLOBAL": true, "GIT_CONFIG_SYSTEM": true, "GIT_CONFIG_COUNT": true,
	"GIT_TEMPLATE_DIR": true, "GIT_EXTERNAL_DIFF": true, "GIT_PAGER": true, "PAGER": true,
	// Shell startup / prompt hooks.
	"BASH_ENV": true, "ENV": true, "SHELLOPTS": true, "BASHOPTS": true, "PS4": true,
	"PROMPT_COMMAND": true, "IFS": true, "CDPATH": true, "GLOBIGNORE": true,
	// Language runtime startup hooks.
	"NODE_OPTIONS": true, "NODE_PATH": true, "PYTHONSTARTUP": true, "PYTHONPATH": true,
	"PYTHONHOME": true, "PERL5OPT": true, "PERL5LIB": true, "RUBYOPT": true, "RUBYLIB": true,
	"JAVA_TOOL_OPTIONS": true, "_JAVA_OPTIONS": true, "JDK_JAVA_OPTIONS": true,
	"RUSTC_WRAPPER": true, "RUSTC_WORKSPACE_WRAPPER": true, "CARGO_BUILD_RUSTC_WRAPPER": true,
	"CC": true, "CXX": true,
}

// envCredentialName reports whether a variable name looks like a credential.
// Such names are never forwarded by default and are rejected in literal
// Overrides (use Allow/ToolAllow to forward an explicitly confirmed host
// credential variable instead of storing a secret in config.json).
func envCredentialName(upper string) bool {
	for _, marker := range []string{"TOKEN", "SECRET", "PASSWORD", "PASSWD", "API_KEY", "APIKEY", "ACCESS_KEY", "PRIVATE_KEY", "CREDENTIAL", "SESSION_KEY"} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

func validEnvName(name string) bool {
	if len(name) == 0 || len(name) > 128 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c == '_':
		case i > 0 && c >= '0' && c <= '9':
		default:
			return false
		}
	}
	return true
}

func validateEnvConfig(env EnvConfig) error {
	checkName := func(where, raw string) error {
		if raw != strings.TrimSpace(raw) || !validEnvName(raw) {
			return fmt.Errorf("%s: invalid environment variable name %q", where, raw)
		}
		upper := strings.ToUpper(raw)
		if envBaseNames[upper] {
			return fmt.Errorf("%s: %q is a protected base environment variable", where, raw)
		}
		if strings.HasPrefix(upper, "GEMINI_BRIDGE_") || envForbiddenNames[upper] {
			return fmt.Errorf("%s: %q is a forbidden environment variable", where, raw)
		}
		return nil
	}
	checkList := func(where string, names []string) error {
		if len(names) > 128 {
			return fmt.Errorf("%s: too many environment variables (max 128)", where)
		}
		seen := map[string]bool{}
		for _, raw := range names {
			if err := checkName(where, raw); err != nil {
				return err
			}
			upper := strings.ToUpper(raw)
			if seen[upper] {
				return fmt.Errorf("%s: duplicate environment variable %q", where, raw)
			}
			seen[upper] = true
		}
		return nil
	}
	if err := checkList("env.allow", env.Allow); err != nil {
		return err
	}
	if len(env.ToolAllow) > 64 {
		return fmt.Errorf("env.tool_allow: too many entries (max 64)")
	}
	for key, names := range env.ToolAllow {
		if !ValidID(key) {
			return fmt.Errorf("env.tool_allow: invalid tool/preset key %q", key)
		}
		if err := checkList("env.tool_allow["+key+"]", names); err != nil {
			return err
		}
	}
	if len(env.Overrides) > 64 {
		return fmt.Errorf("env.overrides: too many entries (max 64)")
	}
	for name, val := range env.Overrides {
		if err := checkName("env.overrides", name); err != nil {
			return err
		}
		upper := strings.ToUpper(name)
		if envCredentialName(upper) {
			return fmt.Errorf("env.overrides: %q looks like a credential; use env.allow/env.tool_allow to forward a host variable instead", name)
		}
		if len(val) > 4096 || strings.ContainsRune(val, 0) {
			return fmt.Errorf("env.overrides[%s]: value is too long or contains invalid characters", name)
		}
	}
	return nil
}

// ValidateConfig performs structural and safety validation.
func ValidateConfig(cfg *Config) error {
	if cfg == nil {
		return errors.New("config is nil")
	}
	if cfg.Version != ConfigVersion {
		return fmt.Errorf("unsupported config version %d (expected %d)", cfg.Version, ConfigVersion)
	}
	if !ValidPipeName(cfg.PipeName) {
		return fmt.Errorf("invalid pipe_name %q", cfg.PipeName)
	}
	if cfg.Auth.TokenRef == "" || !ValidSecretRef(cfg.Auth.TokenRef) {
		return fmt.Errorf("invalid auth.token_ref %q", cfg.Auth.TokenRef)
	}
	if cfg.Auth.AdminTokenRef != "" && !ValidSecretRef(cfg.Auth.AdminTokenRef) {
		return fmt.Errorf("invalid auth.admin_token_ref %q", cfg.Auth.AdminTokenRef)
	}
	if cfg.Auth.ClientPath != "" {
		if !filepath.IsAbs(cfg.Auth.ClientPath) {
			return fmt.Errorf("auth.client_path must be absolute: %q", cfg.Auth.ClientPath)
		}
		if IsShellWrapperExt(cfg.Auth.ClientPath) {
			return fmt.Errorf("auth.client_path must not be a shell wrapper: %q", cfg.Auth.ClientPath)
		}
	}

	l := cfg.Limits
	if l.ExecutionTimeoutSecs < 1 || l.ExecutionTimeoutSecs > 86400 {
		return fmt.Errorf("limits.execution_timeout_secs out of range: %d", l.ExecutionTimeoutSecs)
	}
	if l.ReviewTimeoutSecs < 1 || l.ReviewTimeoutSecs > 86400 {
		return fmt.Errorf("limits.review_timeout_secs out of range: %d", l.ReviewTimeoutSecs)
	}
	if l.MaxRunning < 1 || l.MaxRunning > 64 {
		return fmt.Errorf("limits.max_running out of range: %d", l.MaxRunning)
	}
	if l.MaxWaiting < 1 || l.MaxWaiting > 4096 {
		return fmt.Errorf("limits.max_waiting out of range: %d", l.MaxWaiting)
	}
	if l.HistoryCount < 1 || l.HistoryCount > 10000 {
		return fmt.Errorf("limits.history_count out of range: %d", l.HistoryCount)
	}
	if l.HistoryTTLSecs < 1 || l.HistoryTTLSecs > 31536000 {
		return fmt.Errorf("limits.history_ttl_secs out of range: %d", l.HistoryTTLSecs)
	}
	if l.OutputBytesPerJob < 1 || l.OutputBytesPerJob > 16*1024*1024 {
		return fmt.Errorf("limits.output_bytes_per_job out of range: %d", l.OutputBytesPerJob)
	}
	if l.OutputBytesTotal < 1 || l.OutputBytesTotal > 1024*1024*1024 {
		return fmt.Errorf("limits.output_bytes_total out of range: %d", l.OutputBytesTotal)
	}
	if err := ValidateWorkspace(cfg.Workspace); err != nil {
		return err
	}

	seenTools := map[string]bool{}
	for i := range cfg.Tools {
		t := &cfg.Tools[i]
		if !ValidID(t.ID) {
			return fmt.Errorf("invalid tool id %q", t.ID)
		}
		if seenTools[t.ID] {
			return fmt.Errorf("duplicate tool id %q", t.ID)
		}
		seenTools[t.ID] = true
		if !filepath.IsAbs(t.Executable) {
			return fmt.Errorf("tool %s: executable must be absolute: %q", t.ID, t.Executable)
		}
		if IsShellWrapperExt(t.Executable) {
			return fmt.Errorf("tool %s: shell wrapper executables are not supported: %q", t.ID, t.Executable)
		}
		if t.Preset != "" {
			if _, ok := GetPreset(t.Preset); !ok {
				return fmt.Errorf("tool %s: unknown preset %q", t.ID, t.Preset)
			}
		}
		if t.TimeoutSecs < 0 || t.TimeoutSecs > 86400 {
			return fmt.Errorf("tool %s: timeout_secs out of range: %d", t.ID, t.TimeoutSecs)
		}
		seenRules := map[string]bool{}
		for _, r := range t.Rules {
			if !ValidPolicy(r.Policy) {
				return fmt.Errorf("tool %s: invalid rule policy %q", t.ID, r.Policy)
			}
			if !validCommandPath(r.Path, t.SingleCommand) {
				return fmt.Errorf("tool %s: invalid rule path %v", t.ID, r.Path)
			}
			if !t.SingleCommand && len(r.Path) == 0 {
				return fmt.Errorf("tool %s: empty rule path requires single_command", t.ID)
			}
			key := joinPathKey(r.Path)
			if seenRules[key] {
				return fmt.Errorf("tool %s: duplicate rule path %v", t.ID, r.Path)
			}
			seenRules[key] = true
		}
		for _, f := range t.DenyFlags {
			if len(f) < 2 || !strings.HasPrefix(f, "-") || strings.ContainsAny(f, " \t\r\n") {
				return fmt.Errorf("tool %s: invalid deny flag %q", t.ID, f)
			}
		}
		for _, p := range t.ManualCommands {
			if !validCommandPath(p, false) {
				return fmt.Errorf("tool %s: invalid manual command path %v", t.ID, p)
			}
		}
	}

	seenMCP := map[string]bool{}
	if err := validateEnvConfig(cfg.Env); err != nil {
		return err
	}
	for i := range cfg.MCPServers {
		s := &cfg.MCPServers[i]
		if !ValidID(s.ID) {
			return fmt.Errorf("invalid mcp server id %q", s.ID)
		}
		if seenMCP[s.ID] {
			return fmt.Errorf("duplicate mcp server id %q", s.ID)
		}
		seenMCP[s.ID] = true
		switch s.Transport {
		case "stdio":
			if s.URL != "" {
				return fmt.Errorf("mcp %s: url must not be set for stdio transport", s.ID)
			}
			if !filepath.IsAbs(s.Executable) {
				return fmt.Errorf("mcp %s: executable must be absolute", s.ID)
			}
			if IsShellWrapperExt(s.Executable) {
				return fmt.Errorf("mcp %s: shell wrapper executables are not supported", s.ID)
			}
		case "http":
			if s.Executable != "" || len(s.Args) > 0 {
				return fmt.Errorf("mcp %s: executable/args must not be set for http transport", s.ID)
			}
			if !ValidHTTPServerURL(s.URL) {
				return fmt.Errorf("mcp %s: invalid url %q (https required; http only for loopback)", s.ID, s.URL)
			}
		default:
			return fmt.Errorf("mcp %s: invalid transport %q", s.ID, s.Transport)
		}
		for name, ref := range s.EnvRefs {
			if name == "" || strings.ContainsAny(name, "=\x00") {
				return fmt.Errorf("mcp %s: invalid env name %q", s.ID, name)
			}
			if !ValidSecretRef(ref) {
				return fmt.Errorf("mcp %s: invalid env secret ref %q", s.ID, ref)
			}
		}
		for name, ref := range s.HeadersRefs {
			if name == "" || strings.ContainsAny(name, ":\r\n") {
				return fmt.Errorf("mcp %s: invalid header name %q", s.ID, name)
			}
			if !ValidSecretRef(ref) {
				return fmt.Errorf("mcp %s: invalid header secret ref %q", s.ID, ref)
			}
		}
		seen := map[string]bool{}
		for _, t := range s.Tools {
			if t.Name == "" || len(t.Name) > 128 {
				return fmt.Errorf("mcp %s: invalid tool name %q", s.ID, t.Name)
			}
			if seen[t.Name] {
				return fmt.Errorf("mcp %s: duplicate tool rule %q", s.ID, t.Name)
			}
			seen[t.Name] = true
			if !ValidPolicy(t.Policy) {
				return fmt.Errorf("mcp %s: invalid policy %q for tool %s", s.ID, t.Policy, t.Name)
			}
		}
	}
	return nil
}

// DefaultConfigPath resolves the host config path: -config flag handled by
// callers; env GEMINI_BRIDGE_CONFIG; otherwise config.json next to executable.
func DefaultConfigPath() string {
	if env := strings.TrimSpace(os.Getenv("GEMINI_BRIDGE_CONFIG")); env != "" {
		return env
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		if !strings.Contains(strings.ToLower(dir), "go-build") {
			return filepath.Join(dir, "config.json")
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		return filepath.Join(cwd, "config.json")
	}
	return "config.json"
}

// AdminPipeName derives the admin pipe name from the data pipe name.
func AdminPipeName(dataPipe string) string {
	if dataPipe == "" {
		dataPipe = DefaultPipeName
	}
	if strings.HasSuffix(dataPipe, DefaultAdminPipeSuffix) {
		return dataPipe
	}
	return dataPipe + DefaultAdminPipeSuffix
}

// LoadConfigFile loads a v2 config or migrates a legacy v1 config. It returns
// migrated=true when a legacy file was converted (a backup is written first).
func LoadConfigFile(path string, store SecretStore) (cfg *Config, migrated bool, err error) {
	abs, aerr := filepath.Abs(path)
	if aerr == nil {
		path = abs
	}
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		if errors.Is(rerr, os.ErrNotExist) {
			c := DefaultConfig()
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return nil, false, fmt.Errorf("create config dir: %w", err)
			}
			if err := SaveConfig(path, c); err != nil {
				return nil, false, err
			}
			return c, false, nil
		}
		return nil, false, fmt.Errorf("read config %s: %w", path, rerr)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, false, fmt.Errorf("config file is empty: %s", path)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, false, fmt.Errorf("config file is corrupt (invalid JSON): %w", err)
	}
	versionRaw, hasVersion := raw["version"]
	if !hasVersion {
		return migrateV1Config(path, data, store)
	}
	var version int
	if err := json.Unmarshal(versionRaw, &version); err != nil {
		return nil, false, fmt.Errorf("config file is corrupt (invalid version): %w", err)
	}
	if version > ConfigVersion {
		return nil, false, fmt.Errorf("config version %d is newer than supported version %d", version, ConfigVersion)
	}
	if version != ConfigVersion {
		return nil, false, fmt.Errorf("unsupported config version %d", version)
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, false, fmt.Errorf("config file is corrupt: %w", err)
	}
	// start_hidden defaults to true when the field is explicitly absent.
	if _, ok := raw["start_hidden"]; !ok {
		c.StartHidden = true
	}
	c.Version = ConfigVersion
	if c.Revision <= 0 {
		c.Revision = 1
	}
	ApplyConfigDefaults(&c)
	if err := ValidateConfig(&c); err != nil {
		return nil, false, fmt.Errorf("config validation failed: %w", err)
	}
	return &c, false, nil
}

type legacyConfig struct {
	AutoApprove   bool   `json:"auto_approve"`
	StartHidden   bool   `json:"start_hidden"`
	APIToken      string `json:"api_token"`
	FileBridgeDir string `json:"file_bridge_dir"`
	PipeName      string `json:"pipe_name"`
}

func migrateV1Config(path string, original []byte, store SecretStore) (*Config, bool, error) {
	var legacy legacyConfig
	if err := json.Unmarshal(original, &legacy); err != nil {
		return nil, false, fmt.Errorf("config file is corrupt (legacy v1): %w", err)
	}
	// Backup the original byte-for-byte before mutating anything.
	backup := path + ".v1.bak"
	if _, statErr := os.Stat(backup); statErr == nil {
		backup = fmt.Sprintf("%s.v1.%d.bak", path, time.Now().UnixNano())
	}
	if err := os.WriteFile(backup, original, 0o600); err != nil {
		return nil, false, fmt.Errorf("backup legacy config: %w", err)
	}
	_ = protectFileOwnerOnly(backup)

	c := DefaultConfig()
	c.StartHidden = legacy.StartHidden
	if ValidPipeName(legacy.PipeName) {
		c.PipeName = legacy.PipeName
	}
	// auto_approve and file_bridge_dir are intentionally discarded.
	// New install / migration always starts paused with no enabled tools.
	c.Armed = false
	legacyToken := strings.TrimSpace(legacy.APIToken)
	if len(legacyToken) >= 8 && !strings.ContainsAny(legacyToken, " \t\r\n") {
		if store == nil {
			return nil, false, errors.New("cannot migrate legacy token: secret store unavailable")
		}
		if err := store.Set(c.Auth.TokenRef, legacyToken); err != nil {
			return nil, false, fmt.Errorf("migrate legacy token: %w", err)
		}
	}
	c.Revision = 1
	if err := ValidateConfig(c); err != nil {
		return nil, false, err
	}
	if err := SaveConfig(path, c); err != nil {
		return nil, false, err
	}
	return c, true, nil
}

// SaveConfig validates, writes atomically with a protected ACL and verifies
// the written file parses back.
func SaveConfig(path string, cfg *Config) error {
	if cfg == nil {
		return errors.New("config is nil")
	}
	if err := ValidateConfig(cfg); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}
	if err := protectFileOwnerOnly(tmpName); err != nil {
		return fmt.Errorf("protect temp config ACL: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace config: %w", err)
	}
	cleanup = false
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("chmod config: %w", err)
	}
	// Verify the on-disk file is readable and valid.
	check, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("verify config: %w", err)
	}
	var verify map[string]json.RawMessage
	if err := json.Unmarshal(check, &verify); err != nil {
		return fmt.Errorf("verify config parse: %w", err)
	}
	return nil
}

// SecretStore abstracts DPAPI-backed secret persistence.
type SecretStore interface {
	Get(ref string) (string, error)
	Set(ref string, value string) error
	Delete(ref string) error
	Exists(ref string) bool
}

// ErrSecretNotFound is returned when a secret reference does not exist.
var ErrSecretNotFound = errors.New("secret not found")

// ValidateSecretRefName is an alias used by protocol parsing.
func ValidateSecretRefName(ref string) bool { return ValidSecretRef(ref) }

// joinPathKey builds a stable map key for a command path.
func joinPathKey(path []string) string {
	return strings.Join(path, "\x00")
}

// PathFromKey reverses joinPathKey.
func PathFromKey(key string) []string {
	if key == "" {
		return nil
	}
	return strings.Split(key, "\x00")
}
