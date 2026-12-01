package pool

import (
	"context"
	"fmt"
	"time"
)

// keepEnded is how long an ended lease stays readable through pods.mine.
const keepEnded = 24 * time.Hour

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

// Tick does what time asks: a provider's list is compared with the records, requests past their wait limit get "no pod", leases not renewed in time end, and an
// unleased pod idle past the idle time plus the backstop is removed (the backstop for a pod whose own watchdog failed;
// never a leased pod).
func (p *Pool) Tick(ctx context.Context) {
	now := p.now()
	var ended, stale []*pod
	p.mu.Lock()
	kept := p.waiters[:0]
	for _, w := range p.waiters {
		if now.Before(w.deadline) {
			kept = append(kept, w)
			continue
		}
		w.done <- noPod("no pod within %d s", w.req.WaitS)
	}
	p.waiters = kept
	for hash, l := range p.leases {
		switch {
		case l.held() && !now.Before(l.Expires):
			p.log.Info("lease not renewed in time", "plan", l.Plan, "pod", l.Pod)
			ended = append(ended, p.pods[l.Pod])
			p.endLeaseLocked(hash, now)
		case !l.held() && now.Sub(l.Released) > keepEnded && !p.settlingLocked(hash):
			delete(p.leases, hash)
			p.dropKey(leasePrefix + hash)
		}
	}
	for _, pd := range p.pods {
		if pd.ready && !pd.removing && pd.Lease == "" && !pd.IdleSince.IsZero() && now.Sub(pd.IdleSince) >= p.cfg.removeAfter() {
			pd.removing = true
			stale = append(stale, pd)
		}
	}
	p.dispatchLocked()
	reconcile := now.Sub(p.reconciled) >= reconcileEvery
	if reconcile {
		p.reconciled = now
	}
	p.mu.Unlock()
	if reconcile {
		for _, prov := range p.providers {
			if _, err := p.reconcile(ctx, prov); err != nil {
				p.log.Warn("cannot list a provider's pods", "err", err)
			}
		}
	}
	for _, pd := range ended {
		p.unmark(ctx, pd)
	}
	for _, pd := range stale {
		p.log.Info("removing a pod idle past the backstop", "pod", pd.Name)
		p.removePod(ctx, pd.Name)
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

// removePod removes a pod through its provider, and forgets it once that worked. A failure leaves it recorded, no longer
// being removed, so the next Tick tries again once it is idle long enough.
func (p *Pool) removePod(ctx context.Context, name string) {
	p.mu.Lock()
	pd := p.pods[name]
	p.mu.Unlock()
	if pd == nil {
		return
	}
	err := p.byName[pd.Provider].Remove(ctx, name)
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		pd.removing = false
		p.log.Error("cannot remove a pod", "pod", name, "err", err)
		return
	}
	p.forgetLocked(pd)
	p.dispatchLocked() // the room it leaves may go to a waiting request
}

// forgetLocked drops a pod that is gone, ending its lease and settling its idle charge.
func (p *Pool) forgetLocked(pd *pod) {
	now := p.now()
	if pd.Lease != "" {
		p.endLeaseLocked(pd.Lease, now)
	}
	p.chargeIdleLocked(pd, now)
	delete(p.pods, pd.Name)
	p.dropKey(podPrefix + pd.Name)
}

// reconcileEvery is how often Tick compares its records with the providers.
const reconcileEvery = 15 * time.Second

// reconcile asks a provider for its pods and forgets each recorded pod it no longer lists (its own watchdog removed
// it): such a pod is never granted. It returns the listed names with the pool's prefix that it has no record of. Only
// pods ready before the listing began are judged: one that became ready meanwhile may be missing from an older list.
func (p *Pool) reconcile(ctx context.Context, prov Provider) ([]string, error) {
	p.mu.Lock()
	before := map[string]bool{}
	for _, pd := range p.pods {
		if pd.Provider == prov.Name() && pd.ready {
			before[pd.Name] = true
		}
	}
	p.mu.Unlock()
	names, err := prov.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", prov.Name(), err)
	}
	listed := map[string]bool{}
	var unknown []string
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, name := range names {
		listed[name] = true
		if p.ours(name) && p.pods[name] == nil {
			unknown = append(unknown, name)
		}
	}
	for name := range before {
		if pd := p.pods[name]; pd != nil && !listed[name] {
			p.log.Warn("a recorded pod is gone from its provider", "pod", name)
			p.forgetLocked(pd)
		}
	}
	p.dispatchLocked()
	return unknown, nil
}

// Sweep is the start-up check against the providers: a pod with the pool's prefix that it has no record of is removed
// (its records are lost with each new box), and a record of a pod the provider no longer lists is dropped. Nothing
// whose name lacks the prefix is touched.
func (p *Pool) Sweep(ctx context.Context) error {
	for _, prov := range p.providers {
		unknown, err := p.reconcile(ctx, prov)
		if err != nil {
			return err
		}
		for _, name := range unknown {
			if err := prov.Remove(ctx, name); err != nil {
				p.log.Error("cannot remove an unknown pod", "pod", name, "err", err)
				continue
			}
			p.log.Info("removed a pod with no record", "pod", name)
		}
	}
	return nil
}
