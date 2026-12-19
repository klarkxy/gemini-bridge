package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallClientTokenDeployAndStrictMode(t *testing.T) {
	dir := t.TempDir()
	installDir := filepath.Join(dir, "install")
	configPath := testConfigPath(t, nil)
	src := writeFakeExe(t, GBExeName, "fake-gb-client-binary-v1")
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: installDir, verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	svc.gbSource = src

	dto, err := svc.InstallClient(false)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !dto.ClientInstalled || dto.ClientIdentityState != "ok" || !dto.TokenDeployed {
		t.Fatalf("unexpected auth dto: %+v", dto)
	}
	gotB, _ := os.ReadFile(filepath.Join(installDir, GBExeName))
	if string(gotB) != "fake-gb-client-binary-v1" {
		t.Fatal("installed gb.exe content mismatch")
	}
	tok1 := svc.currentDataToken()
	tokFile, _ := os.ReadFile(filepath.Join(installDir, GBTokenName))
	if strings.TrimSpace(string(tokFile)) != tok1 {
		t.Fatal("gb.token content mismatch")
	}
	if has, aerr := aclHasSID(filepath.Join(installDir, GBTokenName), AppContainerPackagesSID); aerr != nil || !has {
		t.Fatalf("token ACL missing AppContainer SID: has=%v err=%v", has, aerr)
	}
	if has, aerr := aclHasSID(filepath.Join(installDir, GBExeName), AppContainerPackagesSID); aerr != nil || !has {
		t.Fatalf("exe ACL missing AppContainer SID: has=%v err=%v", has, aerr)
	}
	cfg := svc.currentConfig()
	if len(cfg.Auth.Clients) != 1 {
		t.Fatalf("expected one registered client slot: %+v", cfg.Auth)
	}
	slot := cfg.Auth.Clients[0]
	if !strings.EqualFold(slot.Path, filepath.Join(installDir, GBExeName)) || slot.Identity == "" {
		t.Fatalf("client path/identity not recorded: %+v", cfg.Auth.Clients)
	}

	if _, err := svc.InstallClient(false); err != nil {
		t.Fatalf("reinstall: %v", err)
	}
	if svc.currentDataToken() != tok1 {
		t.Fatal("reinstall must not rotate token")
	}
	if _, err := os.Stat(filepath.Join(installDir, GBTokenName)); err != nil {
		t.Fatal("gb.token must stay deployed")
	}

	tok2, auth, err := svc.SetStrict(true)
	if err != nil {
		t.Fatalf("set strict: %v", err)
	}
	if !auth.Strict || tok2 == "" || tok2 == tok1 {
		t.Fatalf("strict mode must rotate token: strict=%v", auth.Strict)
	}
	if _, err := os.Stat(filepath.Join(installDir, GBTokenName)); !os.IsNotExist(err) {
		t.Fatal("gb.token must be removed in strict mode")
	}
	if svc.verifyDataToken(tok1) {
		t.Fatal("old token must be invalid after strict rotation")
	}
	if !svc.verifyDataToken(tok2) {
		t.Fatal("new token must verify")
	}

	if _, err := svc.InstallClient(false); err != nil {
		t.Fatalf("strict reinstall: %v", err)
	}
	if !svc.currentConfig().Auth.Strict {
		t.Fatal("reinstall must not silently disable strict mode")
	}
	if _, err := os.Stat(filepath.Join(installDir, GBTokenName)); !os.IsNotExist(err) {
		t.Fatal("strict reinstall must not deploy gb.token")
	}

	if _, _, err := svc.SetStrict(false); err != nil {
		t.Fatalf("disable strict: %v", err)
	}
	b, rerr := os.ReadFile(filepath.Join(installDir, GBTokenName))
	if rerr != nil || strings.TrimSpace(string(b)) != tok2 {
		t.Fatalf("gb.token not redeployed: %v", rerr)
	}

	tok3, _, err := svc.RotateToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(installDir, GBTokenName))
	if strings.TrimSpace(string(b)) != tok3 {
		t.Fatal("rotate must update gb.token")
	}
	if svc.verifyDataToken(tok2) {
		t.Fatal("old token must be invalid after rotate")
	}
}

func TestInstallRejectsShellWrapperSource(t *testing.T) {
	dir := t.TempDir()
	installDir := filepath.Join(dir, "install")
	configPath := testConfigPath(t, nil)
	src := writeFakeExe(t, "gb.cmd", "@echo off")
	svc, err := Open(Options{ConfigPath: configPath, InstallDir: installDir, verifier: &FakeVerifier{}})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Stop()
	svc.gbSource = src
	if _, err := svc.InstallClient(false); err == nil {
		t.Fatal("shell wrapper gb source must be rejected")
	}
}
