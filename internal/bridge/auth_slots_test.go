//go:build windows

package bridge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newSlotEnv(t *testing.T) (*Service, string) {
	t.Helper()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.json")
	installDir := filepath.Join(dir, "slots", "user1")
	src := writeFakeExe(t, GBExeName, "fake-gb-client-binary-v1")
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: installDir, verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Stop() })
	svc.gbSource = src
	return svc, dir
}

func slotToken(t *testing.T, slotDir string) string {
	t.Helper()
	b, err := os.ReadFile(TokenFilePath(slotDir))
	if err != nil {
		t.Fatalf("read token in %s: %v", slotDir, err)
	}
	return strings.TrimSpace(string(b))
}

func TestAuthLegacyClientConfigMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg := DefaultConfig()
	cfg.Auth.ClientPath = `C:\Users\dev\.gemini\users\user1\gb.exe`
	cfg.Auth.ClientIdentity = "sha256:abc123:4"
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	store := NewSecretStore(filepath.Join(dir, "secrets"))
	loaded, migrated, lerr := LoadConfigFile(path, store)
	if lerr != nil {
		t.Fatalf("load legacy auth config: %v", lerr)
	}
	if !migrated {
		t.Fatal("legacy single-slot auth config must report migrated")
	}
	if len(loaded.Auth.Clients) != 1 {
		t.Fatalf("expected one migrated slot, got %+v", loaded.Auth.Clients)
	}
	if loaded.Auth.Clients[0].Path != cfg.Auth.ClientPath || loaded.Auth.Clients[0].Identity != cfg.Auth.ClientIdentity {
		t.Fatalf("migrated slot not lossless: %+v", loaded.Auth.Clients[0])
	}
	if loaded.Auth.ClientPath != "" || loaded.Auth.ClientIdentity != "" {
		t.Fatalf("legacy fields must be cleared after migration: %+v", loaded.Auth)
	}
	backup, berr := os.ReadFile(path + ".auth-clients.bak")
	if berr != nil {
		t.Fatalf("auth migration backup missing: %v", berr)
	}
	if string(backup) != string(raw) {
		t.Fatal("auth migration backup must be byte-exact")
	}
	disk, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	var m map[string]any
	if uerr := json.Unmarshal(disk, &m); uerr != nil {
		t.Fatal(uerr)
	}
	authObj, _ := m["auth"].(map[string]any)
	if _, ok := authObj["client_path"]; ok {
		t.Fatal("migrated config must not keep auth.client_path")
	}
	if _, ok := authObj["client_identity"]; ok {
		t.Fatal("migrated config must not keep auth.client_identity")
	}
	clients, ok := authObj["clients"].([]any)
	if !ok || len(clients) != 1 {
		t.Fatalf("migrated config must contain auth.clients[1]: %v", authObj["clients"])
	}
	again, migrated2, lerr2 := LoadConfigFile(path, store)
	if lerr2 != nil || migrated2 {
		t.Fatalf("second load: err=%v migrated=%v", lerr2, migrated2)
	}
	if len(again.Auth.Clients) != 1 || again.Auth.Clients[0].Path != cfg.Auth.ClientPath {
		t.Fatalf("reloaded slots mismatch: %+v", again.Auth.Clients)
	}
}

