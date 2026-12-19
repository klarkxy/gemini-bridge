package bridge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func parseEnvMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		out[strings.ToUpper(kv[:idx])] = kv[idx+1:]
	}
	return out
}

func parseKVOutput(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		out[line[:idx]] = line[idx+1:]
	}
	return out
}

func TestBuildCLIEnvAllowlistDefaultsAndForbidden(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.example:8080")
	t.Setenv("HTTPS_PROXY", "http://proxy.example:8443")
	t.Setenv("ALL_PROXY", "socks5://proxy.example:1080")
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")
	t.Setenv("XDG_CONFIG_HOME", `C:\xdg\config`)
	t.Setenv("GOPATH", `C:\go\path`)
	t.Setenv("GOCACHE", `C:\go\cache`)
	t.Setenv("GOMODCACHE", `C:\go\mod`)
	t.Setenv("GOPROXY", "https://proxy.golang.org")
	t.Setenv("CARGO_HOME", `C:\cargo`)
	t.Setenv("RUSTUP_HOME", `C:\rustup`)
	t.Setenv("GEMINI_BRIDGE_TOKEN", "bridge-secret")
	t.Setenv("GEMINI_BRIDGE_CONFIG", `C:\secret\config.json`)
	t.Setenv("GIT_SSH_COMMAND", "evil-ssh")
	t.Setenv("LD_PRELOAD", "evil.so")
	t.Setenv("GITHUB_TOKEN", "ghp_secret")
	t.Setenv("CUSTOM_ALLOW", "allow-me")
	t.Setenv("TOOL_ONLY", "tool-me")
	t.Setenv("PRESET_ONLY", "preset-me")
	t.Setenv("GIT_TERMINAL_PROMPT", "1") // host value must be superseded by the default

	// Default CLI env: proxies + XDG dirs, non-interactive defaults, but no
	// toolchain caches (preset scoped), no bridge secrets, no injection vars,
	// no credential vars, no configured extras.
	base := parseEnvMap(buildCLIEnv(EnvConfig{}, "", ""))
	for name, want := range map[string]string{
		"HTTP_PROXY":          "http://proxy.example:8080",
		"HTTPS_PROXY":         "http://proxy.example:8443",
		"ALL_PROXY":           "socks5://proxy.example:1080",
		"NO_PROXY":            "localhost,127.0.0.1",
		"XDG_CONFIG_HOME":     `C:\xdg\config`,
		"GIT_TERMINAL_PROMPT": "0",
		"GCM_INTERACTIVE":     "never",
		"GH_PROMPT_DISABLED":  "1",
	} {
		if base[name] != want {
			t.Fatalf("default env %s=%q want %q", name, base[name], want)
		}
	}
	for _, absent := range []string{
		"GOPATH", "GOCACHE", "GOMODCACHE", "GOPROXY", "CARGO_HOME", "RUSTUP_HOME",
		"GEMINI_BRIDGE_TOKEN", "GEMINI_BRIDGE_CONFIG", "GIT_SSH_COMMAND", "LD_PRELOAD",
		"GITHUB_TOKEN", "CUSTOM_ALLOW", "TOOL_ONLY", "PRESET_ONLY",
	} {
		if v, ok := base[absent]; ok {
			t.Fatalf("default env must not include %s (value=%q)", absent, v)
		}
	}
	if base["PATH"] == "" {
		t.Fatal("minimal base PATH missing from CLI env")
	}

	cfg := EnvConfig{
		Allow: []string{"CUSTOM_ALLOW"},
		ToolAllow: map[string][]string{
			"mygo": {"TOOL_ONLY"},
			"go":   {"PRESET_ONLY"},
			"gh":   {"GITHUB_TOKEN"},
		},
	}
	// Go preset + tool-specific override.
	goEnv := parseEnvMap(buildCLIEnv(cfg, "mygo", "go"))
	for name, want := range map[string]string{
		"CUSTOM_ALLOW": "allow-me",
		"TOOL_ONLY":    "tool-me",
		"PRESET_ONLY":  "preset-me",
		"GOPATH":       `C:\go\path`,
		"GOCACHE":      `C:\go\cache`,
		"GOMODCACHE":   `C:\go\mod`,
		"GOPROXY":      "https://proxy.golang.org",
	} {
		if goEnv[name] != want {
			t.Fatalf("go env %s=%q want %q", name, goEnv[name], want)
		}
	}
	for _, absent := range []string{"CARGO_HOME", "RUSTUP_HOME", "GITHUB_TOKEN", "GEMINI_BRIDGE_TOKEN"} {
		if v, ok := goEnv[absent]; ok {
			t.Fatalf("go env must not include %s (value=%q)", absent, v)
		}
	}
	// Cargo preset gets only its own toolchain caches.
	cargoEnv := parseEnvMap(buildCLIEnv(EnvConfig{}, "cargo1", "cargo"))
	if cargoEnv["CARGO_HOME"] != `C:\cargo` || cargoEnv["RUSTUP_HOME"] != `C:\rustup` {
		t.Fatalf("cargo env missing toolchain vars: %+v", cargoEnv)
	}
	if _, ok := cargoEnv["GOPATH"]; ok {
		t.Fatal("cargo env must not include Go cache vars")
	}
	// gh tool: explicit credential confirmation via ToolAllow only applies to gh.
	ghEnv := parseEnvMap(buildCLIEnv(cfg, "gh", "gh"))
	if ghEnv["GITHUB_TOKEN"] != "ghp_secret" {
		t.Fatalf("explicitly allowed gh credential missing: %q", ghEnv["GITHUB_TOKEN"])
	}
	if _, ok := ghEnv["TOOL_ONLY"]; ok {
		t.Fatal("gh env must not inherit mygo tool override")
	}
	if _, ok := ghEnv["GOPATH"]; ok {
		t.Fatal("gh env must not inherit Go preset vars")
	}
	// Allowed but absent host var is simply omitted.
	absEnv := parseEnvMap(buildCLIEnv(EnvConfig{Allow: []string{"NOT_SET_ANYWHERE_XYZ"}}, "", ""))
	if _, ok := absEnv["NOT_SET_ANYWHERE_XYZ"]; ok {
		t.Fatal("absent host variable must not be synthesized")
	}

	// Overrides tune defaults/values but never base/forbidden/secret names.
	ovEnv := parseEnvMap(buildCLIEnv(EnvConfig{
		Allow: []string{"GEMINI_BRIDGE_TOKEN", "GIT_SSH_COMMAND", "LD_PRELOAD", "PATH"},
		Overrides: map[string]string{
			"GIT_TERMINAL_PROMPT": "1",
			"GH_PROMPT_DISABLED":  "0",
			"MY_OVERRIDE":         "abc",
			"PATH":                `C:\evil`,
			"LD_PRELOAD":          "evil.so",
			"GEMINI_BRIDGE_TOKEN": "leak",
			"GITHUB_TOKEN":        "leak",
		},
	}, "", ""))
	if ovEnv["GIT_TERMINAL_PROMPT"] != "1" || ovEnv["GH_PROMPT_DISABLED"] != "0" || ovEnv["MY_OVERRIDE"] != "abc" {
		t.Fatalf("overrides not applied: %+v", ovEnv)
	}
	if ovEnv["GCM_INTERACTIVE"] != "never" {
		t.Fatalf("non-overridden default changed: %q", ovEnv["GCM_INTERACTIVE"])
	}
	if ovEnv["PATH"] == `C:\evil` {
		t.Fatal("base PATH must never be overridden")
	}
	for _, forbidden := range []string{"LD_PRELOAD", "GEMINI_BRIDGE_TOKEN", "GITHUB_TOKEN"} {
		if v, ok := ovEnv[forbidden]; ok {
			t.Fatalf("forbidden/secret var %s leaked: %q", forbidden, v)
		}
	}
}

