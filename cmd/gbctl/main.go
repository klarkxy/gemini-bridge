package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gemini-bridge/internal/bridge"
)

const gbctlUsage = `Usage: gbctl [-config PATH] [-install-dir DIR] [-json] <command>

  install [--strict] [--slot DIR]
  doctor
  start | stop | status | arm | pause
  tool list
  tool add --id ID --exe ABS_PATH [--preset NAME] [--single] [--timeout SECS]
           [--manual "a,b"]... [--deny-flag FLAG]...
  tool remove|enable|disable|scan <id>
  tool set-policy <id> --path "a,b"|"" --policy allow|review|deny
  tool manual-add <id> --path "a,b"
  tool expand <id> [--path "group"]
  mcp list
  mcp add --id ID --transport stdio --exe ABS_PATH [--arg X]... [--env KEY=REF]...
        --transport http --url URL [--header Name=REF]...
  mcp remove|enable|disable|refresh <id>
  mcp set-policy <server> --tool NAME --policy allow|review|deny
  secret set <ref>                (value read from stdin)
  workspace list | add <dir> | remove <dir> | set-default <dir>
  auth status | rotate | set-strict on|off
  job list | cancel <job_id>
  audit [list] [-limit N]

All commands support -json for structured output and non-zero exit codes on failure.`

type globals struct {
	configPath string
	installDir string
	jsonOut    bool
}

func main() { os.Exit(run(os.Args[1:])) }

func usageError(err error) int {
	fmt.Fprintf(os.Stderr, "gbctl: %v\n%s\n", err, gbctlUsage)
	return 2
}

func run(args []string) int {
	g := &globals{}
	i := 0
	for i < len(args) {
		tok := args[i]
		if tok == "-h" || tok == "--help" || tok == "-help" || tok == "help" {
			fmt.Println(gbctlUsage)
			return 0
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			break
		}
		name, val, hasVal := parseFlagToken(tok)
		switch name {
		case "json":
			g.jsonOut = true
			i++
		case "config", "install-dir":
			if !hasVal {
				if i+1 >= len(args) {
					return usageError(fmt.Errorf("flag -%s requires a value", name))
				}
				i++
				val = args[i]
			}
			if name == "config" {
				g.configPath = val
			} else {
				g.installDir = val
			}
			i++
		default:
			return usageError(fmt.Errorf("unknown global flag %s", tok))
		}
	}
	args = args[i:]
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, gbctlUsage)
		return 2
	}
	if g.configPath == "" {
		g.configPath = bridge.DefaultConfigPath()
	}
	if g.installDir != "" && !filepath.IsAbs(g.installDir) {
		if abs, err := filepath.Abs(g.installDir); err == nil {
			g.installDir = abs
		}
	}
	switch args[0] {
	case "install":
		vals, _, bools, _, err := parseFlex(args[1:], strSet("slot", "install-dir"), nil, strSet("strict"))
		if err != nil {
			return usageError(err)
		}
		// Explicit slot selection: --slot DIR or --install-dir DIR appends or
		// refreshes exactly that registered slot; the default stays the single
		// configured install dir.
		slotDir := firstNonEmpty(vals["slot"], []string{vals["install-dir"], g.installDir})
		if slotDir != "" {
			abs, aerr := filepath.Abs(slotDir)
			if aerr != nil {
				return usageError(fmt.Errorf("resolve install slot dir: %w", aerr))
			}
			slotDir = abs
			g.installDir = abs
		}
		return g.runAndPrint("install", &bridge.AdminParams{Strict: bools["strict"], Slot: slotDir})
	case "doctor":
		return g.runAndPrint("doctor", nil)
	case "start":
		return cmdStart(g)
	case "stop":
		return cmdStop(g)
	case "status":
		return g.runAndPrint("status", nil)
	case "arm":
		return g.runAndPrint("arm", nil)
	case "pause":
		return g.runAndPrint("pause", nil)
	case "tool":
		return cmdTool(g, args[1:])
	case "mcp":
		return cmdMCP(g, args[1:])
	case "workspace":
		return cmdWorkspace(g, args[1:])
	case "auth":
		return cmdAuth(g, args[1:])
	case "secret":
		return cmdSecret(g, args[1:])
	case "job":
		return cmdAdminJob(g, args[1:])
	case "audit":
		limit := 100
		if len(args) > 1 && args[1] == "list" {
			args = append([]string{args[0]}, args[2:]...)
		}
		vals, _, _, _, err := parseFlex(args[1:], strSet("limit"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		if v, ok := vals["limit"]; ok {
			n, perr := strconv.Atoi(v)
			if perr != nil {
				return usageError(errors.New("--limit must be an integer"))
			}
			limit = n
		}
		return g.runAndPrint("audit.list", &bridge.AdminParams{Limit: limit})
	default:
		return usageError(fmt.Errorf("unknown command %q", args[0]))
	}
}

func strSet(items ...string) map[string]bool {
	m := make(map[string]bool, len(items))
	for _, it := range items {
		m[it] = true
	}
	return m
}

func parseFlagToken(tok string) (name, val string, hasVal bool) {
	s := strings.TrimLeft(tok, "-")
	if idx := strings.IndexByte(s, '='); idx >= 0 {
		return s[:idx], s[idx+1:], true
	}
	return s, "", false
}

// parseFlex parses flags (with --flag value / --flag=value), repeatable flags
// and boolean flags, returning positionals.
func parseFlex(args []string, valueFlags, multiFlags, boolFlags map[string]bool) (vals map[string]string, multi map[string][]string, bools map[string]bool, pos []string, err error) {
	vals = map[string]string{}
	multi = map[string][]string{}
	bools = map[string]bool{}
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			name, val, hasVal := parseFlagToken(tok)
			if multiFlags[name] {
				if !hasVal {
					if i+1 >= len(args) {
						return nil, nil, nil, nil, fmt.Errorf("flag --%s requires a value", name)
					}
					i++
					val = args[i]
				}
				multi[name] = append(multi[name], val)
				continue
			}
			if valueFlags[name] {
				if !hasVal {
					if i+1 >= len(args) {
						return nil, nil, nil, nil, fmt.Errorf("flag --%s requires a value", name)
					}
					i++
					val = args[i]
				}
				vals[name] = val
				continue
			}
			if boolFlags[name] {
				if hasVal {
					return nil, nil, nil, nil, fmt.Errorf("flag --%s does not take a value", name)
				}
				bools[name] = true
				continue
			}
			return nil, nil, nil, nil, fmt.Errorf("unknown flag %s", tok)
		}
		pos = append(pos, tok)
	}
	return vals, multi, bools, pos, nil
}

