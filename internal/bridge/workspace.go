package bridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ExpandHomeDir expands a leading ~ to the user's home directory.
func ExpandHomeDir(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "~" || strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
			if trimmed == "~" {
				return home
			}
			return filepath.Join(home, trimmed[2:])
		}
	}
	return trimmed
}

// NormalizeWorkspaceInput validates an absolute local directory path. It
// rejects relative paths, drive-relative paths, UNC/network paths and device
// paths (\\?\, \\.\).
func NormalizeWorkspaceInput(p string, expandHome bool) (string, error) {
	s := strings.TrimSpace(p)
	if s == "" {
		return "", errors.New("empty path")
	}
	if strings.ContainsAny(s, "\x00\r\n") {
		return "", errors.New("path contains control characters")
	}
	if expandHome {
		s = ExpandHomeDir(s)
	}
	if strings.HasPrefix(s, `\\`) || strings.HasPrefix(s, `//`) {
		return "", errors.New("UNC/network and device paths are not allowed")
	}
	if len(s) >= 2 && s[1] == ':' && (len(s) == 2 || (s[2] != '\\' && s[2] != '/')) {
		return "", errors.New("drive-relative paths are not allowed")
	}
	if !filepath.IsAbs(s) {
		return "", errors.New("relative paths are not allowed")
	}
	return filepath.Clean(s), nil
}

func canonicalLower(p string) string {
	p = filepath.Clean(p)
	vol := filepath.VolumeName(p)
	rest := strings.TrimRight(p[len(vol):], `\/`)
	return strings.ToLower(vol + rest)
}

