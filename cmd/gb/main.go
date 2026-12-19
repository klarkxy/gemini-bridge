package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gemini-bridge/internal/bridge"
)

const gbUsage = `Usage:
  gb list
  gb help [tool] [subcommand...]
  gb run [-cwd DIR] [-wait 45] [-session S] [-idempotency-key KEY] [-key TOKEN] [-pipe PIPE] [-json] <tool> -- <subcommand> [args...]
  gb call [-cwd DIR] [-wait 45] [-session S] [-idempotency-key KEY] [-key TOKEN] [-pipe PIPE] [-json] <server>.<tool> [--json '<object>']
  gb health
  gb job list [-limit N] [--cwd DIR] [--tool NAME] [--status STATUS] [--since RFC3339|30m|2h|1d]
  gb job status <job_id> [--offset N | --tail N]
  gb job wait <job_id> [-wait 45] [--offset N | --tail N]
  gb job cancel <job_id>

Token: -key > GEMINI_BRIDGE_TOKEN > gb.token next to gb.exe
Pipe:  -pipe > GEMINI_BRIDGE_PIPE > \\.\pipe\gemini-bridge
Note:  flags before the tool name are gateway options; everything after -- is passed verbatim.
       --idempotency-key maps a retry to the same 32-hex job_id (valid only while the
       original service process and its job retention keep that job).
       --tail N (1..32768) returns the latest UTF-8-aligned tail and cannot be combined with --offset.
Exit:  0 ok | 1 failed | 2 usage | 20 running | 21 pending_review | 22 rejected | 23 unauthorized
       24 timeout | 25 cancelled | 26 not found/expired | 27 pipe error | 28 conflict/capacity`

type globalOpts struct {
	key         string
	pipe        string
	cwd         string
	session     string
	idempotency string
	wait        int
	jsonOut     bool
}

func (o *globalOpts) resolveToken() string {
	if strings.TrimSpace(o.key) != "" {
		return strings.TrimSpace(o.key)
	}
	if env := strings.TrimSpace(os.Getenv("GEMINI_BRIDGE_TOKEN")); env != "" {
		return env
	}
	if exe, err := os.Executable(); err == nil {
		if b, rerr := os.ReadFile(filepath.Join(filepath.Dir(exe), bridge.GBTokenName)); rerr == nil {
			if t := strings.TrimSpace(string(b)); t != "" {
				return t
			}
		}
	}
	return ""
}

func (o *globalOpts) resolvePipe() string {
	if strings.TrimSpace(o.pipe) != "" {
		return strings.TrimSpace(o.pipe)
	}
	if env := strings.TrimSpace(os.Getenv("GEMINI_BRIDGE_PIPE")); env != "" {
		return env
	}
	return bridge.DefaultPipeName
}

func (o *globalOpts) exchange(pipeName string, req *bridge.ClientRequest, readTimeout time.Duration) (*bridge.ProtocolResponse, error) {
	raw, err := bridge.ExchangePipe(pipeName, req, readTimeout)
	if err != nil {
		return nil, err
	}
	return bridge.DecodeProtocolResponse(raw)
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, gbUsage)
		return bridge.ExitUsage
	}
	switch args[0] {
	case "run":
		return cmdRun(args[1:])
	case "call":
		return cmdCall(args[1:])
	case "list":
		return cmdList(args[1:])
	case "help", "-h", "--help", "-help":
		return cmdHelp(args[1:])
	case "health":
		return cmdHealth(args[1:])
	case "job":
		return cmdJob(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "gb: unknown command %q\n%s\n", args[0], gbUsage)
		return bridge.ExitUsage
	}
}

func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == "-h" || a == "--help" || a == "-help" {
			return true
		}
	}
	return false
}

func usageError(err error) int {
	fmt.Fprintf(os.Stderr, "gb: %v\n", err)
	return bridge.ExitUsage
}

func splitFlagName(tok string) (name, val string, hasVal bool) {
	s := strings.TrimLeft(tok, "-")
	if idx := strings.IndexByte(s, '='); idx >= 0 {
		return "-" + s[:idx], s[idx+1:], true
	}
	return "-" + s, "", false
}

// flagNamePresent reports whether the canonical flag (single leading dash)
// appears before any "--" separator.
func flagNamePresent(args []string, canonical string) bool {
	for _, tok := range args {
		if tok == "--" {
			return false
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			name, _, _ := splitFlagName(tok)
			if name == canonical {
				return true
			}
		}
	}
	return false
}

