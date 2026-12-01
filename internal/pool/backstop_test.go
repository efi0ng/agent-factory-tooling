package pool_test

import (
	"slices"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// Claim: the backstop removes an unleased pod idle past idle_minutes plus backstop_minutes (a second short of it kept,
// at it removed) and never a leased pod, whatever its age.
func TestBackstopRemovesAnIdlePodAtTheLimitAndNeverALeasedOne(t *testing.T) {
	r := newRig(t, testConfig)
	leased, idle := r.request("leased"), r.request("idle")
	r.release(idle.Lease)
	step := func(d time.Duration) {
		r.clock.Advance(d)
		if got := r.pool.Renew(r.ctx, r.lease(leased.Lease)); !got.OK {
			t.Fatalf("renew: %+v", got)
		}
		r.pool.Tick(r.ctx)
	}
	step(20*time.Minute - time.Second)
	if _, ok := r.podOf(idle.Pod.Name); !ok || !r.fake.Has(idle.Pod.Name) {
		t.Fatal("the idle pod was removed a second before the limit")
	}
	step(time.Second)
	if _, ok := r.podOf(idle.Pod.Name); ok || r.fake.Has(idle.Pod.Name) {
		t.Fatal("the idle pod was kept at the limit")
	}
	for range 10 { // the leased pod passes 100 minutes of age
		step(10 * time.Minute)
	}
	if v, ok := r.podOf(leased.Pod.Name); !ok || v.Status != pool.StatusRunning || v.AgeS < 100*60 || !r.fake.Has(leased.Pod.Name) {
		t.Fatalf("the leased pod: %+v", v)
	}
	if !slices.Equal(r.fake.Removed(), []string{idle.Pod.Name}) {
		t.Fatalf("removed %v", r.fake.Removed())
	}
}

// Claim: the start-up sweep removes only names with the prefix that the service has no record of; it keeps what it
// records, finds the leases a restart left, and drops a record whose pod the provider no longer has.
func TestSweepRemovesOnlyUnknownPodsWithThePrefix(t *testing.T) {
	r := newRig(t, testConfig)
	held, gone := r.request("held"), r.request("gone")
	r.release(gone.Lease)
	for _, name := range []string{"pool-unknown", "poolish-1", "other-1"} {
		r.fake.Add(name)
	}
	if err := r.fake.Remove(r.ctx, gone.Pod.Name); err != nil { // its provider lost it: the record is stale
		t.Fatal(err)
	}
	r.open(testConfig) // the service restarts on the same bucket
	if err := r.pool.Sweep(r.ctx); err != nil {
		t.Fatal(err)
	}
	if want := []string{gone.Pod.Name, "pool-unknown"}; !slices.Equal(r.fake.Removed(), want) {
		t.Fatalf("removed %v, want %v", r.fake.Removed(), want)
	}
	for _, name := range []string{held.Pod.Name, "poolish-1", "other-1"} {
		if !r.fake.Has(name) {
			t.Errorf("%s was removed", name)
		}
	}
	if mine := r.pool.Mine(r.lease(held.Lease)); !mine.OK || mine.State != "held" {
		t.Errorf("the restarted service lost the lease: %+v", mine)
	}
	if pods := r.pool.List(pool.ListIn{V: pool.ProtocolVersion}).Pods; len(pods) != 1 || pods[0].Name != held.Pod.Name {
		t.Errorf("pods after the sweep: %+v", pods)
	}
}
