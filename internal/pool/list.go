package pool

import (
	"sort"
	"time"
)

// List is every pod with its cost and who holds it, for monitors. It never carries a lease id.
func (p *Pool) List(in ListIn) ListReply {
	if msg := versionError(in.V); msg != "" {
		return ListReply{Protocol: ProtocolVersion, Box: p.box, Error: msg, Pods: []PodView{}}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	out := ListReply{Protocol: ProtocolVersion, Box: p.box, Pods: []PodView{}}
	for _, pd := range p.pods {
		price := pd.Machine.PricePerHour
		v := PodView{Name: pd.Name, Provider: pd.Provider, Status: pd.status(), AgeS: seconds(now.Sub(pd.Started)),
			CostPerHour: price, Cost: round(price * now.Sub(pd.Started).Hours())}
		if pd.dev() {
			v.Kind, v.Address, v.Port, v.User, v.HostKey = pd.Kind, pd.Machine.Address, pd.Machine.Port, pd.Machine.User, pd.Machine.HostKey
		}
		if v.Status == StatusIdle {
			v.IdleS = seconds(now.Sub(pd.IdleSince))
		}
		if l := p.leases[pd.Lease]; l != nil {
			v.Leased = &Leased{Plan: l.Plan, Branch: l.Branch, SinceS: seconds(now.Sub(l.Granted))}
		}
		for i := range pd.Uses {
			v.Ended = append(v.Ended, endedOf(&pd.Uses[i], useCost(&pd.Uses[i])))
		}
		if l := p.leases[pd.LastLease]; l != nil { // ended, its idle time not settled yet
			v.Ended = append(v.Ended, endedOf(l, p.costLocked(pd.LastLease, l).Total))
		}
		out.Pods = append(out.Pods, v)
	}
	out.FailedProviders = p.failedLocked()
	sort.Slice(out.Pods, func(i, j int) bool { return out.Pods[i].Name < out.Pods[j].Name })
	return out
}

func endedOf(l *lease, cost float64) EndedLease {
	return EndedLease{Plan: l.Plan, Branch: l.Branch, Run: l.Run, Cost: cost, Trial: l.Trial, Ran: l.Ran}
}

func seconds(d time.Duration) int64 { return max(0, int64(d.Seconds())) }