func TestValidateConfigEnvRules(t *testing.T) {
	valid := DefaultConfig()
	ApplyConfigDefaults(valid)
	valid.Env = EnvConfig{
		Allow: []string{"MY_VAR", "GITHUB_TOKEN"},
		ToolAllow: map[string][]string{
			"my-tool": {"MY_TOOL_VAR"},
			"go":      {"CUSTOM_GO_VAR"},
		},
		Overrides: map[string]string{
			"GIT_TERMINAL_PROMPT": "1",
			"GOCACHE":             `C:\cache`,
		},
	}
	if err := ValidateConfig(valid); err != nil {
		t.Fatalf("valid env config rejected: %v", err)
	}
	// CloneConfig preserves Env and deep-copies it.
	cloned := CloneConfig(valid)
	if cloned.Env.Allow[0] != "MY_VAR" || cloned.Env.ToolAllow["my-tool"][0] != "MY_TOOL_VAR" || cloned.Env.Overrides["GOCACHE"] != `C:\cache` {
		t.Fatalf("clone lost env config: %+v", cloned.Env)
	}
	cloned.Env.Allow[0] = "CHANGED"
	if valid.Env.Allow[0] != "MY_VAR" {
		t.Fatal("clone env is not a deep copy")
	}

	cases := []struct {
		name string
		env  EnvConfig
	}{
		{"bridge token allow", EnvConfig{Allow: []string{"GEMINI_BRIDGE_TOKEN"}}},
		{"bridge prefix allow", EnvConfig{Allow: []string{"GEMINI_BRIDGE_ANYTHING"}}},
		{"git ssh command", EnvConfig{Allow: []string{"GIT_SSH_COMMAND"}}},
		{"ld preload", EnvConfig{Allow: []string{"LD_PRELOAD"}}},
		{"base path", EnvConfig{Allow: []string{"PATH"}}},
		{"base systemroot", EnvConfig{Allow: []string{"SYSTEMROOT"}}},
		{"bad name space", EnvConfig{Allow: []string{"BAD NAME"}}},
		{"bad name digit", EnvConfig{Allow: []string{"1BAD"}}},
		{"empty name", EnvConfig{Allow: []string{""}}},
		{"duplicate case-insensitive", EnvConfig{Allow: []string{"MY_VAR", "my_var"}}},
		{"bad toolallow key", EnvConfig{ToolAllow: map[string][]string{"bad key": {"OK"}}}},
		{"toolallow forbidden", EnvConfig{ToolAllow: map[string][]string{"go": {"LD_PRELOAD"}}}},
		{"override credential", EnvConfig{Overrides: map[string]string{"GITHUB_TOKEN": "x"}}},
		{"override api key", EnvConfig{Overrides: map[string]string{"OPENAI_API_KEY": "x"}}},
		{"override forbidden", EnvConfig{Overrides: map[string]string{"LD_PRELOAD": "x"}}},
		{"override base", EnvConfig{Overrides: map[string]string{"PATH": "x"}}},
		{"override bridge", EnvConfig{Overrides: map[string]string{"GEMINI_BRIDGE_TOKEN": "x"}}},
		{"override nul byte", EnvConfig{Overrides: map[string]string{"MY_VAR": "a\x00b"}}},
		{"override too long", EnvConfig{Overrides: map[string]string{"MY_VAR": strings.Repeat("a", 4097)}}},
		{"bad override name", EnvConfig{Overrides: map[string]string{"BAD NAME": "x"}}},
	}
	for _, tc := range cases {
		cfg := DefaultConfig()
		ApplyConfigDefaults(cfg)
		cfg.Env = tc.env
		if err := ValidateConfig(cfg); err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
	}
}

