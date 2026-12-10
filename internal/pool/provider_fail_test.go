package pool_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// Claim: a provider whose first list fails is down at once, and is asked again after 15, 30, 60, 120 and 120 s while
// the other provider is still asked every 15 s; a list cut off at its deadline says "no answer in 10 s"; one failure
// after an answer changes nothing, a second in a row takes the provider out, and an answer brings it back. Every list
// is given a deadline of at most 10 s.
func TestAProviderWhoseListFailsIsDownUntilItAnswersAndAskedOnABackoff(t *testing.T) {
	r := newRig(t, testConfig)
	failed := func() []pool.FailedProvider { return r.pool.List(pool.ListIn{V: pool.ProtocolVersion}).FailedProviders }
	r.fake.ListErr = errors.New("boom")
	var asked []int
	for s := 0; s <= 345; s++ {
		before := r.fake.Lists()
		r.pool.Tick(r.ctx)
		if r.fake.Lists() > before {
			asked = append(asked, s)
		}
		r.clock.Advance(time.Second)
	}
	if want := []int{0, 15, 45, 105, 225, 345}; !slices.Equal(asked, want) {
		t.Errorf("the failing provider was asked at %v s, want %v", asked, want)
	}
	if got := r.other.Lists(); got != 24 {
		t.Errorf("the other provider was asked %d times in 346 s, want 24 (every 15 s)", got)
	}
	if got := failed(); len(got) != 1 || got[0] != (pool.FailedProvider{Provider: "fake", Error: "boom"}) {
		t.Errorf("failed providers: %+v", got)
	}

	r.fake.ListErr = context.DeadlineExceeded // a list cut off at its deadline
	r.clock.Advance(120 * time.Second)
	r.pool.Tick(r.ctx)
	if got := failed(); len(got) != 1 || got[0].Error != "no answer in 10 s" {
		t.Errorf("failed providers after a cut-off list: %+v", got)
	}

	r.fake.ListErr = nil
	r.clock.Advance(120 * time.Second)
	r.pool.Tick(r.ctx)
	if got := failed(); len(got) != 0 {
		t.Errorf("an answer did not bring the provider back: %+v", got)
	}
	if list, _ := r.fake.Waits(); list <= 0 || list > 10*time.Second {
		t.Errorf("the list was given %v, want a deadline of at most 10 s", list)
	}

	r.fake.ListErr = errors.New("boom")
	r.clock.Advance(15 * time.Second) // an answer resets the wait to 15 s
	r.pool.Tick(r.ctx)
	if got := failed(); len(got) != 0 {
		t.Errorf("one failure after an answer took the provider out: %+v", got)
	}
	r.clock.Advance(15 * time.Second)
	r.pool.Tick(r.ctx)
	if got := failed(); len(got) != 1 {
		t.Errorf("two failures in a row did not take the provider out: %+v", got)
	}
}

// Claim: with no provider answering the pool still starts, both failures show in the listing (sorted, and the field is
// left out when none failed), and a request is refused "no pod" naming both; when they answer again it is served.
func TestWithNoProviderAnsweringTheServiceStartsAndARequestIsRefusedNamingEach(t *testing.T) {
	r := newRig(t, testConfig)
	r.fake.ListErr, r.other.ListErr = errors.New("fake boom"), errors.New("other boom")
	r.pool.Sweep(r.ctx)
	got := r.request("a")
	if !got.NoPod || !strings.Contains(got.Error, "fake (fake boom)") || !strings.Contains(got.Error, "other (other boom)") {
		t.Fatalf("a request got %+v, want no pod naming both providers", got)
	}
	want := []pool.FailedProvider{{Provider: "fake", Error: "fake boom"}, {Provider: "other", Error: "other boom"}}
	if list := r.pool.List(pool.ListIn{V: pool.ProtocolVersion}); !slices.Equal(list.FailedProviders, want) {
		t.Errorf("failed providers %+v, want %+v", list.FailedProviders, want)
	}
	r.fake.ListErr, r.other.ListErr = nil, nil
	r.clock.Advance(15 * time.Second)
	r.pool.Tick(r.ctx)
	list := r.pool.List(pool.ListIn{V: pool.ProtocolVersion})
	raw, _ := json.Marshal(list)
	if len(list.FailedProviders) != 0 || strings.Contains(string(raw), "failed_providers") {
		t.Errorf("the listing after the answers: %s", raw)
	}
	if got := r.request("b"); !got.OK {
		t.Errorf("after the providers answered a request got %+v", got)
	}
}

