package pool

import (
	"context"
	"sort"
	"strings"
	"time"
)

// waiter is a request that has not been granted yet.
type waiter struct {
	req      RequestIn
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
	w := &waiter{req: in, done: make(chan outcome, 1)}
	t := &Ticket{p, w}
	switch {
	case versionError(in.V) != "":
		w.done <- outcome{reply: refuse("%s", versionError(in.V))}
	case in.Plan == "" || in.Branch == "" || in.WaitS <= 0:
		w.done <- outcome{reply: refuse("a request needs a plan, a branch and a wait_s above 0")}
	default:
		p.mu.Lock()
		defer p.mu.Unlock()
		if in.RefuseIfFull && !p.canServeLocked() {
			o := noPod("no pod is free and the pool is at its limit of %d%s", p.cfg.MaxPods, p.downNoteLocked())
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
	select { // already answered: a grant nobody will read is released
	case o := <-w.done:
		p.endLeaseLocked(o.hash, p.now())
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
		p.endLeaseLocked(o.hash, p.now())
		p.mu.Unlock()
		p.removePod(ctx, pd.Name)
		return refuse("the pod could not be prepared; ask again")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.leaseReply(o.hash, l)
	r.Lease = o.id
	return r
}

// dispatchLocked grants idle pods to the oldest waiters, then rents for the waiters still without one.
func (p *Pool) dispatchLocked() {
	for len(p.waiters) > 0 {
		pd := p.oldestIdleLocked()
		if pd == nil {
			break
		}
		w := p.waiters[0]
		p.waiters = p.waiters[1:]
		p.grantLocked(w, pd)
	}
	starting := 0
	for _, pd := range p.pods {
		if !pd.ready {
			starting++
		}
	}
	for need := len(p.waiters) - starting; need > 0 && len(p.pods) < p.cfg.MaxPods; need-- {
		if !p.startRentalLocked() {
			return
		}
	}
}

// canServeLocked is whether one more request, behind those already waiting, gets a pod without waiting for a release:
// an idle pod (not one of a provider that is down), a rental under way, or room under max_pods to rent one.
func (p *Pool) canServeLocked() bool {
	supply := p.cfg.MaxPods - len(p.pods)
	for _, pd := range p.pods {
		if !pd.ready || (!pd.Removing && pd.Lease == "" && !p.downLocked(pd.Provider)) {
			supply++
		}
	}
	return supply > len(p.waiters)
}

func (p *Pool) oldestIdleLocked() *pod {
	var idle []*pod
	for _, pd := range p.pods {
		if pd.ready && !pd.Removing && pd.Lease == "" && !p.downLocked(pd.Provider) {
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
	l := &lease{Plan: w.req.Plan, Branch: w.req.Branch, Run: w.req.Run, Pod: pd.Name, Granted: now,
		Expires: now.Add(p.cfg.lease()), Price: pd.Machine.PricePerHour}
	p.leases[hash] = l
	pd.Lease, pd.IdleSince = hash, time.Time{}
	p.saveLease(hash, l)
	p.savePod(pd)
	p.log.Info("granted", "plan", l.Plan, "branch", l.Branch, "pod", pd.Name)
	w.done <- outcome{id: id, hash: hash}
}

// startRentalLocked records a starting pod and rents it in the background; false when no name could be made.
func (p *Pool) startRentalLocked() bool {
	suffix, err := randomID(p.rand, 4)
	if err != nil {
		p.log.Error("cannot name a pod", "err", err)
		return false
	}
	name := p.cfg.Prefix + suffix
	p.pods[name] = &pod{Name: name, Started: p.now()}
	p.wg.Add(1)
	go p.rent(name)
	return true
}

func (p *Pool) rent(name string) {
	defer p.wg.Done()
	var (
		machine Machine
		by      Provider
	)
	p.mu.Lock()
	var up []Provider // a rental needs the list to find and remove the pod, so a provider that is down is skipped
	for _, prov := range p.providers {
		if !p.downLocked(prov.Name()) {
			up = append(up, prov)
		}
	}
	p.mu.Unlock()
	for _, prov := range up {
		m, err := prov.Rent(p.ctx, name)
		if err == nil {
			machine, by = m, prov
			break
		}
		p.log.Warn("a provider could not rent a pod", "provider", prov.Name(), "err", err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if by == nil {
		delete(p.pods, name)
		if len(p.waiters) > 0 { // the oldest request was the one this rental was for
			w := p.waiters[0]
			p.waiters = p.waiters[1:]
			w.done <- noPod("no provider could rent a pod%s", p.downNoteLocked())
		}
	} else {
		pd := p.pods[name]
		pd.Provider, pd.Machine, pd.ready, pd.IdleSince = by.Name(), machine, true, p.now()
		p.savePod(pd)
	}
	p.dispatchLocked()
}

// ours is whether a provider's pod name is the pool's: the pool removes nothing else.
func (p *Pool) ours(name string) bool { return strings.HasPrefix(name, p.cfg.Prefix) }
