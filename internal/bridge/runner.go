package bridge

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type streamSink struct {
	stream    byte
	appendOut func(stream byte, p []byte)
}

func (w *streamSink) Write(p []byte) (int, error) {
	if len(p) > 0 && w.appendOut != nil {
		w.appendOut(w.stream, p)
	}
	return len(p), nil
}

// minimalChildEnv builds a minimal environment for child processes. It is a
// whitelist, so bridge credentials (GEMINI_BRIDGE_*) are never inherited.
// Help probing and MCP stdio use this minimal environment directly (plus their
// own explicit variables) and never inherit the CLI allowlist below.
func minimalChildEnv() []string {
	keep := map[string]bool{
		"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "PATH": true, "PATHEXT": true,
		"TEMP": true, "TMP": true, "USERPROFILE": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true,
		"PROGRAMW6432": true, "PROGRAMDATA": true, "OS": true, "PROCESSOR_ARCHITECTURE": true,
		"NUMBER_OF_PROCESSORS": true, "COMSPEC": true,
	}
	out := make([]string, 0, 20)
	seen := map[string]bool{}
	for _, kv := range os.Environ() {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		upper := strings.ToUpper(kv[:idx])
		if !keep[upper] || seen[upper] {
			continue
		}
		seen[upper] = true
		out = append(out, kv)
	}
	return out
}

// defaultCLIEnvAllow lists host variables that are safe to forward to every
// CLI child when present. Matching is case-insensitive, so both upper- and
// lower-case proxy names are covered. Toolchain cache variables are scoped by
// preset (see Preset.DefaultEnv) instead of being forwarded globally.
var defaultCLIEnvAllow = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME",
}

// cliNonInteractiveEnv prevents common CLIs from hanging on credential or
// login prompts. They are injected by default for CLI children and may be
// tuned through env.overrides.
var cliNonInteractiveEnv = []struct{ Name, Value string }{
	{"GIT_TERMINAL_PROMPT", "0"},
	{"GCM_INTERACTIVE", "never"},
	{"GH_PROMPT_DISABLED", "1"},
}

// buildCLIEnv builds the environment for a CLI child: minimal base env +
// built-in safe proxy/cache allowlist + configured global/tool/preset
// allowlists + non-interactive defaults + configured literal overrides.
// Bridge secrets (GEMINI_BRIDGE_*), base system variables and command
// injection variables are never forwarded, even if misconfigured.
func buildCLIEnv(envCfg EnvConfig, toolID, preset string) []string {
	entries := map[string]string{}
	addKV := func(kv string) {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			return
		}
		entries[strings.ToUpper(kv[:idx])] = kv
	}
	for _, kv := range minimalChildEnv() {
		addKV(kv)
	}

	allow := map[string]bool{}
	addAllow := func(names []string) {
		for _, n := range names {
			n = strings.TrimSpace(n)
			if n != "" {
				allow[strings.ToUpper(n)] = true
			}
		}
	}
	addAllow(defaultCLIEnvAllow)
	addAllow(envCfg.Allow)
	if toolID != "" {
		addAllow(envCfg.ToolAllow[toolID])
	}
	if preset != "" {
		if p, ok := GetPreset(preset); ok {
			addAllow(p.DefaultEnv)
		}
		addAllow(envCfg.ToolAllow[preset])
	}

	host := map[string]string{}
	for _, kv := range os.Environ() {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		upper := strings.ToUpper(kv[:idx])
		if _, exists := host[upper]; !exists {
			host[upper] = kv
		}
	}
	for upper := range allow {
		if _, exists := entries[upper]; exists {
			continue // minimal base environment always wins
		}
		// Defense in depth: validation already rejects these in config, and
		// the built-in allowlist only contains safe names.
		if envBaseNames[upper] || strings.HasPrefix(upper, "GEMINI_BRIDGE_") || envForbiddenNames[upper] {
			continue
		}
		if kv, ok := host[upper]; ok {
			entries[upper] = kv
		}
	}

	for _, d := range cliNonInteractiveEnv {
		entries[strings.ToUpper(d.Name)] = d.Name + "=" + d.Value
	}
	// Explicit host config overrides (validated; never base/forbidden/secret).
	for name, val := range envCfg.Overrides {
		upper := strings.ToUpper(strings.TrimSpace(name))
		if !validEnvName(name) || envBaseNames[upper] || strings.HasPrefix(upper, "GEMINI_BRIDGE_") ||
			envForbiddenNames[upper] || envCredentialName(upper) {
			continue
		}
		entries[upper] = name + "=" + val
	}

	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, entries[k])
	}
	return out
}