func splitPathFlag(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var parts []string
	if strings.Contains(s, ",") {
		for _, p := range strings.Split(s, ",") {
			p = strings.TrimSpace(p)
			if p != "" {
				parts = append(parts, p)
			}
		}
		return parts
	}
	for _, p := range strings.Fields(s) {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return parts
}

func firstNonEmpty(a string, b []string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	if len(b) > 0 {
		return b[0]
	}
	return ""
}

// call performs an admin request over the pipe, falling back to offline mode
// (same config lock + Service code path) only when the service pipe could not
// be dialed at all. Once a request has been written, a read/transport error is
// an uncertain outcome: the action may already have executed, so it is never
// replayed against the config file.
func (g *globals) call(action string, params *bridge.AdminParams) (*bridge.AdminResponse, error) {
	var onlineErr error
	if client, cerr := bridge.NewAdminClient(g.configPath); cerr == nil {
		resp, err := client.Call(action, params, 60*time.Second)
		if err == nil {
			return resp, nil
		}
		if !bridge.IsPipeUnavailable(err) {
			return nil, fmt.Errorf("admin pipe communication error (request may have been executed; check status before retrying): %w", err)
		}
		onlineErr = err
	} else {
		onlineErr = cerr
	}
	svc, oerr := bridge.Open(bridge.Options{ConfigPath: g.configPath, InstallDir: g.installDir, LockConfig: true})
	if oerr != nil {
		return nil, fmt.Errorf("admin pipe unavailable (%v); offline fallback failed: %w", onlineErr, oerr)
	}
	defer svc.Close()
	return svc.ExecuteAdminAction(action, params), nil
}

func (g *globals) runAndPrint(action string, params *bridge.AdminParams) int {
	resp, err := g.call(action, params)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gbctl: %v\n", err)
		return 1
	}
	if g.jsonOut {
		b, merr := json.Marshal(resp)
		if merr != nil {
			fmt.Fprintf(os.Stderr, "gbctl: marshal response: %v\n", merr)
			return 1
		}
		fmt.Println(string(b))
		if resp.OK {
			return 0
		}
		if resp.ErrorCode == bridge.ErrCodeInvalidRequest || resp.ErrorCode == bridge.ErrCodeUnknownAction {
			return 2
		}
		return 1
	}
	if !resp.OK {
		if resp.Doctor != nil {
			printDoctor(*resp.Doctor)
		}
		fmt.Fprintf(os.Stderr, "gbctl: %s failed (%s): %s\n", action, resp.ErrorCode, resp.Error)
		if resp.ErrorCode == bridge.ErrCodeInvalidRequest || resp.ErrorCode == bridge.ErrCodeUnknownAction {
			return 2
		}
		return 1
	}
	printAdminHuman(action, resp)
	return 0
}

