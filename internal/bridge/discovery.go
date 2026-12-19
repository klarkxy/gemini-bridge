package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// CommandEntry is one parsed subcommand entry from a tool's --help output.
type CommandEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ToolHelpCache stores cached two-level help for one tool, tied to the
// program identity it was probed from.
type ToolHelpCache struct {
	Identity  string                    `json:"identity"`
	Level1    []CommandEntry            `json:"level1,omitempty"`
	Groups    map[string][]CommandEntry `json:"groups,omitempty"`
	ProbedAt  string                    `json:"probed_at,omitempty"`
	LastError string                    `json:"last_error,omitempty"`
}

type helpCacheFile struct {
	Version int                       `json:"version"`
	Tools   map[string]*ToolHelpCache `json:"tools"`
}

// HelpCache is a separately persisted, non-authoritative help cache.
type HelpCache struct {
	mu    sync.Mutex
	path  string
	tools map[string]*ToolHelpCache
}

// NewHelpCache loads (best-effort) the help cache at path.
func NewHelpCache(path string) *HelpCache {
	h := &HelpCache{path: path, tools: map[string]*ToolHelpCache{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return h
	}
	var f helpCacheFile
	if err := json.Unmarshal(data, &f); err != nil {
		return h
	}
	if f.Tools != nil {
		h.tools = f.Tools
	}
	return h
}

func cloneHelpEntry(e *ToolHelpCache) *ToolHelpCache {
	if e == nil {
		return nil
	}
	out := &ToolHelpCache{
		Identity:  e.Identity,
		ProbedAt:  e.ProbedAt,
		LastError: e.LastError,
		Level1:    append([]CommandEntry{}, e.Level1...),
	}
	if e.Groups != nil {
		out.Groups = make(map[string][]CommandEntry, len(e.Groups))
		for k, v := range e.Groups {
			out.Groups[k] = append([]CommandEntry{}, v...)
		}
	}
	return out
}

// Snapshot returns a deep copy of the cached help for toolID.
func (h *HelpCache) Snapshot(toolID string) *ToolHelpCache {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return cloneHelpEntry(h.tools[toolID])
}

// SetRoot stores level-1 help for toolID under identity. A changed identity
// discards cached groups.
func (h *HelpCache) SetRoot(toolID, identity string, entries []CommandEntry, probeErr string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := h.tools[toolID]
	if entry == nil || entry.Identity != identity {
		entry = &ToolHelpCache{Identity: identity}
		h.tools[toolID] = entry
	}
	entry.Identity = identity
	entry.Level1 = append([]CommandEntry{}, entries...)
	entry.ProbedAt = time.Now().Format(time.RFC3339)
	entry.LastError = probeErr
	h.saveLocked()
}

// SetGroup stores level-2 help for a group path. It refuses to store entries
// for a stale identity.
func (h *HelpCache) SetGroup(toolID, identity string, path []string, entries []CommandEntry, probeErr string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	entry := h.tools[toolID]
	if entry == nil || entry.Identity != identity {
		entry = &ToolHelpCache{Identity: identity}
		h.tools[toolID] = entry
	}
	if entry.Groups == nil {
		entry.Groups = map[string][]CommandEntry{}
	}
	entry.Groups[joinPathKey(path)] = append([]CommandEntry{}, entries...)
	entry.ProbedAt = time.Now().Format(time.RFC3339)
	if probeErr != "" {
		entry.LastError = probeErr
	}
	h.saveLocked()
}

// ClearTool removes cached help for a tool.
func (h *HelpCache) ClearTool(toolID string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.tools, toolID)
	h.saveLocked()
}

func (h *HelpCache) saveLocked() {
	if h.path == "" {
		return
	}
	f := helpCacheFile{Version: 1, Tools: h.tools}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return
	}
	_ = writeProtectedFile(h.path, data)
}

// helpSnapshot returns a deep copy of cached help for a tool.
func (s *Service) helpSnapshot(toolID string) *ToolHelpCache {
	if s == nil || s.helpCache == nil {
		return nil
	}
	return s.helpCache.Snapshot(toolID)
}

