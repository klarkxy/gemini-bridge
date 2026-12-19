package bridge

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func entryNames(entries []CommandEntry) string {
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name)
	}
	return strings.Join(names, ",")
}

const cobraHelpSample = `Usage:
  gh pr <command> [flags]

Available Commands:
  checkout    Check out a pull request in git
  checks      Show checks status
  list        List pull requests
  view        View a pull request

Flags:
  -h, --help   help for pr
      --limit  Maximum number of items to fetch

Use "gh pr <command> --help" for more information.
`

const ghHelpSample = `CORE COMMANDS
  auth:          Authenticate gh and git with GitHub
  browse:        Open repositories in the browser
  pr:            Manage pull requests

GENERAL COMMANDS
  api:           Make an authenticated GitHub API request
  status:        Print info about status

FLAGS
  -h, --help     Show help
`

const dockerHelpSample = `Usage:  docker [OPTIONS] COMMAND

Management Commands:
  builder     Manage builds
  container   Manage containers
  image       Manage images

Commands:
  attach      Attach local standard input, output, and error streams
  build       Build an image from a Dockerfile
  run         Create and run a new container from an image

Run 'docker COMMAND --help' for more information on a command.
`

const kubectlHelpSample = `Basic Commands (Beginner):
  create        Create a resource from a file or from stdin
  expose        Expose a resource as a new Kubernetes service
  get           Display one or many resources
  run           Run a particular image on the cluster

Deploy Commands:
  rollout       Manage the rollout of a resource
  scale         Set a new size for a deployment or replica set

Options:
  -n, --namespace=''   If present, the namespace scope for this CLI request
`

const gitHelpSample = `usage: git [-v | --version] [-h | --help] [-C <path>] <command> [<args>]

These are common Git commands used in various situations:

   start a working area (see also: git help tutorial)
      clone     Clone a repository into a new directory
      init      Create an empty Git repository or reinitialize an existing one

   work on the current change (see also: git help everyday)
      add       Add file contents to the index
      mv        Move or rename a file, a directory, or a symlink
      restore   Restore working tree files
`

const wranglerHelpSample = `COMMANDS
  deploy      Deploy your Worker
  dev         Start a local development server
  tail        Start a live log tail
  versions    List and manage Worker versions
`

func TestParseHelpCommandsFormats(t *testing.T) {
	if got := entryNames(ParseHelpCommands(cobraHelpSample)); got != "checkout,checks,list,view" {
		t.Fatalf("cobra: %s", got)
	}
	if got := entryNames(ParseHelpCommands(ghHelpSample)); got != "auth,browse,pr,api,status" {
		t.Fatalf("gh: %s", got)
	}
	if got := entryNames(ParseHelpCommands(dockerHelpSample)); got != "builder,container,image,attach,build,run" {
		t.Fatalf("docker: %s", got)
	}
	if got := entryNames(ParseHelpCommands(kubectlHelpSample)); got != "create,expose,get,run,rollout,scale" {
		t.Fatalf("kubectl: %s", got)
	}
	if got := entryNames(ParseHelpCommands(gitHelpSample)); got != "clone,init,add,mv,restore" {
		t.Fatalf("git: %s", got)
	}
	if got := entryNames(ParseHelpCommands(wranglerHelpSample)); got != "deploy,dev,tail,versions" {
		t.Fatalf("wrangler: %s", got)
	}
}

func TestParseHelpCommandsANSIAndAbnormalOutput(t *testing.T) {
	ansi := "\x1b[1mAvailable Commands:\x1b[0m\r\n" +
		"  \x1b[32malpha\x1b[0m   First command\r\n" +
		"  beta   Second command\r\n" +
		"  alpha   Duplicate must be ignored\r\n" +
		"  -x, --flag   Not a command\r\n" +
		"  BadName   Uppercase prose line\r\n"
	entries := ParseHelpCommands(ansi)
	if got := entryNames(entries); got != "alpha,beta" {
		t.Fatalf("ansi parse: %s", got)
	}
	if entries[0].Description != "First command" {
		t.Fatalf("desc=%q", entries[0].Description)
	}
	// Random prose yields nothing.
	if got := ParseHelpCommands("just some prose\nwithout any sections\n  indented prose only\n"); len(got) != 0 {
		t.Fatalf("expected no commands, got %v", got)
	}
	// Cap at 200 entries.
	var b strings.Builder
	b.WriteString("Commands:\n")
	for i := 0; i < 250; i++ {
		fmt.Fprintf(&b, "  cmd%03d   Description %d\n", i, i)
	}
	if got := ParseHelpCommands(b.String()); len(got) != 200 {
		t.Fatalf("entry cap = %d, want 200", len(got))
	}
}

// TestHelpHelperProcess is re-executed by probeHelp tests via extraEnv.
func TestHelpHelperProcess(t *testing.T) {
	mode := os.Getenv("GB_TEST_HELP_MODE")
	if mode == "" {
		return
	}
	switch mode {
	case "help":
		fmt.Print("Available Commands:\n  alpha   First command\n  beta    Second command\n")
	case "sleep":
		time.Sleep(4 * time.Second)
	case "big":
		fmt.Print(strings.Repeat("x", 50000))
	case "emptyfail":
		os.Exit(1)
	}
	os.Exit(0)
}