func printAdminHuman(action string, resp *bridge.AdminResponse) {
	switch action {
	case "status", "arm", "pause":
		if resp.Status != nil {
			printStatus(resp.Status)
		}
	case "shutdown":
		fmt.Println("shutdown requested")
	case "install":
		if resp.Auth != nil {
			printAuth(*resp.Auth)
		}
		if resp.InstalledPath != "" {
			fmt.Printf("installed client: %s\n", resp.InstalledPath)
		}
		if resp.Message != "" {
			fmt.Println(resp.Message)
		}
	case "tool.list":
		if len(resp.Tools) == 0 {
			fmt.Println("(no tools)")
		}
		for _, t := range resp.Tools {
			printTool(t)
		}
	case "tool.add", "tool.enable", "tool.disable", "tool.scan", "tool.set-policy", "tool.manual-add":
		if resp.Tool != nil {
			printTool(*resp.Tool)
		} else {
			fmt.Println("ok")
		}
	case "tool.expand":
		if len(resp.Commands) == 0 {
			fmt.Println("(no subcommands discovered)")
		}
		for _, c := range resp.Commands {
			printCommandInfo(c, "  ")
		}
	case "tool.remove":
		fmt.Println("tool removed")
	case "mcp.list":
		if len(resp.Servers) == 0 {
			fmt.Println("(no MCP servers)")
		}
		for _, s := range resp.Servers {
			printServer(s)
		}
	case "mcp.add", "mcp.enable", "mcp.disable", "mcp.refresh", "mcp.set-policy":
		if resp.Server != nil {
			printServer(*resp.Server)
		} else {
			fmt.Println("ok")
		}
	case "mcp.remove":
		fmt.Println("MCP server removed")
	case "secret.set":
		fmt.Println("secret stored")
	case "doctor":
		if resp.Doctor != nil {
			printDoctor(*resp.Doctor)
		}
	case "workspace.list", "workspace.add", "workspace.remove", "workspace.set-default":
		if resp.Workspace != nil {
			printWorkspace(*resp.Workspace)
		}
	case "auth.status", "auth.rotate", "auth.set-strict":
		if resp.Auth != nil {
			printAuth(*resp.Auth)
		}
		if resp.Token != "" {
			fmt.Printf("token (shown once): %s\n", resp.Token)
		}
	case "job.list":
		printJobList(resp.Jobs)
	case "job.cancel":
		if resp.Job != nil {
			fmt.Printf("job %s: %s\n", resp.Job.ID, resp.Job.Status)
		}
	case "audit.list":
		for _, e := range resp.Audit {
			fmt.Printf("%s  %-10s %-14s %s %s %s\n", e.Time, e.Kind, e.Action, e.Detail, e.Reason, e.JobID)
		}
		if len(resp.Audit) == 0 {
			fmt.Println("(no audit entries)")
		}
	default:
		if resp.Message != "" {
			fmt.Println(resp.Message)
		} else {
			fmt.Println("ok")
		}
	}
}

func printStatus(s *bridge.Snapshot) {
	running := "not running"
	if s.ServiceRunning {
		running = "running"
	}
	gw := "paused"
	if s.Armed {
		gw = "armed"
	}
	fmt.Printf("service: %s | gateway: %s | revision: %d\n", running, gw, s.Revision)
	fmt.Printf("pipe: %s | admin_pipe: %s\n", s.PipeName, s.AdminPipeName)
	fmt.Printf("jobs: pending_review=%d queued=%d running=%d total=%d\n", s.PendingReview, s.Queued, s.Running, s.TotalJobs)
	fmt.Printf("tools: %d | mcp_servers: %d | workspace_roots: %d | strict: %v\n", len(s.Tools), len(s.MCPServers), len(s.Workspace.Roots), s.Auth.Strict)
	if s.Fault != "" {
		fmt.Printf("fault: %s\n", s.Fault)
	}
}

