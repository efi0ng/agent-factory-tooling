package guard_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod/guard"
)

// aliveChildren lists the recorded children still running: a pid that exists and is not a zombie
// (an init that does not reap leaves killed orphans as Z, which kill -0 still finds).
const aliveChildren = `for pid in $(cat "$DIR/children"); do if [ -r /proc/$pid/status ] && ! grep -q '^State:[[:space:]]*Z' /proc/$pid/status; then echo "alive $pid"; fi; done; echo checked`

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
	t.Setenv("HOME", filepath.ToSlash(t.TempDir())) // the look also searches the home: an empty one, not the developer's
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
	return cloneIn(t, t.TempDir(), "work")
}

func cloneIn(t *testing.T, root, name string) string {
	t.Helper()
	origin, work := filepath.ToSlash(filepath.Join(root, name+"-origin.git")), filepath.ToSlash(filepath.Join(root, name))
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
		"an uncommitted file": {func(t *testing.T, w string) { os.WriteFile(filepath.Join(w, "scratch.txt"), []byte("x"), 0o600) }, "work: 1 uncommitted file, +1 -0"},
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
	t.Run("a worktree whose folder was deleted counts by its recorded head only", func(t *testing.T) {
		work := clone(t)
		gone := filepath.ToSlash(filepath.Join(filepath.Dir(work), "gone-tree"))
		git(t, work, "worktree", "add", "-q", "--detach", gone)
		os.RemoveAll(gone)
		if rc, out := look(t, work); rc != 0 {
			t.Fatalf("a pushed head with its folder gone: exit %d: %s", rc, out)
		}
		lost := filepath.ToSlash(filepath.Join(filepath.Dir(work), "lost-tree"))
		git(t, work, "worktree", "add", "-q", "--detach", lost)
		commit(t, lost, "lost")
		os.RemoveAll(lost)
		if rc, out := look(t, work); rc != 1 || !strings.Contains(out, "lost-tree: detached head (folder gone) with 1 commit(s)") {
			t.Fatalf("a lost commit with its folder gone: exit %d: %s", rc, out)
		}
	})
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

// VRL-1016: a worktree's uncommitted files are one line, named by the folder, counting files and lines added and removed
// over tracked changes against HEAD and untracked files git does not ignore; no file is named. A count git cannot make
// still prints a line and still exits 1.
func TestTheLookSumsUpAWorktreesUncommittedFilesInOneLine(t *testing.T) {
	work := clone(t)
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("kept", "a\nb\nc\n")
	write("gone", "a\nb\n")
	write(".gitignore", "ignored*\n")
	git(t, work, "add", "kept", "gone", ".gitignore")
	git(t, work, "commit", "-q", "-m", "more")
	git(t, work, "push", "-q", "origin", "main")
	write("kept", "a\nB\nc\nd\n")          // +2 -1
	os.Remove(filepath.Join(work, "gone")) // -2
	write("staged", "s\n")                 // +1, staged only
	git(t, work, "add", "staged")
	for i := range 12 { // +12 over 12 untracked files
		write("new"+strings.Repeat("x", i), "n\n")
	}
	write("binary", "\x00\x01\n\x00") // a file with no lines
	write("ignored.log", "1\n2\n3\n") // not counted
	rc, out := look(t, work)
	if want := "work: 16 uncommitted files, +15 -3\n"; rc != 1 || out != want {
		t.Fatalf("exit %d, want 1 with %q: %q", rc, want, out)
	}

	unborn := filepath.ToSlash(filepath.Join(t.TempDir(), "unborn"))
	git(t, filepath.Dir(unborn), "init", "-q", unborn)
	os.WriteFile(filepath.Join(unborn, "first"), []byte("x\n"), 0o600)
	if rc, out := look(t, unborn); rc != 1 || out != "unborn: uncommitted changes (git could not count them)\n" {
		t.Fatalf("a count git cannot make: exit %d: %q", rc, out)
	}
}

// Claim 1 (work lost): a repository the session cloned that the project does not list is looked at too, wherever it is
// under the home; hidden folders directly under the home and node_modules are not searched.
func TestTheLookFindsUnlistedRepositoriesUnderTheHomeButNotInHiddenFoldersOrNodeModules(t *testing.T) {
	listed := clone(t)
	home := filepath.ToSlash(t.TempDir())
	t.Setenv("HOME", home)
	for _, skipped := range []string{".cache/tool", "project/node_modules/dep"} {
		os.MkdirAll(filepath.Join(home, filepath.FromSlash(skipped)), 0o700)
		repo := cloneIn(t, filepath.Join(home, filepath.FromSlash(skipped)), "r")
		commit(t, repo, "lost")
	}
	if rc, out := look(t, listed); rc != 0 {
		t.Fatalf("repositories in a hidden folder and in node_modules were looked at: exit %d: %s", rc, out)
	}
	second := cloneIn(t, home, "second")
	commit(t, second, "lost")
	if rc, out := look(t, listed); rc != 1 || !strings.Contains(out, "/second: branch main has 1 commit(s)") {
		t.Fatalf("an unlisted repository under the home: exit %d: %s", rc, out)
	}
	git(t, second, "push", "-q", "origin", "main")
	if rc, out := look(t, listed, second); rc != 0 { // listed and found: looked at once, and now clean
		t.Fatalf("exit %d: %s", rc, out)
	}
}

// drive runs the guard's steps on a clock and a process list the test moves by hand; it prints "kept" or "cleared" for
// the lease marker after each step, then the report the step sent, if any ("R " and its JSON). extra is more settings of
// the guard, which win over the defaults. A fake cistore in the script's folder keeps the last report it was given.
func drive(t *testing.T, repo string, steps string, extra ...string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{"guard.sh": guard.GuardScript(), "look.sh": guard.LookScript(), "report.sh": guard.ReportScript(),
		// `cistore needs-you --open-file F -- ...` runs the test's own stub (NEEDS_STUB), with those arguments.
		"cistore": "#!/bin/sh\nif [ \"$1\" = needs-you ]; then echo ran >>\"$SENT.needs\"; exec sh \"$NEEDS_STUB\" \"$@\"; fi\nmkdir -p \"$SENT\" && cp \"$2\" \"$SENT/last.json\" && echo \"$CISTORE_JOB_FILE\" >>\"$SENT/jobs\"\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir = filepath.ToSlash(dir)
	script := ". " + dir + "/guard.sh\n" + `
now() { echo "$T"; }
as_work() { "$@"; }
proc() { mkdir -p "$PROC_DIR/$1"; printf 'Name:\t%s\nState:\t%s\nUid:\t%s\t%s\t%s\t%s\n' "$2" "$3" "$4" "$4" "$4" "$4" >"$PROC_DIR/$1/status"; }
settle() { n=0; while { [ -f "$RDIR/busy" ] || [ -f "$RDIR/needs.busy" ]; } && [ "$n" -lt 100 ] && [ -z "$NOSETTLE" ]; do sleep 0.1; n=$((n+1)); done; }
step() {
  T=$1; rm -f "$SENT/last.json"; guard_step; settle
  if [ -f "$MARKER" ]; then echo "$T kept"; else echo "$T cleared"; fi
  [ ! -f "$SENT/last.json" ] || echo "R $(cat "$SENT/last.json")"
}
[ -n "$CISTORE" ] || noted=1 # no report: nothing to say about it
[ -z "$REPORT" ] || { mkdir -p "$RDIR" && echo job >"$JOB_FILE"; }
last_busy=0
echo 99999999999 >"$MARKER"
proc 1 bash S 1000   # the session's own shell: ignored
proc 2 sleep S 0     # another user's program: not the work user's
stat() { printf '%s (%s) S 1 1 1 0 -1 0 0 0 0 0 0 0 %s %s 20 0 1 0\n' "$1" "$2" "$3" "$4" >"$PROC_DIR/$1/stat"; }
stat 1 "(a b) c" 0 0 # the name field holds spaces and brackets
` + steps
	cmd := exec.Command(tool(t, "sh"), "-c", script)
	cmd.Env = append(os.Environ(), "GUARD_SOURCED=1", "DIR="+dir, "PROC_DIR="+dir+"/proc", "WORK_UID=1000", "WORK_USER=agent", "IDLE_S=1800",
		"IGNORE=bash sshd", "REPOS="+repo, "LOOK_S=30", "LOOK="+dir+"/look.sh", "REPORT_SH="+dir+"/report.sh", "SENT="+dir+"/sent", "RDIR="+dir+"/rd")
	for _, e := range extra {
		cmd.Env = append(cmd.Env, strings.ReplaceAll(e, "@dir@", dir))
	}
	cmd.Env = append(cmd.Env, "DIR="+dir) // the folder is the test's, wherever extra points
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// reporting is the settings of a guard that reports: the fake cistore, a job file, and the status command if given.
func reporting(t *testing.T, status string) []string {
	t.Helper()
	tool(t, "jq")
	tool(t, "bash")
	return []string{"CISTORE=@dir@/cistore", "REPORT=1", "STATUS=" + status}
}

// bodyOf is a report's body, as the reader sees it.
type bodyOf struct {
	State    string          `json:"state"`
	IdleS    int             `json:"idle_s"`
	Unpushed *bool           `json:"unpushed"`
	Detail   []string        `json:"unpushed_detail"`
	GoesInS  *int            `json:"goes_in_s"`
	Removing bool            `json:"removing"`
	Status   json.RawMessage `json:"status"`
}

type reportOf struct {
	V      int    `json:"v"`
	Kind   string `json:"kind"`
	EveryS int    `json:"every_s"`
	Body   bodyOf `json:"body"`
}

// reportsIn are the reports a drive printed, in order.
func reportsIn(t *testing.T, out string) []reportOf {
	t.Helper()
	var all []reportOf
	for _, line := range strings.Split(out, "\n") {
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), "R "); ok {
			var r reportOf
			if err := json.Unmarshal([]byte(text), &r); err != nil {
				t.Fatalf("a report that is not JSON: %v: %s", err, text)
			}
			all = append(all, r)
		}
	}
	return all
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
	t.Run("commands that only ever ran between looks restart the clock", func(t *testing.T) {
		// the ignored shell's finished children used CPU between two looks; a new ignored process, and one that went, are no rise
		got := drive(t, work, `step 0
stat 1 "(a b) c" 0 7; step 1000
rm -r "$PROC_DIR/1"; proc 6 sshd S 1000; stat 6 sshd 500 500; step 1200
step 2799; step 2800`)
		if want := "0 kept\n1000 kept\n1200 kept\n2799 kept\n2800 cleared"; got != want {
			t.Fatalf("got:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("a command a terminal server runs by itself does not restart the clock; the session's do", func(t *testing.T) {
		t.Setenv("IGNORE_CHILDREN", "sshd")
		got := drive(t, work, `proc 6 sshd S 1000; stat 6 sshd 5 5; step 0
stat 6 sshd 6 5; step 900; stat 6 sshd 900 5; step 1799; step 1800
echo 99999999999 >"$MARKER"; stat 1 "(a b) c" 0 7; step 1900   # the session's own shell`)
		if want := "0 kept\n900 kept\n1799 kept\n1800 cleared\n1900 kept"; got != want {
			t.Fatalf("got:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("the look list and drop run does not restart the clock; the session's own git does", func(t *testing.T) {
		t.Setenv("LOOK_LINE", guard.LookCommand(time.Minute, []string{"/repo"}))
		got := drive(t, work, `in_session() { proc "$1" "$2" S 1000; printf '%s (%s) S 9 %s %s 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0\n' "$1" "$2" "$1" "$3" >"$PROC_DIR/$1/stat"; }
step 0
in_session 50 timeout 50; printf 'bash\0-c\0%s' "$LOOK_LINE" >"$PROC_DIR/50/cmdline"; in_session 51 git 50; step 1000
rm -r "$PROC_DIR/50" "$PROC_DIR/51"; step 1799; step 1800`)
		if want := "0 kept\n1000 kept\n1799 kept\n1800 cleared"; got != want {
			t.Fatalf("got:\n%s\nwant:\n%s", got, want)
		}
		got = drive(t, work, `in_session() { proc "$1" "$2" S 1000; printf '%s (%s) S 9 %s %s 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0\n' "$1" "$2" "$1" "$3" >"$PROC_DIR/$1/stat"; }
step 0
printf 'opencode' >"$PROC_DIR/1/cmdline"; in_session 60 git 1; step 1000   # the session's
rm -r "$PROC_DIR/60"; step 2799; step 2800
echo 99999999999 >"$MARKER"; in_session 61 git 999; step 3000   # its session's leader is gone: unsure is work
rm -r "$PROC_DIR/61"; step 4799`)
		if want := "0 kept\n1000 kept\n2799 kept\n2800 cleared\n3000 kept\n4799 kept"; got != want {
			t.Fatalf("got:\n%s\nwant:\n%s", got, want)
		}
	})
	t.Run("the removal rests on a look of its own step: work saved after the last look keeps the pod", func(t *testing.T) {
		// clean at 1750, a file saved before 1800: the step that reaches the idle time looks again, and must not act on 1750's look
		out := drive(t, work, `printf '[ ! -f "$DIR/dirty" ]\n' >"$DIR/stub.sh"; step 0; step 1750; : >"$DIR/dirty"; step 1800; rm "$DIR/dirty"; step 1830`,
			"LOOK=@dir@/stub.sh")
		if want := "0 kept\n1750 kept\n1800 kept\n1830 cleared"; out != want {
			t.Fatalf("got:\n%s\nwant:\n%s", out, want)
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

// Claims 3 and 4: each report shows its state (working; idle with when the pod goes; unpushed work with what it is, at
// most 10 lines; a look that could not tell, which is never "pushed" and never clears the marker; the status line only as
// valid JSON), and the guard reports on after it clears the marker, with removing true, whatever the session then does.
func TestTheReportShowsEachStateAndGoesOnAfterTheMarkerIsCleared(t *testing.T) {
	work := clone(t)
	one := func(t *testing.T, repo, status, steps string) (reportOf, string) {
		t.Helper()
		out := drive(t, repo, steps, reporting(t, status)...)
		got := reportsIn(t, out)
		if len(got) == 0 {
			t.Fatalf("no report:\n%s", out)
		}
		return got[0], out
	}
	t.Run("working", func(t *testing.T) {
		r, _ := one(t, work, `echo '{"branch":"main"}'`, "proc 3 node S 1000; step 0")
		b := r.Body
		if r.V != 1 || r.Kind != "dev" || r.EveryS != 60 || b.State != "working" || b.IdleS != 0 || b.Unpushed == nil || *b.Unpushed || b.GoesInS != nil || b.Removing || string(b.Status) != `{"branch":"main"}` {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("idle, everything pushed, then removed, then work again", func(t *testing.T) {
		out := drive(t, work, "step 0; step 600; step 1740; step 1800; proc 3 node S 1000; step 1900", reporting(t, "")...)
		got := reportsIn(t, out)
		if len(got) != 5 {
			t.Fatalf("%d reports:\n%s", len(got), out)
		}
		for i, want := range []struct {
			state    string
			idle     int
			goes     int // -1: null
			removing bool
		}{{"idle", 0, 1800, false}, {"idle", 600, 1200, false}, {"idle", 1740, 60, false}, {"idle", 1800, 0, true}, {"working", 0, -1, true}} {
			b := got[i].Body
			if b.State != want.state || b.IdleS != want.idle || b.Removing != want.removing || b.Unpushed == nil || *b.Unpushed ||
				(want.goes < 0) != (b.GoesInS == nil) || (b.GoesInS != nil && *b.GoesInS != want.goes) || string(b.Status) != "null" {
				t.Errorf("report %d: %+v", i, b)
			}
		}
		// the marker went at 1800 and was not written back when the session worked again at 1900
		if !strings.Contains(out, "1740 kept") || !strings.Contains(out, "1800 cleared") || !strings.Contains(out, "1900 cleared") {
			t.Errorf("the marker: %s", out)
		}
	})
	t.Run("unpushed work is named, in at most 10 lines, and keeps the marker", func(t *testing.T) {
		dirty := clone(t)
		for i := range 15 { // 15 lines: one for each branch
			git(t, dirty, "switch", "-q", "-c", "feature"+strings.Repeat("x", i))
			commit(t, dirty, "commit"+strings.Repeat("x", i))
		}
		r, out := one(t, dirty, "", "step 0; step 1800")
		b := r.Body
		if b.Unpushed == nil || !*b.Unpushed || len(b.Detail) != 10 || !strings.Contains(b.Detail[0], "has 1 commit(s)") || b.GoesInS != nil || !strings.Contains(out, "1800 kept") {
			t.Fatalf("%+v\n%s", b, out)
		}
	})
	t.Run("a look that fails or runs out of time is null, never pushed, and keeps the marker", func(t *testing.T) {
		for name, stub := range map[string]string{"fails": "exit 7", "runs out of time": "sleep 30"} {
			t.Run(name, func(t *testing.T) {
				out := drive(t, work, `echo '`+stub+`' >"$DIR/stub.sh"; step 0; step 1800`, append(reporting(t, ""), "LOOK=@dir@/stub.sh", "LOOK_S=1", "KILL_S=1")...)
				got := reportsIn(t, out)
				if len(got) != 2 || got[1].Body.Unpushed != nil || got[1].Body.GoesInS != nil || got[1].Body.Removing || !strings.Contains(out, "1800 kept") {
					t.Fatalf("%s", out)
				}
			})
		}
	})
	for name, c := range map[string]struct{ status, want string }{
		"a status that is JSON":        {`echo '{"ok":true}'`, `{"ok":true}`},
		"a status that is not JSON":    {`echo not json`, "null"},
		"a status of two values":       {`echo '1 2'`, "null"},
		"a status that fails":          {`echo '{"ok":true}'; exit 1`, "null"},
		"a status that prints nothing": {`true`, "null"},
	} {
		t.Run(name, func(t *testing.T) {
			if r, _ := one(t, work, c.status, "step 0"); string(r.Body.Status) != c.want {
				t.Fatalf("status %s, want %s", r.Body.Status, c.want)
			}
		})
	}
}

// Claim 1: the guard's own look and status command never restart the idle clock, also while they run: the look comes every
// minute while idle and every 5 minutes while working, the status command with each report, and a session left alone is
// still removed at the whole idle time. A pod whose processes cannot be read is not idle.
func TestTheGuardsOwnLookAndStatusCommandNeverMoveTheIdleClock(t *testing.T) {
	work := clone(t)
	// each shows itself as a process of the work user for as long as it runs, as the real ones would to a scan that met them
	setup := `cat >"$DIR/look-stub.sh" <<'EOF'
mkdir -p "$PROC_DIR/90" && printf 'Name:\tgit\nState:\tS\nUid:\t1000\t1000\t1000\t1000\n' >"$PROC_DIR/90/status"
echo ran >>"$DIR/looks"
sleep 1
rm -r "$PROC_DIR/90"
EOF
`
	status := `mkdir -p "$PROC_DIR/91" && printf "Name:\tnode\nState:\tS\nUid:\t1000\t1000\t1000\t1000\n" >"$PROC_DIR/91/status"; echo ran >>"$DIR/statuses"; sleep 0.2; rm -r "$PROC_DIR/91"; echo "{}"`
	env := append(reporting(t, status), "LOOK=@dir@/look-stub.sh", "IDLE_S=300")
	count := `echo "looks $(wc -l <"$DIR/looks") statuses $(wc -l <"$DIR/statuses")"`
	t.Run("idle: a look and a status each minute, removed at the whole idle time", func(t *testing.T) {
		out := drive(t, work, setup+`i=0; while [ $i -le 300 ]; do step $i; i=$((i+60)); done; `+count, env...)
		kept := strings.Count(out, " kept")
		if kept != 5 || !strings.Contains(out, "\n300 cleared") || !strings.HasSuffix(out, "looks 6 statuses 6") {
			t.Fatalf("kept %d:\n%s", kept, out)
		}
	})
	t.Run("working: a look every 5 minutes, and a pod that cannot be read is working", func(t *testing.T) {
		out := drive(t, work, setup+`proc 3 node S 1000; i=0; while [ $i -le 600 ]; do step $i; i=$((i+60)); done; `+count, env...)
		if !strings.HasSuffix(out, "looks 3 statuses 11") || strings.Contains(out, "cleared") {
			t.Fatalf("%s", out)
		}
		out = drive(t, work, setup+`rm -r "${PROC_DIR:?}"/*; step 0; step 5000`, env...)
		if strings.Contains(out, "cleared") {
			t.Fatalf("a pod whose processes cannot be read was idle:\n%s", out)
		}
	})
}

// Claims 2 and 3: a look, a status command or a report that hangs delays no removal beyond its own time limit: the look is
// killed with everything it started (a leftover would count as work), a hung status command comes after the removal's
// decision, and a hung report is never waited for, never sent twice at once, and is killed with its children. A look that
// ran out of time is no "pushed": it leaves the marker.
func TestAHungLookStatusCommandOrReportDelaysNoRemovalAndLeavesNothingBehind(t *testing.T) {
	work := clone(t)
	hang := func(name string) string { // a program that starts a child and waits for it, both for a long time
		return `cat >"$DIR/` + name + `" <<'EOF'
#!/bin/sh
echo start >>"$DIR/starts"
sleep 300 &
echo $! >>"$DIR/children"
sleep 300
EOF
chmod +x "$DIR/` + name + `"
`
	}
	alive := aliveChildren
	t.Run("a hung look: the marker stays, it and its child are killed", func(t *testing.T) {
		out := drive(t, work, hang("hung-look.sh")+`step 0; step 1800; `+alive, append(reporting(t, ""), "LOOK=@dir@/hung-look.sh", "LOOK_S=1", "KILL_S=1", "IDLE_S=1800")...)
		if strings.Contains(out, "cleared") || strings.Contains(out, "alive") || !strings.HasSuffix(out, "checked") {
			t.Fatalf("%s", out)
		}
	})
	t.Run("a hung status command: the removal is decided before it, and it and its child are killed", func(t *testing.T) {
		out := drive(t, work, hang("hung-status.sh")+`step 0; step 1800; `+alive, append(reporting(t, `sh "$DIR/hung-status.sh"`), "STATUS_S=1", "KILL_S=1")...)
		if !strings.Contains(out, "1800 cleared") || strings.Contains(out, "alive") || len(reportsIn(t, out)) != 2 {
			t.Fatalf("%s", out)
		}
	})
	t.Run("a hung report: not waited for, not sent twice at once, killed with its child", func(t *testing.T) {
		wait := `waitfor() { n=0; while [ "$(cat "$DIR/starts" 2>/dev/null | wc -l)" -lt "$1" ] && [ $n -lt 100 ]; do sleep 0.1; n=$((n+1)); done; }
`
		out := drive(t, work, hang("hung-cistore")+wait+`step 0; waitfor 1; step 5; step 12; echo "started $(wc -l <"$DIR/starts")"
sleep 5; step 40; waitfor 2; echo "started $(wc -l <"$DIR/starts")"; sleep 5; `+alive,
			append(reporting(t, ""), "CISTORE=@dir@/hung-cistore", "IDLE_S=10", "REPORT_S=3", "KILL_S=1", "REPORT_EVERY=3", "NOSETTLE=1")...)
		want := "0 kept\n5 kept\n12 cleared\nstarted 1\n40 cleared\nstarted 2\nchecked"
		if out != want {
			t.Fatalf("got:\n%q\nwant:\n%q", out, want)
		}
	})
}

// buildReport runs the report script on the inputs; it returns the file it wrote ("" when it wrote none) and its exit status.
func buildReport(t *testing.T, detail []byte, status string, env ...string) (string, int) {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(p)
	}
	script := write("report.sh", []byte(guard.ReportScript()))
	cmd := exec.Command(tool(t, "sh"), script)
	cmd.Env = append(os.Environ(), "OUT="+filepath.ToSlash(dir)+"/out.json", "STATE=idle", "IDLE_FOR=5", "UNPUSHED=true", "GOES_IN=null", "REMOVING=false", "EVERY_S=60",
		"DETAIL_FILE="+write("detail", detail), "STATUS_FILE="+write("status", []byte(status)))
	cmd.Env = append(cmd.Env, env...)
	rc := 0
	if err := cmd.Run(); err != nil {
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatal(err)
		}
		rc = exit.ExitCode()
	}
	data, _ := os.ReadFile(filepath.Join(dir, "out.json"))
	return string(data), rc
}

// Decision 4 and the evidence plan: whatever bytes a file or branch name holds, the report is one valid JSON line of at
// most 8 KB; too much detail or status is left out, never cut in the middle; a status that is not one value is null; and
// with no jq it says so by its exit status and writes nothing.
func TestTheReportIsValidJSONOfAtMost8KBWhateverTheBytesAndNothingWithoutJq(t *testing.T) {
	tool(t, "jq")
	odd := []byte("a: uncommitted ?? caf\xc3\xa9 \xff\xfe \"quoted\" back\\slash \x1b[0m tab\t\x00nul\nsecond line\n\n")
	out, rc := buildReport(t, odd, `{"ok":true}`)
	var r reportOf
	if rc != 0 || json.Unmarshal([]byte(out), &r) != nil || len(r.Body.Detail) != 2 || !strings.Contains(r.Body.Detail[0], "café") || string(r.Body.Status) != `{"ok":true}` {
		t.Fatalf("exit %d: %s", rc, out)
	}
	control := []byte(strings.Repeat(strings.Repeat("\x1b", 190)+"\n", 12)) // each escapes to 6 bytes: far over 8 KB in all
	out, rc = buildReport(t, control, `{"ok":true}`)
	if rc != 0 || len(out) > 8192 || json.Unmarshal([]byte(out), &r) != nil || len(r.Body.Detail) != 0 || string(r.Body.Status) != "null" || r.Body.Unpushed == nil || !*r.Body.Unpushed {
		t.Fatalf("a report that is too big: exit %d, %d bytes: %.200s", rc, len(out), out)
	}
	big := `{"x":"` + strings.Repeat("y", 5000) + `"}`
	if out, _ = buildReport(t, nil, big); json.Unmarshal([]byte(out), &r) != nil || string(r.Body.Status) != "null" {
		t.Fatalf("a status over 4 KB: %.200s", out)
	}
	if out, rc = buildReport(t, nil, "", "PATH=/nonexistent"); rc == 0 || out != "" {
		t.Fatalf("with no jq: exit %d, %q", rc, out)
	}
}

// needsYou is the settings of a guard that runs the pod's `needs-you sync`: the fake cistore's relay runs stub, a shell
// script given the relay's arguments ($3 is the open-file); the removal is after 300 s idle, 3600 s with a question open.
func needsYou(t *testing.T, stub string) []string {
	t.Helper()
	return append(reporting(t, ""), "NEEDS_CMD=needs-you sync", "NEEDS_STUB=@dir@/stub-needs.sh", "NEEDS_EVERY=60", "NEEDS_S=1", "NEEDS_KEEP_S=3600",
		"IDLE_S=300", "KILL_S=1", "IGNORE=bash sshd needs-you", "IGNORE_CHILDREN=needs-you", "STUB_TEXT="+stub)
}

// Claims 1 to 3: the pod's needs-you leg runs beside the guard and never holds it up. A pod with a question open is kept
// past idle_minutes and, once the question is answered (a good run that sees none), the idle clock starts again; a run that
// fails or hangs keeps no pod (after three runs without a good one, the idle rule alone); a hung run is killed with what it
// started, and the guard goes on reporting and removing on time; the needs-you program and what it runs are no work.
func TestAPodWithAQuestionOpenIsKeptAndAFailingOrHungSyncKeepsNoPodAndNeverHoldsTheGuard(t *testing.T) {
	work := clone(t)
	// The stub: copies the count the test sets into the open-file, as the relay does after a put the service took.
	prepare := `printf '%s\n' "$STUB_TEXT" >"$DIR/stub-needs.sh"; `
	count := `[ ! -f "$DIR/count" ] || cp "$DIR/count" "$3"`
	run := func(t *testing.T, stub, steps string, extra ...string) string {
		t.Helper()
		return drive(t, work, prepare+steps, append(needsYou(t, stub), extra...)...)
	}
	loop := func(from, to int) string { // a step each minute
		return `i=` + strconv.Itoa(from) + `; while [ $i -le ` + strconv.Itoa(to) + ` ]; do step $i; i=$((i+60)); done; `
	}
	t.Run("a question open keeps the pod past the idle time; answered, the clock starts again", func(t *testing.T) {
		out := run(t, count, `echo 1 >"$DIR/count"; `+loop(0, 720)+`echo 0 >"$DIR/count"; `+loop(780, 1140), "NEEDS_KEEP_S=900")
		// the run at 780 writes the empty list's count and the step at 840 sees it: idle 300 s from there
		if !strings.Contains(out, "\n720 kept") || !strings.Contains(out, "\n1080 kept") || !strings.Contains(out, "\n1140 cleared") ||
			strings.Index(out, "cleared") != strings.Index(out, "1140 cleared")+5 {
			t.Fatalf("a question open did not keep the pod, or its answer did not restart the clock:\n%s", out)
		}
	})
	t.Run("a sync that fails keeps no pod, with a question or not", func(t *testing.T) {
		out := run(t, count+"; exit 1", `echo 1 >"$DIR/count"; `+loop(0, 300))
		if !strings.Contains(out, "\n300 cleared") {
			t.Fatalf("a failing sync kept the pod:\n%s", out)
		}
	})
	t.Run("a good run that went stale: the idle rule applies after three runs without one", func(t *testing.T) {
		out := run(t, `if [ -f "$DIR/broken" ]; then exit 1; fi; `+count, `echo 1 >"$DIR/count"; step 0; step 60; : >"$DIR/broken"; `+loop(120, 360))
		if !strings.Contains(out, "\n300 cleared") && !strings.Contains(out, "\n360 cleared") {
			t.Fatalf("a sync that stopped working kept the pod:\n%s", out)
		}
		if strings.Contains(out, "\n180 cleared") || strings.Contains(out, "\n240 cleared") {
			t.Fatalf("the pod went before the idle time:\n%s", out)
		}
	})
	t.Run("a hung sync is killed with its children and holds up no report or removal", func(t *testing.T) {
		hang := `echo start >>"$DIR/starts"; sleep 300 & echo $! >>"$DIR/children"; sleep 300`
		out := run(t, hang, `step 0; step 60; step 300; sleep 3; `+aliveChildren,
			"NOSETTLE=1", "NEEDS_S=1")
		if !strings.Contains(out, "300 cleared") || strings.Contains(out, "alive") || !strings.HasSuffix(out, "checked") || len(reportsIn(t, out)) < 2 {
			t.Fatalf("%s", out)
		}
		// a run that is still hung (8 s to its end) delays no step
		began := time.Now()
		out = run(t, hang, `step 0; step 60; step 300`, "NOSETTLE=1", "NEEDS_S=8")
		if took := time.Since(began); !strings.Contains(out, "300 cleared") || took > 6*time.Second {
			t.Fatalf("the steps took %s:\n%s", took, out)
		}
	})
	t.Run("the needs-you program and what it runs are no work", func(t *testing.T) {
		out := run(t, count, `proc 7 needs-you S 1000; proc 8 hc S 1000; step 0; stat 7 needs-you 0 0; step 300`, "IGNORE=bash sshd needs-you hc", "IGNORE_CHILDREN=needs-you hc")
		if !strings.Contains(out, "300 cleared") {
			t.Fatalf("%s", out)
		}
		s := guard.Settings{Idle: 30 * time.Minute, WorkUser: "agent", Repos: []string{"/r"}, Ignore: []string{"bash"}, Cistore: "/usr/local/bin/cistore",
			NeedsYou: &guard.NeedsYou{Binary: "/usr/local/bin/needs-you", File: "/etc/ny.toml", Every: time.Minute, Timeout: 2 * time.Minute, Keep: 12 * time.Hour}}
		if !strings.Contains(guard.GuardScript(), "WORK_EXEC='exec setpriv --reuid=") {
			t.Error("the sync does not run as the work user")
		}
		cmd := s.InstallCommand()
		for _, want := range []string{"IGNORE='bash needs-you'", "IGNORE_CHILDREN='needs-you'", "NEEDS_CMD='/usr/local/bin/needs-you sync --bus-stdio --config /etc/ny.toml'", "NEEDS_KEEP_S=43200", "NEEDS_S=120"} {
			if !strings.Contains(cmd, want) {
				t.Errorf("the guard's command lacks %s:\n%s", want, cmd)
			}
		}
	})
}