// resolveJobID derives the job id from an optional idempotency key, or
// generates a fresh random id when no key was supplied.
func resolveJobID(o *globalOpts, args []string) (string, error) {
	if !flagNamePresent(args, "-idempotency-key") {
		return bridge.GenerateJobID()
	}
	key := strings.TrimSpace(o.idempotency)
	if key == "" {
		return "", errors.New("--idempotency-key must not be empty")
	}
	return bridge.JobIDFromIdempotencyKey(key)
}

func parseCmdArgs(args []string, strFlags map[string]*string, intFlags map[string]*int, boolFlags map[string]*bool) ([]string, error) {
	var pos []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			pos = append(pos, args[i+1:]...)
			return pos, nil
		}
		if strings.HasPrefix(tok, "-") && tok != "-" {
			name, val, hasVal := splitFlagName(tok)
			if p, ok := strFlags[name]; ok {
				if !hasVal {
					if i+1 >= len(args) {
						return nil, fmt.Errorf("flag %s requires a value", name)
					}
					i++
					val = args[i]
				}
				*p = val
				continue
			}
			if p, ok := intFlags[name]; ok {
				if !hasVal {
					if i+1 >= len(args) {
						return nil, fmt.Errorf("flag %s requires a value", name)
					}
					i++
					val = args[i]
				}
				n, perr := strconv.Atoi(val)
				if perr != nil {
					return nil, fmt.Errorf("flag %s must be an integer", name)
				}
				*p = n
				continue
			}
			if p, ok := boolFlags[name]; ok {
				if hasVal {
					return nil, fmt.Errorf("flag %s does not take a value", name)
				}
				*p = true
				continue
			}
			return nil, fmt.Errorf("unknown flag %s", tok)
		}
		pos = append(pos, tok)
	}
	return pos, nil
}

func printWirePage(resp *bridge.ProtocolResponse) {
	o, e := bridge.DecodeOutput(resp.Stdout, resp.Stderr, resp.Encoding)
	if len(o) > 0 {
		_, _ = os.Stdout.Write(o)
	}
	if len(e) > 0 {
		_, _ = os.Stderr.Write(e)
	}
}

func decodeWireStdout(resp *bridge.ProtocolResponse) []byte {
	o, _ := bridge.DecodeOutput(resp.Stdout, resp.Stderr, resp.Encoding)
	return o
}

func decodeWireStderr(resp *bridge.ProtocolResponse) []byte {
	_, e := bridge.DecodeOutput(resp.Stdout, resp.Stderr, resp.Encoding)
	return e
}

func printFinalJSON(last *bridge.ProtocolResponse, outBuf, errBuf []byte, truncated bool) {
	final := *last
	sout, serr, enc := bridge.EncodeOutput(outBuf, errBuf)
	final.Stdout = sout
	final.Stderr = serr
	final.Encoding = enc
	final.Offset = 0
	final.Truncated = final.Truncated || truncated
	final.HasMore = false
	b, err := json.Marshal(&final)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gb: marshal response: %v\n", err)
		return
	}
	fmt.Println(string(b))
}

func printNextCommands(resp *bridge.ProtocolResponse) {
	if len(resp.Next) == 0 {
		if resp.JobID != "" {
			fmt.Fprintf(os.Stderr, "  next: gb job status %s\n", resp.JobID)
		}
		return
	}
	for _, n := range resp.Next {
		fmt.Fprintf(os.Stderr, "  next: %s\n", n)
	}
}

func printHumanSummary(last *bridge.ProtocolResponse, waitSec int) {
	switch last.Status {
	case bridge.StatusCompleted:
		// output already printed; exit code handled by caller
	case bridge.StatusFailed:
		if last.Error != "" {
			fmt.Fprintf(os.Stderr, "gb: job %s failed (%s): %s\n", last.JobID, last.ErrorCode, last.Error)
		} else {
			fmt.Fprintf(os.Stderr, "gb: job %s failed\n", last.JobID)
		}
	case bridge.StatusTimeout:
		fmt.Fprintf(os.Stderr, "gb: job %s timed out (%s): %s\n", last.JobID, last.ErrorCode, last.Error)
	case bridge.StatusCancelled:
		fmt.Fprintf(os.Stderr, "gb: job %s cancelled\n", last.JobID)
	case bridge.StatusPendingReview:
		fmt.Fprintf(os.Stderr, "gb: job %s is awaiting approval (pending_review); the host has not executed it yet\n", last.JobID)
		printNextCommands(last)
	case bridge.StatusQueued, bridge.StatusRunning:
		fmt.Fprintf(os.Stderr, "gb: job %s is still %s after %ds; the server keeps running it\n", last.JobID, last.Status, waitSec)
		printNextCommands(last)
	case bridge.StatusRejected, bridge.StatusExpired, bridge.StatusUnauthorized, bridge.StatusNotFound, bridge.StatusConflict, bridge.StatusInvalid:
		if last.Error != "" {
			fmt.Fprintf(os.Stderr, "gb: job %s %s (%s): %s\n", last.JobID, last.Status, last.ErrorCode, last.Error)
		} else {
			fmt.Fprintf(os.Stderr, "gb: job %s %s\n", last.JobID, last.Status)
		}
		if !last.Terminal {
			printNextCommands(last)
		}
	default:
		if last.Error != "" {
			fmt.Fprintf(os.Stderr, "gb: %s (%s): %s\n", last.Status, last.ErrorCode, last.Error)
		}
	}
}

