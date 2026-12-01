package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const exclude = "docs/,.agent-memories/,changes/,tools/changes/,test/,*.md,test_*.py"

func lines(n int) string { return strings.Repeat("x\n", n) }

// git runs a git command in dir with an identity of its own.
func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=", "GIT_CONFIG_SYSTEM=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// Claim 7: `needed` counts added code lines of the branch's diff against a base: 29 no, 30 yes; only docs, .md, test/ and
// test_*.py no; a deletion alone no.
func TestNeededCountsOnlyAddedCodeLines(t *testing.T) {
	cases := []struct {
		name   string
		write  map[string]string
		remove []string
		want   string
	}{
		{"29 lines", map[string]string{"app/a.go": lines(29)}, nil, "no 29"},
		{"30 lines", map[string]string{"app/a.go": lines(30)}, nil, "yes 30"},
		{"only what is not code", map[string]string{"docs/a.txt": lines(99), "README.md": lines(99), "test/t.go": lines(99), "app/test_x.py": lines(99),
			".agent-memories/w/log.txt": lines(99), "changes/x.txt": lines(99), "tools/changes/y.txt": lines(99)}, nil, "no 0"},
		{"a folder that only looks excluded is code", map[string]string{"src/changes/z.py": lines(30), "tools/changes/y.txt": lines(99)}, nil, "yes 30"},
		{"a deletion alone", nil, []string{"app/old.go"}, "no 0"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			git(t, dir, "init", "-q")
			if err := os.MkdirAll(filepath.Join(dir, "app"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "app", "old.go"), []byte(lines(50)), 0o644); err != nil {
				t.Fatal(err)
			}
			git(t, dir, "add", "-A")
			git(t, dir, "commit", "-q", "-m", "base")
			for name, text := range c.write {
				path := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for _, name := range c.remove {
				_ = os.Remove(filepath.Join(dir, filepath.FromSlash(name)))
			}
			git(t, dir, "add", "-A")
			git(t, dir, "commit", "-q", "-m", "branch")
			var out, errs bytes.Buffer
			code := runMain([]string{"needed", "--repo", dir, "--base", "HEAD~1", "--exclude", exclude, "--min-lines", "30"}, &out, &errs)
			if got := strings.TrimSpace(out.String()); code != 0 || got != c.want {
				t.Fatalf("exit %d, %q, want %q (%s)", code, got, c.want, errs.String())
			}
		})
	}
}