// writeProtectedFile atomically writes data with owner-only ACL.
func writeProtectedFile(path string, data []byte) error {
	dir := dirOf(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gb-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := protectFileOwnerOnly(name); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	cleanup = false
	_ = os.Chmod(path, 0o600)
	return nil
}

func dirOf(p string) string {
	i := strings.LastIndexAny(p, `\/`)
	if i <= 0 {
		return "."
	}
	return p[:i]
}

var (
	ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
	helpColonRe  = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9_.-]*):\s+(.+)$`)
	helpTableRe  = regexp.MustCompile(`^([a-zA-Z][a-zA-Z0-9_.-]*)(?:\s*\([^)]*\))?(?:\t+|[ ]{2,})(\S.*)$`)
)

func isHelpHeader(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	lower := strings.ToLower(t)
	l := strings.TrimSuffix(lower, ":")
	if strings.Contains(l, "flag") || strings.Contains(l, "option") || strings.Contains(l, "example") ||
		strings.Contains(l, "usage") || strings.Contains(l, "argument") || strings.Contains(l, "environment") {
		return false
	}
	if strings.HasSuffix(lower, ":") && (strings.Contains(l, "command") || strings.Contains(l, "action") || strings.Contains(l, "subcommand")) {
		return true
	}
	if lower == "commands" || lower == "actions" || lower == "subcommands" || strings.HasSuffix(lower, "commands") {
		return true
	}
	if strings.Contains(lower, "commands used in") {
		return true
	}
	upper := strings.ToUpper(t)
	if upper == t && (strings.HasSuffix(upper, "COMMANDS") || strings.HasSuffix(upper, "ACTIONS") || strings.HasSuffix(upper, "SUBCOMMANDS")) {
		return true
	}
	return false
}

func validHelpCommandName(name string) bool {
	if len(name) == 0 || len(name) > 40 {
		return false
	}
	c := name[0]
	if c < 'a' || c > 'z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		c = name[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

// ParseHelpCommands extracts subcommand candidates from arbitrary --help text.
// It strips ANSI escapes, ignores flags/examples/prose, dedupes and caps output.
func ParseHelpCommands(text string) []CommandEntry {
	if text == "" {
		return nil
	}
	clean := ansiEscapeRe.ReplaceAllString(text, "")
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	out := make([]CommandEntry, 0, 16)
	seen := map[string]bool{}
	inSection := false
	for _, line := range strings.Split(clean, "\n") {
		if len(out) >= 200 {
			break
		}
		trimmedLeft := strings.TrimLeft(line, " \t")
		if strings.TrimSpace(trimmedLeft) == "" {
			continue
		}
		indent := len(line) - len(trimmedLeft)
		if indent == 0 {
			inSection = isHelpHeader(line)
			continue
		}
		if !inSection {
			continue
		}
		cand := strings.TrimRight(trimmedLeft, " \t")
		if strings.HasPrefix(cand, "-") || strings.HasPrefix(cand, "*") || strings.HasPrefix(cand, "(") {
			continue
		}
		var name, desc string
		if m := helpColonRe.FindStringSubmatch(cand); m != nil {
			name, desc = m[1], m[2]
		} else if m := helpTableRe.FindStringSubmatch(cand); m != nil {
			name, desc = m[1], m[2]
		} else {
			continue
		}
		if !validHelpCommandName(name) || seen[name] {
			continue
		}
		desc = strings.Join(strings.Fields(desc), " ")
		if r := []rune(desc); len(r) > 200 {
			desc = string(r[:200])
		}
		seen[name] = true
		out = append(out, CommandEntry{Name: name, Description: desc})
	}
	return out
}

// capWriter bounds probe output.
type capWriter struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (w *capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.max <= 0 {
		w.max = 256 * 1024
	}
	remain := w.max - len(w.buf)
	if remain > 0 {
		if len(p) > remain {
			w.buf = append(w.buf, p[:remain]...)
		} else {
			w.buf = append(w.buf, p...)
		}
	}
	return len(p), nil
}

func (w *capWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.buf)
}

// ProbeHelp runs <exe> [args...] --help with a timeout and output cap. stdin
// is closed (no interactive input) and no shell is involved.
func ProbeHelp(exe string, args []string, timeout time.Duration, maxBytes int) (string, error) {
	return probeHelp(exe, args, nil, timeout, maxBytes)
}

func probeHelp(exe string, args []string, extraEnv []string, timeout time.Duration, maxBytes int) (string, error) {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if maxBytes <= 0 {
		maxBytes = 256 * 1024
	}
	full := append(append([]string{}, args...), "--help")
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, full...)
	env := minimalChildEnv()
	if len(extraEnv) > 0 {
		env = append(env, extraEnv...)
	}
	cmd.Env = env
	cmd.Stdin = nil
	hideWindow(cmd)
	w := &capWriter{max: maxBytes}
	cmd.Stdout = w
	cmd.Stderr = w
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return w.String(), fmt.Errorf("help probe timed out after %s", timeout)
	}
	out := w.String()
	if err != nil && strings.TrimSpace(out) == "" {
		return "", fmt.Errorf("help probe failed: %w", err)
	}
	return out, nil
}

// lookupHelpDescription finds a cached description for a command path.
func lookupHelpDescription(cache *ToolHelpCache, path []string) string {
	if cache == nil || len(path) == 0 {
		return ""
	}
	if len(path) == 1 {
		for _, e := range cache.Level1 {
			if e.Name == path[0] {
				return e.Description
			}
		}
		return ""
	}
	base := path[:len(path)-1]
	entries := cache.Groups[joinPathKey(base)]
	for _, e := range entries {
		if e.Name == path[len(path)-1] {
			return e.Description
		}
	}
	return ""
}

// buildCommandInfos renders the governed tree (leaf + group nodes) for a tool.
func buildCommandInfos(tool *ToolConfig, cache *ToolHelpCache) []CommandInfo {
	if tool == nil {
		return nil
	}
	ruleFor := func(path []string) (string, bool) {
		return findRule(tool.Rules, path)
	}
	if tool.SingleCommand {
		policy, found := ruleFor(nil)
		if !found {
			policy = PolicyDeny
		}
		return []CommandInfo{{
			Path:   []string{},
			Name:   "(single command)",
			IsLeaf: true,
			Policy: policy,
			Source: "single",
		}}
	}
	if cache != nil && cache.Identity != tool.ProgramIdentity {
		cache = nil
	}
	u := buildToolUniverse(tool, cache)
	preset, hasPreset := GetPreset(tool.Preset)
	out := make([]CommandInfo, 0, len(u.leaves)+len(u.groups))
	seen := map[string]bool{}
	keys := make([]string, 0, len(u.leaves)+len(u.groups))
	for k := range u.leaves {
		keys = append(keys, k)
	}
	for k := range u.groups {
		if _, ok := u.leaves[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		if seen[key] {
			continue
		}
		seen[key] = true
		path := PathFromKey(key)
		name := path[len(path)-1]
		isLeaf := u.leaves[key]
		hardDenied, hardReason := false, ""
		if hasPreset {
			hardReason, hardDenied = preset.HardDenyPathReason(path)
		}
		policy := ""
		if isLeaf {
			if p, found := ruleFor(path); found {
				policy = p
			} else {
				policy = PolicyDeny
			}
		}
		desc := lookupHelpDescription(cache, path)
		source := leafSource(tool, cache, path, u)
		out = append(out, CommandInfo{
			Path:        path,
			Name:        name,
			Description: desc,
			IsLeaf:      isLeaf,
			Policy:      policy,
			HardDenied:  hardDenied,
			HardReason:  hardReason,
			Source:      source,
		})
	}
	return out
}

func leafSource(tool *ToolConfig, cache *ToolHelpCache, path []string, u *toolUniverse) string {
	key := joinPathKey(path)
	for _, r := range tool.Rules {
		if joinPathKey(r.Path) == key {
			return "rule"
		}
	}
	for _, m := range tool.ManualCommands {
		if joinPathKey(m) == key {
			return "manual"
		}
	}
	if p, ok := GetPreset(tool.Preset); ok {
		for _, c := range p.Commands {
			if joinPathKey(c) == key {
				return "preset"
			}
		}
		for _, h := range p.HardDenyPaths {
			if joinPathKey(h) == key {
				return "preset"
			}
		}
	}
	if cache != nil && cache.Identity == tool.ProgramIdentity {
		for _, e := range cache.Level1 {
			if joinPathKey([]string{e.Name}) == key {
				return "discovered"
			}
		}
		for gk := range cache.Groups {
			base := PathFromKey(gk)
			for _, e := range cache.Groups[gk] {
				p := append(append([]string{}, base...), e.Name)
				if joinPathKey(p) == key {
					return "discovered"
				}
			}
		}
	}
	return "unknown"
}