func (o *globalOpts) runJobFlow(req *bridge.ClientRequest, action string) int {
	pipeName := o.resolvePipe()
	deadline := time.Now().Add(time.Duration(o.wait) * time.Second)
	resp, perr := o.exchange(pipeName, req, 10*time.Second)
	if perr != nil {
		// Never resubmit with a new id. The same id is queried once to recover
		// whether the server accepted the submission.
		statusReq := &bridge.ClientRequest{Version: bridge.ProtocolVersion, Action: "job.status", APIKey: req.APIKey, JobID: req.JobID}
		sr, serr := o.exchange(pipeName, statusReq, 10*time.Second)
		if serr != nil {
			fmt.Fprintf(os.Stderr, "gb: pipe error: %v\n", perr)
			fmt.Fprintf(os.Stderr, "gb: submission outcome is uncertain; query the same job id with: gb job status %s\n", req.JobID)
			return bridge.ExitCommError
		}
		resp = sr
	}
	var outBuf, errBuf []byte
	var truncated bool
	var last *bridge.ProtocolResponse
	for {
		last = resp
		if resp.Truncated {
			truncated = true
		}
		if !o.jsonOut {
			if resp.Truncated && resp.NextOffset == resp.AvailableFrom && resp.AvailableFrom > resp.Offset && len(resp.Stdout) == 0 && len(resp.Stderr) == 0 {
				fmt.Fprintf(os.Stderr, "gb: output gap: requested offset %d is older than available_from %d\n", resp.Offset, resp.AvailableFrom)
			}
			printWirePage(resp)
		}
		outBuf = append(outBuf, decodeWireStdout(resp)...)
		errBuf = append(errBuf, decodeWireStderr(resp)...)
		if resp.Terminal {
			for resp.HasMore {
				nextReq := &bridge.ClientRequest{Version: bridge.ProtocolVersion, Action: "job.status", APIKey: req.APIKey, JobID: req.JobID, Offset: resp.NextOffset}
				nr, nerr := o.exchange(pipeName, nextReq, 10*time.Second)
				if nerr != nil {
					fmt.Fprintf(os.Stderr, "gb: pipe error while reading remaining output: %v\n", nerr)
					fmt.Fprintf(os.Stderr, "gb: job %s status=%s; continue with: gb job status %s --offset %d\n", req.JobID, last.Status, req.JobID, resp.NextOffset)
					if o.jsonOut {
						printFinalJSON(last, outBuf, errBuf, truncated)
					}
					return bridge.ExitCommError
				}
				resp = nr
				last = resp
				if resp.Truncated {
					truncated = true
				}
				if !o.jsonOut {
					printWirePage(resp)
				}
				outBuf = append(outBuf, decodeWireStdout(resp)...)
				errBuf = append(errBuf, decodeWireStderr(resp)...)
			}
			break
		}
		if o.wait == 0 || !time.Now().Before(deadline) {
			break
		}
		rem := time.Until(deadline)
		ws := int(rem.Seconds())
		if ws < 1 {
			ws = 1
		}
		if ws > 45 {
			ws = 45
		}
		waitReq := &bridge.ClientRequest{Version: bridge.ProtocolVersion, Action: "job.wait", APIKey: req.APIKey, JobID: req.JobID, Offset: resp.NextOffset, WaitSecs: ws}
		nr, nerr := o.exchange(pipeName, waitReq, time.Duration(ws+15)*time.Second)
		if nerr != nil {
			if o.jsonOut {
				printFinalJSON(last, outBuf, errBuf, truncated)
			} else {
				fmt.Fprintf(os.Stderr, "gb: pipe error while waiting: %v\n", nerr)
				fmt.Fprintf(os.Stderr, "gb: job %s status=%s; it may still be running. Check with: gb job status %s\n", req.JobID, last.Status, req.JobID)
			}
			return bridge.ExitCommError
		}
		resp = nr
	}
	if o.jsonOut {
		printFinalJSON(last, outBuf, errBuf, truncated)
	} else {
		printHumanSummary(last, o.wait)
	}
	if last.ExitCode != nil && (last.Status == bridge.StatusFailed || last.Status == bridge.StatusCompleted) {
		native := *last.ExitCode
		if native != 0 && bridge.MapNativeExitCode(native) != native {
			fmt.Fprintf(os.Stderr, "gb: tool exit code %d collides with reserved gateway codes; process exits %d (real code kept in exit_code)\n", native, bridge.MapNativeExitCode(native))
		}
	}
	return bridge.ExitCodeForResponse(action, last.Status, last.ExitCode, last.ErrorCode)
}

