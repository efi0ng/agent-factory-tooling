// Package rounds asks the pool for a pod in rounds, as every caller that waits for one must: the broker refuses a reply
// later than its export's 2-minute window, so no single request waits longer than a round.
package rounds

import (
	"context"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

const (
	roundWaitS    = 60               // what each round asks the pool to wait
	roundDeadline = 90 * time.Second // a round the pool has not answered by then is over
)

// Requester is the pool's request service.
type Requester interface {
	Request(ctx context.Context, in pool.RequestIn) (pool.Reply, error)
}

// Clock is time that a test moves by hand.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Outcome is how a request ended.
type Outcome int

const (
	Granted Outcome = iota
	Refused         // the pool itself said there is no pod: nothing was leased
	Failed          // no answer, or an interruption: a request that got no answer may still have been granted a pod, which nobody holds
)

// Ask requests a pod until the pool grants one or wait is used up. The pool keeps renting a pod it started and grants it
// to the next round, so a round that ends with "no pod" costs nothing. With in.RefuseIfFull only a "no pod" the pool
// marks as "full" is final at once; a round that timed out on a pool with room is asked again. A zero deadline is 90 s.
func Ask(ctx context.Context, p Requester, clock Clock, in pool.RequestIn, wait, deadline time.Duration, say func(string)) (pool.Reply, Outcome) {
	if deadline <= 0 {
		deadline = roundDeadline
	}
	in.WaitS = roundWaitS
	start := clock.Now()
	for {
		roundStart := clock.Now()
		rctx, cancel := context.WithTimeout(ctx, deadline)
		reply, err := p.Request(rctx, in)
		cancel()
		switch {
		case err != nil:
			why := "the pool did not answer (" + err.Error() + ")"
			if ctx.Err() != nil {
				why = "the request was interrupted"
			}
			say(why + "; a pod may have been granted, so this is not \"no pod\"")
			return pool.Reply{}, Failed
		case reply.OK && reply.Pod != nil && reply.Lease != "":
			return reply, Granted
		case reply.NoPod && !(in.RefuseIfFull && reply.Full) && clock.Now().Sub(start) < wait:
			if early := roundWaitS*time.Second - clock.Now().Sub(roundStart); early > 0 { // an early "no pod" is not asked again at once
				select {
				case <-ctx.Done():
					say("the request was interrupted")
					return pool.Reply{}, Failed
				case <-clock.After(early):
				}
			}
		default:
			why := reply.Error
			if why == "" {
				why = "no pod was granted"
			}
			say("no pod: " + why)
			return pool.Reply{}, Refused
		}
	}
}
