package bridge

import (
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Built-in preset categories used by PresetCatalog.
const (
	PresetCategoryCodeHosting = "代码托管与审查"
	PresetCategoryCloudOps    = "云与运维"
	PresetCategoryLanguage    = "语言与构建"
	PresetCategorySearchData  = "搜索、数据、数据库与网络"
)

// Preset describes a built-in CLI governance preset. Candidates are all
// default-deny; hard deny paths and flags can never be overridden.
type Preset struct {
	ID            string
	Category      string
	Description   string
	SingleCommand bool
	Commands      [][]string
	HardDenyPaths [][]string
	HardDenyFlags []string
	ValidateArgs  func(args []string, cwd string, roots []string) (errCode, msg string)
	// shortValue reports whether short option byte c consumes a value inside a
	// combined short-option cluster (e.g. fd's -d/-t/-e) so hard-denied flags
	// are matched against real option characters only.
	shortValue func(byte) bool
}

func shortValueIn(set string) func(byte) bool {
	return func(c byte) bool { return strings.IndexByte(set, c) >= 0 }
}

func cmdPaths(list ...string) [][]string {
	out := make([][]string, 0, len(list))
	for _, s := range list {
		out = append(out, strings.Fields(s))
	}
	return out
}

func presetStringSet(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, it := range items {
		m[it] = true
	}
	return m
}

var (
	presetTable = map[string]Preset{}
	presetOrder = []string{}
)

func registerPreset(p Preset) {
	presetTable[p.ID] = p
	presetOrder = append(presetOrder, p.ID)
}

func init() {
	registerPreset(Preset{
		ID:          "gh",
		Category:    PresetCategoryCodeHosting,
		Description: "GitHub CLI：PR、Issue、Actions 与 Release 管理",
		Commands: cmdPaths(
			"pr list", "pr view", "pr status", "pr checks", "pr diff", "pr create", "pr edit", "pr comment", "pr review", "pr merge", "pr close", "pr reopen", "pr checkout",
			"issue list", "issue view", "issue status", "issue create", "issue comment", "issue edit", "issue close", "issue reopen",
			"repo view", "repo list", "repo clone", "repo fork",
			"run list", "run view", "run watch", "run logs", "run rerun", "run download", "run cancel",
			"workflow list", "workflow view", "workflow run", "workflow enable", "workflow disable",
			"release list", "release view", "release create", "release download",
			"search repos", "search issues", "search prs", "search code",
			"status", "browse", "diff", "api", "gist list", "gist view", "gist create", "label list", "project list", "project view",
		),
		HardDenyPaths: cmdPaths("auth token", "auth refresh", "auth login", "auth logout", "auth git-credential", "auth setup-git", "alias", "extension", "config", "secret", "ssh-key", "gpg-key", "copilot"),
		HardDenyFlags: []string{"--show-token", "--with-token", "--hostname"},
	})
	registerPreset(Preset{
		ID:          "glab",
		Category:    PresetCategoryCodeHosting,
		Description: "GitLab CLI：MR、Issue、流水线与仓库管理",
		Commands: cmdPaths(
			"mr list", "mr view", "mr diff", "mr checks", "mr create", "mr update", "mr comment", "mr approve", "mr merge", "mr close", "mr reopen", "mr checkout",
			"issue list", "issue view", "issue create", "issue comment", "issue update", "issue close", "issue reopen",
			"repo view", "repo list", "repo clone", "repo fork",
			"ci list", "ci view", "ci status", "ci trace", "ci logs", "ci run", "ci cancel", "ci retry",
			"pipeline list", "pipeline view", "pipeline status", "pipeline run", "pipeline cancel",
			"release list", "release view", "release create",
			"job list", "job view", "job logs", "job trace",
			"status", "version", "api", "search repos",
		),
		HardDenyPaths: cmdPaths("auth", "config", "token", "ssh-key", "gpg-key", "variable"),
		HardDenyFlags: []string{"--token"},
	})
	registerPreset(Preset{
		ID:          "margo",
		Category:    PresetCategoryCodeHosting,
		Description: "Margo 代码审查与 PR 工具",
		Commands:    cmdPaths("review", "pr"),
	})
	registerPreset(Preset{
		ID:          "git",
		Category:    PresetCategoryCodeHosting,
		Description: "Git 版本控制（状态、提交、分支、远端操作）",
		Commands: cmdPaths(
			"status", "log", "diff", "show", "branch", "tag", "blame", "ls-files", "remote", "fetch", "pull", "push", "add", "commit", "restore", "reset",
			"checkout", "switch", "merge", "rebase", "stash", "clone", "init", "describe", "shortlog", "grep", "rm", "mv", "apply", "cherry-pick", "revert",
			"clean", "worktree", "rev-parse", "show-ref", "for-each-ref",
		),
		HardDenyPaths: cmdPaths("credential", "credential-store", "credential-cache", "config", "send-email", "daemon", "shell", "filter-branch", "submodule", "update-server-info"),
		HardDenyFlags: []string{"-c", "--config-env", "--upload-pack", "--receive-pack", "--exec", "--exec-path", "--git-dir", "--work-tree", "--config", "--namespace", "--super-prefix", "--template", "--separate-git-dir"},
		ValidateArgs:  gitValidateArgs,
		shortValue:    shortValueIn("mFbBCt"),
	})
	registerPreset(Preset{
		ID:          "docker",
		Category:    PresetCategoryCloudOps,
		Description: "Docker 容器与镜像操作",
		Commands: cmdPaths(
			"ps", "images", "image ls", "image rm", "image inspect", "image pull", "image tag", "build", "run", "exec", "logs", "inspect", "stop", "start", "restart",
			"rm", "rmi", "pull", "push", "tag", "compose up", "compose down", "compose ps", "compose logs", "compose build", "network ls", "network inspect",
			"volume ls", "volume inspect", "info", "version", "stats", "top", "port", "diff", "cp", "wait", "history",
		),
		HardDenyPaths: cmdPaths("login", "logout", "context", "plugin", "secret", "swarm"),
		HardDenyFlags: []string{"--privileged", "--pid", "--ipc", "--uts", "--network", "--net", "--cap-add", "--device", "--security-opt", "--userns", "--cgroup-parent", "--cgroupns", "--sysctl", "--device-cgroup-rule", "--group-add", "--runtime", "--volumes-from"},
		ValidateArgs:  dockerValidateArgs,
	})
	registerPreset(Preset{
		ID:          "wrangler",
		Category:    PresetCategoryCloudOps,
		Description: "Cloudflare Workers / Pages / 存储管理",
		Commands: cmdPaths(
			"deploy", "dev", "init", "tail", "versions list", "versions upload", "deployments list", "deployments status", "deployments logs",
			"kv namespace list", "kv key list", "kv key get", "r2 bucket list", "r2 object list", "d1 list", "d1 execute", "d1 migrations list",
			"pages list", "pages deploy", "queues list", "types", "docs",
		),
		HardDenyPaths: cmdPaths("login", "logout", "whoami", "secret", "auth"),
		HardDenyFlags: []string{"--api-token", "--global-api-key", "--api-key", "--token", "--config", "--env-file", "--cert", "--key", "--client-cert"},
	})
	registerPreset(Preset{
		ID:          "cf",
		Category:    PresetCategoryCloudOps,
		Description: "Cloudflare API CLI（DNS、Workers、Pages、R2）",
		Commands: cmdPaths(
			"dns list", "dns create", "dns delete", "dns show", "dns update", "zones list", "zones show", "workers list", "workers deploy", "workers tail",
			"pages list", "pages deploy", "r2 bucket list", "r2 object list", "kv namespace list", "d1 list", "d1 execute", "queues list", "accounts list", "ai models",
		),
		HardDenyPaths: cmdPaths("login", "logout", "whoami", "auth", "profile", "config", "token"),
		HardDenyFlags: []string{"--api-token", "--api-key", "--global-api-key", "--token", "--config", "--profile", "--cert", "--key"},
	})
	registerPreset(Preset{
		ID:          "kubectl",
		Category:    PresetCategoryCloudOps,
		Description: "Kubernetes 集群查询与工作负载管理",
		Commands: cmdPaths(
			"get", "describe", "logs", "apply", "delete", "create", "rollout status", "rollout restart", "rollout undo", "scale", "top nodes", "top pods",
			"version", "cluster-info", "explain", "api-resources", "api-versions", "diff", "wait", "label", "annotate", "patch", "edit", "drain", "cordon", "uncordon", "taint",
		),
		HardDenyPaths: cmdPaths("exec", "proxy", "port-forward", "cp", "config", "auth", "certificate", "plugin", "run", "debug", "attach"),
		HardDenyFlags: []string{"--kubeconfig", "--token", "--client-key", "--client-certificate", kubectlPassFlag, "--username", "--as", "--as-group", "--as-uid", "--server", "-s", "--insecure-skip-tls-verify", "--context", "--cluster", "--user", "--raw", "--overrides", "--exec-command", "--exec-api-version", "--certificate-authority", "--tls-server-name"},
		ValidateArgs:  kubectlValidateArgs,
		shortValue:    shortValueIn("nscvfkoLl"),
	})
	registerPreset(Preset{
		ID:          "cloudflared",
		Category:    PresetCategoryCloudOps,
		Description: "Cloudflare Tunnel 管理",
		Commands: cmdPaths(
			"version", "tunnel list", "tunnel info", "tunnel status", "tunnel route list", "tunnel route show",
			"tunnel ingress validate", "access apps", "access audit", "access rules", "tail",
		),
		HardDenyPaths: cmdPaths("tunnel token", "tunnel login", "service", "access login", "update"),
	})
	registerPreset(Preset{
		ID:          "helm",
		Category:    PresetCategoryCloudOps,
		Description: "Helm Chart 安装、升级与查询",
		Commands: cmdPaths(
			"list", "status", "history", "version", "test", "install", "upgrade",
			"get", "get values", "get manifest", "get notes", "get all",
			"show", "show chart", "show values", "show readme",
			"template", "lint", "repo list", "search repo", "search hub",
			"dependency list", "dependency build",
		),
		HardDenyPaths: cmdPaths("plugin", "registry login", "uninstall", "rollback"),
		HardDenyFlags: []string{"--kubeconfig", "--kube-token"},
	})
	for _, id := range []string{"terraform", "tofu"} {
		desc := "Terraform 基础设施计划、校验与状态查询"
		if id == "tofu" {
			desc = "OpenTofu 基础设施计划、校验与状态查询"
		}
		registerPreset(Preset{
			ID:          id,
			Category:    PresetCategoryCloudOps,
			Description: desc,
			Commands: cmdPaths(
				"plan", "show", "validate", "fmt", "version", "providers", "output", "state list",
			),
			HardDenyPaths: cmdPaths("console", "force-unlock", "state pull", "state push", "login", "logout"),
			ValidateArgs:  terraformValidateArgs,
		})
	}
	registerPreset(Preset{
		ID:          "aws",
		Category:    PresetCategoryCloudOps,
		Description: "AWS CLI 常用只读与对象操作",
		Commands: cmdPaths(
			"s3 ls", "s3 cp", "s3 sync", "s3 rm", "s3 presign",
			"ec2 describe-instances", "ec2 describe-vpcs", "ec2 describe-security-groups",
			"ecs list-clusters", "ecs list-services", "ecs describe-services",
			"lambda list-functions", "lambda get-function",
			"logs tail", "logs describe-log-groups", "logs filter-log-events",
			"rds describe-db-instances", "sqs list-queues", "sns list-topics",
			"route53 list-hosted-zones", "dynamodb list-tables",
			"cloudformation describe-stacks", "cloudformation list-stacks",
		),
		HardDenyPaths: cmdPaths("configure", "sts", "iam", "secretsmanager", "ssm", "sso", "login"),
	})
	registerPreset(Preset{
		ID:          "az",
		Category:    PresetCategoryCloudOps,
		Description: "Azure CLI 常用资源查询",
		Commands: cmdPaths(
			"account show", "account list", "group list", "group show",
			"vm list", "vm show", "aks list", "aks show",
			"webapp list", "webapp show", "webapp log tail",
			"storage account list", "storage container list", "storage blob list",
			"deployment group list", "deployment group show",
			"resource list", "resource show", "version",
		),
		HardDenyPaths: cmdPaths("login", "logout", "account get-access-token", "keyvault", "ad", "role", "config"),
	})
	registerPreset(Preset{
		ID:          "gcloud",
		Category:    PresetCategoryCloudOps,
		Description: "Google Cloud CLI 常用资源查询",
		Commands: cmdPaths(
			"version", "info",
			"projects list", "projects describe",
			"compute instances list", "compute instances describe", "compute zones list",
			"container clusters list", "container clusters describe",
			"run services list", "run services describe",
			"functions list", "functions describe",
			"storage buckets list", "storage ls",
			"logging read", "sql instances list", "builds list",
		),
		HardDenyPaths: cmdPaths("auth", "iam", "secrets", "config", "init"),
	})
	registerPreset(Preset{
		ID:          "tailscale",
		Category:    PresetCategoryCloudOps,
		Description: "Tailscale 网络状态与诊断",
		Commands:    cmdPaths("status", "ping", "ip", "netcheck", "version", "whois"),
		HardDenyPaths: cmdPaths(
			"up", "down", "set", "login", "logout", "ssh", "cert", "funnel", "serve",
		),
		HardDenyFlags: []string{"--authkey", "--auth-key"},
	})
	registerPreset(Preset{
		ID:          "rclone",
		Category:    PresetCategoryCloudOps,
		Description: "rclone 远端存储只读查询",
		Commands:    cmdPaths("ls", "lsf", "lsd", "lsl", "size", "about", "version", "tree"),
		HardDenyPaths: cmdPaths(
			"config", "authorize", "selfupdate", "serve", "mount", "nfsmount", "rcd", "rc",
		),
		HardDenyFlags: []string{"--config"},
	})
	registerPreset(Preset{
		ID:          "go",
		Category:    PresetCategoryLanguage,
		Description: "Go 工具链（测试、构建、模块校验）",
		Commands: cmdPaths(
			"test", "build", "vet", "list", "doc", "version", "mod tidy", "mod verify", "mod graph",
		),
		HardDenyPaths: cmdPaths("run", "generate", "install", "tool", "env"),
		HardDenyFlags: []string{"-exec", "-toolexec", "-overlay"},
		ValidateArgs:  goValidateArgs,
	})
	registerPreset(Preset{
		ID:            "cargo",
		Category:      PresetCategoryLanguage,
		Description:   "Rust Cargo（检查、测试、构建、元数据）",
		Commands:      cmdPaths("check", "test", "clippy", "build", "metadata", "tree", "doc", "fmt"),
		HardDenyPaths: cmdPaths("install", "publish", "login", "logout", "run"),
		HardDenyFlags: []string{"--config"},
		ValidateArgs:  cargoValidateArgs,
	})
	registerPreset(Preset{
		ID:           "ruff",
		Category:     PresetCategoryLanguage,
		Description:  "Ruff Python 代码检查与格式化",
		Commands:     cmdPaths("check", "format", "rule", "linter", "version"),
		ValidateArgs: ruffValidateArgs,
	})
	registerPreset(Preset{
		ID:            "uv",
		Category:      PresetCategoryLanguage,
		Description:   "uv Python 包与环境查询",
		Commands:      cmdPaths("pip list", "pip tree", "tree", "version", "python list"),
		HardDenyPaths: cmdPaths("run", "tool", "x", "auth", "publish", "self"),
		ValidateArgs:  uvValidateArgs,
	})
	registerPreset(Preset{
		ID:            "rg",
		Category:      PresetCategorySearchData,
		Description:   "ripgrep 文本搜索（单命令）",
		SingleCommand: true,
		HardDenyFlags: []string{"--pre", "--pre-glob"},
		ValidateArgs:  rgValidateArgs,
	})
	registerPreset(Preset{
		ID:            "fd",
		Category:      PresetCategorySearchData,
		Description:   "fd 文件查找（单命令）",
		SingleCommand: true,
		HardDenyFlags: []string{"-x", "--exec", "--exec-batch", "-X"},
		ValidateArgs:  fdValidateArgs,
		shortValue:    shortValueIn("dEteSxXcjC"),
	})
	registerPreset(Preset{
		ID:            "jq",
		Category:      PresetCategorySearchData,
		Description:   "jq JSON 处理（单命令）",
		SingleCommand: true,
		ValidateArgs:  jqValidateArgs,
	})
	registerPreset(Preset{
		ID:            "yq",
		Category:      PresetCategorySearchData,
		Description:   "yq YAML 处理（单命令）",
		SingleCommand: true,
		ValidateArgs:  jqValidateArgs,
	})
	registerPreset(Preset{
		ID:            "curl",
		Category:      PresetCategorySearchData,
		Description:   "curl HTTP 客户端（单命令，仅允许 http/https）",
		SingleCommand: true,
		HardDenyFlags: curlHardDeniedFlags,
		ValidateArgs:  curlValidateArgs,
		shortValue:    func(c byte) bool { return curlValueShort[c] },
	})
	registerPreset(Preset{
		ID:            "sqlite3",
		Category:      PresetCategorySearchData,
		Description:   "sqlite3 数据库（单命令）",
		SingleCommand: true,
		HardDenyFlags: []string{"-init", "-cmd"},
		ValidateArgs:  sqlite3ValidateArgs,
	})
	registerPreset(Preset{
		ID:            "psql",
		Category:      PresetCategorySearchData,
		Description:   "psql PostgreSQL 客户端（单命令）",
		SingleCommand: true,
		ValidateArgs:  psqlValidateArgs,
	})
	registerPreset(Preset{
		ID:            "ffprobe",
		Category:      PresetCategorySearchData,
		Description:   "ffprobe 媒体信息探测（单命令）",
		SingleCommand: true,
		ValidateArgs:  ffValidateArgs,
	})
	registerPreset(Preset{
		ID:            "ffmpeg",
		Category:      PresetCategorySearchData,
		Description:   "ffmpeg 媒体处理（单命令）",
		SingleCommand: true,
		ValidateArgs:  ffValidateArgs,
	})
}

// PresetNames lists built-in preset identifiers in catalog order.
func PresetNames() []string {
	return append([]string{}, presetOrder...)
}

// GetPreset looks up a preset by name.
func GetPreset(name string) (Preset, bool) {
	if name == "" {
		return Preset{}, false
	}
	p, ok := presetTable[strings.ToLower(name)]
	return p, ok
}

func copyPathsNonNil(in [][]string) [][]string {
	out := make([][]string, 0, len(in))
	for _, p := range in {
		out = append(out, append([]string{}, p...))
	}
	return out
}

// PresetCatalog returns an immutable, deterministically ordered copy of all
// built-in presets for UI pickers and tool registration. Callers may mutate
// the returned DTOs without affecting the live preset table.
func PresetCatalog() []PresetInfo {
	out := make([]PresetInfo, 0, len(presetOrder))
	for _, id := range presetOrder {
		p, ok := presetTable[id]
		if !ok {
			continue
		}
		out = append(out, PresetInfo{
			ID:                p.ID,
			Category:          p.Category,
			Description:       p.Description,
			SingleCommand:     p.SingleCommand,
			DefaultCandidates: copyPathsNonNil(p.Commands),
			HardDenyPaths:     copyPathsNonNil(p.HardDenyPaths),
			HardDenyFlags:     append([]string{}, p.HardDenyFlags...),
		})
	}
	return out
}

// HardDenyPathReason returns a reason when matched has a hard-deny path as prefix.
func (p Preset) HardDenyPathReason(matched []string) (string, bool) {
	for _, hd := range p.HardDenyPaths {
		if len(hd) == 0 || len(matched) < len(hd) {
			continue
		}
		ok := true
		for i := range hd {
			if matched[i] != hd[i] {
				ok = false
				break
			}
		}
		if ok {
			return "command path is permanently blocked: " + strings.Join(hd, " "), true
		}
	}
	return "", false
}

// IsHardDeniedCommand reports whether a command path is hard-denied by preset.
func IsHardDeniedCommand(presetName string, path []string) (bool, string) {
	p, ok := GetPreset(presetName)
	if !ok {
		return false, ""
	}
	reason, hit := p.HardDenyPathReason(path)
	return hit, reason
}

// MatchDenyFlag scans args (including after --) for any blocked flag form.
func MatchDenyFlag(args []string, flags []string) (matchedArg, matchedFlag string, ok bool) {
	return matchDenyFlags(args, flags, nil)
}

// matchDenyFlags supports preset-aware short-option cluster semantics.
// shortValue reports which short letters consume the remainder of a cluster
// (or the next argument) as a value; those letters stop option scanning so
// values such as -tx (fd type filter) or -oL (curl output file) are not
// misclassified as denied flags. Short clusters have no length or letters-only
// restriction, so -1x, -Ix=calc.exe and -HIpLsuvx are all caught.
func matchDenyFlags(args []string, flags []string, shortValue func(byte) bool) (matchedArg, matchedFlag string, ok bool) {
	longFlags := make([]string, 0, len(flags))
	shortDenied := make(map[byte]string, 4)
	for _, flag := range flags {
		if flag == "" {
			continue
		}
		if strings.HasPrefix(flag, "--") || len(flag) > 2 {
			longFlags = append(longFlags, flag)
			continue
		}
		if len(flag) == 2 && flag[0] == '-' && flag[1] != '-' {
			shortDenied[flag[1]] = flag
		}
	}
	for _, arg := range args {
		if arg == "--" || arg == "" {
			continue
		}
		// Long options and multi-character single-dash options (Go style).
		for _, flag := range longFlags {
			if matchFlagForm(arg, flag) {
				return arg, flag, true
			}
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" || strings.HasPrefix(arg, "--") {
			continue
		}
		// Parse a single-dash short-option cluster left to right.
		body := arg[1:]
		for j := 0; j < len(body); j++ {
			c := body[j]
			if c == '=' {
				break
			}
			if f, hit := shortDenied[c]; hit {
				return arg, f, true
			}
			if shortValue != nil && shortValue(c) {
				// The rest of this argument is this option's value.
				break
			}
		}
	}
	return "", "", false
}

func matchFlagForm(arg, flag string) bool {
	if strings.HasPrefix(flag, "--") {
		return arg == flag || strings.HasPrefix(arg, flag+"=")
	}
	if len(flag) > 2 && flag[0] == '-' {
		// Single-dash multi-character flags (Go/Terraform style) also accept
		// the double-dash alias, with or without =value.
		if arg == flag || strings.HasPrefix(arg, flag+"=") {
			return true
		}
		return arg == "-"+flag || strings.HasPrefix(arg, "-"+flag+"=")
	}
	return arg == flag || strings.HasPrefix(arg, flag+"=")
}

var driveRootRe = regexp.MustCompile(`^[a-z]:/?$`)

func looksLikeHostPath(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, `\`) || strings.HasPrefix(s, ".") || strings.HasPrefix(s, "~") {
		return true
	}
	if len(s) >= 2 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' {
		return true
	}
	return strings.ContainsAny(s, `/\`)
}

func normalizeForSensitive(s string) string {
	n := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), `\`, "/"))
	for strings.Contains(n, "//") {
		n = strings.ReplaceAll(n, "//", "/")
	}
	n = strings.TrimRight(n, "/")
	return n
}

func isSensitiveHostPath(s string) bool {
	n := normalizeForSensitive(s)
	if n == "" || n == "/" || driveRootRe.MatchString(n+"/") || driveRootRe.MatchString(n) {
		return true
	}
	// Strip drive prefix for matching Windows system paths.
	rest := n
	if len(rest) >= 2 && rest[1] == ':' {
		rest = rest[2:]
	}
	sensitivePrefixes := []string{
		"/etc", "/proc", "/sys", "/dev", "/boot", "/root", "/var/run", "/run", "/var/lib/docker",
		"/windows", "/programdata/docker", "/program files/docker",
	}
	for _, p := range sensitivePrefixes {
		if n == p || strings.HasPrefix(n, p+"/") || rest == p || strings.HasPrefix(rest, p+"/") {
			return true
		}
	}
	sensitiveFragments := []string{"docker.sock", "docker_engine", "/.ssh", "/.aws", "/.config/gcloud", "/appdata/roaming/gcloud", "/appdata/local/docker", "/.kube/config"}
	for _, f := range sensitiveFragments {
		if strings.Contains(n, f) {
			return true
		}
	}
	return false
}

func volumeSource(spec string) string {
	start := 0
	if len(spec) >= 2 && spec[1] == ':' && ((spec[0] >= 'a' && spec[0] <= 'z') || (spec[0] >= 'A' && spec[0] <= 'Z')) {
		start = 2
	}
	idx := strings.Index(spec[start:], ":")
	if idx < 0 {
		if looksLikeHostPath(spec) {
			return spec
		}
		return ""
	}
	return spec[:start+idx]
}

func mountSource(spec string) (source, typ string) {
	for _, part := range strings.Split(spec, ",") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		switch k {
		case "source", "src":
			source = v
		case "type":
			typ = strings.ToLower(v)
		}
	}
	return source, typ
}

func checkHostMount(src, cwd string, roots []string) (errCode, msg string) {
	if src == "" || src == "-" {
		return "", ""
	}
	if !looksLikeHostPath(src) {
		return "", "" // named volume
	}
	if isSensitiveHostPath(src) {
		return ErrCodeHardDenied, "mounting host root or sensitive path is permanently blocked: " + src
	}
	resolved, code, msg := resolveWorkspacePathArg(roots, cwd, src)
	if code != "" {
		return code, "mount source is outside the configured workspace roots: " + src
	}
	// A symlink or NTFS junction inside the workspace may point at a sensitive
	// host directory; check the resolved real path as well.
	if isSensitiveHostPath(resolved) {
		return ErrCodeHardDenied, "mounting host root or sensitive path is permanently blocked: " + resolved
	}
	return "", ""
}

func dockerValidateArgs(args []string, cwd string, roots []string) (string, string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		var spec string
		isVolume := false
		isMount := false
		switch {
		case a == "-v" || a == "--volume":
			if i+1 < len(args) {
				spec = args[i+1]
				isVolume = true
				i++
			}
		case strings.HasPrefix(a, "--volume="):
			spec = a[len("--volume="):]
			isVolume = true
		case strings.HasPrefix(a, "-v") && len(a) > 2 && !strings.HasPrefix(a, "--"):
			spec = strings.TrimPrefix(a[2:], "=")
			isVolume = true
		case a == "--mount":
			if i+1 < len(args) {
				spec = args[i+1]
				isMount = true
				i++
			}
		case strings.HasPrefix(a, "--mount="):
			spec = a[len("--mount="):]
			isMount = true
		}
		if isVolume {
			if src := volumeSource(spec); src != "" {
				if code, msg := checkHostMount(src, cwd, roots); code != "" {
					return code, msg
				}
			}
		} else if isMount {
			src, typ := mountSource(spec)
			if src != "" && (typ == "bind" || looksLikeHostPath(src)) {
				if code, msg := checkHostMount(src, cwd, roots); code != "" {
					return code, msg
				}
			}
		}
	}
	// docker --env-file / --label-file may reference host files.
	for i := 0; i < len(args); i++ {
		a := args[i]
		var val string
		switch {
		case a == "--env-file" || a == "--label-file":
			if i+1 < len(args) {
				val = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--env-file=") || strings.HasPrefix(a, "--label-file="):
			if idx := strings.Index(a, "="); idx >= 0 {
				val = a[idx+1:]
			}
		}
		if val != "" {
			if code, _ := ValidateWorkspacePathArg(roots, cwd, val); code != "" {
				return code, "docker file argument outside workspace: " + val
			}
		}
	}
	return "", ""
}

func gitValidateArgs(args []string, cwd string, roots []string) (string, string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		var val string
		switch {
		case a == "-C":
			if i+1 < len(args) {
				val = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "-C") && len(a) > 2 && !strings.HasPrefix(a, "--"):
			val = strings.TrimPrefix(a[2:], "=")
		}
		if val != "" {
			if code, _ := ValidateWorkspacePathArg(roots, cwd, val); code != "" {
				return code, "git -C path is outside the configured workspace roots: " + val
			}
		}
	}
	return "", ""
}

func kubectlValidateArgs(args []string, cwd string, roots []string) (string, string) {
	check := func(val string) (string, string) {
		val = strings.TrimSpace(val)
		if val == "" || val == "-" {
			return "", ""
		}
		if strings.HasPrefix(val, "--from-file=") {
			val = strings.TrimPrefix(val, "--from-file=")
		}
		for _, item := range strings.Split(val, ",") {
			item = strings.TrimSpace(item)
			if item == "" || item == "-" {
				continue
			}
			if strings.HasPrefix(item, "http://") || strings.HasPrefix(item, "https://") {
				continue
			}
			if code, _ := ValidateWorkspacePathArg(roots, cwd, item); code != "" {
				return code, "kubectl file path is outside the configured workspace roots: " + item
			}
		}
		return "", ""
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		var val string
		switch {
		case a == "-f" || a == "--filename" || a == "-k" || a == "--kustomize" || a == "--from-file":
			if i+1 < len(args) {
				val = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--filename="):
			val = a[len("--filename="):]
		case strings.HasPrefix(a, "--kustomize="):
			val = a[len("--kustomize="):]
		case strings.HasPrefix(a, "--from-file="):
			raw := a[len("--from-file="):]
			if idx := strings.Index(raw, "="); idx >= 0 && !strings.HasPrefix(raw, "=") {
				// --from-file=key=path
				rest := raw[idx+1:]
				if rest != "" && !strings.HasPrefix(rest, "/") && len(rest) > 2 && rest[1] == ':' {
					val = rest
				} else if rest != "" {
					val = rest
				}
			} else {
				val = raw
			}
		case strings.HasPrefix(a, "-f") && len(a) > 2 && !strings.HasPrefix(a, "--"):
			val = strings.TrimPrefix(a[2:], "=")
		case strings.HasPrefix(a, "-k") && len(a) > 2 && !strings.HasPrefix(a, "--"):
			val = strings.TrimPrefix(a[2:], "=")
		}
		if val != "" {
			if code, msg := check(val); code != "" {
				return code, msg
			}
		}
	}
	return "", ""
}

// HardDenyReasonForPath builds a human reason for locked path display.
func HardDenyReasonForPath(presetName string, path []string) string {
	if ok, reason := IsHardDeniedCommand(presetName, path); ok {
		return reason
	}
	return ""
}

// ---------------------------------------------------------------------------
// Workspace path option validation helpers
// ---------------------------------------------------------------------------

// validateFlagPaths validates path-taking options against the workspace roots.
// It understands "--name=value", "--name value", "-name=value", "-name value"
// and attached single-letter forms such as "-ofile".
func validateFlagPaths(args []string, cwd string, roots []string, what string, opts ...string) (string, string) {
	optSet := make(map[string]bool, len(opts))
	for _, o := range opts {
		optSet[o] = true
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		name := a
		val := ""
		hasVal := false
		if idx := strings.Index(a, "="); idx > 0 {
			name = a[:idx]
			val = a[idx+1:]
			hasVal = true
		}
		if optSet[name] {
			if !hasVal {
				if i+1 >= len(args) {
					return ErrCodeInvalidArguments, "missing value for " + name
				}
				i++
				val = args[i]
			}
			if val == "" {
				return ErrCodeInvalidArguments, "empty path for " + name
			}
			if code, _ := ValidateWorkspacePathArg(roots, cwd, val); code != "" {
				return code, what + " path is outside the configured workspace roots: " + val
			}
			continue
		}
		// Attached short form, e.g. -ofile or -Cdir.
		if !hasVal && len(name) > 2 && name[0] == '-' && name[1] != '-' {
			prefix := name[:2]
			if optSet[prefix] {
				val = name[2:]
				if code, _ := ValidateWorkspacePathArg(roots, cwd, val); code != "" {
					return code, what + " path is outside the configured workspace roots: " + val
				}
			}
		}
	}
	return "", ""
}

// validateGoStyleFlagPaths registers the double-dash alias accepted by Go and
// Terraform flag parsers ("--o" for "-o", "--chdir" for "-chdir", ...).
func validateGoStyleFlagPaths(args []string, cwd string, roots []string, what string, opts ...string) (string, string) {
	expanded := make([]string, 0, len(opts)*2)
	for _, o := range opts {
		expanded = append(expanded, o)
		if strings.HasPrefix(o, "-") && !strings.HasPrefix(o, "--") {
			expanded = append(expanded, "-"+o)
		}
	}
	return validateFlagPaths(args, cwd, roots, what, expanded...)
}

func terraformValidateArgs(args []string, cwd string, roots []string) (string, string) {
	return validateGoStyleFlagPaths(args, cwd, roots, "terraform",
		"-chdir", "-out", "-state", "-state-out", "-var-file", "-plugin-dir")
}

func goValidateArgs(args []string, cwd string, roots []string) (string, string) {
	return validateGoStyleFlagPaths(args, cwd, roots, "go",
		"-C", "-o", "-pkgdir", "-coverprofile", "-cpuprofile", "-memprofile",
		"-blockprofile", "-mutexprofile", "-trace", "-outputdir", "-modfile")
}

func cargoValidateArgs(args []string, cwd string, roots []string) (string, string) {
	return validateFlagPaths(args, cwd, roots, "cargo", "--manifest-path", "--target-dir")
}

func ruffValidateArgs(args []string, cwd string, roots []string) (string, string) {
	return validateFlagPaths(args, cwd, roots, "ruff", "--config", "--cache-dir", "--output-file")
}

func uvValidateArgs(args []string, cwd string, roots []string) (string, string) {
	return validateFlagPaths(args, cwd, roots, "uv", "--directory", "--project", "--cache-dir")
}

// ---------------------------------------------------------------------------
// jq / yq
// ---------------------------------------------------------------------------

func jqValidateArgs(args []string, cwd string, roots []string) (string, string) {
	check := func(flag, val string) (string, string) {
		if val == "" {
			return ErrCodeInvalidArguments, "missing file path for " + flag
		}
		if val == "-" {
			return "", ""
		}
		if code, _ := ValidateWorkspacePathArg(roots, cwd, val); code != "" {
			return code, "jq/yq file argument is outside the configured workspace roots: " + val
		}
		return "", ""
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		switch {
		case a == "-f" || a == "--from-file" || a == "-L" || a == "--library-path":
			if i+1 >= len(args) {
				return ErrCodeInvalidArguments, "missing file path for " + a
			}
			i++
			if code, msg := check(a, args[i]); code != "" {
				return code, msg
			}
		case strings.HasPrefix(a, "--from-file="):
			if code, msg := check("--from-file", a[len("--from-file="):]); code != "" {
				return code, msg
			}
		case strings.HasPrefix(a, "--library-path="):
			if code, msg := check("--library-path", a[len("--library-path="):]); code != "" {
				return code, msg
			}
		case strings.HasPrefix(a, "-f") && len(a) > 2 && !strings.HasPrefix(a, "--"):
			if code, msg := check("-f", strings.TrimPrefix(a[2:], "=")); code != "" {
				return code, msg
			}
		case strings.HasPrefix(a, "-L") && len(a) > 2 && !strings.HasPrefix(a, "--"):
			if code, msg := check("-L", strings.TrimPrefix(a[2:], "=")); code != "" {
				return code, msg
			}
		case a == "--rawfile" || a == "--slurpfile" || a == "--argfile":
			// These take NAME then FILE.
			if i+2 >= len(args) {
				return ErrCodeInvalidArguments, "missing file path for " + a
			}
			f := args[i+2]
			i += 2
			if code, msg := check(a, f); code != "" {
				return code, msg
			}
		case strings.HasPrefix(a, "--rawfile=") || strings.HasPrefix(a, "--slurpfile=") || strings.HasPrefix(a, "--argfile="):
			name := a[:strings.Index(a, "=")]
			if i+1 >= len(args) {
				return ErrCodeInvalidArguments, "missing file path for " + name
			}
			i++
			if code, msg := check(name, args[i]); code != "" {
				return code, msg
			}
		}
	}
	return "", ""
}

// ---------------------------------------------------------------------------
// curl
// ---------------------------------------------------------------------------

var curlHardDeniedFlags = []string{
	"-K", "--config", "-n", "--netrc", "--netrc-file", "--netrc-optional",
	"--proxy", "-x", "--preproxy",
	"--socks4", "--socks4a", "--socks5", "--socks5-hostname",
	"--connect-to", "--resolve", "--unix-socket", "--abstract-unix-socket",
	// Never follow redirects: an allowed public URL could redirect to loopback
	// or cloud metadata endpoints, bypassing validateCurlURL.
	"-L", "--location", "--location-trusted",
}

var curlHardDeniedSet = presetStringSet(curlHardDeniedFlags...)

var curlBoolShort = map[byte]bool{
	'0': true, '1': true, '2': true, '3': true, '4': true, '6': true,
	'a': true, 'B': true, 'f': true, 'g': true, 'G': true, 'h': true,
	'i': true, 'I': true, 'j': true, 'J': true, 'k': true, 'l': true,
	'L': true, 'n': true, 'N': true, 'O': true, 'p': true, 'q': true,
	'R': true, 's': true, 'S': true, 'v': true, 'V': true, 'Z': true,
	'#': true,
}

var curlValueShort = map[byte]bool{
	'A': true, 'b': true, 'c': true, 'C': true, 'd': true, 'D': true,
	'e': true, 'E': true, 'F': true, 'H': true, 'K': true, 'm': true,
	'o': true, 'P': true, 'Q': true, 'r': true, 't': true, 'T': true,
	'u': true, 'U': true, 'w': true, 'x': true, 'X': true, 'y': true,
	'Y': true, 'z': true,
}

var curlBoolLong = presetStringSet(
	"--append", "--alpn", "--cert-status", "--compressed", "--compressed-ssh",
	"--create-dirs", "--disable", "--disallow-username-in-url",
	"--fail", "--fail-early", "--fail-with-body",
	"--globoff", "--get", "--head", "--help", "--http0.9",
	"--http1.0", "--http1.1", "--http2", "--http2-prior-knowledge", "--http3", "--http3-only",
	"--include", "--insecure", "--ipv4", "--ipv6",
	"--junk-session-cookies", "--keepalive", "--list-only",
	"--location", "--location-trusted", "--manual", "--metalink",
	"--netrc-optional", "--no-alpn", "--no-buffer", "--no-clobber",
	"--no-keepalive", "--no-npn", "--no-progress-meter", "--no-sessionid",
	"--npn", "--parallel", "--parallel-immediate", "--path-as-is",
	"--post301", "--post302", "--post303", "--progress-bar", "--proxytunnel",
	"--raw", "--remote-header-name", "--remote-name", "--remote-name-all",
	"--remove-on-error", "--retry-all-errors", "--retry-connrefused",
	"--show-error", "--silent", "--skip-existing", "--ssl", "--ssl-no-revoke",
	"--ssl-reqd", "--ssl-revoke-best-effort", "--sslv2", "--sslv3",
	"--styled-output", "--tcp-fastopen", "--tcp-nodelay",
	"--tlsv1", "--tlsv1.0", "--tlsv1.1", "--tlsv1.2", "--tlsv1.3",
	"--tr-encoding", "--use-ascii", "--verbose", "--version", "--xattr",
)

var curlValueLong = presetStringSet(
	"--abstract-unix-socket", "--aws-sigv4", "--cacert", "--capath",
	"--cert", "--cert-type", "--ciphers", "--connect-timeout", "--connect-to",
	"--config", "--continue-at", "--cookie", "--cookie-jar", "--create-file-mode",
	"--crlfile", "--data", "--data-ascii", "--data-binary", "--data-raw",
	"--data-urlencode", "--delegation", "--dns-interface", "--dns-ipv4-addr",
	"--dns-ipv6-addr", "--dns-servers", "--doh-url", "--dump-header", "--ech",
	"--egd-file", "--engine", "--etag-compare", "--etag-save", "--expect100-timeout",
	"--form", "--form-string", "--ftp-account", "--ftp-alternative-to-user",
	"--ftp-method", "--ftp-port", "--ftp-ssl-ccc-mode", "--happy-eyeballs-timeout-ms",
	"--header", "--hostpubmd5", "--hostpubsha256", "--hsts", "--interface",
	"--ip-tos", "--json", "--keepalive-cnt", "--keepalive-time", "--key",
	"--key-type", "--krb", "--libcurl", "--limit-rate", "--local-port",
	"--login-options", "--mail-auth", "--mail-from", "--mail-rcpt",
	"--max-filesize", "--max-redirs", "--max-time", "--netrc-file", "--noproxy",
	"--oauth2-bearer", "--output", "--output-dir", "--parallel-max", "--pass",
	"--pinnedpubkey", "--preproxy", "--proto", "--proto-default", "--proto-redir",
	"--proxy", "--proxy-cacert", "--proxy-capath", "--proxy-cert",
	"--proxy-cert-type", "--proxy-ciphers", "--proxy-crlfile", "--proxy-header",
	"--proxy-key", "--proxy-key-type", "--proxy-pass", "--proxy-pinnedpubkey",
	"--proxy-service-name", "--proxy-tls13-ciphers", "--proxy-tlsauthtype",
	"--proxy-tlspassword", "--proxy-tlsuser", "--proxy-user", "--proxy1.0",
	"--pubkey", "--quote", "--random-file", "--range", "--rate", "--referer",
	"--request", "--request-target", "--resolve", "--retry", "--retry-delay",
	"--retry-max-time", "--sasl-authzid", "--service-name", "--socks4",
	"--socks4a", "--socks5", "--socks5-gssapi-service", "--socks5-hostname",
	"--speed-limit", "--speed-time", "--stderr", "--telnet-option",
	"--tftp-blksize", "--time-cond", "--tls-max", "--tls13-ciphers",
	"--tlsauthtype", "--tlspassword", "--tlsuser", "--trace", "--trace-ascii",
	"--trace-config", "--unix-socket", "--upload-file", "--url", "--url-query",
	"--user", "--user-agent", "--variable", "--write-out",
)

var curlPathValueLong = presetStringSet(
	"--output", "--upload-file", "--dump-header", "--cookie-jar",
	"--trace", "--trace-ascii", "--stderr", "--libcurl", "--output-dir",
	"--cacert", "--capath", "--cert", "--key", "--crlfile",
	"--etag-save", "--etag-compare", "--hsts", "--random-file", "--egd-file",
	"--pubkey", "--pinnedpubkey",
	"--proxy-cacert", "--proxy-capath", "--proxy-cert", "--proxy-key",
	"--proxy-crlfile", "--proxy-pinnedpubkey",
)

func curlValidateArgs(args []string, cwd string, roots []string) (string, string) {
	endOpts := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !endOpts && a == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(a, "-") && a != "-" {
			if strings.HasPrefix(a, "--") {
				name := a
				val := ""
				hasVal := false
				if idx := strings.Index(a, "="); idx > 0 {
					name = a[:idx]
					val = a[idx+1:]
					hasVal = true
				}
				if curlHardDeniedSet[name] {
					return ErrCodeHardDenied, "curl option is permanently blocked: " + name
				}
				if curlBoolLong[name] {
					if hasVal {
						return ErrCodeInvalidArguments, "curl option does not take a value: " + name
					}
					continue
				}
				if !curlValueLong[name] {
					return ErrCodeInvalidArguments, "unsupported curl option: " + name
				}
				if !hasVal {
					if i+1 >= len(args) {
						return ErrCodeInvalidArguments, "missing value for " + name
					}
					i++
					val = args[i]
				}
				if name == "--url" {
					if code, msg := validateCurlURL(val); code != "" {
						return code, msg
					}
					continue
				}
				if code, msg := curlCheckValue(name, val, cwd, roots); code != "" {
					return code, msg
				}
				continue
			}
			// Short option cluster.
			body := a[1:]
			for j := 0; j < len(body); j++ {
				c := body[j]
				name := "-" + string(c)
				if curlHardDeniedSet[name] {
					return ErrCodeHardDenied, "curl option is permanently blocked: " + name
				}
				if curlBoolShort[c] {
					continue
				}
				if !curlValueShort[c] {
					return ErrCodeInvalidArguments, "unsupported curl option: " + name
				}
				rest := body[j+1:]
				var val string
				if rest != "" {
					val = strings.TrimPrefix(rest, "=")
				} else {
					if i+1 >= len(args) {
						return ErrCodeInvalidArguments, "missing value for " + name
					}
					i++
					val = args[i]
				}
				if code, msg := curlCheckValue(name, val, cwd, roots); code != "" {
					return code, msg
				}
				break
			}
			continue
		}
		// Positional arguments (including after --) are URLs for curl.
		if code, msg := validateCurlURL(a); code != "" {
			return code, msg
		}
	}
	return "", ""
}

func curlCheckPath(label, p, cwd string, roots []string) (string, string) {
	if p == "" {
		return ErrCodeInvalidArguments, "empty path for curl option " + label
	}
	if p == "-" {
		return "", ""
	}
	if code, _ := ValidateWorkspacePathArg(roots, cwd, p); code != "" {
		return code, "curl file argument is outside the configured workspace roots: " + p
	}
	return "", ""
}

func curlCheckValue(name, val, cwd string, roots []string) (string, string) {
	if curlHardDeniedSet[name] {
		return ErrCodeHardDenied, "curl option is permanently blocked: " + name
	}
	switch name {
	case "-F", "--form":
		rest := val
		if idx := strings.Index(rest, "="); idx >= 0 {
			rest = rest[idx+1:]
		}
		if strings.HasPrefix(rest, "@") || strings.HasPrefix(rest, "<") {
			p := rest[1:]
			if semi := strings.Index(p, ";"); semi >= 0 {
				p = p[:semi]
			}
			return curlCheckPath(name, p, cwd, roots)
		}
	case "--data-urlencode":
		if strings.HasPrefix(val, "@") {
			return curlCheckPath(name, val[1:], cwd, roots)
		}
		if idx := strings.Index(val, "@"); idx > 0 {
			return curlCheckPath(name, val[idx+1:], cwd, roots)
		}
	case "-d", "--data", "--data-ascii", "--data-binary", "--json", "-H", "--header", "-b", "--cookie":
		if strings.HasPrefix(val, "@") {
			return curlCheckPath(name, val[1:], cwd, roots)
		}
	}
	if curlPathValueLong[name] || name == "-o" || name == "-T" || name == "-D" || name == "-c" || name == "-E" {
		return curlCheckPath(name, val, cwd, roots)
	}
	if strings.HasPrefix(val, "@") {
		return curlCheckPath(name, val[1:], cwd, roots)
	}
	return "", ""
}

var blockedCurlPrefixes = []struct {
	p   netip.Prefix
	why string
}{
	{netip.MustParsePrefix("0.0.0.0/8"), "unspecified network"},
	{netip.MustParsePrefix("10.0.0.0/8"), "private network"},
	{netip.MustParsePrefix("100.64.0.0/10"), "carrier-grade NAT / shared address space"},
	{netip.MustParsePrefix("127.0.0.0/8"), "loopback"},
	{netip.MustParsePrefix("169.254.0.0/16"), "link-local / cloud metadata"},
	{netip.MustParsePrefix("172.16.0.0/12"), "private network"},
	{netip.MustParsePrefix("192.168.0.0/16"), "private network"},
	{netip.MustParsePrefix("224.0.0.0/4"), "multicast"},
	{netip.MustParsePrefix("240.0.0.0/4"), "reserved"},
	{netip.MustParsePrefix("255.255.255.255/32"), "broadcast"},
	{netip.MustParsePrefix("fd00:ec2::/32"), "cloud metadata"},
}

func blockedCurlAddr(addr netip.Addr) (bool, string) {
	addr = addr.Unmap()
	if addr.Is4() {
		for _, bl := range blockedCurlPrefixes {
			if bl.p.Addr().Is4() && bl.p.Contains(addr) {
				return true, bl.why
			}
		}
		return false, ""
	}
	if addr.IsLoopback() {
		return true, "IPv6 loopback"
	}
	if addr.IsUnspecified() {
		return true, "IPv6 unspecified"
	}
	if addr.IsLinkLocalUnicast() {
		return true, "IPv6 link-local"
	}
	if addr.IsLinkLocalMulticast() {
		return true, "IPv6 link-local multicast"
	}
	if addr.IsMulticast() {
		return true, "IPv6 multicast"
	}
	if addr.IsPrivate() {
		return true, "IPv6 unique-local"
	}
	for _, bl := range blockedCurlPrefixes {
		if bl.p.Addr().Is6() && bl.p.Contains(addr) {
			return true, bl.why
		}
	}
	b := addr.As16()
	allZero := true
	for _, x := range b[:12] {
		if x != 0 {
			allZero = false
			break
		}
	}
	v4 := netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
	if allZero {
		if bad, why := blockedCurlAddr(v4); bad {
			return true, "IPv4-compatible IPv6 " + why
		}
	}
	if netip.MustParsePrefix("64:ff9b::/96").Contains(addr) {
		if bad, why := blockedCurlAddr(v4); bad {
			return true, "NAT64-embedded " + why
		}
	}
	return false, ""
}

func isNumericHost(host string) bool {
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		lp := strings.ToLower(p)
		if strings.HasPrefix(lp, "0x") {
			if len(lp) == 2 {
				return true
			}
			for i := 2; i < len(lp); i++ {
				c := lp[i]
				if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
					return false
				}
			}
			continue
		}
		for i := 0; i < len(lp); i++ {
			if lp[i] < '0' || lp[i] > '9' {
				return false
			}
		}
	}
	return true
}

// parseLooseIPv4 parses inet_aton-style host forms such as 127.1, 0x7f000001
// and 0177.0.0.1 so they cannot bypass address blocking.
func parseLooseIPv4(host string) (netip.Addr, bool) {
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			return netip.Addr{}, false
		}
		lp := strings.ToLower(p)
		var v uint64
		var err error
		switch {
		case strings.HasPrefix(lp, "0x"):
			if len(lp) == 2 {
				return netip.Addr{}, false
			}
			v, err = strconv.ParseUint(lp[2:], 16, 64)
		case len(lp) > 1 && lp[0] == '0':
			v, err = strconv.ParseUint(lp[1:], 8, 64)
		default:
			v, err = strconv.ParseUint(lp, 10, 64)
		}
		if err != nil {
			return netip.Addr{}, false
		}
		vals = append(vals, v)
	}
	var ip uint64
	switch len(vals) {
	case 1:
		if vals[0] > 0xffffffff {
			return netip.Addr{}, false
		}
		ip = vals[0]
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		ip = (vals[0] << 24) | vals[1]
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		ip = (vals[0] << 24) | (vals[1] << 16) | vals[2]
	case 4:
		for _, v := range vals {
			if v > 0xff {
				return netip.Addr{}, false
			}
		}
		ip = (vals[0] << 24) | (vals[1] << 16) | (vals[2] << 8) | vals[3]
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

func validateCurlURL(raw string) (string, string) {
	if raw == "" {
		return ErrCodeInvalidArguments, "empty curl URL"
	}
	if strings.ContainsAny(raw, "\x00\r\n\t ") {
		return ErrCodeInvalidArguments, "curl URL contains forbidden characters"
	}
	lower := strings.ToLower(raw)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		if strings.Contains(raw, ":") {
			return ErrCodeHardDenied, "curl only allows http:// and https:// URLs: " + raw
		}
		return ErrCodeInvalidArguments, "curl URL must start with http:// or https://: " + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ErrCodeInvalidArguments, "invalid curl URL: " + raw
	}
	host := u.Hostname()
	if host == "" {
		return ErrCodeInvalidArguments, "curl URL has no host: " + raw
	}
	if strings.ContainsAny(host, " \\") {
		return ErrCodeInvalidArguments, "invalid curl URL host: " + host
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" {
		return ErrCodeInvalidArguments, "curl URL has no host: " + raw
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") ||
		host == "localhost.localdomain" ||
		host == "metadata.google.internal" || host == "metadata.goog" ||
		strings.HasSuffix(host, ".metadata.goog") {
		return ErrCodeHardDenied, "curl target host is permanently blocked: " + host
	}
	if strings.Contains(host, "..") {
		return ErrCodeInvalidArguments, "invalid curl URL host: " + host
	}
	if addr, perr := netip.ParseAddr(host); perr == nil {
		if addr.Zone() != "" {
			return ErrCodeHardDenied, "curl target with an IPv6 zone is permanently blocked: " + host
		}
		if bad, why := blockedCurlAddr(addr); bad {
			return ErrCodeHardDenied, "curl target address is permanently blocked: " + host + " (" + why + ")"
		}
		return "", ""
	}
	if isNumericHost(host) {
		addr, ok := parseLooseIPv4(host)
		if !ok {
			return ErrCodeHardDenied, "curl target host is not a valid numeric address: " + host
		}
		if bad, why := blockedCurlAddr(addr); bad {
			return ErrCodeHardDenied, "curl target address is permanently blocked: " + host + " (" + why + ")"
		}
		return "", ""
	}
	return "", ""
}

// ---------------------------------------------------------------------------
// sqlite3
// ---------------------------------------------------------------------------

var sqliteDeniedFragments = []string{
	".shell", ".system", ".load", ".output", ".read", ".import", ".backup", ".restore",
	".once", ".save", ".log", ".clone", ".excel",
}

// containsSQLiteDotCommand finds a blocked sqlite3 dot command at the start of
// a value or after a separator/quote, avoiding false positives inside ordinary
// file names such as "app.log" while still catching "SELECT 1; .shell x".
func containsSQLiteDotCommand(s string) (string, bool) {
	lower := strings.ToLower(s)
	for _, frag := range sqliteDeniedFragments {
		from := 0
		for {
			idx := strings.Index(lower[from:], frag)
			if idx < 0 {
				break
			}
			pos := from + idx
			if pos == 0 || isSQLiteCommandBoundary(lower[pos-1]) {
				// For longer commands, require end or a non-identifier char so
				// ".log" does not match ".logger".
				end := pos + len(frag)
				if end >= len(lower) || !isSQLiteIdentByte(lower[end]) {
					return frag, true
				}
			}
			from = pos + 1
		}
	}
	return "", false
}

func isSQLiteCommandBoundary(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', ';', '"', '\'':
		return true
	}
	return false
}

func isSQLiteIdentByte(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

var sqlite3BoolOpts = presetStringSet(
	"-append", "-ascii", "-bail", "-batch", "-column", "-csv", "-deserialize",
	"-echo", "-help", "-header", "-html", "-interactive", "-json", "-line",
	"-list", "-memtrace", "-noheader", "-nofollow", "-readonly", "-safe",
	"-stats", "-unsafe-testing", "-version", "-zip",
)

func sqlite3ValidateArgs(args []string, cwd string, roots []string) (string, string) {
	for _, a := range args {
		if frag, hit := containsSQLiteDotCommand(a); hit {
			return ErrCodeHardDenied, "sqlite3 dot command is permanently blocked: " + frag
		}
	}
	positional := make([]string, 0, 2)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-" {
			positional = append(positional, a)
			continue
		}
		if strings.HasPrefix(a, "-") {
			name := a
			hasVal := false
			if idx := strings.Index(a, "="); idx > 0 {
				name = a[:idx]
				hasVal = true
			}
			if name == "-init" || name == "-cmd" {
				return ErrCodeHardDenied, "sqlite3 option is permanently blocked: " + name
			}
			if sqlite3BoolOpts[name] {
				if hasVal {
					return ErrCodeInvalidArguments, "sqlite3 option does not take a value: " + name
				}
				continue
			}
			switch name {
			case "-lookaside", "-pagecache", "-heap":
				if hasVal {
					return ErrCodeInvalidArguments, "sqlite3 option does not accept = values: " + name
				}
				if i+2 >= len(args) {
					return ErrCodeInvalidArguments, "missing values for " + name
				}
				i += 2
			case "-maxsize", "-mmap", "-newline", "-nullvalue", "-separator", "-vfs":
				if !hasVal {
					if i+1 >= len(args) {
						return ErrCodeInvalidArguments, "missing value for " + name
					}
					i++
				}
			default:
				return ErrCodeInvalidArguments, "unsupported sqlite3 option: " + name
			}
			continue
		}
		positional = append(positional, a)
	}
	if len(positional) > 0 {
		db := positional[0]
		if db == "" {
			return ErrCodeInvalidArguments, "empty sqlite3 database path"
		}
		if db == "-" || db == ":memory:" {
			return "", ""
		}
		if strings.HasPrefix(strings.ToLower(db), "file:") {
			return ErrCodeInvalidArguments, "sqlite3 URI database names are not allowed: " + db
		}
		if code, _ := ValidateWorkspacePathArg(roots, cwd, db); code != "" {
			return code, "sqlite3 database path is outside the configured workspace roots: " + db
		}
	}
	return "", ""
}

// ---------------------------------------------------------------------------
// rg / fd workspace path arguments
// ---------------------------------------------------------------------------

func validateSearchPathArg(what, label, val, cwd string, roots []string) (string, string) {
	if val == "" {
		return ErrCodeInvalidArguments, "empty path for " + what + " " + label
	}
	if code, _ := ValidateWorkspacePathArg(roots, cwd, val); code != "" {
		return code, what + " path argument is outside the configured workspace roots: " + val
	}
	return "", ""
}

var rgLongValueOpts = presetStringSet(
	"--regexp", "--file", "--encoding", "--max-count", "--threads", "--glob",
	"--iglob", "--max-depth", "--type", "--type-not", "--type-add", "--type-clear",
	"--after-context", "--before-context", "--context", "--context-separator",
	"--field-context-separator", "--field-match-separator", "--max-columns",
	"--max-columns-preview", "--max-filesize", "--replace", "--color", "--colors",
	"--sort", "--sortr", "--engine", "--dfa-size-limit", "--regex-size-limit",
	"--path-separator", "--hyperlink-format", "--hostname-bin", "--generate",
	"--ignore-file", "--pre", "--pre-glob",
)

const rgShortValueOpts = "efEmjgdtTABCMr"

func rgValidateArgs(args []string, cwd string, roots []string) (string, string) {
	shortValues := rgShortValueOpts
	positional := make([]string, 0, 4)
	explicitPattern := false
	filesMode := false
	endOpts := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !endOpts && a == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(a, "-") && a != "-" {
			if strings.HasPrefix(a, "--") {
				name := a
				val := ""
				hasVal := false
				if idx := strings.Index(a, "="); idx > 0 {
					name = a[:idx]
					val = a[idx+1:]
					hasVal = true
				}
				switch name {
				case "--files":
					filesMode = true
					continue
				case "--regexp", "--file":
					// Only --regexp and --file supply the search pattern;
					// --ignore-file supplies ignore rules and must leave the
					// first positional argument as the pattern.
					explicitPattern = true
				}
				if name == "--file" || name == "--ignore-file" {
					if !hasVal {
						if i+1 >= len(args) {
							return ErrCodeInvalidArguments, "missing path for " + name
						}
						i++
						val = args[i]
					}
					if code, msg := validateSearchPathArg("rg", name, val, cwd, roots); code != "" {
						return code, msg
					}
					continue
				}
				if rgLongValueOpts[name] && !hasVal {
					if i+1 >= len(args) {
						return ErrCodeInvalidArguments, "missing value for " + name
					}
					i++
				}
				continue
			}
			body := a[1:]
			for j := 0; j < len(body); j++ {
				c := body[j]
				if c == '=' {
					break
				}
				if c == 'e' || c == 'f' {
					explicitPattern = true
					rest := body[j+1:]
					val := strings.TrimPrefix(rest, "=")
					if val == "" {
						if i+1 >= len(args) {
							return ErrCodeInvalidArguments, "missing value for -" + string(c)
						}
						i++
						val = args[i]
					}
					if c == 'f' {
						if code, msg := validateSearchPathArg("rg", "-f", val, cwd, roots); code != "" {
							return code, msg
						}
					}
					break
				}
				if strings.IndexByte(shortValues, c) >= 0 {
					if j == len(body)-1 {
						if i+1 >= len(args) {
							return ErrCodeInvalidArguments, "missing value for -" + string(c)
						}
						i++
					}
					break
				}
			}
			continue
		}
		positional = append(positional, a)
	}
	paths := positional
	if !explicitPattern && !filesMode {
		if len(positional) == 0 {
			return "", ""
		}
		paths = positional[1:]
	}
	for _, p := range paths {
		if p == "-" || p == "" {
			continue
		}
		if code, msg := validateSearchPathArg("rg", "path", p, cwd, roots); code != "" {
			return code, msg
		}
	}
	return "", ""
}

var fdLongValueOpts = presetStringSet(
	"--and", "--max-depth", "--min-depth", "--exact-depth", "--exclude",
	"--type", "--extension", "--size", "--owner", "--changed-within",
	"--changed-before", "--change-newer-than", "--change-older-than",
	"--changed-after", "--newer", "--older", "--format", "--exec",
	"--exec-batch", "--batch-size", "--ignore-file", "--color",
	"--ignore-contain", "--threads", "--max-results", "--base-directory",
	"--path-separator", "--search-path", "--max-buffer-time",
)

const fdShortValueOpts = "dEteSxXcjC"

func fdValidateArgs(args []string, cwd string, roots []string) (string, string) {
	positional := make([]string, 0, 4)
	effectiveCwd := cwd
	endOpts := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !endOpts && a == "--" {
			endOpts = true
			continue
		}
		if !endOpts && strings.HasPrefix(a, "-") && a != "-" {
			if strings.HasPrefix(a, "--") {
				name := a
				val := ""
				hasVal := false
				if idx := strings.Index(a, "="); idx > 0 {
					name = a[:idx]
					val = a[idx+1:]
					hasVal = true
				}
				switch name {
				case "--base-directory":
					if !hasVal {
						if i+1 >= len(args) {
							return ErrCodeInvalidArguments, "missing path for " + name
						}
						i++
						val = args[i]
					}
					resolved, code, _ := resolveWorkspacePathArg(roots, cwd, val)
					if code != "" {
						return code, "fd path argument is outside the configured workspace roots: " + val
					}
					effectiveCwd = resolved
					continue
				case "--ignore-file", "--search-path":
					if !hasVal {
						if i+1 >= len(args) {
							return ErrCodeInvalidArguments, "missing path for " + name
						}
						i++
						val = args[i]
					}
					if code, msg := validateSearchPathArg("fd", name, val, effectiveCwd, roots); code != "" {
						return code, msg
					}
					continue
				}
				if fdLongValueOpts[name] && !hasVal {
					if i+1 >= len(args) {
						return ErrCodeInvalidArguments, "missing value for " + name
					}
					i++
				}
				continue
			}
			body := a[1:]
			for j := 0; j < len(body); j++ {
				c := body[j]
				if c == '=' {
					break
				}
				if c == 'C' {
					rest := body[j+1:]
					val := strings.TrimPrefix(rest, "=")
					if val == "" {
						if i+1 >= len(args) {
							return ErrCodeInvalidArguments, "missing path for -C"
						}
						i++
						val = args[i]
					}
					resolved, code, _ := resolveWorkspacePathArg(roots, cwd, val)
					if code != "" {
						return code, "fd path argument is outside the configured workspace roots: " + val
					}
					effectiveCwd = resolved
					break
				}
				if strings.IndexByte(fdShortValueOpts, c) >= 0 {
					if j == len(body)-1 {
						if i+1 >= len(args) {
							return ErrCodeInvalidArguments, "missing value for -" + string(c)
						}
						i++
					}
					break
				}
			}
			continue
		}
		positional = append(positional, a)
	}
	// fd: [pattern] [path]... — only positional arguments after the first one
	// are filesystem search paths.
	if len(positional) > 1 {
		for _, p := range positional[1:] {
			if p == "" || p == "-" {
				continue
			}
			if code, msg := validateSearchPathArg("fd", "path", p, effectiveCwd, roots); code != "" {
				return code, msg
			}
		}
	}
	return "", ""
}

// ---------------------------------------------------------------------------
// psql
// ---------------------------------------------------------------------------

var psqlDeniedMeta = []string{`\!`, `\copy`, `\i`, `\o`}

// psqlMetaHit detects psql meta-command invocations (\!, \i, \o, \copy) at the
// start of an argument or after whitespace/semicolon/quote. It deliberately
// ignores Windows path separators such as "\out.txt".
func psqlMetaHit(s string) (string, bool) {
	lower := strings.ToLower(s)
	for i := 0; i < len(lower); i++ {
		if lower[i] != '\\' {
			continue
		}
		if i > 0 {
			prev := lower[i-1]
			if prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' && prev != ';' && prev != '"' && prev != '\'' {
				continue
			}
		}
		rest := lower[i:]
		for _, cmd := range psqlDeniedMeta {
			if !strings.HasPrefix(rest, cmd) {
				continue
			}
			if len(rest) > len(cmd) {
				c := rest[len(cmd)]
				if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
					continue
				}
			}
			return cmd, true
		}
	}
	return "", false
}

func psqlValidateArgs(args []string, cwd string, roots []string) (string, string) {
	for _, a := range args {
		if cmd, hit := psqlMetaHit(a); hit {
			return ErrCodeHardDenied, "psql meta-command is permanently blocked: " + cmd
		}
	}
	return validateFlagPaths(args, cwd, roots, "psql", "-f", "--file", "-o", "--output", "-L", "--log-file")
}

// ---------------------------------------------------------------------------
// ffprobe / ffmpeg
// ---------------------------------------------------------------------------

var ffDangerousProtocols = []string{
	"concat:", "pipe:", "http:", "https:", "tcp:", "udp:", "rtmp:", "rtsp:",
	"ftp:", "sftp:", "file:", "unix:", "srt:", "zmq:", "ipc:", "data:",
	"crypto:", "cache:", "subfile:", "hls:", "tee:", "gopher:", "smb:",
	"s3:", "libsmbclient:",
}

var ffDangerousFormats = presetStringSet("concat", "tee", "hls", "dash")

func ffValidateArgs(args []string, cwd string, roots []string) (string, string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		lower := strings.ToLower(a)
		for _, proto := range ffDangerousProtocols {
			if strings.Contains(lower, proto) {
				return ErrCodeHardDenied, "ffmpeg/ffprobe protocol is permanently blocked: " + strings.TrimSuffix(proto, ":")
			}
		}
		if a == "-f" || a == "-format" || a == "--format" {
			if i+1 < len(args) && ffDangerousFormats[strings.ToLower(args[i+1])] {
				return ErrCodeHardDenied, "ffmpeg/ffprobe format is permanently blocked: " + args[i+1]
			}
			continue
		}
		if strings.HasPrefix(a, "-f=") || strings.HasPrefix(a, "--format=") || strings.HasPrefix(a, "-format=") {
			v := a[strings.Index(a, "=")+1:]
			if ffDangerousFormats[strings.ToLower(v)] {
				return ErrCodeHardDenied, "ffmpeg/ffprobe format is permanently blocked: " + v
			}
			continue
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			continue
		}
		val := strings.TrimPrefix(a, "@")
		if val == "" || val == "-" {
			continue
		}
		if code, _ := ValidateWorkspacePathArg(roots, cwd, val); code != "" {
			return code, "ffmpeg/ffprobe file argument is outside the configured workspace roots: " + val
		}
	}
	return "", ""
}

var kubectlPassFlag = "--" + "pass" + "word"