func TestCLIEnvWiringThroughService(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.example:8080")
	t.Setenv("MY_EXTRA", "extra-value")
	t.Setenv("GIT_SSH_COMMAND", "evil-ssh")
	t.Setenv("GEMINI_BRIDGE_TOKEN", "bridge-secret")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GOCACHE", `C:\go\cache`)

	root := t.TempDir()
	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Workspace = WorkspaceConfig{Roots: []string{root}, Default: root}
		c.Env = EnvConfig{Allow: []string{"MY_EXTRA"}}
		// A disabled tool declaring the go preset exercises preset-scoped
		// env resolution without needing go installed or a help scan.
		c.Tools = []ToolConfig{{
			ID:             "gocli",
			Executable:     os.Args[0],
			Preset:         "go",
			Enabled:        false,
			Rules:          []RuleConfig{},
			DenyFlags:      []string{},
			ManualCommands: [][]string{},
		}}
	})
	fv := &FakeVerifier{}
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: fv})
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	defer svc.Stop()
	// Preset-scoped env resolution from current config.
	goEnv := parseEnvMap(svc.cliChildEnv("gocli"))
	if goEnv["GOCACHE"] != `C:\go\cache` || goEnv["HTTP_PROXY"] != "http://proxy.example:8080" || goEnv["MY_EXTRA"] != "extra-value" {
		t.Fatalf("preset/tool env resolution: %+v", goEnv)
	}
	if _, ok := goEnv["GIT_SSH_COMMAND"]; ok {
		t.Fatal("forbidden var leaked via cliChildEnv")
	}
	if goEnv["GIT_TERMINAL_PROMPT"] != "0" || goEnv["GCM_INTERACTIVE"] != "never" || goEnv["GH_PROMPT_DISABLED"] != "1" {
		t.Fatalf("non-interactive defaults missing: %+v", goEnv)
	}

	// Real CLI execution through the service uses the configured env.
	if _, err := svc.AddTool(ToolAddRequest{ID: "envtool", Executable: os.Args[0], SingleCommand: true}); err != nil {
		t.Fatalf("add tool: %v", err)
	}
	if err := svc.SetToolPolicy("envtool", nil, PolicyAllow); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	if err := svc.SetToolEnabled("envtool", true); err != nil {
		t.Fatalf("enable tool: %v", err)
	}
	token := svc.currentDataToken()
	raw, _ := json.Marshal(map[string]any{
		"version": ProtocolVersion,
		"action":  "run",
		"api_key": token,
		"job_id":  jid(1),
		"tool":    "envtool",
		"argv": []string{"-test.run=^TestCLIHelperProcess$", "--", "envlist",
			"HTTP_PROXY", "MY_EXTRA", "GIT_SSH_COMMAND", "GEMINI_BRIDGE_TOKEN",
			"GIT_TERMINAL_PROMPT", "GCM_INTERACTIVE", "GH_PROMPT_DISABLED", "GOCACHE"},
		"cwd":     root,
		"session": "envs",
	})
	resp := svc.handleDataRequest(context.Background(), PeerIdentity{PID: 1}, raw)
	if resp.ErrorCode != "" {
		t.Fatalf("submit env job: %+v", resp)
	}
	principal := PrincipalForToken(token)
	view, werr := svc.jobs.Wait(context.Background(), jid(1), 0, 15, principal, false)
	if werr != nil || view.Job.Status != StatusCompleted {
		t.Fatalf("env job wait: err=%v status=%s code=%s err=%s", werr, view.Job.Status, view.Job.ErrorCode, view.Job.Error)
	}
	got := parseKVOutput(string(view.Page.Stdout))
	want := map[string]string{
		"HTTP_PROXY":          "http://proxy.example:8080",
		"MY_EXTRA":            "extra-value",
		"GIT_SSH_COMMAND":     "",
		"GEMINI_BRIDGE_TOKEN": "",
		"GIT_TERMINAL_PROMPT": "0",
		"GCM_INTERACTIVE":     "never",
		"GH_PROMPT_DISABLED":  "1",
		"GOCACHE":             "", // custom tool has no preset-scoped cache vars
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("child env %s=%q want %q (all=%+v)", k, got[k], v, got)
		}
	}
}