func printTool(t bridge.ToolDTO) {
	state := "disabled"
	if t.Enabled {
		state = "enabled"
	}
	fmt.Printf("tool %s: %s | preset=%s | single=%v | identity=%s\n", t.ID, state, t.Preset, t.SingleCommand, t.IdentityState)
	fmt.Printf("  exe: %s\n", t.Executable)
	allow, review, deny := 0, 0, 0
	for _, r := range t.Rules {
		switch r.Policy {
		case bridge.PolicyAllow:
			allow++
		case bridge.PolicyReview:
			review++
		default:
			deny++
		}
	}
	fmt.Printf("  rules: allow=%d review=%d deny=%d | deny_flags=%d | commands=%d\n", allow, review, deny, len(t.DenyFlags), len(t.Commands))
	for _, c := range t.Commands {
		printCommandInfo(c, "  ")
	}
	if t.HelpError != "" {
		fmt.Printf("  help probe: %s\n", t.HelpError)
	}
}

func printCommandInfo(c bridge.CommandInfo, indent string) {
	label := strings.Join(c.Path, " ")
	if label == "" {
		label = "(command)"
	}
	extra := ""
	if c.HardDenied {
		extra = "LOCKED"
	} else if c.IsLeaf {
		extra = c.Policy
	} else {
		extra = "(group)"
	}
	fmt.Printf("%s%-40s %-8s %s\n", indent, label, extra, c.Description)
}

func printServer(s bridge.MCPServerDTO) {
	state := "disabled"
	if s.Enabled {
		state = "enabled"
	}
	conn := "disconnected"
	if s.Connected {
		conn = "connected"
	}
	fmt.Printf("mcp %s: %s | transport=%s | %s\n", s.ID, state, s.Transport, conn)
	if s.Executable != "" {
		fmt.Printf("  exe: %s %s\n", s.Executable, strings.Join(s.Args, " "))
	}
	if s.URL != "" {
		fmt.Printf("  url: %s\n", s.URL)
	}
	if s.Error != "" {
		fmt.Printf("  error: %s\n", s.Error)
	}
	for _, t := range s.Tools {
		fmt.Printf("  %-36s %-8s %s\n", t.Name, t.Policy, t.Description)
	}
}

func printWorkspace(w bridge.WorkspaceDTO) {
	fmt.Printf("roots: %d\n", len(w.Roots))
	for _, r := range w.Roots {
		fmt.Printf("  %s\n", r)
	}
	if w.Default != "" {
		fmt.Printf("default: %s\n", w.Default)
	} else {
		fmt.Println("default: (not set)")
	}
}

func printAuth(a bridge.AuthDTO) {
	fmt.Printf("strict: %v | token: %s | token_deployed: %v\n", a.Strict, a.TokenMasked, a.TokenDeployed)
	if a.TokenPath != "" {
		fmt.Printf("token_path: %s\n", a.TokenPath)
	}
	fmt.Printf("client: installed=%v path=%s identity=%s state=%s\n", a.ClientInstalled, a.ClientPath, a.ClientIdentity, a.ClientIdentityState)
	if len(a.Clients) > 0 {
		fmt.Printf("client slots: %d\n", len(a.Clients))
		for _, cl := range a.Clients {
			fmt.Printf("  - path=%s installed=%v identity_state=%s token_deployed=%v token_path=%s\n",
				cl.Path, cl.Installed, cl.IdentityState, cl.TokenDeployed, cl.TokenPath)
		}
	}
	fmt.Printf("blocked auth attempts: %d\n", a.Stats.BlockedCount)
}

func printDoctor(d bridge.DoctorDTO) {
	fmt.Printf("doctor: ok=%v strict=%v slots=%d\n", d.OK, d.Strict, len(d.Clients))
	for _, cl := range d.Clients {
		fmt.Printf("  [%s] %s (identity=%s token=%s)\n", map[bool]string{true: "OK", false: "FAIL"}[cl.OK], cl.Path, cl.IdentityState, cl.TokenState)
		for _, issue := range cl.Issues {
			fmt.Printf("      - %s\n", issue)
		}
	}
	for _, issue := range d.Issues {
		fmt.Printf("  - %s\n", issue)
	}
}

