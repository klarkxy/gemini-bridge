//go:build windows

package bridge

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func newPRATestDir(t *testing.T, tag string) string {
	t.Helper()
	base := `H:\Temp`
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatalf("create H:\\Temp: %v", err)
	}
	dir, err := os.MkdirTemp(base, "gb-pr-a-test-"+tag+"-")
	if err != nil {
		t.Fatalf("create temp dir under H:\\Temp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func makeJunction(t *testing.T, link, target string) {
	t.Helper()
	out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput()
	if err != nil {
		t.Fatalf("create NTFS junction %s -> %s: %v (%s)", link, target, err, strings.TrimSpace(string(out)))
	}
	t.Cleanup(func() { _ = os.Remove(link) })
}

func TestR1WorkspacePathArgRealPathAndJunctionEscape(t *testing.T) {
	base := newPRATestDir(t, "r1")
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside, filepath.Join(root, "sub")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(root, "escape")
	makeJunction(t, escapeLink, outside)
	roots := []string{root}
	cwd := root

	// Legal existing and not-yet-existing paths inside the workspace.
	for _, p := range []string{
		filepath.Join(root, "new-output.txt"),
		filepath.Join(root, "sub", "missing", "deep.txt"),
		"sub",
		`sub\missing.txt`,
		".",
	} {
		if code, msg := ValidateWorkspacePathArg(roots, cwd, p); code != "" {
			t.Fatalf("inside path %q rejected: %s %s", p, code, msg)
		}
	}

	// Lexically outside / relative escape.
	for _, p := range []string{
		filepath.Join(outside, "secret.txt"),
		filepath.Join(outside, "new.txt"),
		`..\outside\secret.txt`,
		`\\server\share\x`,
	} {
		if code, msg := ValidateWorkspacePathArg(roots, cwd, p); code != ErrCodeWorkspaceOutside {
			t.Fatalf("outside path %q: got %s %s", p, code, msg)
		}
	}

	// Existing file and not-yet-existing output under a junction pointing
	// outside the allowed root must both be rejected; the old lexical
	// short-circuit allowed them.
	for _, p := range []string{
		filepath.Join(escapeLink, "secret.txt"),
		filepath.Join(escapeLink, "new-output.txt"),
		filepath.Join(escapeLink, "nested", "new.txt"),
		`escape\secret.txt`,
		`escape\new.txt`,
	} {
		if code, msg := ValidateWorkspacePathArg(roots, cwd, p); code != ErrCodeWorkspaceOutside {
			t.Fatalf("junction escape %q: got %s %s", p, code, msg)
		}
	}

	// Docker mount source through a junction is resolved before the sensitive
	// path check: a junction to .ssh inside the workspace is hard denied.
	sshDir := filepath.Join(root, ".ssh")
	if err := os.MkdirAll(sshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sensLink := filepath.Join(root, "sens")
	makeJunction(t, sensLink, sshDir)
	if code, msg := checkHostMount(sensLink, cwd, roots); code != ErrCodeHardDenied {
		t.Fatalf("sensitive resolved mount: got %s %s", code, msg)
	}
	if code, msg := dockerValidateArgs([]string{"run", "-v", sensLink + ":/data", "img"}, cwd, roots); code != ErrCodeHardDenied {
		t.Fatalf("docker sensitive resolved mount: got %s %s", code, msg)
	}

	// Dangling junction (target removed after creation) must be rejected, not
	// silently re-attached lexically inside the root.
	danglingTarget := filepath.Join(base, "dangling-target")
	if err := os.MkdirAll(danglingTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	danglingLink := filepath.Join(root, "dangling")
	makeJunction(t, danglingLink, danglingTarget)
	if err := os.RemoveAll(danglingTarget); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		filepath.Join(danglingLink, "file.txt"),
		`dangling\file.txt`,
	} {
		v := e0EvalWorkspacePath(roots, cwd, p)
		if v == "" {
			t.Fatalf("dangling junction %q was accepted", p)
		}
	}
}

// e0EvalWorkspacePath is a tiny indirection so the dangling-link assertion can
// report the error code in failure messages.
func e0EvalWorkspacePath(roots []string, cwd, p string) string {
	if code, _ := ValidateWorkspacePathArg(roots, cwd, p); code != "" {
		return code
	}
	return ""
}
