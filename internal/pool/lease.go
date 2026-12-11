package pool

import (
	"context"
	"math"
	"time"
)

// lookupLocked finds the lease an id names. An unknown id and another holder's are the same answer: no such lease.
func (p *Pool) lookupLocked(id string) (string, *lease) {
	hash := hashID(id)
	return hash, p.leases[hash]
}

// Renew keeps a held lease for another lease period. A dev lease is not renewed: its first expiry is a lease period, the
// holder's first renew confirms it and extends it to the cap, and any later renew changes nothing. A dev lease nobody
// confirms ends like any lease, and its pod is removed.
func (p *Pool) Renew(ctx context.Context, in LeaseIn) Reply {
	if msg := versionError(in.V); msg != "" {
		return refuse("%s", msg)
	}
	p.mu.Lock()
	hash, l := p.lookupLocked(in.Lease)
	if l == nil {
		p.mu.Unlock()
		return refuse("no such lease")
	}
	if !l.held() {
		p.mu.Unlock()
		return refuse("the lease has ended")
	}
	pd := p.pods[l.Pod]
	if l.Confirmed { // a dev lease already runs to the cap: nothing changes
		r := p.leaseReply(hash, l)
		p.mu.Unlock()
		return r
	}
	prov, machine, expires := p.byName[pd.Provider], pd.Machine, p.now().Add(p.cfg.lease())
	if pd.dev() { // the first renew confirms a dev lease: it then lasts to the cap
		expires = pd.Started.Add(p.cfg.devCap())
	}
	p.mu.Unlock()
	if err := prov.Mark(ctx, pd.Name, machine, expires); err != nil {
		p.log.Error("cannot renew a lease marker", "pod", pd.Name, "err", err)
		return refuse("the lease could not be renewed; try again")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !l.held() {
		return refuse("the lease has ended")
	}
	l.Expires, l.Confirmed = expires, pd.dev()
	p.saveLease(hash, l)
	return p.leaseReply(hash, l)
}

// Mine is what the holder of a lease may see of it, held or ended.
func (p *Pool) Mine(in LeaseIn) Reply {
	if msg := versionError(in.V); msg != "" {
		return refuse("%s", msg)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	hash, l := p.lookupLocked(in.Lease)
	if l == nil {
		return refuse("no such lease")
	}
	return p.leaseReply(hash, l)
}

// Release ends a lease: a dev pod is removed; any other pod is idle and goes to the next request, or with in.Remove is removed through its provider
// (it is marked for removal before the next request is dispatched, so none is granted it). Releasing an ended lease only
// reads it.
func (p *Pool) Release(ctx context.Context, in LeaseIn) Reply {
	if msg := versionError(in.V); msg != "" {
		return refuse("%s", msg)
	}
	if in.Pod != "" {
		if in.Lease != "" {
			return refuse("name a lease or a pod, not both")
		}
		return p.releasePod(ctx, in.Pod)
	}
	p.mu.Lock()
	hash, l := p.lookupLocked(in.Lease)
	if l == nil {
		p.mu.Unlock()
		return refuse("no such lease")
	}
	wasHeld, remove := l.held(), false
	var pd *pod
	if wasHeld {
		pd = p.pods[l.Pod]
		remove = in.Remove || pd.dev()
		pd.Removing = pd.Removing || remove
		if remove {
			pd.Reason = firstOf(pd.Reason, WhyReleased)
		}
		l.Ran, l.Trial = in.Ran, in.Trial
		p.endLeaseLocked(hash, p.now())
		p.dispatchLocked()
	}
	r := p.leaseReply(hash, l)
	p.mu.Unlock()
	if wasHeld {
		p.unmark(ctx, pd)
		if remove {
			p.log.Info("removing a pod its holder released for removal", "pod", pd.Name)
			p.removePod(ctx, pd.Name, WhyReleased)
		}
	}
	return r
}

func (p *Pool) unmark(ctx context.Context, pd *pod) {
	if err := p.byName[pd.Provider].Unmark(ctx, pd.Name, pd.Machine); err != nil {
		p.log.Warn("cannot remove a lease marker", "pod", pd.Name, "err", err)
	}
}

// endLeaseLocked ends a held lease: the pod it held is idle from now, and that idle time is charged to the lease.
func (p *Pool) endLeaseLocked(hash string, now time.Time) {
	l := p.leases[hash]
	if l == nil || !l.held() {
		return
	}
	l.Released = now
	p.saveLease(hash, l)
	if pd := p.pods[l.Pod]; pd != nil && pd.Lease == hash {
		pd.Lease, pd.IdleSince, pd.LastLease = "", now, hash
		pd.Removing = pd.Removing || pd.dev() // a dev pod is never granted again
		p.savePod(pd)
	}
}

// chargeIdleLocked settles the pod's idle time up to now onto the lease that left it idle.
func (p *Pool) chargeIdleLocked(pd *pod, now time.Time) {
	if l := p.leases[pd.LastLease]; l != nil {
		if !pd.IdleSince.IsZero() {
			l.IdleCost += l.Price * hours(now.Sub(pd.IdleSince))
			p.saveLease(pd.LastLease, l)
		}
		pd.Uses = append(pd.Uses, *l)
	}
	pd.LastLease = ""
}

// costLocked is a lease's cost so far: its own time, and the idle time of the pod it left idle that is not yet settled.
func (p *Pool) costLocked(hash string, l *lease) Cost {
	now := p.now()
	end := now
	if !l.held() {
		end = l.Released
	}
	c := Cost{Own: l.Price * hours(end.Sub(l.Granted)), Idle: l.IdleCost}
	if pd := p.pods[l.Pod]; pd != nil && pd.LastLease == hash && !pd.IdleSince.IsZero() {
		c.Idle += l.Price * hours(now.Sub(pd.IdleSince))
	}
	c.Own, c.Idle = round(c.Own), round(c.Idle)
	c.IdleBound = round(l.Price * float64(p.cfg.IdleMinutes) / 60)
	c.Total = round(c.Own + c.Idle)
	return c
}

func round(dollars float64) float64 { return math.Round(dollars*1e6) / 1e6 }

// leaseReply is what a holder is told of its lease: its pod only while held, never a key.
func (p *Pool) leaseReply(hash string, l *lease) Reply {
	now := p.now()
	cost := p.costLocked(hash, l)
	r := Reply{V: ProtocolVersion, OK: true, State: "released", Plan: l.Plan, Branch: l.Branch, Run: l.Run,
		SinceS: int64(now.Sub(l.Granted).Seconds()), Cost: &cost, PricePerH: l.Price}
	if l.held() {
		pd := p.pods[l.Pod]
		r.State, r.ExpiresS = "held", max(0, int64(l.Expires.Sub(now).Seconds()))
		r.Kind, r.CPU = pd.Kind, pd.CPU
		r.Pod = &PodAccess{Name: pd.Name, Provider: pd.Provider, Address: pd.Machine.Address, Port: pd.Machine.Port,
			User: pd.Machine.User, HostKey: pd.Machine.HostKey}
	}
	return r
}

// releasePod removes a dev pod by its name, whoever holds it: the only pods it names are dev pods the pool has ready (a
// pod being rented, a review pod and a name with no record are refused). A removal that fails leaves the pod marked, to be
// removed at the next list that answers, and the reply says so.
func (p *Pool) releasePod(ctx context.Context, name string) Reply {
	p.mu.Lock()
	pd := p.pods[name]
	if pd == nil || !pd.dev() {
		p.mu.Unlock()
		return refuse("no such dev pod")
	}
	if !pd.ready {
		p.mu.Unlock()
		return refuse("the dev pod is still being rented")
	}
	pd.Removing = true
	pd.Reason = firstOf(pd.Reason, WhyDropped)
	if pd.Lease != "" {
		p.endLeaseLocked(pd.Lease, p.now())
	}
	p.savePod(pd)
	p.mu.Unlock()
	p.unmark(ctx, pd)
	p.log.Info("removing a dev pod by its name", "pod", name)
	p.removePod(ctx, name, WhyDropped)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.pods[name] == pd {
		return refuse("the dev pod could not be removed now; the pool tries again at the provider's next list")
	}
	return Reply{V: ProtocolVersion, OK: true, State: "released"}
}