func printJobList(jobs []bridge.JobDTO) {
	for _, j := range jobs {
		fmt.Printf("%s  %-15s  %-4s  %-24s  %s\n", j.ID, j.Status, j.Kind, j.Tool, j.CreatedAt)
	}
	if len(jobs) == 0 {
		fmt.Println("(no jobs)")
	}
}

func siblingExecutable(name string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	p := filepath.Join(filepath.Dir(exe), name)
	if info, err := os.Stat(p); err != nil || info.IsDir() {
		return "", fmt.Errorf("%s not found next to gbctl (%s)", name, p)
	}
	return p, nil
}

func cmdStart(g *globals) int {
	if client, cerr := bridge.NewAdminClient(g.configPath); cerr == nil {
		if resp, err := client.Call("status", nil, 3*time.Second); err == nil && resp.OK && resp.Status != nil && resp.Status.ServiceRunning {
			if g.jsonOut {
				b, _ := json.Marshal(resp)
				fmt.Println(string(b))
			} else {
				fmt.Println("already running")
				printStatus(resp.Status)
			}
			return 0
		}
	}
	gui, err := siblingExecutable("gemini-bridge.exe")
	if err != nil {
		fmt.Fprintf(os.Stderr, "gbctl: %v\n", err)
		return 1
	}
	args := []string{}
	if g.configPath != "" && !strings.EqualFold(g.configPath, bridge.DefaultConfigPath()) {
		args = append(args, "-config", g.configPath)
	}
	if g.installDir != "" {
		args = append(args, "-install-dir", g.installDir)
	}
	args = append(args, "-hidden")
	cmd := exec.Command(gui, args...)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "gbctl: failed to start %s: %v\n", gui, err)
		return 1
	}
	_ = cmd.Process.Release()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if c, cerr := bridge.NewAdminClient(g.configPath); cerr == nil {
			if resp, err := c.Call("status", nil, 2*time.Second); err == nil && resp.OK && resp.Status != nil {
				if g.jsonOut {
					b, _ := json.Marshal(resp)
					fmt.Println(string(b))
				} else {
					fmt.Println("started")
					printStatus(resp.Status)
				}
				return 0
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	fmt.Fprintln(os.Stderr, "gbctl: started gemini-bridge.exe but the admin pipe did not become ready within 20s")
	return 1
}

func cmdStop(g *globals) int {
	client, cerr := bridge.NewAdminClient(g.configPath)
	if cerr != nil {
		if g.jsonOut {
			fmt.Println(`{"version":2,"ok":true,"message":"service is not running"}`)
		} else {
			fmt.Println("service is not running")
		}
		return 0
	}
	resp, err := client.Call("shutdown", nil, 5*time.Second)
	if err != nil {
		// A dial failure means the service is not running. After a request was
		// written, only treat the pipe disappearing as success; otherwise report
		// the uncertain outcome instead of pretending the service stopped.
		if bridge.IsPipeUnavailable(err) {
			if g.jsonOut {
				fmt.Println(`{"version":2,"ok":true,"message":"service is not running"}`)
			} else {
				fmt.Println("service is not running")
			}
			return 0
		}
		if conn, derr := bridge.DialPipe(client.AdminPipe, 150*time.Millisecond); derr == nil {
			_ = conn.Close()
			fmt.Fprintf(os.Stderr, "gbctl: stop communication error (shutdown may not have been delivered): %v\n", err)
			return 1
		}
		if g.jsonOut {
			fmt.Println(`{"version":2,"ok":true,"message":"stopped"}`)
		} else {
			fmt.Println("stopped")
		}
		return 0
	}
	if !resp.OK {
		if g.jsonOut {
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
		}
		fmt.Fprintf(os.Stderr, "gbctl: stop failed (%s): %s\n", resp.ErrorCode, resp.Error)
		return 1
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		conn, derr := bridge.DialPipe(client.AdminPipe, 150*time.Millisecond)
		if derr != nil {
			break
		}
		_ = conn.Close()
		time.Sleep(100 * time.Millisecond)
	}
	if g.jsonOut {
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
	} else {
		fmt.Println("stopped")
	}
	return 0
}

func cmdTool(g *globals, args []string) int {
	if len(args) == 0 {
		return usageError(errors.New("gbctl tool requires a subcommand"))
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return g.runAndPrint("tool.list", nil)
	case "add":
		vals, multi, bools, pos, err := parseFlex(rest, strSet("id", "exe", "preset", "timeout"), strSet("manual", "deny-flag"), strSet("single", "enabled"))
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		exe := vals["exe"]
		timeout := 0
		if v, ok := vals["timeout"]; ok {
			n, perr := strconv.Atoi(v)
			if perr != nil || n < 0 {
				return usageError(errors.New("--timeout must be a non-negative integer"))
			}
			timeout = n
		}
		params := &bridge.AdminParams{
			ID: id, Executable: exe, Preset: vals["preset"], SingleCommand: bools["single"],
			TimeoutSecs: timeout, DenyFlags: multi["deny-flag"],
		}
		for _, m := range multi["manual"] {
			params.ManualCommands = append(params.ManualCommands, splitPathFlag(m))
		}
		return g.runAndPrint("tool.add", params)
	case "remove", "enable", "disable", "scan":
		vals, _, _, pos, err := parseFlex(rest, strSet("id"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		if id == "" {
			return usageError(fmt.Errorf("gbctl tool %s requires a tool id", sub))
		}
		return g.runAndPrint("tool."+sub, &bridge.AdminParams{ID: id})
	case "set-policy":
		vals, _, _, pos, err := parseFlex(rest, strSet("id", "path", "policy"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		policy := vals["policy"]
		pathStr, hasPath := vals["path"]
		if id == "" || policy == "" || !hasPath {
			return usageError(errors.New(`usage: gbctl tool set-policy <id> --path "a,b" --policy allow|review|deny`))
		}
		return g.runAndPrint("tool.set-policy", &bridge.AdminParams{ID: id, Path: splitPathFlag(pathStr), Policy: policy})
	case "manual-add":
		vals, _, _, pos, err := parseFlex(rest, strSet("id", "path"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		pathStr, hasPath := vals["path"]
		if id == "" || !hasPath || strings.TrimSpace(pathStr) == "" {
			return usageError(errors.New(`usage: gbctl tool manual-add <id> --path "a,b"`))
		}
		return g.runAndPrint("tool.manual-add", &bridge.AdminParams{ID: id, Path: splitPathFlag(pathStr)})
	case "expand":
		vals, _, _, pos, err := parseFlex(rest, strSet("id", "path"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		if id == "" {
			return usageError(errors.New("gbctl tool expand requires a tool id"))
		}
		return g.runAndPrint("tool.expand", &bridge.AdminParams{ID: id, Path: splitPathFlag(vals["path"])})
	default:
		return usageError(fmt.Errorf("unknown tool subcommand %q", sub))
	}
}

func splitKV(s string) (string, string, error) {
	idx := strings.IndexByte(s, '=')
	if idx <= 0 || idx == len(s)-1 {
		return "", "", fmt.Errorf("expected KEY=VALUE, got %q", s)
	}
	return s[:idx], s[idx+1:], nil
}

func cmdMCP(g *globals, args []string) int {
	if len(args) == 0 {
		return usageError(errors.New("gbctl mcp requires a subcommand"))
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return g.runAndPrint("mcp.list", nil)
	case "add":
		vals, multi, _, pos, err := parseFlex(rest, strSet("id", "transport", "exe", "url"), strSet("arg", "env", "header"), nil)
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		params := &bridge.AdminParams{
			ID: id, Transport: vals["transport"], Executable: vals["exe"], URL: vals["url"],
			Args: multi["arg"], EnvRefs: map[string]string{}, HeadersRefs: map[string]string{},
		}
		for _, e := range multi["env"] {
			k, v, kerr := splitKV(e)
			if kerr != nil {
				return usageError(fmt.Errorf("--env %v", kerr))
			}
			params.EnvRefs[k] = v
		}
		for _, h := range multi["header"] {
			k, v, kerr := splitKV(h)
			if kerr != nil {
				return usageError(fmt.Errorf("--header %v", kerr))
			}
			params.HeadersRefs[k] = v
		}
		return g.runAndPrint("mcp.add", params)
	case "remove", "enable", "disable", "refresh":
		vals, _, _, pos, err := parseFlex(rest, strSet("id"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		if id == "" {
			return usageError(fmt.Errorf("gbctl mcp %s requires a server id", sub))
		}
		return g.runAndPrint("mcp."+sub, &bridge.AdminParams{ID: id})
	case "set-policy":
		vals, _, _, pos, err := parseFlex(rest, strSet("id", "tool", "policy"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		if id == "" || vals["tool"] == "" || vals["policy"] == "" {
			return usageError(errors.New(`usage: gbctl mcp set-policy <server> --tool NAME --policy allow|review|deny`))
		}
		return g.runAndPrint("mcp.set-policy", &bridge.AdminParams{ID: id, Tool: vals["tool"], Policy: vals["policy"]})
	default:
		return usageError(fmt.Errorf("unknown mcp subcommand %q", sub))
	}
}

func cmdWorkspace(g *globals, args []string) int {
	if len(args) == 0 {
		return usageError(errors.New("gbctl workspace requires a subcommand"))
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list":
		return g.runAndPrint("workspace.list", nil)
	case "add", "remove", "set-default":
		vals, _, _, pos, err := parseFlex(rest, strSet("dir"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		dir := firstNonEmpty(vals["dir"], pos)
		if dir == "" {
			return usageError(fmt.Errorf("gbctl workspace %s requires a directory", sub))
		}
		return g.runAndPrint("workspace."+sub, &bridge.AdminParams{Dir: dir})
	default:
		return usageError(fmt.Errorf("unknown workspace subcommand %q", sub))
	}
}

func cmdAuth(g *globals, args []string) int {
	if len(args) == 0 {
		return usageError(errors.New("gbctl auth requires a subcommand"))
	}
	switch args[0] {
	case "status":
		return g.runAndPrint("auth.status", nil)
	case "rotate":
		return g.runAndPrint("auth.rotate", nil)
	case "set-strict":
		vals, _, _, pos, err := parseFlex(args[1:], strSet("value"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		raw := firstNonEmpty(vals["value"], pos)
		var strict bool
		switch strings.ToLower(raw) {
		case "on", "true", "1", "yes":
			strict = true
		case "off", "false", "0", "no":
			strict = false
		default:
			return usageError(errors.New("usage: gbctl auth set-strict on|off"))
		}
		return g.runAndPrint("auth.set-strict", &bridge.AdminParams{Strict: strict})
	default:
		return usageError(fmt.Errorf("unknown auth subcommand %q", args[0]))
	}
}

func cmdSecret(g *globals, args []string) int {
	if len(args) < 2 || args[0] != "set" {
		return usageError(errors.New("usage: gbctl secret set <ref>   (value read from stdin)"))
	}
	ref := args[1]
	data, err := io.ReadAll(io.LimitReader(os.Stdin, 16*1024))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gbctl: read secret from stdin: %v\n", err)
		return 1
	}
	value := strings.TrimRight(string(data), "\r\n")
	if value == "" {
		return usageError(errors.New("secret value read from stdin is empty"))
	}
	return g.runAndPrint("secret.set", &bridge.AdminParams{Ref: ref, Value: value})
}

func cmdAdminJob(g *globals, args []string) int {
	if len(args) == 0 {
		return usageError(errors.New("usage: gbctl job list|cancel <job_id>"))
	}
	switch args[0] {
	case "list":
		vals, _, _, _, err := parseFlex(args[1:], strSet("limit"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		limit := 50
		if v, ok := vals["limit"]; ok {
			n, perr := strconv.Atoi(v)
			if perr != nil {
				return usageError(errors.New("--limit must be an integer"))
			}
			limit = n
		}
		return g.runAndPrint("job.list", &bridge.AdminParams{Limit: limit})
	case "cancel":
		vals, _, _, pos, err := parseFlex(args[1:], strSet("id"), nil, nil)
		if err != nil {
			return usageError(err)
		}
		id := firstNonEmpty(vals["id"], pos)
		if id == "" {
			return usageError(errors.New("gbctl job cancel requires <job_id>"))
		}
		return g.runAndPrint("job.cancel", &bridge.AdminParams{ID: id})
	default:
		return usageError(fmt.Errorf("unknown job subcommand %q", args[0]))
	}
}