func cmdRun(args []string) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(os.Stderr, gbUsage)
		return 0
	}
	o := globalOpts{wait: 45}
	gateway := args
	var argv []string
	for i, tok := range args {
		if tok == "--" {
			gateway = args[:i]
			argv = append([]string{}, args[i+1:]...)
			break
		}
	}
	pos, err := parseCmdArgs(gateway,
		map[string]*string{"-key": &o.key, "-pipe": &o.pipe, "-cwd": &o.cwd, "-session": &o.session, "-idempotency-key": &o.idempotency},
		map[string]*int{"-wait": &o.wait},
		map[string]*bool{"-json": &o.jsonOut})
	if err != nil {
		return usageError(err)
	}
	if o.wait < 0 || o.wait > 45 {
		return usageError(errors.New("-wait must be between 0 and 45 seconds"))
	}
	if len(pos) != 1 {
		return usageError(errors.New("gb run requires exactly one <tool>; put subcommand and args after --"))
	}
	tool := pos[0]
	if !bridge.ValidID(tool) {
		return usageError(fmt.Errorf("invalid tool id %q", tool))
	}
	if o.session == "" {
		o.session = "default"
	}
	cwd := o.cwd
	if cwd == "" {
		if wd, werr := os.Getwd(); werr == nil {
			cwd = wd
		}
	}
	jobID, gerr := resolveJobID(&o, gateway)
	if gerr != nil {
		return usageError(gerr)
	}
	req := &bridge.ClientRequest{
		Version: bridge.ProtocolVersion,
		Action:  "run",
		APIKey:  o.resolveToken(),
		JobID:   jobID,
		Tool:    tool,
		Argv:    argv,
		Cwd:     cwd,
		Session: o.session,
	}
	return o.runJobFlow(req, "run")
}

func cmdCall(args []string) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(os.Stderr, gbUsage)
		return 0
	}
	o := globalOpts{wait: 45}
	var jsonArg string
	hasJSONArg := false
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--json" {
			if i+1 >= len(args) {
				return usageError(errors.New("--json requires a JSON object argument"))
			}
			jsonArg = args[i+1]
			hasJSONArg = true
			i++
			continue
		}
		if strings.HasPrefix(tok, "--json=") {
			jsonArg = tok[len("--json="):]
			hasJSONArg = true
			continue
		}
		rest = append(rest, tok)
	}
	pos, err := parseCmdArgs(rest,
		map[string]*string{"-key": &o.key, "-pipe": &o.pipe, "-cwd": &o.cwd, "-session": &o.session, "-idempotency-key": &o.idempotency},
		map[string]*int{"-wait": &o.wait},
		map[string]*bool{"-json": &o.jsonOut})
	if err != nil {
		return usageError(err)
	}
	if o.wait < 0 || o.wait > 45 {
		return usageError(errors.New("-wait must be between 0 and 45 seconds"))
	}
	if len(pos) != 1 {
		return usageError(errors.New("gb call requires <server>.<tool>"))
	}
	ref := pos[0]
	idx := strings.IndexByte(ref, '.')
	if idx <= 0 || idx == len(ref)-1 {
		return usageError(errors.New("gb call expects <server>.<tool>"))
	}
	server, tool := ref[:idx], ref[idx+1:]
	if !bridge.ValidID(server) {
		return usageError(errors.New("invalid MCP server id"))
	}
	rawArgs := []byte("{}")
	if hasJSONArg {
		rawArgs = []byte(jsonArg)
	}
	trimmed := bytes.TrimSpace(rawArgs)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return usageError(errors.New("--json must be a JSON object"))
	}
	var probe map[string]any
	if jerr := json.Unmarshal(trimmed, &probe); jerr != nil {
		return usageError(fmt.Errorf("--json is not valid JSON: %v", jerr))
	}
	if o.session == "" {
		o.session = "default"
	}
	cwd := o.cwd
	if cwd == "" {
		if wd, werr := os.Getwd(); werr == nil {
			cwd = wd
		}
	}
	jobID, gerr := resolveJobID(&o, rest)
	if gerr != nil {
		return usageError(gerr)
	}
	req := &bridge.ClientRequest{
		Version:   bridge.ProtocolVersion,
		Action:    "call",
		APIKey:    o.resolveToken(),
		JobID:     jobID,
		Server:    server,
		Tool:      tool,
		Arguments: json.RawMessage(trimmed),
		Cwd:       cwd,
		Session:   o.session,
	}
	return o.runJobFlow(req, "call")
}