// cliChildEnv resolves the CLI child environment for the given tool from the
// current configuration (tool/preset allowlist overrides and global env).
func (s *Service) cliChildEnv(toolID string) []string {
	envCfg := EnvConfig{}
	preset := ""
	if cfg := s.currentConfig(); cfg != nil {
		envCfg = cfg.Env
		for i := range cfg.Tools {
			if cfg.Tools[i].ID == toolID {
				preset = cfg.Tools[i].Preset
				break
			}
		}
	}
	return buildCLIEnv(envCfg, toolID, preset)
}

// Hooks overridable in tests to exercise process-job-object failure handling.
var (
	newJobObjectFn    = newJobObject
	assignJobObjectFn = func(jo *jobObject, pid uint32) bool { return jo.assign(pid) }
)

// runCLIProcess executes exe with argv verbatim (no shell) using the built-in
// default CLI environment and streams stdout/stderr into appendOut.
func runCLIProcess(ctx context.Context, exe string, argv []string, cwd string, appendOut func(byte, []byte)) RunResult {
	return runCLIProcessWithEnv(ctx, exe, argv, cwd, buildCLIEnv(EnvConfig{}, "", ""), appendOut)
}

// runCLIProcessWithEnv executes exe with argv verbatim (no shell) and the
// supplied environment (see buildCLIEnv) and streams stdout/stderr into
// appendOut. On Windows the child is attached to a KILL_ON_JOB_CLOSE job
// object; failure to create or attach the job object fails closed (the
// process is terminated and exec_failed is returned) instead of leaving an
// untracked process tree behind.
func runCLIProcessWithEnv(ctx context.Context, exe string, argv []string, cwd string, env []string, appendOut func(byte, []byte)) RunResult {
	cmd := exec.CommandContext(ctx, exe, argv...)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout = &streamSink{stream: 'o', appendOut: appendOut}
	cmd.Stderr = &streamSink{stream: 'e', appendOut: appendOut}
	hideWindow(cmd)

	jo, joErr := newJobObjectFn()
	if joErr != nil {
		return RunResult{ErrCode: ErrCodeExecFailed, ErrMsg: fmt.Sprintf("failed to initialize process job object: %v", joErr)}
	}
	if jo != nil {
		cmd.Cancel = func() error {
			jo.terminate(1)
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			return nil
		}
		cmd.WaitDelay = 3 * time.Second
	}
	if err := cmd.Start(); err != nil {
		if jo != nil {
			jo.Close()
		}
		return RunResult{ErrCode: ErrCodeExecFailed, ErrMsg: fmt.Sprintf("failed to start %s: %v", filepath.Base(exe), err)}
	}
	if jo != nil {
		pid := uint32(cmd.Process.Pid)
		if !assignJobObjectFn(jo, pid) {
			if processAlive(pid) {
				// Fail closed: never continue running a process outside the
				// managing job object.
				jo.Close()
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				return RunResult{ErrCode: ErrCodeExecFailed, ErrMsg: "failed to attach process to job object; execution refused"}
			}
			// The child exited before it could be attached; there is no
			// running tree left to manage, so reap and report its result.
		}
	}
	waitErr := cmd.Wait()
	if jo != nil {
		jo.Close()
	}
	if waitErr == nil {
		z := 0
		return RunResult{ExitCode: &z}
	}
	var ee *exec.ExitError
	if errors.As(waitErr, &ee) {
		code := ee.ExitCode()
		if code < 0 {
			code = 1
		}
		return RunResult{ExitCode: &code}
	}
	if ctx.Err() != nil {
		return RunResult{}
	}
	return RunResult{ErrCode: ErrCodeExecFailed, ErrMsg: fmt.Sprintf("run failed: %v", waitErr)}
}
