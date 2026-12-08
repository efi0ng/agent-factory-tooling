//go:build !windows

package jobs_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
)

// Claim: stop interrupts a job first, so it can release what it holds, and kills it only after the grace time: a job
// that ends on the interrupt is not killed. Unix only: Windows has no interrupt a job gets without a shared console.
func TestStopInterruptsTheJobBeforeTheKill(t *testing.T) {
	released := filepath.Join(t.TempDir(), "released")
	r := newRig(t, 30, map[string]jobs.Kind{"graceful": kind(120, nil, "graceful", released)})
	r.start("g1", "graceful")
	grows(t, released+".ready") // the job has its handler
	began := time.Now()
	r.m.Stop(context.Background(), "g1")
	done := r.await("g1")
	if done.State != jobs.StateStopped {
		t.Errorf("state %s", done.State)
	}
	if data, _ := os.ReadFile(released); string(data) != "released" {
		t.Error("the job was not interrupted before it ended")
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("stop took %v: the job was killed after the grace time, not interrupted", took)
	}
}