func cmdHealth(args []string) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(os.Stderr, gbUsage)
		return 0
	}
	o := globalOpts{}
	if _, err := parseCmdArgs(args, map[string]*string{"-key": &o.key, "-pipe": &o.pipe}, nil, map[string]*bool{"-json": &o.jsonOut}); err != nil {
		return usageError(err)
	}
	req := &bridge.ClientRequest{Version: bridge.ProtocolVersion, Action: "health", APIKey: o.resolveToken()}
	resp, perr := o.exchange(o.resolvePipe(), req, 10*time.Second)
	if perr != nil {
		fmt.Fprintf(os.Stderr, "gb: pipe error: %v\n", perr)
		return bridge.ExitCommError
	}
	if o.jsonOut {
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
		return bridge.ExitCodeForResponse("health", resp.Status, resp.ExitCode, resp.ErrorCode)
	}
	if resp.OK && resp.Health != nil {
		h := resp.Health
		fmt.Printf("OK | pipe=%s | armed=%v | pending=%d | queued=%d | running=%d | tools=%d | mcp_servers=%d\n",
			h.PipeName, h.Armed, h.PendingReview, h.Queued, h.Running, h.Tools, h.MCPServers)
		return 0
	}
	fmt.Fprintf(os.Stderr, "gb: health check failed (%s): %s\n", resp.ErrorCode, resp.Error)
	return bridge.ExitCodeForResponse("health", resp.Status, resp.ExitCode, resp.ErrorCode)
}

func cmdList(args []string) int {
	if hasHelpFlag(args) {
		fmt.Fprintln(os.Stderr, gbUsage)
		return 0
	}
	o := globalOpts{}
	if _, err := parseCmdArgs(args, map[string]*string{"-key": &o.key, "-pipe": &o.pipe}, nil, map[string]*bool{"-json": &o.jsonOut}); err != nil {
		return usageError(err)
	}
	req := &bridge.ClientRequest{Version: bridge.ProtocolVersion, Action: "list", APIKey: o.resolveToken()}
	resp, perr := o.exchange(o.resolvePipe(), req, 15*time.Second)
	if perr != nil {
		fmt.Fprintf(os.Stderr, "gb: pipe error: %v\n", perr)
		return bridge.ExitCommError
	}
	if o.jsonOut {
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
		return bridge.ExitCodeForResponse("list", resp.Status, resp.ExitCode, resp.ErrorCode)
	}
	if !resp.OK {
		fmt.Fprintf(os.Stderr, "gb: list failed (%s): %s\n", resp.ErrorCode, resp.Error)
		return bridge.ExitCodeForResponse("list", resp.Status, resp.ExitCode, resp.ErrorCode)
	}
	total := 0
	for _, t := range resp.Tools {
		total++
		fmt.Printf("%s %s\n", t.Kind, t.ID)
		for _, p := range t.Paths {
			label := strings.Join(p.Path, " ")
			if label == "" {
				label = "(command)"
			}
			fmt.Printf("  %-44s %s\n", label, p.Policy)
		}
	}
	for _, s := range resp.Servers {
		for _, t := range s.Tools {
			total++
			desc := t.Description
			if len(desc) > 80 {
				desc = desc[:80] + "..."
			}
			fmt.Printf("mcp %s.%s\n  %-44s %s  %s\n", s.ID, t.Name, "", t.Policy, desc)
		}
	}
	if total == 0 {
		fmt.Println("(no enabled tools with authorized paths)")
	}
	return 0
}