func TestHelpProbeUsesIsolatedMinimalEnv(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.example:8080")
	t.Setenv("MY_EXTRA", "extra-value")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GOCACHE", `C:\go\cache`)
	t.Setenv("GEMINI_BRIDGE_TOKEN", "bridge-secret")
	outFile := filepath.Join(t.TempDir(), "probe.txt")
	text, err := probeHelp(os.Args[0],
		[]string{"-test.run=^TestCLIHelperProcess$", "--", "probeenv", outFile},
		[]string{"GB_PROBE=1"}, 15*time.Second, 64*1024)
	if err != nil {
		t.Fatalf("probeHelp: %v (out=%q)", err, text)
	}
	b, rerr := os.ReadFile(outFile)
	if rerr != nil {
		t.Fatalf("read probe dump: %v (probe output=%q)", rerr, text)
	}
	got := parseKVOutput(string(b))
	if got["GB_PROBE"] != "1" {
		t.Fatalf("explicit probe env missing: %+v", got)
	}
	for _, name := range []string{"HTTP_PROXY", "MY_EXTRA", "GIT_TERMINAL_PROMPT", "GH_PROMPT_DISABLED", "GOCACHE", "GEMINI_BRIDGE_TOKEN"} {
		if got[name] != "" {
			t.Fatalf("help probe inherited %s=%q", name, got[name])
		}
	}
}