// Claim: each list that answers removes the pods with the prefix that have no record: never a recorded pod, one still
// being rented, a name without the prefix, or a pod recorded ready at another provider's name (that one is removed).
func TestAnAnsweringListRemovesOnlyPodsWithNoRecord(t *testing.T) {
	r := newRig(t, pool.Config{Prefix: "pool-", MaxPods: 3, LeaseMinutes: 25, IdleMinutes: 5, BackstopMinutes: 15})
	held := r.request("held")
	r.fake.RentErr = errors.New("sold out")
	crossed := r.request("crossed") // rented at the other provider
	r.fake.RentErr = nil
	gate := make(chan struct{})
	r.fake.Hold, r.fake.Entered = gate, make(chan string, 1)
	starting := r.pool.Enqueue(pool.RequestIn{V: pool.ProtocolVersion, Plan: "starting", Branch: "b", WaitS: 600})
	startName := <-r.fake.Entered // a rental under way: its record is not ready
	if crossed.Pod.Provider != "other" {
		t.Fatalf("crossed was rented at %s", crossed.Pod.Provider)
	}
	for _, name := range []string{"pool-ghost", "poolish-1", "other-1", crossed.Pod.Name, startName} {
		r.fake.Add(name)
	}
	r.clock.Advance(20 * time.Second)
	r.pool.Tick(r.ctx)
	want := []string{"pool-ghost", crossed.Pod.Name}
	slices.Sort(want)
	if got := r.fake.Removed(); !slices.Equal(got, want) {
		t.Fatalf("removed %v, want %v", got, want)
	}
	for _, name := range []string{held.Pod.Name, startName, "poolish-1", "other-1"} {
		if !r.fake.Has(name) {
			t.Errorf("%s was removed", name)
		}
	}
	if !r.other.Has(crossed.Pod.Name) {
		t.Error("the pod at the provider that holds its record was removed")
	}
	close(gate)
	if got := starting.Wait(r.ctx); !got.OK || got.Pod.Name != startName {
		t.Errorf("the rental that was under way got %+v", got)
	}
}

// Claim: a pod whose removal failed is never granted, also after a restart, and is removed at the next list that
// answers once its provider can remove it.
func TestAPodWhoseRemovalFailedIsNeverGrantedAndIsRemovedLater(t *testing.T) {
	r := newRig(t, testConfig)
	a := r.request("a")
	r.release(a.Lease)
	r.fake.RemoveErr = errors.New("busy")
	r.clock.Advance(20 * time.Minute) // past the backstop
	r.pool.Tick(r.ctx)
	if !r.fake.Has(a.Pod.Name) {
		t.Fatal("the removal was meant to fail")
	}
	b := r.request("b")
	if !b.OK || b.Pod.Name == a.Pod.Name {
		t.Fatalf("a request got %+v while %s waits for removal", b, a.Pod.Name)
	}
	r.release(b.Lease)
	r.open(testConfig) // a restart: the mark is kept
	if c := r.request("c"); !c.OK || c.Pod.Name != b.Pod.Name {
		t.Fatalf("after a restart a request got %+v, want %s", c, b.Pod.Name)
	}
	r.fake.RemoveErr = nil
	r.clock.Advance(15 * time.Second)
	r.pool.Tick(r.ctx)
	if !slices.Equal(r.fake.Removed(), []string{a.Pod.Name}) {
		t.Fatalf("removed %v, want %s", r.fake.Removed(), a.Pod.Name)
	}
	if _, ok := r.podOf(a.Pod.Name); ok {
		t.Error("the removed pod is still recorded")
	}
}

// downFake takes the fake provider down with an idle pod of its own: returns that pod.
func downFake(r *rig) pool.Reply {
	r.t.Helper()
	a := r.request("a")
	r.release(a.Lease)
	r.pool.Tick(r.ctx)
	r.fake.ListErr = errors.New("boom")
	for range 2 {
		r.clock.Advance(15 * time.Second)
		r.pool.Tick(r.ctx)
	}
	if got := r.pool.List(pool.ListIn{V: pool.ProtocolVersion}).FailedProviders; len(got) != 1 {
		r.t.Fatalf("the provider is not down: %+v", got)
	}
	return a
}

// Claim: while a provider is down the pool goes on with the other: its idle pod is not granted, it is not asked to
// rent, its idle pod does not count as room and the refusal names it; once it answers, its idle pod is granted again.
func TestAProviderThatIsDownIsLeftOutUntilItAnswers(t *testing.T) {
	r := newRig(t, testConfig)
	a := downFake(r)
	b := r.request("b")
	if !b.OK || b.Pod.Provider != "other" {
		t.Fatalf("a request got %+v, want a pod of the provider that answers (not %s, idle at the one that is down)", b, a.Pod.Name)
	}
	full := r.pool.Enqueue(pool.RequestIn{V: pool.ProtocolVersion, Plan: "c", Branch: "w", WaitS: 60, RefuseIfFull: true}).Wait(r.ctx)
	if !full.NoPod || !full.Full || !strings.Contains(full.Error, "down: fake (boom)") {
		t.Fatalf("a request that must not wait got %+v, want a full refusal naming the provider that is down", full)
	}
	r.fake.ListErr = nil
	r.clock.Advance(120 * time.Second)
	r.pool.Tick(r.ctx)
	r.release(b.Lease)
	if c := r.request("c"); !c.OK || c.Pod.Name != a.Pod.Name {
		t.Fatalf("after the provider answered a request got %+v, want its idle pod %s", c, a.Pod.Name)
	}
}

// Claim: the backstop never removes a pod of a provider that is down, and does once it answers.
func TestTheBackstopLeavesTheIdlePodOfAProviderThatIsDown(t *testing.T) {
	r := newRig(t, testConfig)
	a := downFake(r)
	r.clock.Advance(21 * time.Minute) // past idle time and backstop
	r.pool.Tick(r.ctx)
	if len(r.fake.Removed()) != 0 {
		t.Fatalf("removed %v while the provider is down", r.fake.Removed())
	}
	r.fake.ListErr = nil
	r.clock.Advance(120 * time.Second)
	r.pool.Tick(r.ctx)
	r.pool.Tick(r.ctx) // the backstop acts at the tick after the one that heard it answer
	if !slices.Equal(r.fake.Removed(), []string{a.Pod.Name}) {
		t.Errorf("removed %v after the provider answered, want %s", r.fake.Removed(), a.Pod.Name)
	}
}