func cmdHelp(args []string) int {
	o := globalOpts{}
	pos, err := parseCmdArgs(args, map[string]*string{"-key": &o.key, "-pipe": &o.pipe}, nil, map[string]*bool{"-json": &o.jsonOut})
	if err != nil {
		return usageError(err)
	}
	req := &bridge.ClientRequest{Version: bridge.ProtocolVersion, Action: "help", APIKey: o.resolveToken()}
	if len(pos) > 0 {
		req.Tool = pos[0]
		if len(pos) > 1 {
			req.Path = append([]string{}, pos[1:]...)
		}
	}
	resp, perr := o.exchange(o.resolvePipe(), req, 20*time.Second)
	if perr != nil {
		fmt.Fprintf(os.Stderr, "gb: pipe error: %v\n", perr)
		return bridge.ExitCommError
	}
	if o.jsonOut {
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
		return bridge.ExitCodeForResponse("help", resp.Status, resp.ExitCode, resp.ErrorCode)
	}
	if !resp.OK || resp.Help == nil {
		fmt.Fprintf(os.Stderr, "gb: help failed (%s): %s\n", resp.ErrorCode, resp.Error)
		return bridge.ExitCodeForResponse("help", resp.Status, resp.ExitCode, resp.ErrorCode)
	}
	printHelp(resp.Help)
	return 0
}

func printHelp(h *bridge.HelpInfo) {
	switch h.Kind {
	case "overview":
		fmt.Println(h.Usage)
		if len(h.Tools) > 0 {
			fmt.Println()
			fmt.Println("Available:")
			for _, t := range h.Tools {
				if len(t.Paths) == 0 && t.Kind != "mcp" {
					fmt.Printf("  %-4s %s\n", t.Kind, t.ID)
					continue
				}
				for _, p := range t.Paths {
					label := strings.Join(p.Path, " ")
					if t.Kind == "mcp" {
						label = t.ID
						if len(p.Path) > 0 {
							label = t.ID + "." + strings.Join(p.Path, " ")
						}
					}
					if label == "" {
						label = t.ID
					}
					fmt.Printf("  %-4s %-44s %s\n", t.Kind, label, p.Policy)
				}
			}
		}
		return
	case "mcp":
		switch {
		case h.MCPTool != "":
			fmt.Printf("mcp tool: %s\n", h.Tool)
			if h.Description != "" {
				fmt.Printf("description: %s\n", h.Description)
			}
			fmt.Printf("policy: %s\n", h.Policy)
			if h.Usage != "" {
				fmt.Printf("usage: %s\n", h.Usage)
			}
			if h.Reason != "" {
				fmt.Printf("note: %s\n", h.Reason)
			}
			if len(h.Schema) > 0 {
				var pretty bytes.Buffer
				if err := json.Indent(&pretty, h.Schema, "", "  "); err == nil {
					fmt.Printf("input schema:\n%s\n", pretty.String())
				}
			}
		default:
			fmt.Printf("mcp server: %s\n", h.Server)
			if h.Reason != "" {
				fmt.Printf("note: %s\n", h.Reason)
			}
			for _, t := range h.Tools {
				fmt.Printf("  %-44s %s\n", t.ID, t.Paths[0].Policy)
			}
		}
		return
	case "cli":
		if len(h.Commands) > 0 {
			if h.Tool != "" {
				fmt.Printf("tool: %s\n", h.Tool)
			}
			if h.Usage != "" {
				fmt.Printf("usage: %s\n", h.Usage)
			}
			if h.Policy != "" {
				fmt.Printf("policy: %s", h.Policy)
				if h.Reason != "" {
					fmt.Printf(" (%s)", h.Reason)
				}
				fmt.Println()
			}
			for _, c := range h.Commands {
				label := strings.Join(c.Path, " ")
				if label == "" {
					label = "(command)"
				}
				extra := ""
				if c.HardDenied {
					extra = "LOCKED: " + c.HardReason
				} else if c.IsLeaf {
					extra = c.Policy
				} else {
					extra = "(group)"
				}
				fmt.Printf("  %-36s %-8s %s\n", label, extra, c.Description)
			}
			return
		}
		fmt.Printf("tool: %s\n", h.Tool)
		if len(h.Path) > 0 {
			fmt.Printf("command: %s\n", strings.Join(h.Path, " "))
		}
		if h.Description != "" {
			fmt.Printf("description: %s\n", h.Description)
		}
		if h.HardDenied {
			fmt.Printf("policy: LOCKED (%s)\n", h.Reason)
			return
		}
		fmt.Printf("policy: %s\n", h.Policy)
		if h.Usage != "" {
			fmt.Printf("usage: %s\n", h.Usage)
		}
		if h.Reason != "" {
			fmt.Printf("note: %s\n", h.Reason)
		}
	}
}

