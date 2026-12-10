package guard_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod/guard"
)

func tool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s is not installed here, so the pod's scripts were not run", name)
	}
	return path
}

// gitEnv keeps a developer's own git settings out of the repositories a test builds.
func gitEnv(t *testing.T) {
	t.Helper()
	empty := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"GIT_CONFIG_GLOBAL": empty, "GIT_CONFIG_NOSYSTEM": "1", "GIT_AUTHOR_NAME": "t", "GIT_AUTHOR_EMAIL": "t@example.com",
		"GIT_COMMITTER_NAME": "t", "GIT_COMMITTER_EMAIL": "t@example.com"} {
		t.Setenv(k, v)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(tool(t, "git"), append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func commit(t *testing.T, dir, file string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, file), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", file)
	git(t, dir, "commit", "-q", "-m", file)
}

// clone is a full clone of a bare "origin" with one pushed commit: nothing in it is unpushed.
func clone(t *testing.T) string {
	t.Helper()
	gitEnv(t)
	root := t.TempDir()
	origin, work := filepath.ToSlash(filepath.Join(root, "origin.git")), filepath.ToSlash(filepath.Join(root, "work"))
	git(t, root, "init", "-q", "--bare", "-b", "main", origin)
	git(t, root, "clone", "-q", origin, work)
	commit(t, work, "first")
	git(t, work, "push", "-q", "origin", "main")
	return work
}

// look runs the look script on the repositories, as a shell would from the pod's command: the exit status and output.
func look(t *testing.T, repos ...string) (int, string) {
	t.Helper()
	cmd := exec.Command(tool(t, "sh"), append([]string{"-c", guard.LookScript(), "look"}, repos...)...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), string(out)
	}
	t.Fatal(err)
	return 0, ""
}

// Claims 1 and 2: the look finds uncommitted files, stashes, commits on a local branch and commits on a detached head in
// a second worktree, each by name, and finds nothing in a clean clone or after a push; a missing folder, a git error and
// a look that runs out of time each count as unpushed, never as nothing.
func TestTheLookNamesEveryKindOfUnpushedWorkAndAFailedLookCountsAsUnpushed(t *testing.T) {
	t.Run("a clean clone", func(t *testing.T) {
		if rc, out := look(t, clone(t)); rc != 0 || out != "" {
			t.Fatalf("exit %d: %s", rc, out)
		}
	})
	for name, c := range map[string]struct {
		prepare func(t *testing.T, work string)
		want    string
	}{
		"an uncommitted file": {func(t *testing.T, w string) { os.WriteFile(filepath.Join(w, "scratch.txt"), []byte("x"), 0o600) }, "uncommitted ?? scratch.txt"},
		"a stash": {func(t *testing.T, w string) {
			os.WriteFile(filepath.Join(w, "first"), []byte("changed"), 0o600)
			git(t, w, "stash", "-q")
		}, "1 stash(es)"},
		"a commit on a local branch": {func(t *testing.T, w string) { git(t, w, "switch", "-q", "-c", "feature"); commit(t, w, "second") }, "branch feature has 1 commit(s)"},
		"a commit on a detached head in another worktree": {func(t *testing.T, w string) {
			wt := filepath.ToSlash(filepath.Join(filepath.Dir(w), "second-tree"))
			git(t, w, "worktree", "add", "-q", "--detach", wt)
			commit(t, wt, "lost")
		}, "second-tree: detached head with 1 commit(s)"},
		"a missing folder": {func(t *testing.T, w string) { os.RemoveAll(w) }, "the folder is missing"},
		"a folder that is no repository": {func(t *testing.T, w string) {
			os.RemoveAll(w)
			os.Mkdir(w, 0o700)
		}, "git cannot read it"},
	} {
		t.Run(name, func(t *testing.T) {
			work := clone(t)
			c.prepare(t, work)
			rc, out := look(t, work)
			if rc != 1 || !strings.Contains(out, c.want) {
				t.Fatalf("exit %d, want 1 with %q: %s", rc, c.want, out)
			}
		})
	}
	t.Run("a pushed branch is safe", func(t *testing.T) {
		work := clone(t)
		git(t, work, "switch", "-q", "-c", "feature")
		commit(t, work, "second")
		git(t, work, "push", "-q", "origin", "feature")
		if rc, out := look(t, work); rc != 0 {
			t.Fatalf("exit %d: %s", rc, out)
		}
	})
	t.Run("a look that runs out of time", func(t *testing.T) {
		work := clone(t)
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 3\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", filepath.ToSlash(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
		stdout, err := os.Create(filepath.Join(t.TempDir(), "out")) // not a pipe: the orphaned sleep must not hold the test
		if err != nil {
			t.Fatal(err)
		}
		defer stdout.Close()
		cmd := exec.Command(tool(t, "sh"), "-c", guard.LookCommand(time.Second, []string{work}))
		cmd.Stdout = stdout
		err = cmd.Run()
		if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 124 {
			t.Fatalf("want exit 124, got %v", err)
		}
	})
}

