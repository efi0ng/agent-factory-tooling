package run

import (
	"context"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

const (
	roundWaitS    = 60               // what each round asks the pool to wait: the broker refuses a reply later than its export's 2-minute window
	roundDeadline = 90 * time.Second // a round the pool has not answered by then is over
)

// requestPod asks the pool for a pod in rounds until it grants one or wait_minutes is used up. The pool keeps renting a
// pod it started and grants it to the next round, so a round that ends with "no pod" costs nothing. With refuse_if_full
// only a "no pod" the pool marks as "full" is final at once; a round that timed out on a pool with room is asked again. The code is 0 for a
// grant, ExitRefused when the pool itself said there is no pod (nothing was leased), and ExitNotRun for every other
// failure: a request that got no answer may still have been granted a pod, which nobody holds.
func requestPod(ctx context.Context, d Deps, j Job, runID string, say func(string)) (pool.Reply, int) {
	start := d.Clock.Now()
	deadline := d.RoundDeadline
	if deadline <= 0 {
		deadline = roundDeadline
	}
	for {
		roundStart := d.Clock.Now()
		rctx, cancel := context.WithTimeout(ctx, deadline)
		reply, err := d.Pool.Request(rctx, pool.RequestIn{V: pool.ProtocolVersion, Plan: j.Plan, Branch: j.Branch, Run: runID, WaitS: roundWaitS, RefuseIfFull: j.Config.RefuseIfFull})
		cancel()
		switch {
		case err != nil:
			why := "the pool did not answer (" + err.Error() + ")"
			if ctx.Err() != nil {
				why = "the request was interrupted"
			}
			say("review: " + why + "; a pod may have been granted, so this is not \"no pod\"")
			return pool.Reply{}, ExitNotRun
		case reply.OK && reply.Pod != nil && reply.Lease != "":
			return reply, 0
		case reply.NoPod && !(j.Config.RefuseIfFull && reply.Full) && d.Clock.Now().Sub(start) < j.Config.Wait():
			if early := roundWaitS*time.Second - d.Clock.Now().Sub(roundStart); early > 0 { // an early "no pod" is not asked again at once
				select {
				case <-ctx.Done():
					say("review: the request was interrupted")
					return pool.Reply{}, ExitNotRun
				case <-d.Clock.After(early):
				}
			}
		default:
			say("review: no pod: " + orElse(reply.Error, "no pod was granted"))
			return pool.Reply{}, ExitRefused
		}
	}
}