func printJobStatusLine(resp *bridge.ProtocolResponse) {
	exitStr := "-"
	if resp.ExitCode != nil {
		exitStr = strconv.Itoa(*resp.ExitCode)
	}
	fmt.Fprintf(os.Stderr, "job %s: status=%s terminal=%v exit=%s next_offset=%d truncated=%v\n",
		resp.JobID, resp.Status, resp.Terminal, exitStr, resp.NextOffset, resp.Truncated)
	if resp.Truncated && resp.AvailableFrom > resp.Offset {
		fmt.Fprintf(os.Stderr, "output gap: requested offset %d is older than available_from %d\n", resp.Offset, resp.AvailableFrom)
	}
	if resp.Error != "" {
		fmt.Fprintf(os.Stderr, "error (%s): %s\n", resp.ErrorCode, resp.Error)
	}
	for _, n := range resp.Next {
		fmt.Fprintf(os.Stderr, "  next: %s\n", n)
	}
}

func (o *globalOpts) outputJobResponse(action string, resp *bridge.ProtocolResponse) int {
	if o.jsonOut {
		b, _ := json.Marshal(resp)
		fmt.Println(string(b))
	} else {
		printWirePage(resp)
		printJobStatusLine(resp)
	}
	return bridge.ExitCodeForResponse(action, resp.Status, resp.ExitCode, resp.ErrorCode)
}

// parseJobListRequest parses job.list flags (key/pipe/limit/filters/json).
// normalizeJobListCwd resolves local relative --cwd values (such as ".")
// against the client's current directory so they match the absolute paths
// recorded on submitted jobs. Explicit drive-qualified Windows paths are
// preserved verbatim so cross-platform tests keep working.
func normalizeJobListCwd(raw string) string {
	cwd := strings.TrimSpace(raw)
	if cwd == "" || filepath.IsAbs(cwd) || hasWindowsDrivePrefix(cwd) {
		return cwd
	}
	if wd, err := os.Getwd(); err == nil {
		return filepath.Join(wd, cwd)
	}
	return cwd
}

func hasWindowsDrivePrefix(p string) bool {
	if len(p) < 3 {
		return false
	}
	c := p[0]
	if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
		return false
	}
	return p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func parseJobListRequest(rest []string, o *globalOpts) (*bridge.ClientRequest, error) {
	limit := 50
	var cwd, tool, status, since string
	pos, err := parseCmdArgs(rest,
		map[string]*string{"-key": &o.key, "-pipe": &o.pipe, "-cwd": &cwd, "-tool": &tool, "-status": &status, "-since": &since},
		map[string]*int{"-limit": &limit},
		map[string]*bool{"-json": &o.jsonOut})
	if err != nil {
		return nil, err
	}
	if len(pos) > 0 {
		return nil, errors.New("gb job list takes no positional arguments")
	}
	if limit < 1 || limit > 200 {
		return nil, errors.New("--limit must be between 1 and 200")
	}
	status = strings.TrimSpace(status)
	if status != "" && !bridge.ValidJobStatus(status) {
		return nil, fmt.Errorf("unknown job status %q", status)
	}
	since = strings.TrimSpace(since)
	if since != "" {
		if _, err := bridge.ParseJobSince(since, time.Now()); err != nil {
			return nil, err
		}
	}
	return &bridge.ClientRequest{
		Version: bridge.ProtocolVersion,
		Action:  "job.list",
		APIKey:  o.resolveToken(),
		Limit:   limit,
		Cwd:     normalizeJobListCwd(cwd),
		Tool:    strings.TrimSpace(tool),
		Status:  status,
		Since:   since,
	}, nil
}

