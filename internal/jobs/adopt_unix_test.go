//go:build !windows

package jobs_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
)

// orphan starts a helper job as an earlier run of the service would have (its own process group) and records it as
// running with no manager watching: the next open adopts it. leader false leaves it in the test's group, as a process
// that only has the job's pid would be.
func (r *rig) orphan(id string, leader bool, helperArgs ...string) *exec.Cmd {
	r.t.Helper()
	cmd := exec.Command(self(), append([]string{"helper"}, helperArgs...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: leader}
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	reaped := make(chan struct{})
	go func() { _ = cmd.Wait(); close(reaped) }() // the test is its parent: an ended process stays listed until reaped
	r.t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Process.Kill(); <-reaped })
	r.cancel()
	r.m.Wait()
	r.seed(jobs.Job{ID: id, Kind: "k", State: jobs.StateRunning, Pid: cmd.Process.Pid, Started: time.Now().UTC()})
	return cmd
}

// Claim: a job that outlives a restart of the service is stopped by id as one the service started: interrupted so it
// releases what it holds, then ended; the record says stopped.
func TestAnAdoptedJobIsStoppedByID(t *testing.T) {
	released := filepath.Join(t.TempDir(), "released")
	r := newRig(t, 30, map[string]jobs.Kind{"k": kind(120, nil, "graceful", released)})
	r.orphan("old", true, "graceful", released)
	grows(t, released+".ready")
	r.open()
	began := time.Now()
	if reply := r.m.Stop(context.Background(), "old"); !reply.OK {
		t.Fatalf("stop: %+v", reply)
	}
	if done := r.await("old"); done.State != jobs.StateStopped {
		t.Errorf("state %s, want stopped", done.State)
	}
	if data, _ := os.ReadFile(released); string(data) != "released" {
		t.Error("the job was not interrupted before it ended")
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("stop took %v: the job was killed after the grace time, not interrupted", took)
	}
}

// Claim: stop with no id also stops the adopted jobs, with everything each started, once the grace time has passed
// for a job that ignores the interrupt.
func TestStopWithNoIDStopsAdoptedJobsToo(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t, 1, map[string]jobs.Kind{"k": kind(120, nil, "beat")})
	r.orphan("old-a", true, "tree", filepath.Join(dir, "a"))
	r.orphan("old-b", true, "beat", filepath.Join(dir, "b"))
	for _, f := range []string{"a", "a.child", "b"} {
		grows(t, filepath.Join(dir, f))
	}
	r.open()
	if reply := r.m.Stop(context.Background(), ""); !reply.OK {
		t.Fatalf("stop: %+v", reply)
	}
	for _, id := range []string{"old-a", "old-b"} {
		if done := r.await(id); done.State != jobs.StateStopped {
			t.Errorf("job %s: state %s, want stopped", id, done.State)
		}
	}
	for _, f := range []string{"a", "a.child", "b"} {
		if !stays(filepath.Join(dir, f)) {
			t.Errorf("%s still runs", f)
		}
	}
}

// Claim: a record whose pid now belongs to a process that is not a job's leader (the pid was reused) is closed as
// unknown at the next start, and the stranger is never signalled, not even by a stop with no id.
func TestAReusedPidIsNotAdoptedNorSignalled(t *testing.T) {
	marks := filepath.Join(t.TempDir(), "marks")
	r := newRig(t, 1, map[string]jobs.Kind{"k": kind(120, nil, "beat")})
	r.orphan("reused", false, "beat", marks)
	grows(t, marks)
	r.open()
	if got := r.m.Get(context.Background(), "reused"); !got.OK || got.Job.State != jobs.StateUnknown {
		t.Fatalf("a reused pid: %+v", got)
	}
	r.m.Stop(context.Background(), "")
	time.Sleep(1500 * time.Millisecond) // past the grace time
	if stays(marks) {
		t.Error("the stranger process was ended")
	}
}