func TestProbeHelpParseTimeoutAndLimit(t *testing.T) {
	exe := os.Args[0]
	baseArgs := []string{"-test.run=^TestHelpHelperProcess$", "--"}
	out, err := probeHelp(exe, baseArgs, []string{"GB_TEST_HELP_MODE=help"}, 10*time.Second, 256*1024)
	if err != nil {
		t.Fatalf("probe help: %v", err)
	}
	if got := entryNames(ParseHelpCommands(out)); got != "alpha,beta" {
		t.Fatalf("helper parsed commands: %q (out=%q)", got, out)
	}
	// Timeout kills the child and reports a timeout error.
	start := time.Now()
	_, err = probeHelp(exe, baseArgs, []string{"GB_TEST_HELP_MODE=sleep"}, 250*time.Millisecond, 256*1024)
	if err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("timeout probe took too long: %s", time.Since(start))
	}
	// Output is capped at maxBytes.
	out, err = probeHelp(exe, baseArgs, []string{"GB_TEST_HELP_MODE=big"}, 10*time.Second, 1000)
	if err != nil {
		t.Fatalf("big probe: %v", err)
	}
	if len(out) != 1000 {
		t.Fatalf("capped output len=%d, want 1000", len(out))
	}
	// Process failure with no output is an error.
	if _, err := probeHelp(exe, baseArgs, []string{"GB_TEST_HELP_MODE=emptyfail"}, 10*time.Second, 1000); err == nil {
		t.Fatal("expected error for failing probe with empty output")
	}
}

func TestHelpCachePersistenceAndIdentityReset(t *testing.T) {
	p := filepath.Join(t.TempDir(), "help_cache.json")
	h := NewHelpCache(p)
	h.SetRoot("gh", "ident1", []CommandEntry{{Name: "pr", Description: "Manage PRs"}}, "")
	h.SetGroup("gh", "ident1", []string{"pr"}, []CommandEntry{{Name: "list", Description: "List PRs"}}, "")
	h2 := NewHelpCache(p)
	snap := h2.Snapshot("gh")
	if snap == nil || snap.Identity != "ident1" || len(snap.Level1) != 1 {
		t.Fatalf("reloaded cache: %+v", snap)
	}
	if entries := snap.Groups[joinPathKey([]string{"pr"})]; len(entries) != 1 || entries[0].Name != "list" {
		t.Fatalf("reloaded groups: %+v", snap.Groups)
	}
	// Identity change wipes cached groups (cache is not authoritative).
	h2.SetRoot("gh", "ident2", []CommandEntry{{Name: "status"}}, "")
	snap = h2.Snapshot("gh")
	if snap.Identity != "ident2" || len(snap.Groups) != 0 || len(snap.Level1) != 1 {
		t.Fatalf("identity reset: %+v", snap)
	}
	h2.ClearTool("gh")
	if NewHelpCache(p).Snapshot("gh") != nil {
		t.Fatal("ClearTool must persist removal")
	}
}

func TestServiceDiscoveryCacheAndProgramChange(t *testing.T) {
	e := newPolicyEnv(t)
	e.addTool(t, "mycli", "", false)
	dto, err := e.svc.InspectTool("mycli")
	if err != nil {
		t.Fatal(err)
	}
	identity := dto.ProgramIdentity
	if identity == "" || dto.IdentityState != "ok" {
		t.Fatalf("identity not recorded: %+v", dto)
	}
	// Seed cached help as if level-1/level-2 probes succeeded.
	e.svc.helpCache.SetRoot("mycli", identity, []CommandEntry{{Name: "deploy", Description: "Deploy"}, {Name: "status", Description: "Status"}}, "")
	e.svc.helpCache.SetGroup("mycli", identity, []string{"deploy"}, []CommandEntry{{Name: "list", Description: "List deployments"}}, "")
	dto, _ = e.svc.InspectTool("mycli")
	foundList := false
	for _, c := range dto.Commands {
		if joinPathKey(c.Path) == joinPathKey([]string{"deploy", "list"}) {
			foundList = true
			if !c.IsLeaf || c.Policy != PolicyDeny || c.Description != "List deployments" {
				t.Fatalf("cached leaf: %+v", c)
			}
		}
	}
	if !foundList {
		t.Fatalf("level-2 cached command missing: %+v", dto.Commands)
	}
	kids, err := e.svc.ExpandToolGroup("mycli", []string{"deploy"})
	if err != nil {
		t.Fatalf("expand cached group: %v", err)
	}
	if len(kids) != 1 || kids[0].Name != "list" {
		t.Fatalf("expanded children: %+v", kids)
	}
	// Manual supplemental command + policy without help.
	if err := e.svc.AddManualCommand("mycli", []string{"manual", "leaf"}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetToolPolicy("mycli", []string{"manual", "leaf"}, PolicyReview); err != nil {
		t.Fatalf("manual policy: %v", err)
	}
	e.enable(t, "mycli")
	if v := e.eval(t, "mycli", []string{"manual", "leaf"}, e.root); v.Decision != PolicyReview {
		t.Fatalf("manual eval: %+v", v)
	}
	// Program change invalidates help cache and rejects until scan.
	f, oerr := os.OpenFile(e.exe, os.O_APPEND|os.O_WRONLY, 0)
	if oerr != nil {
		t.Fatal(oerr)
	}
	_, _ = f.WriteString("-changed")
	_ = f.Close()
	if _, err := e.svc.ExpandToolGroup("mycli", []string{"deploy"}); err == nil || !strings.Contains(err.Error(), ErrCodeToolChanged) {
		t.Fatalf("expand after program change must fail tool_changed: %v", err)
	}
	if v := e.eval(t, "mycli", []string{"manual", "leaf"}, e.root); v.ErrorCode != ErrCodeToolChanged {
		t.Fatalf("eval after program change: %+v", v)
	}
	dto, err = e.svc.ScanTool("mycli")
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	_ = dto
	dto, _ = e.svc.InspectTool("mycli")
	for _, c := range dto.Commands {
		if len(c.Path) == 2 && c.Path[0] == "deploy" && c.Path[1] == "list" {
			t.Fatalf("stale cached command survived program change: %+v", c)
		}
	}
}