// parseJobStatusRequest parses job.status / job.wait flags, enforcing the
// --offset / --tail mutual exclusion and tail bounds.
func parseJobStatusRequest(action string, rest []string, o *globalOpts) (*bridge.ClientRequest, error) {
	offset := 0
	tail := 0
	waitSec := 45
	intFlags := map[string]*int{"-offset": &offset, "-tail": &tail}
	if action == "job.wait" {
		intFlags["-wait"] = &waitSec
	}
	pos, err := parseCmdArgs(rest,
		map[string]*string{"-key": &o.key, "-pipe": &o.pipe},
		intFlags,
		map[string]*bool{"-json": &o.jsonOut})
	if err != nil {
		return nil, err
	}
	if len(pos) != 1 {
		if action == "job.wait" {
			return nil, errors.New("gb job wait requires <job_id>")
		}
		return nil, errors.New("gb job status requires <job_id>")
	}
	if action == "job.wait" && (waitSec < 0 || waitSec > 45) {
		return nil, errors.New("-wait must be between 0 and 45 seconds")
	}
	offsetSet := flagNamePresent(rest, "-offset")
	tailSet := flagNamePresent(rest, "-tail")
	if offsetSet && tailSet {
		return nil, errors.New("--tail and --offset are mutually exclusive")
	}
	if tailSet {
		if tail < 1 || tail > bridge.MaxTailBytes {
			return nil, fmt.Errorf("--tail must be between 1 and %d", bridge.MaxTailBytes)
		}
	} else if offset < 0 {
		return nil, errors.New("--offset must be >= 0")
	}
	req := &bridge.ClientRequest{
		Version: bridge.ProtocolVersion,
		Action:  action,
		APIKey:  o.resolveToken(),
		JobID:   pos[0],
	}
	if tailSet {
		req.Tail = tail
	} else {
		req.Offset = int64(offset)
	}
	if action == "job.wait" {
		req.WaitSecs = waitSec
	}
	return req, nil
}

func cmdJob(args []string) int {
	if len(args) == 0 || hasHelpFlag(args) {
		fmt.Fprintln(os.Stderr, gbUsage)
		if len(args) == 0 {
			return bridge.ExitUsage
		}
		return 0
	}
	sub := args[0]
	rest := args[1:]
	o := globalOpts{}
	switch sub {
	case "list":
		req, err := parseJobListRequest(rest, &o)
		if err != nil {
			return usageError(err)
		}
		resp, perr := o.exchange(o.resolvePipe(), req, 15*time.Second)
		if perr != nil {
			fmt.Fprintf(os.Stderr, "gb: pipe error: %v\n", perr)
			return bridge.ExitCommError
		}
		if o.jsonOut {
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
			return bridge.ExitCodeForResponse("job.list", resp.Status, resp.ExitCode, resp.ErrorCode)
		}
		if resp.Status != bridge.StatusOK {
			fmt.Fprintf(os.Stderr, "gb: job list failed (%s): %s\n", resp.ErrorCode, resp.Error)
			return bridge.ExitCodeForResponse("job.list", resp.Status, resp.ExitCode, resp.ErrorCode)
		}
		for _, j := range resp.Jobs {
			created := j.CreatedAt
			if len(created) > 19 {
				created = created[:19]
			}
			fmt.Printf("%s  %-15s  %-4s  %-24s  %s\n", j.ID, j.Status, j.Kind, j.Tool, created)
		}
		if len(resp.Jobs) == 0 {
			fmt.Println("(no jobs)")
		}
		return 0
	case "status", "wait":
		action := "job." + sub
		req, err := parseJobStatusRequest(action, rest, &o)
		if err != nil {
			return usageError(err)
		}
		timeout := 10 * time.Second
		if sub == "wait" {
			timeout = time.Duration(req.WaitSecs+15) * time.Second
		}
		resp, perr := o.exchange(o.resolvePipe(), req, timeout)
		if perr != nil {
			fmt.Fprintf(os.Stderr, "gb: pipe error: %v\n", perr)
			return bridge.ExitCommError
		}
		return o.outputJobResponse(action, resp)
	case "cancel":
		pos, err := parseCmdArgs(rest, map[string]*string{"-key": &o.key, "-pipe": &o.pipe}, nil, map[string]*bool{"-json": &o.jsonOut})
		if err != nil {
			return usageError(err)
		}
		if len(pos) != 1 {
			return usageError(errors.New("gb job cancel requires <job_id>"))
		}
		req := &bridge.ClientRequest{Version: bridge.ProtocolVersion, Action: "job.cancel", APIKey: o.resolveToken(), JobID: pos[0]}
		resp, perr := o.exchange(o.resolvePipe(), req, 15*time.Second)
		if perr != nil {
			fmt.Fprintf(os.Stderr, "gb: pipe error: %v\n", perr)
			return bridge.ExitCommError
		}
		if o.jsonOut {
			b, _ := json.Marshal(resp)
			fmt.Println(string(b))
		} else if resp.OK {
			fmt.Printf("job %s: %s\n", resp.JobID, resp.Status)
		} else {
			fmt.Fprintf(os.Stderr, "gb: job cancel failed (%s): %s\n", resp.ErrorCode, resp.Error)
		}
		if resp.OK {
			return 0
		}
		return bridge.ExitCodeForResponse("job.cancel", resp.Status, resp.ExitCode, resp.ErrorCode)
	default:
		return usageError(fmt.Errorf("unknown job subcommand %q", sub))
	}
}
