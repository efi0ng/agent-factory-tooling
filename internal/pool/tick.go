package pool

import (
	"context"
	"sort"
	"time"
)

// keepEnded is how long an ended lease stays readable through pods.mine.
const keepEnded = 24 * time.Hour

// devUnclaimed is how long a ready dev pod may wait for a request: the caller that started it may be asking again in
// rounds, and one that is gone leaves a pod nobody will take.
const devUnclaimed = time.Minute

// tickEvery is how often Run calls Tick.
const tickEvery = time.Second

// Run calls Tick every second until ctx ends.
func (p *Pool) Run(ctx context.Context) {
	t := time.NewTicker(tickEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			p.Tick(ctx)
		}
	}
}

// Tick does what time asks: each provider whose wait is over is listed and compared with the records, requests past
// their wait limit get "no pod", leases not renewed in time end, and an unleased pod idle past the idle time plus the
// backstop is removed (the backstop for a pod whose own watchdog failed; never a leased pod, never a pod of a provider
// that is down).
func (p *Pool) Tick(ctx context.Context) {
	now := p.now()
	type doomed struct{ name, why string }
	var ended []*pod
	var stale, capped []doomed
	p.mu.Lock()
	kept := p.waiters[:0]
	for _, w := range p.waiters {
		if now.Before(w.deadline) {
			kept = append(kept, w)
			continue
		}
		w.done <- noPod("no pod within %d s%s", w.req.WaitS, p.downNoteLocked())
	}
	p.waiters = kept
	for hash, l := range p.leases {
		switch {
		case l.held() && !now.Before(l.Expires):
			p.log.Info("lease not renewed in time", "plan", l.Plan, "pod", l.Pod)
			if pd := p.pods[l.Pod]; pd.dev() {
				why := WhyLapsed
				if l.Confirmed {
					why = WhyCap // its lease ran to the cap
				}
				pd.Reason = firstOf(pd.Reason, why)
				capped = append(capped, doomed{pd.Name, why})
			}
			ended = append(ended, p.pods[l.Pod])
			p.endLeaseLocked(hash, now)
		case !l.held() && now.Sub(l.Released) > keepEnded && !p.settlingLocked(hash):
			delete(p.leases, hash)
			p.dropKey(leasePrefix + hash)
		}
	}
	for _, pd := range p.pods {
		if pd.dev() { // the cap is the service's own, whatever the pod's watchdog does; the idle backstop skips a dev pod
			atCap := !now.Before(pd.Started.Add(p.cfg.devCap()))
			due := atCap || (!pd.Found && pd.Lease == "" && now.Sub(pd.IdleSince) >= devUnclaimed)
			if pd.ready && !pd.Removing && !p.downLocked(pd.Provider) && due {
				why := WhyUnclaimed
				if atCap {
					why = WhyCap
				}
				pd.Removing = true
				pd.Reason = firstOf(pd.Reason, why)
				p.savePod(pd)
				capped = append(capped, doomed{pd.Name, why})
			}
			continue
		}
		if pd.ready && !pd.Removing && pd.Lease == "" && !p.downLocked(pd.Provider) && !pd.IdleSince.IsZero() && now.Sub(pd.IdleSince) >= p.cfg.removeAfter() {
			pd.Removing = true
			stale = append(stale, doomed{pd.Name, WhyIdle})
		}
	}
	p.dispatchLocked()
	var due []Provider
	for _, prov := range p.providers {
		if h := p.health[prov.Name()]; !now.Before(h.next) {
			h.next = now.Add(reconcileEvery) // until its list is recorded
			due = append(due, prov)
		}
	}
	p.mu.Unlock()
	for _, pd := range ended {
		p.unmark(ctx, pd)
	}
	for _, d := range capped {
		p.log.Info("removing a dev pod at its cap", "pod", d.name)
		p.removePod(ctx, d.name, d.why)
	}
	for _, d := range stale {
		p.log.Info("removing a pod idle past the backstop", "pod", d.name)
		p.removePod(ctx, d.name, d.why)
	}
	for _, prov := range due {
		p.reconcile(ctx, prov)
	}
}

// settlingLocked is whether an idle pod's time is still being charged to the lease.
func (p *Pool) settlingLocked(hash string) bool {
	for _, pd := range p.pods {
		if pd.LastLease == hash {
			return true
		}
	}
	return false
}

// removePod removes a pod through its provider and forgets it once that worked. It leaves a pod whose removal failed
// recorded, marked and saved: it is never granted, and the next list of its provider that answers removes it again. A
// pod already being removed, or gone, is left alone. The reason is kept with the pod if none is known yet, and saved
// with it when the removal fails, so a restart before the provider stops listing the pod still knows it.
func (p *Pool) removePod(ctx context.Context, name, why string) {
	p.mu.Lock()
	pd := p.pods[name]
	if pd == nil || pd.busy {
		p.mu.Unlock()
		return
	}
	pd.busy = true
	pd.Reason = firstOf(pd.Reason, why)
	p.mu.Unlock()
	err := p.removeThrough(ctx, p.byName[pd.Provider], name)
	p.mu.Lock()
	defer p.mu.Unlock()
	pd.busy = false
	if err != nil {
		p.log.Error("cannot remove a pod", "pod", name, "err", err)
		if p.pods[name] == pd {
			pd.Removing = true
			p.savePod(pd)
		}
		return
	}
	if p.pods[name] == pd {
		p.forgetLocked(pd, why, p.now())
	}
	p.dispatchLocked() // the room it leaves may go to a waiting request
}

// removeThrough is one removal a provider gets providerWait for.
func (p *Pool) removeThrough(ctx context.Context, prov Provider, name string) error {
	ctx, cancel := context.WithTimeout(ctx, providerWait)
	defer cancel()
	return prov.Remove(ctx, name)
}

