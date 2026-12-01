package publish_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/review/publish"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com", "GIT_CONFIG_GLOBAL=", "GIT_CONFIG_SYSTEM=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// A record lands as a folder on the records branch, beside what is already there, and the deploy key never touches a
// file in the repository.
func TestAPublishedRecordLandsBesideTheOnesThatAreThere(t *testing.T) {
	// A Windows temp path (backslashes, a space) and one with a quote reach ssh whole when a POSIX shell reads the command.
	for _, key := range []string{`E:\Users\a b\Temp\review-publish-1\deploy_key`, `/tmp/it's here/deploy_key`} {
		out, err := exec.Command("bash", "-c", `printf '%s\n' `+publish.SSHCommand(key)).Output()
		words := strings.Split(strings.TrimSpace(string(out)), "\n")
		if err != nil || len(words) < 3 || words[2] != strings.ReplaceAll(key, `\`, "/") {
			t.Fatalf("%s: ssh was given %q (%v)", key, words, err)
		}
	}
	root := t.TempDir()
	bare := filepath.Join(root, "origin.git")
	git(t, root, "init", "-q", "--bare", "--initial-branch=records", bare)
	seed := filepath.Join(root, "seed")
	git(t, root, "init", "-q", "--initial-branch=records", seed)
	if err := os.WriteFile(filepath.Join(seed, "keep.txt"), []byte("kept"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "-q", "-m", "seed")
	git(t, seed, "push", "-q", bare, "records")

	p := publish.Git{RepoURL: bare, Ref: "records", AuthorName: "t", AuthorEmail: "t@example.com", DeployKey: "SENTINEL-KEY"}
	for _, run := range []string{"run1", "run2"} {
		if err := p.Publish(context.Background(), "review/"+run, map[string][]byte{"result.json": []byte(run), "tests/test_a.py": []byte("t")}, run); err != nil {
			t.Fatal(err)
		}
	}
	check := filepath.Join(root, "check")
	git(t, root, "clone", "-q", "--branch", "records", bare, check)
	for path, want := range map[string]string{"keep.txt": "kept", "review/run1/result.json": "run1", "review/run2/tests/test_a.py": "t"} {
		got, err := os.ReadFile(filepath.Join(check, filepath.FromSlash(path)))
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q, %v", path, got, err)
		}
	}
	if out, err := exec.Command("git", "-C", check, "grep", "-l", "SENTINEL-KEY").Output(); err == nil {
		t.Fatalf("the key is in the repository: %s", out)
	}
}
