package pool_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// saved is the records handed over so far, by pod: the pool is let finish its writes first. A folder holding anything
// but finished records fails the test (a temp file seen here is a partial write).
func (r *rig) saved() map[string]pool.Record {
	r.t.Helper()
	r.pool.Wait()
	entries, err := os.ReadDir(r.records)
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string]pool.Record{}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(r.records, e.Name()))
		var rec pool.Record
		if err != nil || !strings.HasSuffix(e.Name(), ".json") || json.Unmarshal(data, &rec) != nil || e.Name() != rec.FileName() {
			r.t.Fatalf("%s in the records folder is not a record (%v)", e.Name(), err)
		}
		if _, dup := out[rec.Pod]; dup {
			r.t.Fatalf("two records for %s", rec.Pod)
		}
		out[rec.Pod] = rec
	}
	return out
}

func (r *rig) why(pod string) string {
	r.t.Helper()
	rec, ok := r.saved()[pod]
	if !ok {
		r.t.Fatalf("no record for %s", pod)
	}
	return rec.Why
}

// Claims: every way a pod ends leaves one record with its reason; a lease released for removal leaves its ran and trial
// mark and its origin; a request with no origin, or one pod's "by" nobody knows, is granted and reads "unknown".
func TestEachWayAPodEndsLeavesOneRecordWithItsReason(t *testing.T) {
	r := newRig(t, devConfig())
	want := map[string]string{}

	rel := r.pool.Request(r.ctx, pool.RequestIn{V: pool.ProtocolVersion, Plan: "p", Branch: "b", Run: "run-p", WaitS: 60,
		Origin: &pool.Origin{By: pool.OriginDaemon, Machine: "box\none", For: "PR 7"}})
	r.clock.Advance(30 * time.Minute)
	ran := &pool.Ran{Result: "pass", Harness: "opencode", Model: "m", ModelUSD: 0.25}
	r.pool.Release(r.ctx, pool.LeaseIn{V: pool.ProtocolVersion, Lease: rel.Lease, Remove: true, Ran: ran, Trial: true})
	want[rel.Pod.Name] = pool.WhyReleased
	rec := r.saved()[rel.Pod.Name]
	if len(rec.Uses) != 1 || rec.Uses[0].Ran == nil || *rec.Uses[0].Ran != *ran || !rec.Uses[0].Trial ||
		rec.Uses[0].Origin != (pool.Origin{By: "daemon", Machine: "box one", For: "PR 7"}) || rec.Kind != "review" ||
		rec.Provider != "fake" || rec.PricePerHour != price || rec.Asked == nil || rec.Ready == nil || rec.Adopted {
		t.Errorf("the released pod's record: %+v", rec)
	}

	dropped := r.devRequest("dropped", false) // no origin at all
	r.pool.Release(r.ctx, pool.LeaseIn{V: pool.ProtocolVersion, Pod: dropped.Pod.Name, Remove: true})
	want[dropped.Pod.Name] = pool.WhyDropped

	lapsed := r.pool.Request(r.ctx, func() pool.RequestIn {
		in := r.devIn("lapsed", false, 60)
		in.Origin = &pool.Origin{By: "somebody"}
		return in
	}())
	r.tick(26 * time.Minute) // never renewed
	want[lapsed.Pod.Name] = pool.WhyLapsed

	capped := r.devRequest("capped", false)
	if renew := r.pool.Renew(r.ctx, r.lease(capped.Lease)); !renew.OK {
		t.Fatal(renew)
	}
	r.tick(12 * time.Hour)
	want[capped.Pod.Name] = pool.WhyCap

	idle := r.request("idle")
	r.release(idle.Lease)
	r.tick(21 * time.Minute) // past the backstop
	want[idle.Pod.Name] = pool.WhyIdle

	r.fake.MarkErr = errors.New("no marker")
	if no := r.request("unprepared"); no.OK {
		t.Fatal("granted without a marker")
	}
	r.fake.MarkErr = nil

	got := r.saved()
	for pod, why := range want {
		if got[pod].Why != why {
			t.Errorf("%s ended %q, want %q", pod, got[pod].Why, why)
		}
	}
	if len(got) != len(want)+1 {
		t.Errorf("%d records for %d pods and an unprepared one: %v", len(got), len(want), got)
	}
	for _, rec := range got {
		if rec.Why == pool.WhyNotPrepared && len(rec.Uses) != 1 {
			t.Errorf("not prepared: %+v", rec)
		}
		for _, u := range rec.Uses {
			if rec.Pod == dropped.Pod.Name && u.Origin != (pool.Origin{By: "unknown"}) {
				t.Errorf("no origin read %+v", u.Origin)
			}
			if rec.Pod == lapsed.Pod.Name && u.Origin.By != "unknown" {
				t.Errorf("an origin nobody knows read %+v", u.Origin)
			}
		}
	}
}