// drive runs the guard's steps on a clock and a process list the test moves by hand; it prints "kept" or "cleared" for
// the lease marker after each step.
func drive(t *testing.T, repo string, steps string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"guard.sh": guard.GuardScript(), "look.sh": guard.LookScript()} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir = filepath.ToSlash(dir)
	script := ". " + dir + "/guard.sh\n" + `
now() { echo "$T"; }
as_work() { "$@"; }
proc() { mkdir -p "$PROC_DIR/$1"; printf 'Name:\t%s\nState:\t%s\nUid:\t%s\t%s\t%s\t%s\n' "$2" "$3" "$4" "$4" "$4" "$4" >"$PROC_DIR/$1/status"; }
step() { T=$1; guard_step; if [ -f "$MARKER" ]; then echo "$T kept"; else echo "$T cleared"; fi; }
last_busy=0
echo 99999999999 >"$MARKER"
proc 1 bash S 1000   # the session's own shell: ignored
proc 2 sleep S 0     # another user's program: not the work user's
` + steps
	cmd := exec.Command(tool(t, "sh"), "-c", script)
	cmd.Env = append(os.Environ(), "GUARD_SOURCED=1", "DIR="+dir, "PROC_DIR="+dir+"/proc", "WORK_UID=1000", "WORK_USER=agent", "IDLE_S=1800",
		"IGNORE=bash sshd", "REPOS="+repo, "LOOK_S=30", "LOOK="+dir+"/look.sh")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// Claim 3: the marker is cleared only after the whole idle time with nothing unpushed, and any program of the work user
// (a zombie, a program of the ignore list or another user's excepted) restarts the clock; unpushed work or a failed look
// leaves it however long the idle.
func TestTheGuardClearsTheMarkerOnlyAfterTheWholeIdleTimeAndAnyWorkRestartsIt(t *testing.T) {
	work := clone(t)
	t.Run("idle the whole time", func(t *testing.T) {
		got := drive(t, work, "step 0; step 900; step 1799; step 1800")
		if want := "0 kept\n900 kept\n1799 kept\n1800 cleared"; got != want {
			t.Fatalf("got:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("a program restarts the clock; a zombie does not", func(t *testing.T) {
		got := drive(t, work, `step 0
proc 3 node S 1000; step 1000   # work: the clock restarts at 1000
rm -r "$PROC_DIR/3"; proc 4 node Z 1000; step 2000   # a zombie is not running
step 2799; step 2800`)
		if want := "0 kept\n1000 kept\n2000 kept\n2799 kept\n2800 cleared"; got != want {
			t.Fatalf("got:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("unpushed work and a failed look keep the pod", func(t *testing.T) {
		os.WriteFile(filepath.Join(work, "scratch.txt"), []byte("x"), 0o600)
		got := drive(t, work, `step 5000; step 9000
step 10000`)
		if want := "5000 kept\n9000 kept\n10000 kept"; got != want {
			t.Fatalf("unpushed: got:\n%s", got)
		}
		got = drive(t, work+"-gone", "step 5000")
		if got != "5000 kept" {
			t.Fatalf("a look that fails: got:\n%s", got)
		}
	})
}
