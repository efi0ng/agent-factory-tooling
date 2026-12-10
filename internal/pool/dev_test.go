package pool_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// devConfig has room for 4 pods, 2 of them dev pods (2 kept free).
func devConfig() pool.Config {
	c := testConfig
	c.MaxPods = 4
	c.Dev = &pool.Dev{NamePrefix: "dev-", KeepFree: 2, CapHours: 12, Image: "dev-img"}
	c.CPU = &pool.CPU{MaxPricePerHour: 0.2, DiskGB: 40, Flavours: []string{"cpu5c"}, VCPUs: 4, RAMGB: 8}
	return c
}

func (r *rig) devIn(plan string, cpu bool, waitS int) pool.RequestIn {
	return pool.RequestIn{V: pool.ProtocolVersion, Plan: plan, Branch: "work-" + plan, WaitS: waitS, Kind: pool.KindDev, CPU: cpu}
}

func (r *rig) devRequest(plan string, cpu bool) pool.Reply {
	r.t.Helper()
	return r.pool.Request(r.ctx, r.devIn(plan, cpu, 60))
}

func (r *rig) tick(d time.Duration) {
	r.clock.Advance(d)
	r.pool.Tick(r.ctx)
}

// Claim 1: a request is granted only a pod of its own sort (dev or review, with a card or without), whatever sits idle,
// and gets no other sort's rental failure.
func TestARequestGetsOnlyAPodOfItsOwnSortAndNoOtherSortsFailure(t *testing.T) {
	r := newRig(t, devConfig())
	idle := r.request("a")
	r.release(idle.Lease)
	dev := r.devRequest("d", true)
	cpu := r.pool.Request(r.ctx, pool.RequestIn{V: pool.ProtocolVersion, Plan: "c", Branch: "b", WaitS: 60, CPU: true})
	review := r.request("x")
	if !dev.OK || dev.Pod.Name == idle.Pod.Name || dev.Kind != pool.KindDev || !dev.CPU || !strings.HasPrefix(dev.Pod.Name, "dev-") {
		t.Fatalf("the dev request: %+v", dev)
	}
	if !cpu.OK || cpu.Pod.Name == idle.Pod.Name || cpu.Kind != "" || !cpu.CPU || !review.OK || review.Pod.Name != idle.Pod.Name {
		t.Fatalf("cpu %+v, review %+v", cpu, review)
	}
	want := []pool.Sort{{}, {Dev: true, CPU: true}, {CPU: true}}
	if got := r.fake.SortsRented(); len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("sorts rented %v, want %v", got, want)
	}

	// No provider rents a dev pod: its request is refused at once, while a review request already renting is not.
	r = newRig(t, devConfig())
	r.fake.NoDev, r.other.NoDev = true, true
	r.fake.Hold, r.fake.Entered = make(chan struct{}), make(chan string, 1)
	got := make(chan pool.Reply, 1)
	go func() { got <- r.request("a") }()
	<-r.fake.Entered
	if no := r.devRequest("d", false); no.OK || !no.NoPod {
		t.Fatalf("a dev request no provider can rent: %+v", no)
	}
	close(r.fake.Hold)
	if a := <-got; !a.OK || a.Kind != "" {
		t.Fatalf("the review request got %+v", a)
	}
}

// Claim 1: dev pods never pass max_pods less keep_free (here 2 of 4), a dev request past that gets "no pod" and "full" at
// once, review pods still get the places kept free, and a dev lease is not renewed.
func TestDevPodsNeverTakeThePlacesKeptFree(t *testing.T) {
	r := newRig(t, devConfig())
	d1, d2 := r.devRequest("d1", false), r.devRequest("d2", true)
	if full := r.devRequest("d3", false); full.OK || !full.NoPod || !full.Full {
		t.Fatalf("the third dev request: %+v", full)
	}
	if a, b := r.request("a"), r.request("b"); !a.OK || !b.OK {
		t.Fatalf("review requests with places kept free: %+v %+v", a, b)
	}
	if got := r.pool.Renew(r.ctx, r.lease(d1.Lease)); got.OK {
		t.Fatalf("a dev lease was renewed: %+v", got)
	}
	r.release(d2.Lease)
	if again := r.devRequest("d3", false); !again.OK {
		t.Fatalf("a dev place freed by a release: %+v", again)
	}
}