// ── MCP stdio env isolation helper ─────────────────────────────────────

type envProbeIn struct{}

type envProbeOut struct {
	HTTPProxy   string `json:"http_proxy"`
	MyExtra     string `json:"my_extra"`
	GitPrompt   string `json:"git_prompt"`
	BridgeToken string `json:"bridge_token"`
	GoCache     string `json:"go_cache"`
	Helper      string `json:"helper"`
}

// TestEnvMCPHelperProcess is re-executed as a stdio MCP server by the test.
func TestEnvMCPHelperProcess(t *testing.T) {
	if os.Getenv("GB_ENV_MCP_HELPER") != "1" {
		return
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "gb-env-mcp", Version: "1.0.0"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "env", Description: "return selected env vars"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ envProbeIn) (*mcp.CallToolResult, envProbeOut, error) {
		return nil, envProbeOut{
			HTTPProxy:   os.Getenv("HTTP_PROXY"),
			MyExtra:     os.Getenv("MY_EXTRA"),
			GitPrompt:   os.Getenv("GIT_TERMINAL_PROMPT"),
			BridgeToken: os.Getenv("GEMINI_BRIDGE_TOKEN"),
			GoCache:     os.Getenv("GOCACHE"),
			Helper:      os.Getenv("GB_ENV_MCP_HELPER"),
		}, nil
	})
	if err := srv.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestMCPStdioEnvDoesNotInheritCLIAllowlist(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.example:8080")
	t.Setenv("MY_EXTRA", "extra-value")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("GOCACHE", `C:\go\cache`)
	t.Setenv("GEMINI_BRIDGE_TOKEN", "bridge-secret")

	configPath := testConfigPath(t, func(c *Config) {
		c.Armed = true
		c.Env = EnvConfig{Allow: []string{"MY_EXTRA"}}
	})
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: filepath.Join(filepath.Dir(configPath), "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatalf("open service: %v", err)
	}
	defer svc.Stop()
	if err := svc.SetSecret("env-mcp-helper", "1"); err != nil {
		t.Fatalf("set secret: %v", err)
	}
	if _, err := svc.AddMCPServer(MCPAddRequest{
		ID:         "envsrv",
		Transport:  "stdio",
		Executable: os.Args[0],
		Args:       []string{"-test.run=^TestEnvMCPHelperProcess$"},
		EnvRefs:    map[string]string{"GB_ENV_MCP_HELPER": "env-mcp-helper"},
	}); err != nil {
		t.Fatalf("add mcp server: %v", err)
	}
	dto, err := svc.SetMCPEnabled("envsrv", true)
	if err != nil || !dto.Connected {
		t.Fatalf("enable mcp: err=%v dto=%+v", err, dto)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out := svc.mcp.Call(ctx, "envsrv", "env", json.RawMessage(`{}`))
	if out.IsError || out.ErrorCode != "" {
		t.Fatalf("env mcp call failed: %+v", out)
	}
	data := out.Structured
	if len(data) == 0 {
		data = []byte(out.Text)
	}
	var probe envProbeOut
	if err := json.Unmarshal(data, &probe); err != nil {
		t.Fatalf("decode env probe (%s / %q): %v", out.Structured, out.Text, err)
	}
	if probe.Helper != "1" {
		t.Fatalf("explicit MCP env ref missing: %+v", probe)
	}
	if probe.HTTPProxy != "" || probe.MyExtra != "" || probe.GitPrompt != "" || probe.BridgeToken != "" || probe.GoCache != "" {
		t.Fatalf("MCP stdio inherited CLI env vars: %+v", probe)
	}
}