func TestAuthClientConfigValidation(t *testing.T) {
	base := func() *Config {
		c := DefaultConfig()
		ApplyConfigDefaults(c)
		return c
	}
	cases := []struct {
		name string
		auth AuthConfig
		want string
	}{
		{"legacy combined with clients", AuthConfig{TokenRef: DefaultTokenRef, Clients: []AuthClient{{Path: `C:\x\gb.exe`, Identity: "sha256:a:1"}}, ClientPath: `C:\y\gb.exe`}, "deprecated"},
		{"legacy identity without path", AuthConfig{TokenRef: DefaultTokenRef, ClientIdentity: "sha256:a:1"}, "deprecated"},
		{"relative path", AuthConfig{TokenRef: DefaultTokenRef, Clients: []AuthClient{{Path: `users\user1\gb.exe`}}}, "must be absolute"},
		{"wildcard path", AuthConfig{TokenRef: DefaultTokenRef, Clients: []AuthClient{{Path: `C:\Users\*\gb.exe`}}}, "wildcard"},
		{"question wildcard", AuthConfig{TokenRef: DefaultTokenRef, Clients: []AuthClient{{Path: `C:\Users\user?\gb.exe`}}}, "wildcard"},
		{"shell wrapper", AuthConfig{TokenRef: DefaultTokenRef, Clients: []AuthClient{{Path: `C:\Users\user1\gb.cmd`}}}, "shell wrapper"},
		{"duplicate case-insensitive", AuthConfig{TokenRef: DefaultTokenRef, Clients: []AuthClient{{Path: `C:\Slots\user1\gb.exe`}, {Path: `c:\slots\user1\GB.EXE`}}}, "duplicate"},
		{"surrounding whitespace", AuthConfig{TokenRef: DefaultTokenRef, Clients: []AuthClient{{Path: ` C:\x\gb.exe`}}}, "whitespace"},
	}
	for _, tc := range cases {
		c := base()
		ref := tc.auth.TokenRef
		c.Auth = tc.auth
		c.Auth.TokenRef = ref
		if c.Auth.TokenRef == "" {
			c.Auth.TokenRef = DefaultTokenRef
		}
		if err := ValidateConfig(c); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err=%v want contains %q", tc.name, err, tc.want)
		}
	}
	c := base()
	c.Auth.Clients = make([]AuthClient, 0, MaxAuthClients+1)
	for i := 0; i < MaxAuthClients+1; i++ {
		c.Auth.Clients = append(c.Auth.Clients, AuthClient{Path: filepath.Join(`C:\slots`, strings.Repeat("x", i+1), "gb.exe")})
	}
	if err := ValidateConfig(c); err == nil || !strings.Contains(err.Error(), "too many") {
		t.Fatalf("slot count limit: %v", err)
	}
	// A valid multi-slot config passes.
	good := base()
	good.Auth.Clients = []AuthClient{
		{Path: `C:\slots\user1\gb.exe`, Identity: "sha256:aaa:3"},
		{Path: `C:\slots\user2\gb.exe`, Identity: "sha256:bbb:3"},
	}
	if err := ValidateConfig(good); err != nil {
		t.Fatalf("valid multi-slot config rejected: %v", err)
	}
}