// PathWithin reports whether target is root or lives under root (case-insensitive
// on Windows, segment-aware).
func PathWithin(root, target string) bool {
	r := canonicalLower(root)
	t := canonicalLower(target)
	if r == "" || t == "" {
		return false
	}
	if r == t {
		return true
	}
	if strings.HasSuffix(r, `\`) || strings.HasSuffix(r, "/") {
		return strings.HasPrefix(t, r)
	}
	sep := string(filepath.Separator)
	return strings.HasPrefix(t, r+sep) || strings.HasPrefix(t, r+"/")
}

// ValidateWorkspace validates configured workspace roots and default dir.
func ValidateWorkspace(w WorkspaceConfig) error {
	if len(w.Roots) == 0 {
		if w.Default != "" {
			return errors.New("workspace default requires at least one allowed root")
		}
		return nil
	}
	seen := map[string]bool{}
	realRoots := make([]string, 0, len(w.Roots))
	for _, root := range w.Roots {
		norm, err := NormalizeWorkspaceInput(root, false)
		if err != nil {
			return fmt.Errorf("invalid workspace root %q: %v", root, err)
		}
		info, err := os.Stat(norm)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("workspace root does not exist or is not a directory: %q", root)
		}
		real, err := RealPath(norm)
		if err != nil {
			return fmt.Errorf("resolve workspace root %q: %v", root, err)
		}
		key := canonicalLower(real)
		if seen[key] {
			return fmt.Errorf("duplicate workspace root %q", root)
		}
		seen[key] = true
		realRoots = append(realRoots, real)
	}
	if w.Default != "" {
		norm, err := NormalizeWorkspaceInput(w.Default, false)
		if err != nil {
			return fmt.Errorf("invalid workspace default %q: %v", w.Default, err)
		}
		info, err := os.Stat(norm)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("workspace default does not exist or is not a directory: %q", w.Default)
		}
		real, err := RealPath(norm)
		if err != nil {
			return fmt.Errorf("resolve workspace default %q: %v", w.Default, err)
		}
		inside := false
		for _, r := range realRoots {
			if PathWithin(r, real) {
				inside = true
				break
			}
		}
		if !inside {
			return fmt.Errorf("workspace default %q is outside allowed roots", w.Default)
		}
	}
	return nil
}

// ResolveWorkspaceCwd resolves and validates the request cwd against the
// configured workspace. It never silently falls back when a supplied cwd is
// invalid; the default dir is used only when requested is empty.
func ResolveWorkspaceCwd(w WorkspaceConfig, requested string) (resolved, errCode, msg string) {
	if len(w.Roots) == 0 {
		return "", ErrCodeWorkspaceNotConfigured, "no workspace roots configured; ask the host to add one with gbctl workspace add"
	}
	candidate := strings.TrimSpace(requested)
	if candidate == "" {
		candidate = strings.TrimSpace(w.Default)
		if candidate == "" {
			return "", ErrCodeCwdRequired, "no cwd supplied and no default workspace configured"
		}
	}
	norm, err := NormalizeWorkspaceInput(candidate, false)
	if err != nil {
		return "", ErrCodeWorkspaceInvalid, "invalid cwd: " + err.Error()
	}
	info, err := os.Stat(norm)
	if err != nil || !info.IsDir() {
		return "", ErrCodeWorkspaceInvalid, fmt.Sprintf("cwd does not exist or is not a directory: %s", candidate)
	}
	real, err := RealPath(norm)
	if err != nil {
		return "", ErrCodeWorkspaceInvalid, "cannot resolve cwd: " + err.Error()
	}
	for _, root := range w.Roots {
		rootReal, rerr := RealPath(root)
		if rerr != nil {
			continue
		}
		if PathWithin(rootReal, real) {
			return real, "", ""
		}
	}
	return "", ErrCodeWorkspaceOutside, "cwd is outside the configured workspace roots: " + real
}

// ValidateWorkspacePathArg checks a path-like argument (e.g. docker mount
// source, git -C, kubectl -f) against the allowed workspace roots.
func ValidateWorkspacePathArg(roots []string, cwd, raw string) (errCode, msg string) {
	if len(roots) == 0 {
		return ErrCodeWorkspaceNotConfigured, "no workspace roots configured"
	}
	arg := strings.TrimSpace(raw)
	if arg == "" {
		return ErrCodeWorkspaceInvalid, "empty path argument"
	}
	if strings.ContainsAny(arg, "\x00\r\n") {
		return ErrCodeWorkspaceInvalid, "path argument contains control characters"
	}
	if strings.HasPrefix(arg, `\\`) || strings.HasPrefix(arg, `//`) {
		return ErrCodeWorkspaceOutside, "UNC/network and device paths are not allowed: " + arg
	}
	var candidate string
	if filepath.IsAbs(arg) {
		if len(arg) >= 2 && arg[1] == ':' && len(arg) > 2 && arg[2] != '\\' && arg[2] != '/' {
			return ErrCodeWorkspaceInvalid, "drive-relative path is not allowed: " + arg
		}
		candidate = filepath.Clean(arg)
	} else {
		if len(arg) >= 2 && arg[1] == ':' {
			return ErrCodeWorkspaceInvalid, "drive-relative path is not allowed: " + arg
		}
		candidate = filepath.Clean(filepath.Join(cwd, arg))
	}
	checkReal := func(root, target string) bool {
		if PathWithin(root, target) {
			return true
		}
		if r, err := RealPath(target); err == nil {
			if rr, err2 := RealPath(root); err2 == nil && PathWithin(rr, r) {
				return true
			}
		}
		return false
	}
	for _, root := range roots {
		normRoot, err := NormalizeWorkspaceInput(root, false)
		if err != nil {
			continue
		}
		if checkReal(normRoot, candidate) {
			return "", ""
		}
	}
	return ErrCodeWorkspaceOutside, "path is outside the configured workspace roots: " + arg
}

// DefaultGBInstallDir returns ~/.gemini/users/user1.
func DefaultGBInstallDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return filepath.Join(".gemini", "users", "user1")
	}
	return filepath.Join(home, ".gemini", "users", "user1")
}