// firstOf is the first non-empty text: a pod's first known reason stays.
func firstOf(first, then string) string {
	if first != "" {
		return first
	}
	return then
}

// forgetLocked drops a pod that is gone, ending its lease and settling its idle charge, and hands its record on. Every
// path that ends a pod comes here with its reason; the first reason known (kept on the pod) wins, and a pod nobody
// can explain is "gone". end is when it ended: now, or for a pod that vanished the provider's last listing of it. The
// record of a failed rental was written when it failed.
func (p *Pool) forgetLocked(pd *pod, why string, end time.Time) {
	if pd.Lease != "" {
		p.endLeaseLocked(pd.Lease, end)
	}
	p.chargeIdleLocked(pd, end)
	delete(p.pods, pd.Name)
	p.dropKey(podPrefix + pd.Name)
	if pd.Reason == WhyRentalFailed {
		return
	}
	p.saveRecord(recordOf(pd, firstOf(firstOf(pd.Reason, why), WhyGone), end))
}

// reconcileEvery is how often Tick compares its records with the providers.
const reconcileEvery = 15 * time.Second

// listedEvery is the most often a pod's last listing is saved: a restart loses at most that much of its time.
const listedEvery = time.Minute

// reconcile lists one provider's pods, records whether it answered, and when it did compares the list with the records:
// it forgets each recorded pod the provider no longer lists (its own watchdog removed it: such a pod is never granted),
// and removes through that provider each listed pod with the pool's prefix that has no record here, and each recorded
// pod marked for removal. A failed list changes no record. Only pods ready before the listing began are judged as
// gone: one that became ready meanwhile may be missing from an older list.
func (p *Pool) reconcile(ctx context.Context, prov Provider) {
	name := prov.Name()
	p.mu.Lock()
	before := map[string]bool{}
	for _, pd := range p.pods {
		if pd.Provider == name && pd.ready {
			before[pd.Name] = true
		}
	}
	p.mu.Unlock()
	names, err := p.listThrough(ctx, prov)
	p.mu.Lock()
	if err != nil {
		if ctx.Err() == nil { // not a stop of the pool
			p.recordLocked(name, err)
		}
		p.mu.Unlock()
		return
	}
	p.recordLocked(name, nil)
	now := p.now()
	listed := map[string]bool{}
	var unknown, found, marked []string
	for _, n := range names {
		listed[n] = true
		// A pod being rented is a record whichever provider lists it; a ready record at another provider is not one here.
		rec := p.pods[n]
		switch {
		case p.devName(n):
			if rec == nil { // a dev pod is recorded and left running, never removed for want of a record
				found = append(found, n)
			}
		case p.ours(n) && (rec == nil || (rec.ready && rec.Provider != name)):
			unknown = append(unknown, n)
		}
	}
	for n := range before {
		if pd := p.pods[n]; pd != nil && listed[n] {
			pd.Listed = now
			if now.Sub(pd.listSaved) >= listedEvery {
				pd.listSaved = now
				p.savePod(pd)
			}
		}
	}
	for n := range before {
		if pd := p.pods[n]; pd != nil && !listed[n] {
			p.log.Warn("a recorded pod is gone from its provider", "pod", n)
			end := pd.Listed
			if end.IsZero() {
				end = p.now()
			}
			p.forgetLocked(pd, p.goneWhyLocked(pd, p.now()), end)
		}
	}
	for n, pd := range p.pods {
		if pd.Provider == name && pd.Removing && listed[n] {
			marked = append(marked, n)
		}
	}
	p.dispatchLocked()
	p.mu.Unlock()
	sort.Strings(found)
	sort.Strings(unknown)
	sort.Strings(marked)
	for _, n := range found {
		p.adopt(ctx, prov, n)
	}
	for _, n := range unknown {
		if err := p.removeThrough(ctx, prov, n); err != nil {
			p.log.Error("cannot remove an unknown pod", "pod", n, "err", err)
			continue
		}
		p.log.Info("removed a pod with no record", "pod", n)
	}
	for _, n := range marked {
		p.removePod(ctx, n, "")
	}
}

func (p *Pool) listThrough(ctx context.Context, prov Provider) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, providerWait)
	defer cancel()
	return prov.List(ctx)
}

// Sweep is the start-up check against the providers: it lists each one at once, so the pods of the pool's prefix that
// it has no record of are removed (its records are lost with each new box) and the records of pods a provider no longer
// lists are dropped. A provider that fails is only noted: the pool serves with the others. Nothing whose name lacks the
// prefix is touched.
func (p *Pool) Sweep(ctx context.Context) {
	for _, prov := range p.providers {
		p.reconcile(ctx, prov)
	}
}

// adopt records a dev pod the provider lists and the pool has no record of (its records were lost, or another box rented
// it), with the address and price the provider gives and the time it was rented: it is left running, listed, never
// granted, and removed at the cap like any dev pod. A pod that does not answer is recorded with no host key.
func (p *Pool) adopt(ctx context.Context, prov Provider, name string) {
	ictx, cancel := context.WithTimeout(ctx, providerWait)
	m, started, err := prov.Inspect(ictx, name)
	cancel()
	if err != nil {
		p.log.Error("cannot read a dev pod with no record", "pod", name, "err", err)
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pods[name] != nil {
		return
	}
	if started.IsZero() {
		started = p.now()
	}
	pd := &pod{Name: name, Provider: prov.Name(), Machine: m, Started: started, Kind: KindDev, Found: true, ready: true,
		Ready: p.now(), Listed: p.now()}
	p.pods[name] = pd
	p.savePod(pd)
	p.log.Info("recorded a dev pod with no record", "pod", name)
}
