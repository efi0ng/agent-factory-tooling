package pool_test

import (
	"testing"
	"time"
)

// Claim: a pod its provider no longer lists (the on-pod watchdog removed it before the backstop) is dropped when Tick
// next compares the records with the provider, so it is never granted: the next request gets a new pod. A leased pod
// that vanishes ends its lease.
func TestAPodTheProviderNoLongerListsIsDroppedAndNeverGranted(t *testing.T) {
	r := newRig(t, testConfig)
	idle, held := r.request("idle"), r.request("held")
	r.release(idle.Lease)
	for _, name := range []string{idle.Pod.Name, held.Pod.Name} {
		if err := r.fake.Remove(r.ctx, name); err != nil { // the watchdog removed them behind the pool's back
			t.Fatal(err)
		}
	}
	r.clock.Advance(20 * time.Second)
	r.pool.Tick(r.ctx)
	if _, ok := r.podOf(idle.Pod.Name); ok {
		t.Error("the removed idle pod is still recorded")
	}
	if mine := r.pool.Mine(r.lease(held.Lease)); mine.State != "released" {
		t.Errorf("the lease of the removed pod: %+v", mine)
	}
	next := r.request("next")
	if !next.OK || next.Pod.Name == idle.Pod.Name || next.Pod.Name == held.Pod.Name || !r.fake.Has(next.Pod.Name) {
		t.Fatalf("granted %+v", next)
	}
}
