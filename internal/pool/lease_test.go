package pool_test

import (
	"math"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

func near(got, want float64) bool { return math.Abs(got-want) < 1e-6 }

// Claims: a lease not renewed within lease_minutes is released and a renewed one is kept; the idle time after a release
// is charged to the lease that left the pod idle, live while the pod waits and settled once it is granted again,
// readable through pods.mine and a repeated release.
func TestLeasesExpireUnlessRenewedAndIdleIsChargedToTheLeaseThatLeftIt(t *testing.T) {
	cfg := testConfig
	cfg.BackstopMinutes = 60 // keeps the backstop out of an hour of idle time
	r := newRig(t, cfg)
	a, c := r.request("a"), r.request("c")
	r.clock.Advance(24 * time.Minute)
	if got := r.pool.Renew(r.ctx, r.lease(a.Lease)); !got.OK {
		t.Fatalf("renew: %+v", got)
	}
	if exp, _ := r.fake.MarkOf(a.Pod.Name); !exp.Equal(r.clock.Now().Add(25 * time.Minute)) {
		t.Errorf("the renewed marker expires %v", exp)
	}
	r.clock.Advance(2 * time.Minute) // minute 26: c's 25 are up, a's run to minute 49
	r.pool.Tick(r.ctx)
	if mine := r.pool.Mine(r.lease(c.Lease)); mine.State != "released" {
		t.Fatalf("an unrenewed lease: %+v", mine)
	}
	if got := r.pool.Renew(r.ctx, r.lease(c.Lease)); got.OK {
		t.Fatalf("an ended lease was renewed: %+v", got)
	}
	if mine := r.pool.Mine(r.lease(a.Lease)); mine.State != "held" {
		t.Fatalf("a renewed lease was not kept: %+v", mine)
	}
	r.clock.Advance(24 * time.Minute) // minute 50: a ended at 50
	r.pool.Tick(r.ctx)
	released := r.release(a.Lease)
	if !released.OK || released.State != "released" || !near(released.Cost.Own, price*50/60) || released.Cost.Idle != 0 || !near(released.Cost.IdleBound, price*5/60) {
		t.Fatalf("release reply: %+v", released)
	}
	r.clock.Advance(3 * time.Minute) // a's pod has been idle 3 minutes, c's since minute 26
	if mine := r.pool.Mine(r.lease(a.Lease)); !near(mine.Cost.Idle, price*3/60) || !near(mine.Cost.Total, price*53/60) {
		t.Fatalf("a's live idle charge: %+v", mine.Cost)
	}
	d := r.request("d") // the longer idle pod, c's
	if d.Pod.Name != c.Pod.Name {
		t.Fatalf("d got %s, want c's pod %s", d.Pod.Name, c.Pod.Name)
	}
	if mine := r.pool.Mine(r.lease(c.Lease)); !near(mine.Cost.Idle, price*27/60) {
		t.Fatalf("c's settled idle charge: %+v", mine.Cost)
	}
	if again := r.release(c.Lease); !near(again.Cost.Idle, price*27/60) {
		t.Fatalf("a repeated release does not read the idle charge: %+v", again.Cost)
	}
}

// Claim: renew, mine and release without a lease id, with an unknown one, or with the id of a lease that has ended (its
// pod now another's) are refused or change nothing, and the pod stays leased.
func TestWithoutTheLeaseIDNothingCanBeSeenRenewedOrReleased(t *testing.T) {
	r := newRig(t, testConfig)
	old := r.request("old")
	r.release(old.Lease)
	held := r.request("held") // the pod the old lease had
	if held.Pod.Name != old.Pod.Name {
		t.Fatalf("the pod was not reused: %s, %s", held.Pod.Name, old.Pod.Name)
	}
	for _, id := range []string{"", "not-a-lease-id"} {
		for name, got := range map[string]pool.Reply{"renew": r.pool.Renew(r.ctx, r.lease(id)), "mine": r.pool.Mine(r.lease(id)), "release": r.release(id)} {
			if got.OK || got.Plan != "" || got.Pod != nil {
				t.Errorf("%s with id %q: %+v", name, id, got)
			}
		}
	}
	if got := r.pool.Renew(r.ctx, r.lease(old.Lease)); got.OK {
		t.Errorf("an ended lease renewed: %+v", got)
	}
	if got := r.release(old.Lease); got.Plan != "old" || got.Pod != nil {
		t.Errorf("the ended lease's own id shows more than its own lease: %+v", got)
	}
	if v, _ := r.podOf(held.Pod.Name); v.Status != pool.StatusRunning || v.Leased == nil || v.Leased.Plan != "held" {
		t.Errorf("the pod did not stay leased: %+v", v)
	}
}
