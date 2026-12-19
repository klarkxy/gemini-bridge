package bridge

import (
	"path/filepath"
	"strings"
	"testing"
)

func catalogByID(t *testing.T) map[string]PresetInfo {
	t.Helper()
	out := map[string]PresetInfo{}
	for _, info := range PresetCatalog() {
		if _, dup := out[info.ID]; dup {
			t.Fatalf("duplicate preset catalog id %q", info.ID)
		}
		out[info.ID] = info
	}
	return out
}

func TestPresetCatalogCompleteAndImmutable(t *testing.T) {
	want := []string{
		"gh", "glab", "margo", "git",
		"docker", "wrangler", "cf", "kubectl", "cloudflared", "helm", "terraform", "tofu", "aws", "az", "gcloud", "tailscale", "rclone",
		"go", "cargo", "ruff", "uv",
		"rg", "fd", "jq", "yq", "curl", "sqlite3", "psql", "ffprobe", "ffmpeg",
	}
	catalog := PresetCatalog()
	if len(catalog) != len(want) {
		t.Fatalf("catalog has %d entries, want %d", len(catalog), len(want))
	}
	names := PresetNames()
	if len(names) != len(want) {
		t.Fatalf("PresetNames has %d entries, want %d", len(names), len(want))
	}
	singleIDs := map[string]bool{
		"rg": true, "fd": true, "jq": true, "yq": true, "curl": true,
		"sqlite3": true, "psql": true, "ffprobe": true, "ffmpeg": true,
	}
	seen := map[string]bool{}
	for i, info := range catalog {
		if info.ID != want[i] || names[i] != want[i] {
			t.Fatalf("catalog[%d]=%q names[%d]=%q, want %q", i, info.ID, i, names[i], want[i])
		}
		seen[info.ID] = true
		if info.Category == "" || info.Description == "" {
			t.Fatalf("preset %q missing category/description", info.ID)
		}
		if info.SingleCommand != singleIDs[info.ID] {
			t.Fatalf("preset %q single_command=%v, want %v", info.ID, info.SingleCommand, singleIDs[info.ID])
		}
		if info.SingleCommand {
			if len(info.DefaultCandidates) != 0 {
				t.Fatalf("single-command preset %q should not list candidates", info.ID)
			}
		} else if len(info.DefaultCandidates) == 0 {
			t.Fatalf("multi-command preset %q must list candidates", info.ID)
		}
		raw, ok := GetPreset(info.ID)
		if !ok || raw.ID != info.ID || raw.Category != info.Category || raw.SingleCommand != info.SingleCommand {
			t.Fatalf("GetPreset(%q) mismatch: %+v", info.ID, raw)
		}
	}
	for _, id := range want {
		if !seen[id] {
			t.Fatalf("missing preset %q", id)
		}
	}

	// Hard deny metadata is exposed for all locked presets.
	byID := catalogByID(t)
	for _, id := range []string{"glab", "cloudflared", "helm", "terraform", "tofu", "aws", "az", "gcloud", "tailscale", "go", "cargo", "uv", "rclone"} {
		if len(byID[id].HardDenyPaths) == 0 {
			t.Fatalf("preset %q should expose hard deny paths", id)
		}
	}
	for _, id := range []string{"glab", "helm", "tailscale", "go", "cargo", "rg", "fd", "curl", "sqlite3"} {
		if len(byID[id].HardDenyFlags) == 0 {
			t.Fatalf("preset %q should expose hard deny flags", id)
		}
	}

	// The catalog must be an immutable copy.
	before := catalogByID(t)
	cat := PresetCatalog()
	for i := range cat {
		if len(cat[i].DefaultCandidates) > 0 {
			cat[i].DefaultCandidates[0][0] = "mutated"
			cat[i].DefaultCandidates = append(cat[i].DefaultCandidates, []string{"extra"})
		}
		if len(cat[i].HardDenyPaths) > 0 {
			cat[i].HardDenyPaths[0][0] = "mutated"
			cat[i].HardDenyPaths = append(cat[i].HardDenyPaths, []string{"extra"})
		}
		if len(cat[i].HardDenyFlags) > 0 {
			cat[i].HardDenyFlags[0] = "mutated"
			cat[i].HardDenyFlags = append(cat[i].HardDenyFlags, "--extra")
		}
	}
	after := catalogByID(t)
	for id, b := range before {
		a := after[id]
		if len(a.DefaultCandidates) != len(b.DefaultCandidates) ||
			(len(a.DefaultCandidates) > 0 && (len(a.DefaultCandidates[0]) != len(b.DefaultCandidates[0]) || a.DefaultCandidates[0][0] != b.DefaultCandidates[0][0])) {
			t.Fatalf("catalog candidates mutated for %q", id)
		}
		if len(a.HardDenyPaths) != len(b.HardDenyPaths) ||
			(len(a.HardDenyPaths) > 0 && (len(a.HardDenyPaths[0]) != len(b.HardDenyPaths[0]) || a.HardDenyPaths[0][0] != b.HardDenyPaths[0][0])) {
			t.Fatalf("catalog hard deny paths mutated for %q", id)
		}
		if strings.Join(a.HardDenyFlags, ",") != strings.Join(b.HardDenyFlags, ",") {
			t.Fatalf("catalog hard deny flags mutated for %q", id)
		}
	}
	names = PresetNames()
	names[0] = "mutated"
	if PresetNames()[0] != "gh" {
		t.Fatal("PresetNames must return a copy")
	}
}

