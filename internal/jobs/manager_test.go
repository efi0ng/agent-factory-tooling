package jobs_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
)

// Claim: a job of a listed kind runs to its end, its record says how (the exit code), and its output is in its log
// file; the record carries what the kind's command did and nothing the caller chose beyond the id, kind and arguments.
func TestAJobOfAListedKindRunsToItsEndAndItsStateIsRead(t *testing.T) {
	r := newRig(t, 1, map[string]jobs.Kind{"ok": kind(60, nil, "exit", "0"), "bad": kind(60, nil, "exit", "3")})
	if reply := r.start("a", "ok"); !reply.OK || reply.Job.State != jobs.StateRunning {
		t.Fatalf("start: %+v", reply)
	}
	done := r.await("a")
	if done.State != jobs.StateEnded || done.ExitCode == nil || *done.ExitCode != 0 || done.Ended.IsZero() {
		t.Errorf("ended job: %+v", done)
	}
	if log, err := os.ReadFile(done.Log); err != nil || !strings.Contains(string(log), "hello from the job") {
		t.Errorf("log %s: %q %v", done.Log, log, err)
	}
	r.start("b", "bad")
	if failed := r.await("b"); failed.State != jobs.StateEnded || failed.ExitCode == nil || *failed.ExitCode != 3 {
		t.Errorf("a failing job: %+v", failed)
	}
}

// Claim: an unknown kind, and an argument the kind's line does not allow, are refused and nothing starts: no record,
// no log. An allowed argument reaches the command.
func TestAnUnknownKindAndADisallowedArgumentAreRefusedWithNothingStarted(t *testing.T) {
	r := newRig(t, 1, map[string]jobs.Kind{"echo": kind(60, []string{"--dry-run"}, "echo")})
	for name, reply := range map[string]jobs.Reply{
		"unknown kind":          r.start("x1", "nope"),
		"disallowed argument":   r.start("x2", "echo", "--delete-everything"),
		"a command, not a kind": r.start("x3", "echo", "rm -rf /"),
		"bad id":                r.start("../x4", "echo"),
	} {
		if reply.OK || reply.Error == "" {
			t.Errorf("%s was not refused: %+v", name, reply)
		}
	}
	if listing := r.m.List(context.Background()); len(listing.Jobs) != 0 {
		t.Errorf("a refused start left records: %+v", listing.Jobs)
	}
	if _, err := os.Stat(r.cfg.LogDir); err == nil {
		if files, _ := os.ReadDir(r.cfg.LogDir); len(files) != 0 {
			t.Errorf("a refused start left logs: %v", files)
		}
	}
	if reply := r.start("ok", "echo", "--dry-run"); !reply.OK {
		t.Fatalf("an allowed argument: %+v", reply)
	}
	done := r.await("ok")
	if log, _ := os.ReadFile(done.Log); !strings.Contains(string(log), "--dry-run") {
		t.Errorf("the argument did not reach the job: %q", log)
	}
}

// Claim: a second start of an id returns the job and starts nothing, even for another kind, and even once it has ended.
func TestASecondStartOfAnIDStartsNothing(t *testing.T) {
	marks := filepath.Join(t.TempDir(), "marks")
	r := newRig(t, 1, map[string]jobs.Kind{"beat": kind(60, nil, "beat", marks), "sleep": kind(60, nil, "sleep")})
	first := r.start("same", "beat")
	if !first.OK {
		t.Fatalf("start: %+v", first)
	}
	second := r.start("same", "sleep")
	if !second.OK || second.Job.Kind != "beat" || second.Job.Pid != first.Job.Pid {
		t.Errorf("a second start: %+v", second)
	}
	if n := len(r.m.List(context.Background()).Jobs); n != 1 {
		t.Errorf("%d jobs after two starts of one id", n)
	}
	r.m.Stop(context.Background(), "same")
	r.await("same")
	if again := r.start("same", "beat"); !again.OK || again.Job.State != jobs.StateStopped {
		t.Errorf("a start of an ended job's id: %+v", again)
	}
}

// Claim: a job that runs past its kind's time limit is ended there, recorded as killed.
func TestAJobIsKilledAtItsLimit(t *testing.T) {
	r := newRig(t, 1, map[string]jobs.Kind{"slow": kind(1, nil, "sleep")})
	r.start("slow1", "slow")
	began := time.Now()
	done := r.await("slow1")
	if done.State != jobs.StateKilled || done.ExitCode != nil {
		t.Errorf("a job past its limit: %+v", done)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("it ran %v on a 1 s limit", took)
	}
}

