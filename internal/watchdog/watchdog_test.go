package watchdog_test

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/provider/runpod"
	"github.com/efi0ng/agent-factory-tooling/internal/provider/vast"
	"github.com/efi0ng/agent-factory-tooling/internal/watchdog"
)

// shell is the sh the script runs under; without one the test is skipped, which the run's output shows.
func shell(t *testing.T) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is not installed here, so the watchdog script was not run")
	}
	return sh
}

// write puts the script (with removeSelf in it) in a folder of its own and returns its path as sh reads it.
func write(t *testing.T, removeSelf string) (dir, script string) {
	t.Helper()
	dir = t.TempDir()
	script = filepath.Join(dir, "watchdog.sh")
	if err := os.WriteFile(script, []byte(watchdog.Script(removeSelf)), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(dir), filepath.ToSlash(script)
}

// drive runs a driver script that sources the watchdog without starting it, so it can call its steps on a clock it moves.
func drive(t *testing.T, removeSelf, driver string, env ...string) string {
	t.Helper()
	dir, script := write(t, removeSelf)
	cmd := exec.Command(shell(t), "-c", ". "+script+"\n"+driver)
	cmd.Env = append(os.Environ(), append([]string{"WATCHDOG_SOURCED=1", "DIR=" + dir}, env...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// Claim: on the pod, a lease marker that has not expired keeps it busy, so it is never removed; an expired marker or
// none is idle, and removal comes after idle_minutes (IDLE_S) of it. The age cap is its own process: with the idle loop
// killed it still removes the pod at CAP_S. The pod's own credentials do the removing, read from its environment.
func TestWatchdogCountsIdleOnlyWithoutALeaseAndEndsAtTheCap(t *testing.T) {
	// A clock moved by hand: now() reads T.
	const clock = `
now() { echo "$T"; }
remove_self() { echo "REMOVED at $T"; }
IDLE_S=300
step() { T=$1; idle_step; }
`
	t.Run("no marker is idle", func(t *testing.T) {
		got := drive(t, "  :", clock+`
last_busy=0
for t in 0 100 299; do step $t; done; echo "kept through 299"
step 300`)
		if got != "kept through 299\nREMOVED at 300" {
			t.Fatalf("got %q", got)
		}
	})
	t.Run("an unexpired marker is never idle; an expired one counts as idle", func(t *testing.T) {
		got := drive(t, "  :", clock+`
last_busy=0
echo 5000 > "$MARKER"
t=0; while [ $t -lt 5000 ]; do step $t; t=$((t + 100)); done; echo "kept while leased"
for t in 5000 5100 5199; do step $t; done; echo "kept 299 s after the last lease"
step 5200
echo garbage > "$MARKER"; removed=; last_busy=5200; step 5499; echo "garbage kept"; step 5500`)
		want := "kept while leased\nkept 299 s after the last lease\nREMOVED at 5200\ngarbage kept\nREMOVED at 5500"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
	t.Run("the cap removes the pod with the idle loop dead", func(t *testing.T) {
		dir, script := write(t, "  echo REMOVED")
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, shell(t), script)
		// The lease never expires within the test, so only the cap can remove the pod.
		cmd.Env = append(os.Environ(), "DIR="+dir, "IDLE_S=3600", "CAP_S=1", "TICK=0.05")
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		lines := make(chan string)
		go func() {
			defer close(lines)
			for s := bufio.NewScanner(stdout); s.Scan(); {
				lines <- s.Text()
			}
		}()
		next := func() string {
			select {
			case l := <-lines:
				return l
			case <-ctx.Done():
				return "(nothing before the time limit)"
			}
		}
		var pids []string // "watchdog: idle loop <pid>, cap loop <pid>"
		for _, f := range strings.Fields(strings.NewReplacer(",", " ").Replace(next())) {
			if f != "" && strings.Trim(f, "0123456789") == "" {
				pids = append(pids, f)
			}
		}
		if len(pids) != 2 {
			t.Fatalf("no start line with both loops: %v", pids)
		}
		// Whatever happens, no loop is left running.
		defer exec.Command(shell(t), "-c", "kill "+pids[0]+" "+pids[1]+" 2>/dev/null").Run()
		if out, err := exec.Command(shell(t), "-c", "kill "+pids[0]).CombinedOutput(); err != nil {
			t.Fatalf("kill %s: %v %s", pids[0], err, out)
		}
		if got := next(); got != "REMOVED" {
			t.Fatalf("the cap did not remove the pod: %q", got)
		}
		if err := cmd.Wait(); err != nil {
			t.Fatalf("the watchdog ended with %v", err)
		}
	})
	t.Run("self-removal uses the pod's own credentials", func(t *testing.T) {
		bin := t.TempDir()
		log := filepath.ToSlash(filepath.Join(bin, "curl.log"))
		curl := "#!/bin/sh\necho \"$*\" >> " + log + "\necho 200\n" // the removals send its output to /dev/null or read the status from it
		if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(curl), 0o700); err != nil {
			t.Fatal(err)
		}
		environ := filepath.Join(t.TempDir(), "environ")
		const pod = "RUNPOD_API_KEY=pod-own-key\x00RUNPOD_POD_ID=pod42\x00CONTAINER_API_KEY=vast-own-key\x00CONTAINER_ID=777\x00"
		if err := os.WriteFile(environ, []byte(pod), 0o600); err != nil {
			t.Fatal(err)
		}
		for name, tc := range map[string]struct{ removal, key, target string }{
			"runpod": {runpod.New("", "").SelfRemoval(), "Bearer pod-own-key", "/pods/pod42"},
			"vast":   {vast.New("", "").SelfRemoval(), "Bearer vast-own-key", "/instances/777/"},
		} {
			dir, script := write(t, tc.removal)
			cmd := exec.Command(shell(t), "-c", ". "+script+"\nremove_self")
			cmd.Env = append(os.Environ(), "WATCHDOG_SOURCED=1", "DIR="+dir, "PROC_ENV="+filepath.ToSlash(environ),
				"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			sent, _ := os.ReadFile(filepath.Join(bin, "curl.log"))
			if err != nil || !strings.Contains(string(sent), tc.key) || !strings.Contains(string(sent), tc.target) {
				t.Errorf("%s: %v\n%s\ncurl was called with: %s", name, err, out, sent)
			}
			_ = os.Remove(filepath.Join(bin, "curl.log"))
		}
	})
}