// Claim 1: a caller asking again in rounds does not count its own starting pod against itself: with room for one dev pod,
// the second round of a request whose first round timed out is not "full" and gets the pod the first started.
func TestADevCallerAskingAgainFindsItsStartingPod(t *testing.T) {
	cfg := devConfig()
	cfg.MaxPods, cfg.Dev.KeepFree = 2, 1
	r := newRig(t, cfg)
	r.fake.Hold, r.fake.Entered = make(chan struct{}), make(chan string, 2)
	first := r.pool.Enqueue(r.devIn("d", false, 10))
	<-r.fake.Entered
	r.tick(11 * time.Second)
	if no := first.Wait(r.ctx); no.OK || !no.NoPod || no.Full {
		t.Fatalf("the first round: %+v", no)
	}
	second := r.pool.Enqueue(r.devIn("d", false, 60))
	close(r.fake.Hold)
	if got := second.Wait(r.ctx); !got.OK || r.fake.Rented() != 1 {
		t.Fatalf("the second round: %+v, %d rented", got, r.fake.Rented())
	}
}

// Claims 2 and 4: a release by name removes a dev pod and refuses every other name, and the removed pod is never granted
// again. A removal that fails leaves the pod marked: never leased again, never recorded as found, removed at the next
// list that answers; so does a rental that failed and left its pod behind.
func TestReleaseByNameRemovesOnlyADevPodAndAFailedRemovalNeverBringsOneBack(t *testing.T) {
	r := newRig(t, devConfig())
	review, d1, d2 := r.request("rev"), r.devRequest("d1", false), r.devRequest("d2", false)
	byPod := func(name string) pool.Reply {
		return r.pool.Release(r.ctx, pool.LeaseIn{V: pool.ProtocolVersion, Pod: name})
	}
	for _, name := range []string{review.Pod.Name, "dev-nonesuch", "other-1"} {
		if got := byPod(name); got.OK {
			t.Errorf("released %q: %+v", name, got)
		}
	}
	if got := r.pool.Release(r.ctx, pool.LeaseIn{V: pool.ProtocolVersion, Lease: d1.Lease, Pod: d1.Pod.Name}); got.OK || !r.fake.Has(d1.Pod.Name) || !r.fake.Has(review.Pod.Name) {
		t.Fatalf("a lease and a pod together: %+v", got)
	}
	if got := byPod(d1.Pod.Name); !got.OK || r.fake.Has(d1.Pod.Name) || r.pool.Mine(r.lease(d1.Lease)).State != "released" {
		t.Fatalf("release by name: %+v", got)
	}
	again := r.devRequest("d3", false)
	if !again.OK || again.Pod.Name == d1.Pod.Name {
		t.Fatalf("after the release: %+v", again)
	}
	r.release(again.Lease) // a release by lease removes a dev pod too
	if !r.fake.Has(d2.Pod.Name) || r.fake.Has(again.Pod.Name) || len(r.fake.Removed()) != 2 {
		t.Fatalf("removed %v", r.fake.Removed())
	}

	r.fake.RemoveErr = errors.New("provider down")
	if got := byPod(d2.Pod.Name); got.OK || !strings.Contains(got.Error, "again") {
		t.Fatalf("a removal that failed: %+v", got)
	}
	r.tick(16 * time.Second)
	if v, _ := r.podOf(d2.Pod.Name); !r.fake.Has(d2.Pod.Name) || v.Kind != pool.KindDev || r.pool.Mine(r.lease(d2.Lease)).State != "released" {
		t.Fatalf("the pod after a failed removal: %+v", v)
	}
	r.fake.RemoveErr = nil
	r.tick(16 * time.Second)
	if r.fake.Has(d2.Pod.Name) {
		t.Fatal("the pod was not removed at the next list that answered")
	}

	r.other.NoDev = true
	r.fake.RentErr, r.fake.LeaveOnErr, r.fake.RemoveErr = errors.Join(errors.New("did not come up"), pool.ErrPodLeft), true, errors.New("down")
	if no := r.devRequest("e", false); no.OK || !no.NoPod {
		t.Fatalf("a failed rental: %+v", no)
	}
	r.tick(16 * time.Second)
	r.fake.RemoveErr = nil
	r.tick(16 * time.Second)
	names, _ := r.fake.List(r.ctx)
	for _, name := range names {
		if strings.HasPrefix(name, "dev-") {
			t.Errorf("%s was left running: found, not removed", name)
		}
	}
}