func TestAuthMultiSlotInstallRotateStrictDoctor(t *testing.T) {
	svc, dir := newSlotEnv(t)
	slot1 := svc.InstallDir()
	slot2 := filepath.Join(dir, "slots", "user2")

	dto, err := svc.InstallClient(false)
	if err != nil {
		t.Fatalf("install default slot: %v", err)
	}
	if len(dto.Clients) != 1 || !dto.ClientInstalled || dto.ClientIdentityState != "ok" || !dto.TokenDeployed {
		t.Fatalf("unexpected auth dto after first install: %+v", dto)
	}
	if _, _, err := svc.InstallClientSlot(false, slot2); err != nil {
		t.Fatalf("install second slot: %v", err)
	}
	cfg := svc.currentConfig()
	if len(cfg.Auth.Clients) != 2 {
		t.Fatalf("expected two registered slots, got %d", len(cfg.Auth.Clients))
	}
	tok1 := svc.currentDataToken()
	if got := slotToken(t, slot1); got != tok1 {
		t.Fatal("slot1 gb.token not deployed with current token")
	}
	if got := slotToken(t, slot2); got != tok1 {
		t.Fatal("slot2 gb.token not deployed with current token")
	}
	status := svc.AuthStatus()
	if len(status.Clients) != 2 || status.ClientPath == "" || !status.TokenDeployed {
		t.Fatalf("auth status slots mismatch: %+v", status)
	}
	for _, cl := range status.Clients {
		if cl.IdentityState != "ok" || !cl.Installed || !cl.TokenDeployed {
			t.Fatalf("slot not healthy after install: %+v", cl)
		}
	}
	if rep := svc.Doctor(); !rep.OK || len(rep.Clients) != 2 {
		t.Fatalf("doctor after multi-slot install: %+v", rep)
	}

	// Rotate deploys the new token to every registered slot.
	tok2, _, err := svc.RotateToken()
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if tok2 == tok1 || svc.verifyDataToken(tok1) || !svc.verifyDataToken(tok2) {
		t.Fatal("rotate did not invalidate old token")
	}
	if got := slotToken(t, slot1); got != tok2 {
		t.Fatal("slot1 gb.token not updated on rotate")
	}
	if got := slotToken(t, slot2); got != tok2 {
		t.Fatal("slot2 gb.token not updated on rotate")
	}

	// Strict mode removes gb.token from every registered slot.
	tok3, _, err := svc.SetStrict(true)
	if err != nil {
		t.Fatalf("set strict on: %v", err)
	}
	if tok3 == "" || tok3 == tok2 || svc.verifyDataToken(tok2) || !svc.verifyDataToken(tok3) {
		t.Fatal("strict mode must rotate the token")
	}
	for _, dir := range []string{slot1, slot2} {
		if _, serr := os.Stat(TokenFilePath(dir)); !os.IsNotExist(serr) {
			t.Fatalf("strict mode must remove gb.token from %s (err=%v)", dir, serr)
		}
	}
	rep := svc.Doctor()
	if !rep.OK || !rep.Strict {
		t.Fatalf("doctor in strict mode: %+v", rep)
	}
	for _, cl := range rep.Clients {
		if cl.TokenState != "absent" || cl.IdentityState != "ok" {
			t.Fatalf("strict slot state mismatch: %+v", cl)
		}
	}

	// Reinstall into the default slot without --strict stays strict and does
	// not redeploy gb.token in any slot.
	if _, err := svc.InstallClient(false); err != nil {
		t.Fatalf("reinstall while strict: %v", err)
	}
	if !svc.currentConfig().Auth.Strict {
		t.Fatal("reinstall must not disable strict mode")
	}
	for _, dir := range []string{slot1, slot2} {
		if _, serr := os.Stat(TokenFilePath(dir)); !os.IsNotExist(serr) {
			t.Fatalf("strict reinstall must not deploy gb.token in %s", dir)
		}
	}

	// Disabling strict mode redeploys the current token to every slot.
	if _, _, err := svc.SetStrict(false); err != nil {
		t.Fatalf("set strict off: %v", err)
	}
	for _, dir := range []string{slot1, slot2} {
		if got := slotToken(t, dir); got != tok3 {
			t.Fatalf("slot %s gb.token not redeployed with current token", dir)
		}
	}

	// Tampering with one slot is reported by doctor and repair reinstalls it.
	exe2 := filepath.Join(slot2, GBExeName)
	if err := os.WriteFile(exe2, []byte("tampered-gb-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	rep = svc.Doctor()
	if rep.OK {
		t.Fatalf("doctor must fail after slot2 tamper: %+v", rep)
	}
	failedSlot := ""
	for _, cl := range rep.Clients {
		if !cl.OK {
			failedSlot = cl.Path
			if cl.IdentityState != "changed" || !strings.Contains(strings.Join(cl.Issues, ";"), "identity changed") {
				t.Fatalf("unexpected tampered slot report: %+v", cl)
			}
		} else if cl.IdentityState != "ok" {
			t.Fatalf("healthy slot reported unhealthy: %+v", cl)
		}
	}
	if !strings.EqualFold(failedSlot, exe2) {
		t.Fatalf("doctor failed slot = %q, want %q", failedSlot, exe2)
	}
	if _, _, err := svc.InstallClientSlot(false, slot2); err != nil {
		t.Fatalf("repair slot2: %v", err)
	}
	if rep = svc.Doctor(); !rep.OK || len(rep.Clients) != 2 {
		t.Fatalf("doctor after slot2 repair: %+v", rep)
	}
}

func TestAuthSlotFailuresReportedExplicitly(t *testing.T) {
	svc, dir := newSlotEnv(t)
	slot1 := svc.InstallDir()
	slot2 := filepath.Join(dir, "slots", "user2")
	if _, err := svc.InstallClient(false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.InstallClientSlot(false, slot2); err != nil {
		t.Fatal(err)
	}
	oldTok := svc.currentDataToken()

	// Simulate a reset sandbox slot: user2 disappears entirely.
	if err := os.RemoveAll(slot2); err != nil {
		t.Fatal(err)
	}
	// Rotate must fail explicitly for the missing slot, never report full
	// success; the secret and the remaining healthy slot roll back.
	if _, _, err := svc.RotateToken(); err == nil {
		t.Fatal("rotate must fail when a registered slot is missing")
	} else if !strings.Contains(err.Error(), "1 of 2") || !strings.Contains(err.Error(), slot2) {
		t.Fatalf("rotate error must name the failed slot: %v", err)
	}
	if !svc.verifyDataToken(oldTok) {
		t.Fatal("failed rotate must roll back the data token")
	}
	if got := slotToken(t, slot1); got != oldTok {
		t.Fatal("failed rotate must roll back gb.token in healthy slot")
	}
	// Disabling strict (token deploy) also covers every slot and surfaces the
	// missing slot instead of silently skipping it.
	if _, _, err := svc.SetStrict(false); err == nil {
		t.Fatal("set-strict off must fail when a registered slot is missing")
	} else if !strings.Contains(err.Error(), slot2) {
		t.Fatalf("set-strict error must name the failed slot: %v", err)
	}
	// Doctor reports the reset slot explicitly.
	rep := svc.Doctor()
	if rep.OK || len(rep.Clients) != 2 {
		t.Fatalf("doctor must fail with reset slot: %+v", rep)
	}
	for _, cl := range rep.Clients {
		if strings.EqualFold(cl.Path, filepath.Join(slot2, GBExeName)) {
			if cl.OK || cl.IdentityState != "missing" || len(cl.Issues) < 2 {
				t.Fatalf("reset slot report incomplete: %+v", cl)
			}
		}
	}
	// Repair by explicitly reinstalling the slot restores full health.
	if _, _, err := svc.InstallClientSlot(false, slot2); err != nil {
		t.Fatalf("repair reset slot: %v", err)
	}
	if rep = svc.Doctor(); !rep.OK {
		t.Fatalf("doctor after repair: %+v", rep)
	}
	if got := slotToken(t, slot1); got != svc.currentDataToken() {
		t.Fatal("slot1 token not in sync after repair")
	}
	if got := slotToken(t, slot2); got != svc.currentDataToken() {
		t.Fatal("slot2 token not in sync after repair")
	}

	// Invalid explicit slot directories are rejected.
	for _, bad := range []string{`relative\slot`, `C:\slot\*`, `C:\slot?`} {
		if _, _, err := svc.InstallClientSlot(false, bad); err == nil {
			t.Fatalf("install slot %q must be rejected", bad)
		}
	}
}

func TestAdminFaultStateAllowsOnlyAuthenticatedDiagnostics(t *testing.T) {
	svc, _, _ := openTestService(t, nil)
	svc.SetFault("pipe listener failed")
	req := func(action, key string) []byte {
		b, err := json.Marshal(map[string]any{
			"version": ProtocolVersion,
			"action":  action,
			"api_key": key,
		})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	adminKey := svc.adminToken
	for _, action := range []string{"status", "auth.status"} {
		resp := svc.handleAdminRequest(context.Background(), req(action, adminKey))
		if resp == nil || !resp.OK {
			t.Fatalf("fault state must allow authenticated %s over admin pipe: %+v", action, resp)
		}
		if action == "status" && (resp.Status == nil || resp.Status.Fault == "") {
			t.Fatalf("status snapshot must expose the fault: %+v", resp.Status)
		}
		if action == "auth.status" && resp.Auth == nil {
			t.Fatalf("auth.status must return auth dto")
		}
	}
	// Unauthorized diagnostic reads are still rejected.
	if resp := svc.handleAdminRequest(context.Background(), req("status", "wrong-key")); resp == nil || resp.OK || resp.ErrorCode != ErrCodeUnauthorized {
		t.Fatalf("wrong admin key must be unauthorized: %+v", resp)
	}
	// Mutating actions remain rejected in fault state.
	for _, action := range []string{"pause", "arm", "auth.rotate", "auth.set-strict", "install", "tool.add"} {
		resp := svc.handleAdminRequest(context.Background(), req(action, adminKey))
		if resp == nil || resp.OK || resp.ErrorCode != ErrCodeServerFault {
			t.Fatalf("fault state must reject %s: %+v", action, resp)
		}
	}
	// Doctor is also a diagnostic, but per the fault policy only status and
	// auth.status are exempt; doctor still reports the fault as an error.
	if resp := svc.handleAdminRequest(context.Background(), req("doctor", adminKey)); resp == nil || resp.OK || resp.ErrorCode != ErrCodeServerFault {
		t.Fatalf("doctor in fault state: %+v", resp)
	}
}

func TestDoctorNoSlotsAndInvalidSlotErrors(t *testing.T) {
	svc, _, _ := openTestService(t, nil)
	rep := svc.Doctor()
	if rep.OK || len(rep.Issues) == 0 || !strings.Contains(rep.Issues[0], "no client slot") {
		t.Fatalf("doctor with no registered slots: %+v", rep)
	}
}
