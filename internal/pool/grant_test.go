package pool_test

import (
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// Claim: two requests at the same moment never get the same pod. The first round has one idle pod and a rental that
// ends only when the test lets it; later rounds have two idle pods. Run with -race.
func TestTwoRequestsAtOnceNeverShareAPod(t *testing.T) {
	r := newRig(t, testConfig)
	seed := r.request("seed")
	r.release(seed.Lease)
	gate := make(chan struct{})
	r.fake.Hold, r.fake.Entered = gate, make(chan string, 1)
	for round := 0; round < 20; round++ {
		start := make(chan struct{})
		replies := make(chan pool.Reply, 2)
		for _, plan := range []string{"x", "y"} {
			go func() {
				<-start
				replies <- r.request(plan)
			}()
		}
		close(start)
		if round == 0 {
			<-r.fake.Entered // one request has the idle pod, the other is renting
			close(gate)
		}
		x, y := <-replies, <-replies
		if !x.OK || !y.OK || x.Pod.Name == y.Pod.Name {
			t.Fatalf("round %d: %+v and %+v", round, x, y)
		}
		r.release(x.Lease)
		r.release(y.Lease)
	}
	if r.fake.Rented() != 2 {
		t.Errorf("%d pods rented, want 2", r.fake.Rented())
	}
}

// Claims: at max_pods a request waits and nothing is rented; a release grants the oldest waiter; an idle pod is granted
// before a new one is rented; past its wait limit a request gets "no pod".
func TestCapacityArrivalOrderIdleFirstAndNoPod(t *testing.T) {
	r := newRig(t, testConfig)
	a := r.request("a")
	r.release(a.Lease)
	x := r.request("x")
	if r.fake.Rented() != 1 || x.Pod.Name != a.Pod.Name {
		t.Fatalf("the idle pod was not granted before a rental: %d rented, %s then %s", r.fake.Rented(), a.Pod.Name, x.Pod.Name)
	}
	y := r.request("y")
	wait := func(plan string, seconds int) *pool.Ticket {
		return r.pool.Enqueue(pool.RequestIn{V: pool.ProtocolVersion, Plan: plan, Branch: "b", WaitS: seconds})
	}
	b, c, d := wait("b", 600), wait("c", 600), wait("d", 30)
	if r.fake.Rented() != 2 {
		t.Fatalf("%d rented with three waiting at max_pods 2", r.fake.Rented())
	}
	r.clock.Advance(31 * time.Second)
	r.pool.Tick(r.ctx)
	if no := d.Wait(r.ctx); no.OK || !no.NoPod || !strings.Contains(no.Error, "no pod") {
		t.Fatalf("a request past its wait limit got %+v", no)
	}
	r.release(x.Lease)
	got := b.Wait(r.ctx)
	if !got.OK || got.Pod.Name != x.Pod.Name {
		t.Fatalf("the oldest waiter did not get the released pod: %+v", got)
	}
	if v, _ := r.podOf(got.Pod.Name); v.Leased == nil || v.Leased.Plan != "b" {
		t.Fatalf("a younger waiter took it: %+v", v)
	}
	r.release(y.Lease)
	if next := c.Wait(r.ctx); !next.OK || next.Pod.Name != y.Pod.Name || r.fake.Rented() != 2 {
		t.Fatalf("the next waiter: %+v, %d rented", next, r.fake.Rented())
	}
}