// Claim 1: stop, and the kill at the time limit, end the job's child processes as well as the job (an orphaned `review`
// would keep a paid pod). The job and its child ignore the interrupt, so only the kill can end them; each keeps writing
// to its own file until it is gone.
func TestStopAndTheLimitKillEndTheJobsChildrenToo(t *testing.T) {
	for _, how := range []string{"stop", "limit"} {
		t.Run(how, func(t *testing.T) {
			marks := filepath.Join(t.TempDir(), "marks")
			limit := 60
			if how == "limit" {
				limit = 2
			}
			r := newRig(t, 1, map[string]jobs.Kind{"tree": kind(limit, nil, "tree", marks)})
			r.start("tree1", "tree")
			grows(t, marks)
			grows(t, marks+".child") // the child runs before anything ends it
			if how == "stop" {
				if reply := r.m.Stop(context.Background(), "tree1"); !reply.OK {
					t.Fatalf("stop: %+v", reply)
				}
			}
			done := r.await("tree1")
			want := jobs.StateStopped
			if how == "limit" {
				want = jobs.StateKilled
			}
			if done.State != want {
				t.Errorf("state %s, want %s", done.State, want)
			}
			if !stays(marks) {
				t.Error("the job still runs")
			}
			if !stays(marks + ".child") {
				t.Error("the job's child still runs")
			}
		})
	}
}

// Claim: an ended job's record is read again after the service restarts, and a restart does not run the job again.
func TestAnEndedJobsStateIsStillReadAfterTheServiceRestarts(t *testing.T) {
	r := newRig(t, 1, map[string]jobs.Kind{"bad": kind(60, nil, "exit", "4")})
	r.start("j1", "bad")
	before := r.await("j1")
	r.open()
	reply := r.m.Get(context.Background(), "j1")
	if !reply.OK || reply.Job.State != jobs.StateEnded || *reply.Job.ExitCode != 4 || !reply.Job.Ended.Equal(before.Ended) {
		t.Errorf("after a restart: %+v (before %+v)", reply.Job, before)
	}
	if reply := r.m.Get(context.Background(), "never-started"); reply.OK || !reply.Unknown {
		t.Errorf("an id the service has no record of: %+v", reply)
	}
}

// Claim: a job recorded as running whose process is gone when the service starts is closed as unknown, not left running.
func TestAJobWhoseProcessIsGoneAtServiceStartIsClosed(t *testing.T) {
	r := newRig(t, 1, map[string]jobs.Kind{"ok": kind(60, nil, "exit", "0")})
	gone := exec.Command(self(), "helper", "exit", "0")
	if err := gone.Run(); err != nil {
		t.Fatal(err)
	}
	r.cancel()
	r.m.Wait()
	r.seed(jobs.Job{ID: "lost1", Kind: "ok", State: jobs.StateRunning, Pid: gone.Process.Pid, Started: time.Now().UTC()})
	r.open()
	reply := r.m.Get(context.Background(), "lost1")
	if !reply.OK || reply.Job.State != jobs.StateUnknown || reply.Job.Ended.IsZero() {
		t.Errorf("a job whose process is gone: %+v", reply.Job)
	}
}

// Claim: stop with no id interrupts every running job: each ends stopped (by the stop, not the time limit), and each one's
// children go with it. The reply lists the jobs still running after the interrupt, so a job that ends at once is absent;
// the ended ones are read with get.
func TestStopWithNoIDStopsEveryRunningJob(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, 1, map[string]jobs.Kind{"tree": kind(120, nil, "tree", filepath.Join(dir, "a")),
		"beat": kind(120, nil, "beat", filepath.Join(dir, "b"))})
	r.start("a", "tree")
	r.start("b", "beat")
	for _, f := range []string{"a", "a.child", "b"} {
		grows(t, filepath.Join(dir, f))
	}
	began := time.Now()
	reply := r.m.Stop(context.Background(), "")
	if !reply.OK || reply.Job != nil {
		t.Fatalf("stop: %+v", reply)
	}
	for _, id := range []string{"a", "b"} {
		if done := r.await(id); done.State != jobs.StateStopped {
			t.Errorf("job %s: state %s, want stopped", id, done.State)
		}
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("stop took %v: the jobs ended at their limit, not by the stop", took)
	}
	for _, f := range []string{"a", "a.child", "b"} {
		if !stays(filepath.Join(dir, f)) {
			t.Errorf("%s still runs", f)
		}
	}
}
