package pool_test

import (
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// Claim: a pod released with remove is removed through its provider and never granted to a waiting request (a new pod
// is rented for it); released without the field it idles and goes to that waiter as before.
func TestAPodReleasedForRemovalIsRemovedAndNeverGrantedToAWaiter(t *testing.T) {
	for _, c := range []struct {
		name   string
		remove bool
	}{{"remove", true}, {"idle", false}} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, pool.Config{Prefix: "pool-", MaxPods: 1, LeaseMinutes: 15, IdleMinutes: 5, BackstopMinutes: 15})
			a := r.request("a")
			waiter := r.pool.Enqueue(pool.RequestIn{V: pool.ProtocolVersion, Plan: "b", Branch: "b", WaitS: 600})
			rel := r.pool.Release(r.ctx, pool.LeaseIn{V: pool.ProtocolVersion, Lease: a.Lease, Remove: c.remove})
			if !rel.OK {
				t.Fatalf("release: %+v", rel)
			}
			got := waiter.Wait(r.ctx)
			if !got.OK {
				t.Fatalf("the waiter got %+v", got)
			}
			removed := len(r.fake.Removed()) == 1 && r.fake.Removed()[0] == a.Pod.Name
			sameAsA := got.Pod.Name == a.Pod.Name
			if c.remove && (!removed || sameAsA || r.fake.Rented() != 2 || r.fake.Has(a.Pod.Name)) {
				t.Fatalf("removed %v, waiter's pod %s (a's %s), %d rented", r.fake.Removed(), got.Pod.Name, a.Pod.Name, r.fake.Rented())
			}
			if !c.remove && (len(r.fake.Removed()) != 0 || !sameAsA || r.fake.Rented() != 1) {
				t.Fatalf("removed %v, waiter's pod %s (a's %s), %d rented", r.fake.Removed(), got.Pod.Name, a.Pod.Name, r.fake.Rented())
			}
		})
	}
}

// Claim: each round of a long wait gets its grant inside its own window. A pod still starting when a round ends goes to
// the next round, and no second pod is rented for the same wait.
func TestAPodStartedForOneRoundGoesToTheNextAndNoSecondPodIsRented(t *testing.T) {
	r := newRig(t, testConfig)
	gate := make(chan struct{})
	r.fake.Hold, r.fake.Entered = gate, make(chan string, 2)
	round := func() *pool.Ticket {
		return r.pool.Enqueue(pool.RequestIn{V: pool.ProtocolVersion, Plan: "p", Branch: "b", Run: "run", WaitS: 60})
	}
	first := round()
	<-r.fake.Entered // the rental has begun
	r.clock.Advance(61 * time.Second)
	r.pool.Tick(r.ctx)
	if no := first.Wait(r.ctx); !no.NoPod {
		t.Fatalf("the first round got %+v, want no pod", no)
	}
	second := round()
	close(gate) // the pod becomes ready after the first round ended
	got := second.Wait(r.ctx)
	if !got.OK || r.fake.Rented() != 1 {
		t.Fatalf("second round %+v, %d pods rented", got, r.fake.Rented())
	}
}
