package pool_test

import (
	"context"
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

func (r *rig) askIfFull(plan string) pool.Reply {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.ctx, 2*time.Second) // a request that waits instead of refusing fails here, not by hanging
	defer cancel()
	return r.pool.Enqueue(pool.RequestIn{V: pool.ProtocolVersion, Plan: plan, Branch: "b", WaitS: 600, RefuseIfFull: true}).Wait(ctx)
}

// Claims: a request with refuse_if_full at max_pods with no idle pod is answered "no pod" at once, rents nothing and
// leaves no waiter (a pod released afterwards stays idle); without the field the same request waits.
func TestRefuseIfFullAnswersNoPodAtOnceAndLeavesNothing(t *testing.T) {
	r := newRig(t, testConfig)
	a, b := r.request("a"), r.request("b")
	no := r.askIfFull("x")
	if no.OK || !no.NoPod || !strings.Contains(no.Error, "no pod") || r.fake.Rented() != 2 {
		t.Fatalf("a full pool answered %+v, %d rented", no, r.fake.Rented())
	}
	r.release(a.Lease)
	if v, _ := r.podOf(a.Pod.Name); v.Status != pool.StatusIdle || v.Leased != nil {
		t.Fatalf("a refused request left a waiter that took the released pod: %+v", v)
	}
	c := r.request("c")
	ctx, cancel := context.WithTimeout(r.ctx, 50*time.Millisecond)
	defer cancel()
	waits := r.pool.Enqueue(pool.RequestIn{V: pool.ProtocolVersion, Plan: "d", Branch: "b", WaitS: 600}).Wait(ctx)
	if waits.NoPod || waits.OK {
		t.Fatalf("a request without the field was answered at once: %+v", waits)
	}
	r.release(b.Lease)
	r.release(c.Lease)
}

// Claims: with refuse_if_full an idle pod is still granted at max_pods, and below max_pods the pool rents one.
func TestRefuseIfFullStillGrantsIdleAndRentsBelowTheLimit(t *testing.T) {
	r := newRig(t, testConfig)
	a := r.request("a")
	got := r.askIfFull("x") // one pod, limit 2: rents
	if !got.OK || r.fake.Rented() != 2 {
		t.Fatalf("below the limit: %+v, %d rented", got, r.fake.Rented())
	}
	r.release(a.Lease)
	idle := r.askIfFull("y") // two pods, one idle: granted, nothing more rented
	if !idle.OK || idle.Pod.Name != a.Pod.Name || r.fake.Rented() != 2 {
		t.Fatalf("an idle pod at the limit: %+v, %d rented", idle, r.fake.Rented())
	}
}

// Claim: only the refuse-at-once reply carries the full mark; the answer to a request that waited out its time does not.
func TestOnlyTheRefuseAtOnceReplyIsMarkedFull(t *testing.T) {
	r := newRig(t, testConfig)
	a, b := r.request("a"), r.request("b")
	if no := r.askIfFull("x"); !no.NoPod || !no.Full {
		t.Fatalf("the full pool's refusal: %+v", no)
	}
	d := r.pool.Enqueue(pool.RequestIn{V: pool.ProtocolVersion, Plan: "d", Branch: "b", WaitS: 30})
	r.clock.Advance(31 * time.Second)
	r.pool.Tick(r.ctx)
	late := d.Wait(r.ctx)
	if !late.NoPod || late.Full || !strings.Contains(late.Error, "no pod within") {
		t.Fatalf("the timed-out request: %+v", late)
	}
	r.release(a.Lease)
	r.release(b.Lease)
}