// Claim 3: a dev pod outlives an ended review lease, the idle backstop and a restart of the service, and is removed by
// the service at its cap (a second short of it kept).
func TestADevPodOutlivesReviewLeasesTheBackstopAndARestartAndIsRemovedAtItsCap(t *testing.T) {
	cfg := devConfig()
	r := newRig(t, cfg)
	dev, review := r.devRequest("d", false), r.request("rev")
	r.tick(26 * time.Minute) // the review lease is not renewed
	r.tick(25 * time.Minute) // its idle pod passes the backstop
	if r.fake.Has(review.Pod.Name) || !r.fake.Has(dev.Pod.Name) || r.pool.Mine(r.lease(dev.Lease)).State != "held" {
		t.Fatalf("review pod there: %v, dev pod there: %v", r.fake.Has(review.Pod.Name), r.fake.Has(dev.Pod.Name))
	}
	r.open(cfg)
	r.pool.Sweep(r.ctx)
	if got := r.pool.Mine(r.lease(dev.Lease)); got.State != "held" || !r.fake.Has(dev.Pod.Name) {
		t.Fatalf("after a restart: %+v", got)
	}
	r.tick(11*time.Hour + 9*time.Minute - time.Second)
	if !r.fake.Has(dev.Pod.Name) {
		t.Fatal("removed a second before its cap")
	}
	r.tick(time.Second)
	if r.fake.Has(dev.Pod.Name) || r.pool.Mine(r.lease(dev.Lease)).State != "released" {
		t.Fatal("not removed at its cap")
	}
}

// Claim 3: a dev pod the provider lists and the pool has no record of is recorded and left running, with the address and
// price the provider gives, whatever the idle backstop; it is never granted and takes a dev place; the review prefix's
// sweep never removes it; and it is removed at its cap counted from the provider's rental time.
func TestADevPodWithNoRecordIsRecordedKeptAndRemovedAtItsCap(t *testing.T) {
	r := newRig(t, devConfig())
	r.fake.AddDev("dev-found", r.clock.Now().Add(-11*time.Hour))
	r.fake.Add("pool-old")
	r.pool.Sweep(r.ctx)
	r.pool.Sweep(r.ctx)
	v, ok := r.podOf("dev-found")
	if !ok || v.Kind != pool.KindDev || v.Address != "198.51.100.7" || v.Port != 2222 || v.HostKey == "" || v.CostPerHour != price || v.AgeS != 11*3600 {
		t.Fatalf("the found pod: %+v", v)
	}
	if got := len(r.pool.List(pool.ListIn{V: pool.ProtocolVersion}).Pods); got != 1 || r.fake.Has("pool-old") {
		t.Fatalf("%d records, pool-old there: %v", got, r.fake.Has("pool-old"))
	}
	if d := r.devRequest("d", false); !d.OK || d.Pod.Name == "dev-found" { // room for one more dev pod
		t.Fatalf("the dev request: %+v", d)
	}
	if removed, err := pool.RemoveOurs(r.ctx, []pool.Provider{r.fake}, testConfig.Prefix); err != nil || len(removed) != 0 || !r.fake.Has("dev-found") {
		t.Fatalf("the review sweep removed %v: %v", removed, err)
	}
	r.tick(30 * time.Minute)
	if !r.fake.Has("dev-found") {
		t.Fatal("removed before its cap")
	}
	r.tick(31 * time.Minute)
	if r.fake.Has("dev-found") {
		t.Fatal("not removed at its cap")
	}
}

// Claim 4: a dev pod whose caller gave up (before or after the grant; the race goes either way, and either ends the same)
// or whose marker failed is removed.
func TestADevPodWhoseCallerGaveUpOrWhoseMarkerFailedIsRemoved(t *testing.T) {
	r := newRig(t, devConfig())
	devPods := func() (left []string) {
		names, _ := r.fake.List(r.ctx)
		for _, name := range names {
			if strings.HasPrefix(name, "dev-") {
				left = append(left, name)
			}
		}
		return left
	}
	for range 6 {
		ctx, cancel := context.WithCancel(r.ctx)
		ticket := r.pool.Enqueue(r.devIn("d", false, 60))
		cancel()
		if got := ticket.Wait(ctx); got.OK {
			r.release(got.Lease)
		}
		r.pool.Wait()
		r.tick(2 * time.Minute)
		r.pool.Wait()
		if left := devPods(); len(left) != 0 {
			t.Fatalf("left running: %v", left)
		}
	}
	r.fake.MarkErr = errors.New("cannot reach the pod")
	if got := r.devRequest("m", false); got.OK || len(devPods()) != 0 {
		t.Fatalf("a dev pod whose marker failed: %+v, left %v", got, devPods())
	}
}
