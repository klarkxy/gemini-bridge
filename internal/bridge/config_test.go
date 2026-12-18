package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFreshConfigDefaultsAndTokenGeneration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	svc, err := Open(Options{ConfigPath: path, InstallDir: filepath.Join(dir, "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatalf("open fresh: %v", err)
	}
	defer svc.Stop()
	if svc.Fault() != "" {
		t.Fatalf("unexpected fault: %s", svc.Fault())
	}
	cfg := svc.currentConfig()
	if cfg == nil {
		t.Fatal("config is nil")
	}
	if cfg.Version != ConfigVersion || cfg.Armed || len(cfg.Tools) != 0 || len(cfg.MCPServers) != 0 {
		t.Fatalf("unexpected fresh config: %+v", cfg)
	}
	if !cfg.StartHidden {
		t.Fatal("fresh config must default start_hidden=true")
	}
	if len(cfg.Workspace.Roots) != 0 || cfg.Workspace.Default != "" {
		t.Fatal("fresh config must have no workspace permissions")
	}
	tok := svc.currentDataToken()
	if !strings.HasPrefix(tok, "gbt_") || len(tok) < 32 {
		t.Fatalf("unexpected generated token %q", tok)
	}
	if svc.adminToken == "" {
		t.Fatal("admin token must be generated")
	}
	// Reload from disk: same token, valid v2 config.
	store := NewSecretStore(filepath.Join(dir, "secrets"))
	reloaded, migrated, err := LoadConfigFile(path, store)
	if err != nil || migrated {
		t.Fatalf("reload: err=%v migrated=%v", err, migrated)
	}
	if !reloaded.StartHidden || reloaded.Armed {
		t.Fatalf("unexpected reloaded config: %+v", reloaded)
	}
	got, err := store.Get(reloaded.Auth.TokenRef)
	if err != nil || got != tok {
		t.Fatalf("token did not persist: err=%v", err)
	}
}

func TestCorruptConfigFaultsWithoutOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	original := []byte(`{"version": 2, "tools": [`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := Open(Options{ConfigPath: path, InstallDir: filepath.Join(dir, "install"), verifier: &FakeVerifier{}})
	if err == nil {
		t.Fatal("expected error for corrupt config")
	}
	if svc == nil || svc.Fault() == "" {
		t.Fatal("faulted service must expose Fault()")
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(original) {
		t.Fatal("corrupt config must not be silently overwritten")
	}
}

func TestUnknownConfigVersionFaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"version": 99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(Options{ConfigPath: path, InstallDir: filepath.Join(dir, "install"), verifier: &FakeVerifier{}})
	if err == nil || !strings.Contains(err.Error(), "newer") {
		t.Fatalf("expected newer-version error, got %v", err)
	}
}

func TestMigrateV1Config(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	legacy := `{"auto_approve":true,"start_hidden":true,"api_token":"gcb_legacy_token_123456","file_bridge_dir":"C:\\Users\\x\\gemini-bridge","pipe_name":"\\\\.\\pipe\\legacy-gb-test"}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	svc, err := Open(Options{ConfigPath: path, InstallDir: filepath.Join(dir, "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatalf("open/migrate: %v", err)
	}
	defer svc.Stop()
	cfg := svc.currentConfig()
	if cfg == nil {
		t.Fatal("migrated config missing")
	}
	if cfg.Armed {
		t.Fatal("auto_approve must be discarded; migrated config must start paused")
	}
	if len(cfg.Tools) != 0 || len(cfg.MCPServers) != 0 {
		t.Fatal("migrated config must not enable tools")
	}
	if cfg.PipeName != `\\.\pipe\legacy-gb-test` {
		t.Fatalf("pipe name not preserved: %q", cfg.PipeName)
	}
	if !cfg.StartHidden {
		t.Fatal("start_hidden not preserved")
	}
	if svc.currentDataToken() != "gcb_legacy_token_123456" {
		t.Fatalf("legacy token not migrated into secret store: %q", svc.currentDataToken())
	}
	// Backup exists with original content.
	backup, err := os.ReadFile(path + ".v1.bak")
	if err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if string(backup) != legacy {
		t.Fatal("backup content mismatch")
	}
	// Migrated file is v2 and has no auto_approve / file_bridge_dir fields.
	raw, _ := os.ReadFile(path)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m["version"].(float64) != 2 {
		t.Fatalf("migrated version = %v", m["version"])
	}
	if _, ok := m["auto_approve"]; ok {
		t.Fatal("auto_approve must not survive migration")
	}
	if _, ok := m["file_bridge_dir"]; ok {
		t.Fatal("file_bridge_dir must not survive migration")
	}
	if m["armed"] != false {
		t.Fatal("migrated config must be armed=false")
	}
	// Second open is not a migration.
	store := NewSecretStore(filepath.Join(dir, "secrets"))
	reloaded, migrated, err := LoadConfigFile(path, store)
	if err != nil || migrated || reloaded.Armed || reloaded.PipeName != `\\.\pipe\legacy-gb-test` {
		t.Fatalf("second load: err=%v migrated=%v cfg=%+v", err, migrated, reloaded)
	}
}

func TestValidateConfigRejectsUnsafeInputs(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Tools = []ToolConfig{{ID: "bad", Executable: `C:\tools\evil.cmd`, Rules: []RuleConfig{}}}
	if err := ValidateConfig(cfg); err == nil || !strings.Contains(err.Error(), "shell wrapper") {
		t.Fatalf("expected shell wrapper rejection, got %v", err)
	}
	cfg = DefaultConfig()
	cfg.Tools = []ToolConfig{{ID: "gh", Executable: `C:\tools\gh.exe`, Rules: []RuleConfig{{Path: []string{"pr", "list"}, Policy: "banana"}}}}
	if err := ValidateConfig(cfg); err == nil {
		t.Fatal("invalid policy must be rejected")
	}
	cfg = DefaultConfig()
	cfg.PipeName = "not-a-pipe"
	if err := ValidateConfig(cfg); err == nil {
		t.Fatal("invalid pipe name must be rejected")
	}
	cfg = DefaultConfig()
	root := t.TempDir()
	other := t.TempDir()
	cfg.Workspace = WorkspaceConfig{Roots: []string{root}, Default: other}
	if err := ValidateConfig(cfg); err == nil {
		t.Fatal("default workspace outside roots must be rejected")
	}
	cfg = DefaultConfig()
	cfg.MCPServers = []MCPServerConfig{{ID: "a.b", Transport: "stdio", Executable: `C:\x.exe`}}
	if err := ValidateConfig(cfg); err == nil {
		t.Fatal("MCP server id with dot must be rejected")
	}
	cfg = DefaultConfig()
	cfg.MCPServers = []MCPServerConfig{{ID: "srv", Transport: "http", URL: "http://example.com/mcp"}}
	if err := ValidateConfig(cfg); err == nil {
		t.Fatal("plain http to non-loopback must be rejected")
	}
}

func TestConfigRevisionAndPersistenceFailure(t *testing.T) {
	dir := t.TempDir()
	root := t.TempDir()
	path := filepath.Join(dir, "config.json")
	svc, err := Open(Options{ConfigPath: path, InstallDir: filepath.Join(dir, "install"), verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	if err := svc.SetArmed(true); err != nil {
		t.Fatalf("arm: %v", err)
	}
	cfg := svc.currentConfig()
	if cfg.Revision != 2 || !cfg.Armed {
		t.Fatalf("expected revision 2 armed, got rev=%d armed=%v", cfg.Revision, cfg.Armed)
	}
	// Point configPath at a directory so the atomic rename fails deterministically.
	bad := filepath.Join(dir, "config-as-dir")
	if err := os.Mkdir(bad, 0o700); err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.configPath = bad
	svc.mu.Unlock()
	// Normal (non-tightening) change must not publish on save failure.
	if err := svc.AddWorkspaceRoot(root); err == nil {
		t.Fatal("expected save failure")
	}
	if got := svc.currentConfig(); len(got.Workspace.Roots) != 0 {
		t.Fatal("failed save must not publish new config snapshot")
	}
	// Tightening change (pause) must apply in memory even when save fails.
	if err := svc.SetArmed(false); err == nil {
		t.Fatal("expected save failure on pause")
	}
	if got := svc.currentConfig(); got.Armed {
		t.Fatal("pause must take effect even when persistence fails")
	}
}

func TestConfigLockSingleWriter(t *testing.T) {
	path := testConfigPath(t, nil)
	lock, err := AcquireConfigLock(path, time.Second)
	if err != nil {
		t.Fatalf("acquire lock: %v", err)
	}
	if _, err := AcquireConfigLock(path, 150*time.Millisecond); err == nil {
		t.Fatal("second lock must fail while first is held")
	}
	lock.Release()
	l2, err := AcquireConfigLock(path, time.Second)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	l2.Release()
}
