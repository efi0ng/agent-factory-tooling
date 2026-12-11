package pool

import (
	"context"
	"sort"
	"time"
)

// waiter is a request that has not been granted yet.
type waiter struct {
	req      RequestIn
	sort     Sort
	deadline time.Time
	done     chan outcome // holds the one outcome
}

// outcome is either a reply that ends the request, or a grant (the lease id and its hash).
type outcome struct {
	reply Reply
	id    string
	hash  string
}

func noPod(format string, args ...any) outcome {
	r := refuse(format, args...)
	r.NoPod = true
	return outcome{reply: r}
}

// Ticket is a request that has been queued.
type Ticket struct {
	p *Pool
	w *waiter
}

// Request queues a request and waits for its answer: a pod, or "no pod" past the wait limit.
func (p *Pool) Request(ctx context.Context, in RequestIn) Reply { return p.Enqueue(in).Wait(ctx) }

// Enqueue queues a request at once: requests are granted in the order they were enqueued.
func (p *Pool) Enqueue(in RequestIn) *Ticket {
	w := &waiter{req: in, done: make(chan outcome, 1), sort: Sort{Dev: in.Kind == KindDev, CPU: in.CPU}}
	t := &Ticket{p, w}
	switch {
	case versionError(in.V) != "":
		w.done <- outcome{reply: refuse("%s", versionError(in.V))}
	case in.Plan == "" || in.Branch == "" || in.WaitS <= 0:
		w.done <- outcome{reply: refuse("a request needs a plan, a branch and a wait_s above 0")}
	case in.Kind != "" && in.Kind != KindDev:
		w.done <- outcome{reply: refuse("kind is %q or left out", KindDev)}
	case w.sort.Dev && p.cfg.Dev == nil:
		w.done <- outcome{reply: refuse("this pool rents no dev pods")}
	case w.sort.CPU && p.cfg.CPU == nil:
		w.done <- outcome{reply: refuse("this pool rents no CPU pods")}
	default:
		p.mu.Lock()
		defer p.mu.Unlock()
		if (in.RefuseIfFull || w.sort.Dev) && !p.canServeLocked(w.sort) {
			o := noPod("no pod is free and the pool is at its limit of %d%s", p.cfg.MaxPods, p.downNoteLocked())
			if w.sort.Dev {
				o = noPod("no dev pod is free and the pool is at its limit (%d pods, %d of them dev)%s", p.cfg.MaxPods, p.cfg.devLimit(), p.downNoteLocked())
			}
			o.reply.Full = true
			w.done <- o
			return t
		}
		w.deadline = p.now().Add(time.Duration(in.WaitS) * time.Second)
		p.waiters = append(p.waiters, w)
		p.dispatchLocked()
	}
	return t
}

// Wait returns the grant, or why there is none. A caller that gives up (ctx) leaves nothing held.
func (t *Ticket) Wait(ctx context.Context) Reply {
	select {
	case o := <-t.w.done:
		return t.p.answer(ctx, o)
	case <-ctx.Done():
		t.p.abandon(t.w)
		return refuse("the request was canceled")
	}
}

func (p *Pool) abandon(w *waiter) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i, queued := range p.waiters {
		if queued == w {
			p.waiters = append(p.waiters[:i], p.waiters[i+1:]...)
			return
		}
	}
	select { // already answered: a grant nobody will read is released, and a dev pod with it is removed
	case o := <-w.done:
		if l := p.leases[o.hash]; l != nil {
			p.endLeaseLocked(o.hash, p.now())
			if pd := p.pods[l.Pod]; pd != nil && pd.dev() {
				p.removeAsyncLocked(pd.Name, WhyUnclaimed)
			}
		}
	default:
	}
}

