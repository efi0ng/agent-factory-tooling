package run

import (
	"context"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/rounds"
)

// requestPod asks the pool for a pod in rounds. The code is 0 for a grant, ExitRefused when the pool itself said there
// is no pod (nothing was leased), and ExitNotRun for every other failure.
func requestPod(ctx context.Context, d Deps, j Job, runID string, say func(string)) (pool.Reply, int) {
	in := pool.RequestIn{V: pool.ProtocolVersion, Plan: j.Plan, Branch: j.Branch, Run: runID, RefuseIfFull: j.Config.RefuseIfFull, Origin: j.Origin}
	reply, outcome := rounds.Ask(ctx, d.Pool, d.Clock, in, j.Config.Wait(), d.RoundDeadline, func(line string) { say("review: " + line) })
	switch outcome {
	case rounds.Granted:
		return reply, 0
	case rounds.Refused:
		return pool.Reply{}, ExitRefused
	}
	return pool.Reply{}, ExitNotRun
}