func TestAddToolInheritsSingleCommandPreset(t *testing.T) {
	e := newPolicyEnv(t)
	dto, err := e.svc.AddTool(ToolAddRequest{ID: "curl", Executable: e.exe, Preset: "curl"})
	if err != nil {
		t.Fatal(err)
	}
	if !dto.SingleCommand {
		t.Fatal("single-command preset must force SingleCommand")
	}
	if len(dto.Rules) != 1 || len(dto.Rules[0].Path) != 0 || dto.Rules[0].Policy != PolicyDeny {
		t.Fatalf("single-command preset rules: %+v", dto.Rules)
	}
	e.enable(t, "curl")
	// Default deny: never auto-authorized.
	if v := e.eval(t, "curl", []string{"https://example.com"}, e.root); v.Decision != PolicyDeny {
		t.Fatalf("default deny expected: %+v", v)
	}
	e.policy(t, "curl", nil, PolicyAllow)
	if v := e.eval(t, "curl", []string{"https://example.com"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("allowed curl: %+v", v)
	}
	// Non-single preset keeps multi-command mode.
	dto2, err := e.svc.AddTool(ToolAddRequest{ID: "glab", Executable: e.exe, Preset: "glab"})
	if err != nil {
		t.Fatal(err)
	}
	if dto2.SingleCommand {
		t.Fatal("multi-command preset must not force SingleCommand")
	}
}

func pickAllowedCandidate(t *testing.T, preset Preset) []string {
	t.Helper()
	for _, c := range preset.Commands {
		if _, hard := preset.HardDenyPathReason(c); hard {
			continue
		}
		return append([]string{}, c...)
	}
	t.Fatalf("preset %q has no usable candidate", preset.ID)
	return nil
}

func TestAllPresetHardDenyPathsAndLock(t *testing.T) {
	e := newPolicyEnv(t)
	for _, info := range PresetCatalog() {
		if len(info.HardDenyPaths) == 0 {
			continue
		}
		e.addTool(t, info.ID, info.ID, false)
		e.enable(t, info.ID)
		preset, ok := GetPreset(info.ID)
		if !ok {
			t.Fatalf("preset %q missing", info.ID)
		}
		for _, hd := range info.HardDenyPaths {
			v := e.eval(t, info.ID, hd, e.root)
			if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeHardDenied || !v.HardDenied {
				t.Fatalf("preset %s hard path %v: %+v", info.ID, hd, v)
			}
			if err := e.svc.SetToolPolicy(info.ID, hd, PolicyAllow); err == nil || !strings.Contains(err.Error(), ErrCodeHardDeniedLocked) {
				t.Fatalf("preset %s hard path %v must be locked: %v", info.ID, hd, err)
			}
		}
		// A normal candidate stays usable and default deny until explicitly allowed.
		if len(preset.Commands) > 0 {
			cand := pickAllowedCandidate(t, preset)
			if v := e.eval(t, info.ID, cand, e.root); v.ErrorCode == ErrCodeHardDenied {
				t.Fatalf("preset %s candidate %v wrongly hard denied: %+v", info.ID, cand, v)
			}
			e.policy(t, info.ID, cand, PolicyAllow)
			if v := e.eval(t, info.ID, cand, e.root); v.Decision != PolicyAllow {
				t.Fatalf("preset %s candidate %v should be allowed after policy: %+v", info.ID, cand, v)
			}
		}
	}
}

func TestAllPresetHardDenyFlagsAndVariants(t *testing.T) {
	e := newPolicyEnv(t)
	for _, info := range PresetCatalog() {
		if len(info.HardDenyFlags) == 0 {
			continue
		}
		preset, ok := GetPreset(info.ID)
		if !ok {
			t.Fatalf("preset %q missing", info.ID)
		}
		e.addTool(t, info.ID, info.ID, false)
		e.enable(t, info.ID)
		var prefix []string
		if info.SingleCommand {
			e.policy(t, info.ID, nil, PolicyAllow)
		} else {
			prefix = pickAllowedCandidate(t, preset)
			e.policy(t, info.ID, prefix, PolicyAllow)
			if v := e.eval(t, info.ID, prefix, e.root); v.Decision != PolicyAllow {
				t.Fatalf("preset %s candidate %v should be allowed: %+v", info.ID, prefix, v)
			}
		}
		for _, flag := range info.HardDenyFlags {
			variants := [][]string{{flag}}
			switch {
			case strings.HasPrefix(flag, "--"):
				variants = append(variants, []string{flag + "=x"})
			case len(flag) > 2:
				// Single-dash long flags accept both single and double dash forms.
				variants = append(variants, []string{flag + "=x"}, []string{"-" + flag}, []string{"-" + flag + "=x"})
			}
			for _, variant := range variants {
				argv := append(append([]string{}, prefix...), variant...)
				v := e.eval(t, info.ID, argv, e.root)
				if v.Decision != PolicyDeny || (v.ErrorCode != ErrCodeDenyFlag && v.ErrorCode != ErrCodeHardDenied) {
					t.Fatalf("preset %s flag variant %v: %+v", info.ID, variant, v)
				}
				if !v.HardDenied {
					t.Fatalf("preset %s flag variant %v must be hard denied: %+v", info.ID, variant, v)
				}
			}
		}
	}
}

func TestNewPresetsSpecificRules(t *testing.T) {
	e := newPolicyEnv(t)
	outside := t.TempDir()

	// glab
	e.addTool(t, "glab", "glab", false)
	e.policy(t, "glab", []string{"mr", "list"}, PolicyAllow)
	e.enable(t, "glab")
	for _, argv := range [][]string{
		{"auth", "login"}, {"config", "get", "token"}, {"token", "x"}, {"ssh-key", "list"},
		{"gpg-key", "list"}, {"variable", "list"},
	} {
		if v := e.eval(t, "glab", argv, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("glab %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "glab", []string{"mr", "list", "--token", "x"}, e.root); v.ErrorCode != ErrCodeDenyFlag {
		t.Fatalf("glab --token: %+v", v)
	}
	if v := e.eval(t, "glab", []string{"mr", "list"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("glab mr list: %+v", v)
	}

	// cloudflared
	e.addTool(t, "cloudflared", "cloudflared", false)
	e.policy(t, "cloudflared", []string{"tunnel", "list"}, PolicyAllow)
	e.enable(t, "cloudflared")
	for _, argv := range [][]string{
		{"tunnel", "token", "x"}, {"tunnel", "login"}, {"service", "install"}, {"access", "login"}, {"update"},
	} {
		if v := e.eval(t, "cloudflared", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("cloudflared %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "cloudflared", []string{"tunnel", "list"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("cloudflared tunnel list: %+v", v)
	}

	// helm
	e.addTool(t, "helm", "helm", false)
	e.policy(t, "helm", []string{"list"}, PolicyAllow)
	e.enable(t, "helm")
	for _, argv := range [][]string{{"plugin", "list"}, {"registry", "login"}, {"uninstall", "x"}, {"rollback", "x"}} {
		if v := e.eval(t, "helm", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("helm %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"list", "--kubeconfig", "x"}, {"list", "--kube-token=abc"},
	} {
		if v := e.eval(t, "helm", argv, e.root); v.ErrorCode != ErrCodeDenyFlag {
			t.Fatalf("helm %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "helm", []string{"list"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("helm list: %+v", v)
	}

	// terraform and tofu
	for _, id := range []string{"terraform", "tofu"} {
		e.addTool(t, id, id, false)
		e.policy(t, id, []string{"plan"}, PolicyAllow)
		e.enable(t, id)
		for _, argv := range [][]string{
			{"console"}, {"force-unlock", "x"}, {"state", "pull"}, {"state", "push"}, {"login"}, {"logout"},
		} {
			if v := e.eval(t, id, argv, e.root); v.ErrorCode != ErrCodeHardDenied {
				t.Fatalf("%s %v: %+v", id, argv, v)
			}
		}
		if v := e.eval(t, id, []string{"plan", "-chdir=" + outside}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("%s -chdir outside: %+v", id, v)
		}
		if v := e.eval(t, id, []string{"plan", "-chdir", outside}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("%s -chdir outside (separate): %+v", id, v)
		}
		if v := e.eval(t, id, []string{"plan", "-var-file", filepath.Join(outside, "x.tfvars")}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("%s -var-file outside: %+v", id, v)
		}
		if v := e.eval(t, id, []string{"plan", "-chdir=" + e.root}, e.root); v.Decision != PolicyAllow {
			t.Fatalf("%s -chdir inside: %+v", id, v)
		}
		if v := e.eval(t, id, []string{"state", "list"}, e.root); v.Decision != PolicyDeny || v.ErrorCode == ErrCodeHardDenied {
			t.Fatalf("%s state list default deny: %+v", id, v)
		}
	}

	// aws / az / gcloud / tailscale
	e.addTool(t, "aws", "aws", false)
	e.policy(t, "aws", []string{"s3", "ls"}, PolicyAllow)
	e.enable(t, "aws")
	for _, argv := range [][]string{
		{"configure"}, {"sts", "get-caller-identity"}, {"iam", "list-users"}, {"secretsmanager", "list-secrets"},
		{"ssm", "get-parameter"}, {"sso", "login"}, {"login"},
	} {
		if v := e.eval(t, "aws", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("aws %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "aws", []string{"s3", "ls"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("aws s3 ls: %+v", v)
	}

	e.addTool(t, "az", "az", false)
	e.policy(t, "az", []string{"account", "show"}, PolicyAllow)
	e.enable(t, "az")
	for _, argv := range [][]string{
		{"login"}, {"logout"}, {"account", "get-access-token"}, {"keyvault", "secret", "list"},
		{"ad", "user", "list"}, {"role", "assignment", "list"}, {"config"},
	} {
		if v := e.eval(t, "az", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("az %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "az", []string{"account", "show"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("az account show: %+v", v)
	}

	e.addTool(t, "gcloud", "gcloud", false)
	e.policy(t, "gcloud", []string{"version"}, PolicyAllow)
	e.enable(t, "gcloud")
	for _, argv := range [][]string{
		{"auth", "list"}, {"iam", "service-accounts", "list"}, {"secrets", "list"},
		{"config", "list"}, {"init"},
	} {
		if v := e.eval(t, "gcloud", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("gcloud %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "gcloud", []string{"version"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("gcloud version: %+v", v)
	}

	e.addTool(t, "tailscale", "tailscale", false)
	e.policy(t, "tailscale", []string{"status"}, PolicyAllow)
	e.enable(t, "tailscale")
	for _, argv := range [][]string{
		{"up"}, {"down"}, {"set", "--hostname", "x"}, {"login"}, {"logout"},
		{"ssh", "host"}, {"cert", "x"}, {"funnel", "x"}, {"serve", "x"},
	} {
		if v := e.eval(t, "tailscale", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("tailscale %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"status", "--authkey", "tskey"}, {"status", "--auth-key=x"},
	} {
		if v := e.eval(t, "tailscale", argv, e.root); v.ErrorCode != ErrCodeDenyFlag {
			t.Fatalf("tailscale %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "tailscale", []string{"status"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("tailscale status: %+v", v)
	}

	// margo
	e.addTool(t, "margo", "margo", false)
	e.enable(t, "margo")
	for _, argv := range [][]string{{"review"}, {"pr"}} {
		if v := e.eval(t, "margo", argv, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodePolicyDenied {
			t.Fatalf("margo %v default deny: %+v", argv, v)
		}
	}
	e.policy(t, "margo", []string{"review"}, PolicyAllow)
	if v := e.eval(t, "margo", []string{"review"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("margo review: %+v", v)
	}
}

func TestGoCargoRuffUvRclonePresets(t *testing.T) {
	e := newPolicyEnv(t)
	outside := t.TempDir()

	// go
	e.addTool(t, "go", "go", false)
	e.policy(t, "go", []string{"test"}, PolicyAllow)
	e.policy(t, "go", []string{"build"}, PolicyAllow)
	e.policy(t, "go", []string{"mod", "tidy"}, PolicyAllow)
	e.enable(t, "go")
	for _, argv := range [][]string{
		{"run", "."}, {"generate", "./..."}, {"install", "pkg"}, {"tool", "x"}, {"env"},
	} {
		if v := e.eval(t, "go", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("go %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"test", "-exec", "evil"}, {"test", "-exec=evil"}, {"test", "--exec=evil"},
		{"test", "-toolexec", "evil"}, {"build", "-toolexec=evil"},
		{"test", "-overlay", "x.json"}, {"test", "-overlay=x.json"}, {"test", "--overlay=x.json"},
	} {
		v := e.eval(t, "go", argv, e.root)
		if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeDenyFlag || !v.HardDenied {
			t.Fatalf("go %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "go", []string{"test", "./..."}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("go test: %+v", v)
	}
	if v := e.eval(t, "go", []string{"mod", "tidy"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("go mod tidy: %+v", v)
	}
	if v := e.eval(t, "go", []string{"build", "-o", filepath.Join(outside, "x.exe")}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("go -o outside: %+v", v)
	}
	if v := e.eval(t, "go", []string{"build", "-o", filepath.Join(e.root, "x.exe")}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("go -o inside: %+v", v)
	}
	if v := e.eval(t, "go", []string{"test", "-C", outside}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("go -C outside: %+v", v)
	}

	// cargo
	e.addTool(t, "cargo", "cargo", false)
	e.policy(t, "cargo", []string{"check"}, PolicyAllow)
	e.enable(t, "cargo")
	for _, argv := range [][]string{
		{"install", "x"}, {"publish"}, {"login"}, {"logout"}, {"run"},
	} {
		if v := e.eval(t, "cargo", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("cargo %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"check", "--config", "x=y"}, {"check", "--config=x=y"},
	} {
		if v := e.eval(t, "cargo", argv, e.root); v.ErrorCode != ErrCodeDenyFlag {
			t.Fatalf("cargo %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "cargo", []string{"check", "--manifest-path", filepath.Join(outside, "Cargo.toml")}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("cargo --manifest-path outside: %+v", v)
	}
	if v := e.eval(t, "cargo", []string{"check", "--target-dir", filepath.Join(outside, "target")}, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
		t.Fatalf("cargo --target-dir outside: %+v", v)
	}
	if v := e.eval(t, "cargo", []string{"check", "--manifest-path", filepath.Join(e.root, "Cargo.toml")}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("cargo check inside: %+v", v)
	}

	// ruff
	e.addTool(t, "ruff", "ruff", false)
	e.policy(t, "ruff", []string{"check"}, PolicyAllow)
	e.enable(t, "ruff")
	for _, argv := range [][]string{
		{"check", "--config", filepath.Join(outside, "ruff.toml")},
		{"check", "--config=" + filepath.Join(outside, "ruff.toml")},
		{"check", "--cache-dir", filepath.Join(outside, "cache")},
	} {
		if v := e.eval(t, "ruff", argv, e.root); v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("ruff %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "ruff", []string{"check", "--config", filepath.Join(e.root, "ruff.toml")}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("ruff --config inside: %+v", v)
	}
	if v := e.eval(t, "ruff", []string{"check", "--config", filepath.Join(e.root, "missing.toml")}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("ruff --config inside nonexistent: %+v", v)
	}

	// uv
	e.addTool(t, "uv", "uv", false)
	e.policy(t, "uv", []string{"pip", "list"}, PolicyAllow)
	e.enable(t, "uv")
	for _, argv := range [][]string{
		{"run", "x"}, {"tool", "list"}, {"x", "ruff"}, {"auth", "login"}, {"publish"}, {"self", "update"},
	} {
		if v := e.eval(t, "uv", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("uv %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "uv", []string{"pip", "list"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("uv pip list: %+v", v)
	}

	// rclone
	e.addTool(t, "rclone", "rclone", false)
	e.policy(t, "rclone", []string{"ls"}, PolicyAllow)
	e.enable(t, "rclone")
	for _, argv := range [][]string{
		{"config"}, {"authorize", "s3"}, {"selfupdate"}, {"serve", "http"}, {"mount", "a", "b"},
		{"nfsmount", "a", "b"}, {"rcd"}, {"rc", "list"},
	} {
		if v := e.eval(t, "rclone", argv, e.root); v.ErrorCode != ErrCodeHardDenied {
			t.Fatalf("rclone %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"ls", "remote:", "--config", "x"}, {"ls", "remote:", "--config=x"},
	} {
		if v := e.eval(t, "rclone", argv, e.root); v.ErrorCode != ErrCodeDenyFlag {
			t.Fatalf("rclone %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "rclone", []string{"ls", "remote:"}, e.root); v.Decision != PolicyAllow {
		t.Fatalf("rclone ls: %+v", v)
	}
}

func TestCurlPresetSchemeSSRFAndPathGuards(t *testing.T) {
	e := newPolicyEnv(t)
	outside := t.TempDir()
	e.addTool(t, "curl", "curl", false)
	e.policy(t, "curl", nil, PolicyAllow)
	e.enable(t, "curl")

	allowed := [][]string{
		{"https://example.com"},
		{"http://example.com/path?q=1"},
		{"-sSL", "https://example.com"},
		{"--url", "https://example.com"},
		{"-o", filepath.Join(e.root, "out.txt"), "https://example.com"},
		{"-o", "-", "https://example.com"},
		{"-d", "@" + filepath.Join(e.root, "body.json"), "https://example.com"},
		{"--data-binary=@" + filepath.Join(e.root, "body.json"), "https://example.com"},
		{"-F", "file=@" + filepath.Join(e.root, "up.bin"), "https://example.com"},
		{"-H", "X-Test: 1", "https://example.com"},
		{"-X", "POST", "https://example.com"},
		{"https://example.com/with/path?user=u"},
		{"http://example.com@example.org/"},
	}
	for _, argv := range allowed {
		if v := e.eval(t, "curl", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("curl allowed %v: %+v", argv, v)
		}
	}

	hardDeniedURLs := []string{
		"file:///C:/Windows/win.ini",
		"gopher://127.0.0.1:70/",
		"ftp://example.com/x",
		"dict://example.com/",
		"data:text/plain,hi",
		"http://localhost:8080/",
		"http://localhost./",
		"http://LOCALHOST/",
		"http://sub.localhost/",
		"http://127.0.0.1/",
		"http://127.1/",
		"http://2130706433/",
		"http://0x7f000001/",
		"http://0177.0.0.1/",
		"http://0x7f.0.0.1/",
		"http://10.0.0.1/",
		"http://172.16.0.1/",
		"http://172.31.255.255/",
		"http://192.168.1.1/",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.200/latest/meta-data/",
		"http://100.64.0.1/",
		"http://0.0.0.0/",
		"http://[::1]/",
		"http://[::ffff:127.0.0.1]/",
		"http://[::ffff:7f00:1]/",
		"http://[0:0:0:0:0:ffff:10.0.0.1]/",
		"http://[fd00:ec2::254]/",
		"http://[fc00::1]/",
		"http://[fe80::1]/",
		"http://metadata.google.internal/",
		"http://metadata.goog/",
		"http://user@127.0.0.1/",
		"http://example.com@127.0.0.1/",
	}
	for _, u := range hardDeniedURLs {
		for _, argv := range [][]string{{u}, {"--url", u}, {"-sS", u}} {
			v := e.eval(t, "curl", argv, e.root)
			if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeHardDenied || !v.HardDenied {
				t.Fatalf("curl SSRF %v: %+v", argv, v)
			}
		}
	}
	for _, argv := range [][]string{
		{"example.com"},
		{"http://"},
		{"https://"},
		{"http://exa mple.com/"},
	} {
		v := e.eval(t, "curl", argv, e.root)
		if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeInvalidArguments {
			t.Fatalf("curl invalid URL %v: %+v", argv, v)
		}
	}

	deniedFlags := [][]string{
		{"-K", "cfg"}, {"--config", "cfg"}, {"--config=cfg"},
		{"-n", "https://example.com"}, {"--netrc", "https://example.com"},
		{"--netrc-file", "file", "https://example.com"}, {"--netrc-optional", "https://example.com"},
		{"-x", "http://proxy", "https://example.com"}, {"--proxy", "http://proxy", "https://example.com"},
		{"--connect-to", "a:1:b:2", "https://example.com"},
		{"--resolve", "example.com:443:127.0.0.1", "https://example.com"},
		{"--unix-socket", "x.sock", "https://example.com"},
		{"-sK", "cfg"},
	}
	for _, argv := range deniedFlags {
		v := e.eval(t, "curl", argv, e.root)
		if v.Decision != PolicyDeny || (v.ErrorCode != ErrCodeDenyFlag && v.ErrorCode != ErrCodeHardDenied) {
			t.Fatalf("curl denied flag %v: %+v", argv, v)
		}
	}

	outsidePath := filepath.Join(outside, "secret.txt")
	outsideArgs := [][]string{
		{"-o", outsidePath, "https://example.com"},
		{"--output=" + outsidePath, "https://example.com"},
		{fmtPathFlag("-o", outsidePath), "https://example.com"},
		{"-T", outsidePath, "https://example.com"},
		{"--upload-file", outsidePath, "https://example.com"},
		{"-d", "@" + outsidePath, "https://example.com"},
		{"--data-binary=@" + outsidePath, "https://example.com"},
		{"-F", "file=@" + outsidePath, "https://example.com"},
		{"-F", "file=<" + outsidePath, "https://example.com"},
		{"--data-urlencode", "x@" + outsidePath, "https://example.com"},
		{"-D", outsidePath, "https://example.com"},
		{"-c", outsidePath, "https://example.com"},
		{"--trace", outsidePath, "https://example.com"},
		{"--stderr", outsidePath, "https://example.com"},
	}
	for _, argv := range outsideArgs {
		v := e.eval(t, "curl", argv, e.root)
		if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("curl outside path %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "curl", []string{"--frobnicate", "https://example.com"}, e.root); v.ErrorCode != ErrCodeInvalidArguments {
		t.Fatalf("curl unknown flag: %+v", v)
	}
}

func fmtPathFlag(flag, path string) string { return flag + path }

func toolIsSingle(t *testing.T, svc *Service, id string) bool {
	t.Helper()
	dto, err := svc.InspectTool(id)
	if err != nil {
		t.Fatalf("inspect tool %s: %v", id, err)
	}
	return dto.SingleCommand
}

func TestJqYqSqlite3PsqlFfPresets(t *testing.T) {
	e := newPolicyEnv(t)
	outside := t.TempDir()

	// jq and yq
	for _, id := range []string{"jq", "yq"} {
		e.addTool(t, id, id, false)
		if !toolIsSingle(t, e.svc, id) {
			t.Fatalf("%s must inherit single-command mode", id)
		}
		e.policy(t, id, nil, PolicyAllow)
		e.enable(t, id)
		inside := filepath.Join(e.root, "filter.jq")
		for _, argv := range [][]string{
			{"."},
			{"-f", inside},
			{"--from-file=" + inside},
			{"--rawfile", "x", inside},
			{"--slurpfile", "x", inside},
			{"-L", e.root},
		} {
			if v := e.eval(t, id, argv, e.root); v.Decision != PolicyAllow {
				t.Fatalf("%s allowed %v: %+v", id, argv, v)
			}
		}
		out := filepath.Join(outside, "x.jq")
		for _, argv := range [][]string{
			{"-f", out}, {"--from-file=" + out}, {"--rawfile", "x", out},
			{"--slurpfile", "x", out}, {"--argfile", "x", out}, {"-L", outside},
		} {
			if v := e.eval(t, id, argv, e.root); v.Decision != PolicyDeny || v.ErrorCode != ErrCodeWorkspaceOutside {
				t.Fatalf("%s outside %v: %+v", id, argv, v)
			}
		}
	}

	// sqlite3
	e.addTool(t, "sqlite3", "sqlite3", false)
	if !toolIsSingle(t, e.svc, "sqlite3") {
		t.Fatal("sqlite3 must inherit single-command mode")
	}
	e.policy(t, "sqlite3", nil, PolicyAllow)
	e.enable(t, "sqlite3")
	for _, argv := range [][]string{
		{":memory:", "SELECT 1"},
		{filepath.Join(e.root, "db.sqlite"), "SELECT 1"},
		{"db.sqlite"},
		{"-readonly", "db.sqlite", "SELECT 1"},
		{"-separator", ",", "db.sqlite", "SELECT 1"},
	} {
		if v := e.eval(t, "sqlite3", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("sqlite3 allowed %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"-init", "x.sql", "db.sqlite"}, {"-init=x.sql", "db.sqlite"},
		{"-cmd", ".shell calc", "db.sqlite"}, {"-cmd=.shell calc", "db.sqlite"},
	} {
		v := e.eval(t, "sqlite3", argv, e.root)
		if v.Decision != PolicyDeny || (v.ErrorCode != ErrCodeDenyFlag && v.ErrorCode != ErrCodeHardDenied) {
			t.Fatalf("sqlite3 denied flag %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{".shell calc"}, {"db.sqlite", ".system calc"}, {"db.sqlite", ".SHELL calc"},
		{"db.sqlite", ".load ext"}, {"db.sqlite", ".output x"}, {"db.sqlite", ".read x"},
		{"db.sqlite", ".import x t"}, {"db.sqlite", ".backup x"}, {"db.sqlite", ".restore x"},
		{"db.sqlite", "SELECT 1; .shell calc"},
	} {
		v := e.eval(t, "sqlite3", argv, e.root)
		if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeHardDenied || !v.HardDenied {
			t.Fatalf("sqlite3 dot command %v: %+v", argv, v)
		}
	}
	dbOutside := filepath.Join(outside, "db.sqlite")
	for _, argv := range [][]string{
		{dbOutside, "SELECT 1"}, {"-separator", ",", dbOutside, "SELECT 1"},
		{"file:" + dbOutside, "SELECT 1"},
	} {
		v := e.eval(t, "sqlite3", argv, e.root)
		if v.Decision != PolicyDeny || (v.ErrorCode != ErrCodeWorkspaceOutside && v.ErrorCode != ErrCodeInvalidArguments) {
			t.Fatalf("sqlite3 outside %v: %+v", argv, v)
		}
	}
	if v := e.eval(t, "sqlite3", []string{"-bogus", "db.sqlite"}, e.root); v.ErrorCode != ErrCodeInvalidArguments {
		t.Fatalf("sqlite3 unknown flag: %+v", v)
	}

	// psql
	e.addTool(t, "psql", "psql", false)
	if !toolIsSingle(t, e.svc, "psql") {
		t.Fatal("psql must inherit single-command mode")
	}
	e.policy(t, "psql", nil, PolicyAllow)
	e.enable(t, "psql")
	for _, argv := range [][]string{
		{"-c", "select 1"},
		{"-f", filepath.Join(e.root, "q.sql")},
		{"--file=" + filepath.Join(e.root, "q.sql")},
	} {
		if v := e.eval(t, "psql", argv, e.root); v.Decision != PolicyAllow {
			t.Fatalf("psql allowed %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"-c", `\! id`}, {"-c", `\i /etc/passwd`}, {"-c", `\o /tmp/x`},
		{"-c", `\copy t from '/etc/passwd'`}, {`\i file.sql`}, {`\o out.txt`},
	} {
		v := e.eval(t, "psql", argv, e.root)
		if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeHardDenied || !v.HardDenied {
			t.Fatalf("psql meta command %v: %+v", argv, v)
		}
	}
	for _, argv := range [][]string{
		{"-f", filepath.Join(outside, "q.sql")},
		{"--file=" + filepath.Join(outside, "q.sql")},
		{"-o", filepath.Join(outside, "out.txt"), "-c", "select 1"},
		{"-L", filepath.Join(outside, "log.txt"), "-c", "select 1"},
	} {
		v := e.eval(t, "psql", argv, e.root)
		if v.ErrorCode != ErrCodeWorkspaceOutside {
			t.Fatalf("psql outside %v: %+v", argv, v)
		}
	}

	// ffprobe and ffmpeg
	for _, id := range []string{"ffprobe", "ffmpeg"} {
		e.addTool(t, id, id, false)
		e.policy(t, id, nil, PolicyAllow)
		e.enable(t, id)
		for _, argv := range [][]string{
			{"-i", "input.mp4"},
			{"-i", filepath.Join(e.root, "in.mp4")},
			{"-i", "in.mp4", filepath.Join(e.root, "out.mp4")},
			{"-f", "mp4", "-i", "in.mp4"},
			{"-vf", "scale=1280:720", "-i", "in.mp4"},
		} {
			if v := e.eval(t, id, argv, e.root); v.Decision != PolicyAllow {
				t.Fatalf("%s allowed %v: %+v", id, argv, v)
			}
		}
		for _, argv := range [][]string{
			{"concat:a.mp3|b.mp3"}, {"pipe:0"}, {"http://example.com/a.mp3"},
			{"https://example.com/a.mp3"}, {"tcp://1.2.3.4:80"}, {"udp://1.2.3.4:80"},
			{"-i", "rtmp://example.com/live"}, {"-i", "file:///etc/passwd"},
			{"-i", "subfile:in.mp4"}, {"-i", "cache:in.mp4"}, {"-f", "concat", "-i", "list.txt"},
			{"-i", "in.mp4", "-vf", "movie=http://evil/x"},
		} {
			v := e.eval(t, id, argv, e.root)
			if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeHardDenied || !v.HardDenied {
				t.Fatalf("%s protocol %v: %+v", id, argv, v)
			}
		}
		for _, argv := range [][]string{
			{"-i", filepath.Join(outside, "in.mp4")},
			{"-i", "in.mp4", filepath.Join(outside, "out.mp4")},
			{"-i", "..\\..\\outside.mp4"},
		} {
			v := e.eval(t, id, argv, e.root)
			if v.Decision != PolicyDeny || v.ErrorCode != ErrCodeWorkspaceOutside {
				t.Fatalf("%s outside path %v: %+v", id, argv, v)
			}
		}
	}
}