// answer completes a grant: the pod's marker is written before the holder hears of it.
func (p *Pool) answer(ctx context.Context, o outcome) Reply {
	if o.hash == "" {
		return o.reply
	}
	p.mu.Lock()
	l := p.leases[o.hash]
	pd := p.pods[l.Pod]
	prov, machine, expires := p.byName[pd.Provider], pd.Machine, l.Expires
	p.mu.Unlock()
	if err := prov.Mark(ctx, pd.Name, machine, expires); err != nil {
		p.log.Error("cannot mark a pod; removing it", "pod", pd.Name, "err", err)
		p.mu.Lock()
		pd.Removing = true
		pd.Reason = firstOf(pd.Reason, WhyNotPrepared)
		p.endLeaseLocked(o.hash, p.now())
		p.mu.Unlock()
		p.removePod(ctx, pd.Name, WhyNotPrepared)
		return refuse("the pod could not be prepared; ask again")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.leaseReply(o.hash, l)
	r.Lease = o.id
	return r
}

// dispatchLocked grants idle pods to the oldest waiters of their sort, then rents for the waiters still without one.
func (p *Pool) dispatchLocked() {
	kept := make([]*waiter, 0, len(p.waiters))
	for _, w := range p.waiters {
		if pd := p.oldestIdleLocked(w.sort); pd != nil {
			p.grantLocked(w, pd)
			continue
		}
		kept = append(kept, w)
	}
	p.waiters = kept
	waiting, starting := map[Sort]int{}, map[Sort]int{}
	var order []Sort
	for _, w := range p.waiters {
		if waiting[w.sort] == 0 {
			order = append(order, w.sort)
		}
		waiting[w.sort]++
	}
	for _, pd := range p.pods {
		if !pd.ready {
			starting[pd.sort()]++
		}
	}
	for _, s := range order {
		for need := waiting[s] - starting[s]; need > 0 && p.roomLocked(s) > 0; need-- {
			if !p.startRentalLocked(s) {
				return
			}
		}
	}
}

// roomLocked is how many more pods of that sort may be rented: under max_pods, and for a dev pod under the dev limit.
func (p *Pool) roomLocked(s Sort) int {
	room := p.cfg.MaxPods - len(p.pods)
	if s.Dev {
		dev := 0
		for _, pd := range p.pods {
			if pd.dev() {
				dev++
			}
		}
		room = min(room, p.cfg.devLimit()-dev)
	}
	return max(0, room)
}

// grantableLocked is whether a pod may go to a request: ready, not marked for removal, unleased, one the pool rented
// (not one it found) and at a provider that is not down. A dev pod's lease ending marks it for removal, so a dev pod is
// granted once.
func (p *Pool) grantableLocked(pd *pod) bool {
	return pd.ready && !pd.Removing && pd.Lease == "" && !pd.Found && !p.downLocked(pd.Provider)
}

// canServeLocked is whether one more request of that sort, behind those already waiting, gets a pod without waiting for
// a release: an idle pod of its sort, a rental of its sort under way (a caller asking again in rounds finds the pod it
// started), or room to rent one.
func (p *Pool) canServeLocked(s Sort) bool {
	supply, waiting := p.roomLocked(s), 0
	for _, w := range p.waiters {
		if w.sort == s {
			waiting++
		}
	}
	for _, pd := range p.pods {
		if pd.sort() == s && (!pd.ready || p.grantableLocked(pd)) {
			supply++
		}
	}
	return supply > waiting
}

func (p *Pool) oldestIdleLocked(s Sort) *pod {
	var idle []*pod
	for _, pd := range p.pods {
		if pd.sort() == s && p.grantableLocked(pd) {
			idle = append(idle, pd)
		}
	}
	sort.Slice(idle, func(i, j int) bool {
		if !idle[i].IdleSince.Equal(idle[j].IdleSince) {
			return idle[i].IdleSince.Before(idle[j].IdleSince)
		}
		return idle[i].Name < idle[j].Name
	})
	if len(idle) == 0 {
		return nil
	}
	return idle[0]
}

func (p *Pool) grantLocked(w *waiter, pd *pod) {
	id, err := randomID(p.rand, 16)
	if err != nil {
		w.done <- outcome{reply: refuse("cannot make a lease id")}
		return
	}
	now := p.now()
	p.chargeIdleLocked(pd, now)
	hash := hashID(id)
	origin := normalOrigin(w.req.Origin)
	l := &lease{Plan: w.req.Plan, Branch: w.req.Branch, Run: w.req.Run, Pod: pd.Name, Granted: now,
		Expires: now.Add(p.cfg.lease()), Price: pd.Machine.PricePerHour, Origin: &origin}
	p.leases[hash] = l
	pd.Lease, pd.IdleSince = hash, time.Time{}
	p.saveLease(hash, l)
	p.savePod(pd)
	p.log.Info("granted", "plan", l.Plan, "branch", l.Branch, "pod", pd.Name)
	w.done <- outcome{id: id, hash: hash}
}

// startRentalLocked records a starting pod and rents it in the background; false when no name could be made.
func (p *Pool) startRentalLocked(s Sort) bool {
	suffix, err := randomID(p.rand, 4)
	if err != nil {
		p.log.Error("cannot name a pod", "err", err)
		return false
	}
	name := p.cfg.prefixOf(s) + suffix
	pd := &pod{Name: name, Started: p.now(), CPU: s.CPU}
	if s.Dev {
		pd.Kind = KindDev
	}
	p.pods[name] = pd
	p.wg.Add(1)
	go p.rent(name, s)
	return true
}

func (p *Pool) rent(name string, s Sort) {
	defer p.wg.Done()
	var (
		machine Machine
		by      Provider
		last    Provider
	)
	tries := &tryCollector{now: p.now}
	ctx := context.WithValue(p.ctx, tryKey{}, tries)
	p.mu.Lock()
	var up []Provider // a rental needs the list to find and remove the pod, so a provider that is down is skipped
	for _, prov := range p.providers {
		if !p.downLocked(prov.Name()) && prov.Rents(s) {
			up = append(up, prov)
		}
	}
	if s.Dev && len(up) > 0 { // the pod may exist at the provider from the first call: a record that outlives a restart
		pd := p.pods[name]
		pd.Provider, pd.Pending = up[0].Name(), true
		p.savePod(pd)
	}
	p.mu.Unlock()
	for _, prov := range up {
		m, err := prov.Rent(ctx, name, s)
		if err == nil {
			machine, by = m, prov
			break
		}
		tries.note(prov.Name(), err)
		last = prov
		p.log.Warn("a provider could not rent a pod", "provider", prov.Name(), "err", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	pd := p.pods[name]
	pd.Tries = tries.tries
	switch {
	case by != nil:
		pd.Provider, pd.Machine, pd.ready, pd.Pending, pd.IdleSince = by.Name(), machine, true, false, p.now()
		pd.Ready, pd.Listed = p.now(), p.now()
		p.savePod(pd)
	case s.Dev && last != nil:
		// A failed call may still have made the pod (past the HTTP limit, no id in the answer, the service stopping): keep
		// the record marked for removal, so the next list that answers removes the pod or finds it gone, and the pool
		// never records it as a dev pod it found.
		pd.Provider, pd.Removing, pd.Pending, pd.ready, pd.IdleSince = last.Name(), true, false, true, p.now()
		p.savePod(pd)
		pd.Reason = WhyRentalFailed // the record is written now; removing the entry later writes none
		p.savePod(pd)
		p.saveRecord(recordOf(pd, WhyRentalFailed, p.now()))
		p.health[last.Name()].next = p.now() // listed at the next tick
		p.failRentalLocked(s)
	default:
		delete(p.pods, name)
		p.saveRecord(recordOf(pd, WhyRentalFailed, p.now()))
		p.failRentalLocked(s)
	}
	p.dispatchLocked()
}

// failRentalLocked answers the oldest request of the sort: the rental was for it.
func (p *Pool) failRentalLocked(s Sort) {
	for i, w := range p.waiters {
		if w.sort == s {
			p.waiters = append(p.waiters[:i], p.waiters[i+1:]...)
			w.done <- noPod("no provider could rent a pod%s", p.downNoteLocked())
			return
		}
	}
}

// removeAsyncLocked removes a pod in the background.
func (p *Pool) removeAsyncLocked(name, why string) {
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		p.removePod(p.ctx, name, why)
	}()
}