// Claims: a pod that vanished ran to its provider's last listing of it, not to when the pool noticed: its rent, and the
// cost of its last lease, stop there; "idle" only when it had been idle for the idle time, otherwise "gone".
func TestAPodThatVanishedRanToItsLastListing(t *testing.T) {
	r := newRig(t, testConfig)
	idle, held := r.request("idle"), r.request("held")
	r.release(idle.Lease)
	r.tick(6 * time.Minute) // listed along the way: 5 minutes idle is the idle time
	r.tick(15 * time.Second)
	for _, name := range []string{idle.Pod.Name, held.Pod.Name} {
		if err := r.fake.Remove(r.ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	r.clock.Advance(50 * time.Second) // nobody looks until then
	r.pool.Tick(r.ctx)
	got := r.saved()
	listed := 6*time.Minute + 15*time.Second // the clock at the last list that showed them
	for _, name := range []string{idle.Pod.Name, held.Pod.Name} {
		rec := got[name]
		if want := round6(price * listed.Hours()); rec.RentUSD != want || rec.Ended.Sub(*rec.Asked) != listed {
			t.Errorf("%s: rent %v ended %v after asking, want %v after %v", name, rec.RentUSD, rec.Ended.Sub(*rec.Asked), want, listed)
		}
	}
	if got[idle.Pod.Name].Why != pool.WhyIdle || got[held.Pod.Name].Why != pool.WhyGone {
		t.Errorf("reasons %q and %q", got[idle.Pod.Name].Why, got[held.Pod.Name].Why)
	}
	if u := got[held.Pod.Name].Uses[0]; u.CostUSD != round6(price*listed.Hours()) || u.Released == nil || u.Released.Sub(u.Granted) != listed {
		t.Errorf("the vanished pod's last lease: %+v", u)
	}
}

func round6(v float64) float64 { return float64(int64(v*1e6+0.5)) / 1e6 }

// Claim: a record that cannot be written never stops or delays a pod's removal: with a records folder that cannot be
// made, the pod is still removed through its provider, forgotten, and the failure is logged.
func TestARecordThatCannotBeWrittenNeverHoldsUpARemoval(t *testing.T) {
	r := newRig(t, testConfig)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r.records = filepath.Join(blocker, "records") // under a file: it can never be made
	r.open(testConfig)
	a := r.request("a")
	rel := r.pool.Release(r.ctx, pool.LeaseIn{V: pool.ProtocolVersion, Lease: a.Lease, Remove: true})
	if !rel.OK || r.fake.Has(a.Pod.Name) {
		t.Fatalf("the pod was not removed: %+v", rel)
	}
	if _, ok := r.podOf(a.Pod.Name); ok {
		t.Error("the pod is still recorded")
	}
	r.pool.Wait()
	if !strings.Contains(r.logs.String(), "cannot write a pod's record") {
		t.Errorf("no log of the failed write: %s", r.logs.String())
	}
}

// Claims: the first known reason stays also when the removal fails and the pool restarts before the provider stops
// listing the pod; a pod's earlier leases survive the restart into its record, and the listing shows them with their cost,
// trial mark and ran as soon as they end; neither the record nor the listing holds an address or a lease id.
func TestTheFirstReasonAndEarlierLeasesSurviveAFailedRemovalAndARestart(t *testing.T) {
	r := newRig(t, devConfig())
	pod := r.request("first")
	ran := &pool.Ran{Result: "fail", Harness: "h", Model: "m", ModelUSD: 1.5}
	r.clock.Advance(10 * time.Minute)
	r.pool.Release(r.ctx, pool.LeaseIn{V: pool.ProtocolVersion, Lease: pod.Lease, Ran: ran, Trial: true})
	r.clock.Advance(time.Minute)
	second := r.request("second")
	if second.Pod.Name != pod.Pod.Name {
		t.Fatalf("the idle pod was not reused: %s and %s", pod.Pod.Name, second.Pod.Name)
	}
	v, _ := r.podOf(pod.Pod.Name)
	if len(v.Ended) != 1 || v.Ended[0].Plan != "first" || !v.Ended[0].Trial || *v.Ended[0].Ran != *ran || v.Ended[0].Cost <= 0 {
		t.Fatalf("the listing shows %+v", v.Ended)
	}
	r.fake.RemoveErr = errors.New("busy")
	r.pool.Release(r.ctx, pool.LeaseIn{V: pool.ProtocolVersion, Lease: second.Lease, Remove: true})
	if !r.fake.Has(pod.Pod.Name) {
		t.Fatal("the removal was meant to fail")
	}
	r.open(devConfig()) // a restart
	r.fake.RemoveErr = nil
	r.tick(20 * time.Minute) // the later, other reasons: idle past the backstop would say "idle"
	rec := r.saved()[pod.Pod.Name]
	if rec.Why != pool.WhyReleased || len(rec.Uses) != 2 || rec.Uses[0].Plan != "first" || rec.Uses[0].Ran == nil || rec.Uses[1].Plan != "second" {
		t.Fatalf("the record after the restart: %+v", rec)
	}
	data, _ := json.Marshal(rec)
	listed, _ := json.Marshal(r.pool.List(pool.ListIn{V: pool.ProtocolVersion}))
	for _, secret := range []string{"192.0.2.", "AAAAfakehostkey", pod.Lease, second.Lease} {
		if strings.Contains(string(data), secret) || strings.Contains(string(listed), secret) {
			t.Errorf("%q is in a record or the listing", secret)
		}
	}
}

// Claims: a failed rental is one record "rental failed", also for a dev pod whose entry stays until the provider's next
// list; a try that failed is in the record also when a later try succeeds; an error is one line of at most 120 characters.
func TestAFailedRentalLeavesOneRecordAndAFailedTryIsKeptWhenALaterOneSucceeds(t *testing.T) {
	r := newRig(t, devConfig())
	long := errors.New("busy\n" + strings.Repeat("x", 200))
	r.fake.RentErr, r.other.TriedFirst = long, errors.New("card one did not come up")
	ok := r.request("a") // the first provider fails; the second tries a card, then rents
	if !ok.OK || ok.Pod.Provider != "other" {
		t.Fatalf("the second provider did not rent: %+v", ok)
	}
	r.release(ok.Lease)
	r.fake.RentErr, r.other.TriedFirst = nil, nil

	r.fake.RentErr, r.other.RentErr = long, long
	if dev := r.devRequest("dev", false); dev.OK {
		t.Fatalf("a dev pod was rented: %+v", dev)
	}
	r.fake.RentErr, r.other.RentErr = nil, nil
	r.tick(20 * time.Second) // the provider's next list ends the dev entry
	r.tick(20 * time.Second)
	failed := 0
	for _, rec := range r.saved() {
		if rec.Why != pool.WhyRentalFailed {
			continue
		}
		failed++
		if len(rec.Tries) != 2 || strings.Contains(rec.Tries[0].Error, "\n") || len([]rune(rec.Tries[0].Error)) != 120 || rec.Ready != nil || rec.RentUSD != 0 {
			t.Errorf("the failed rental's record: %+v", rec)
		}
	}
	if failed != 1 {
		t.Fatalf("%d records of a failed rental, want 1", failed)
	}

	r.tick(21 * time.Minute) // the review pod ends idle, with the tries of its own rental
	rec := r.saved()[ok.Pod.Name]
	if len(rec.Tries) != 2 || rec.Tries[0].Provider != "fake" || rec.Tries[1].Provider != "other" || rec.Tries[1].Error != "card one did not come up" {
		t.Errorf("the tries of a rental that succeeded: %+v", rec.Tries)
	}
}
