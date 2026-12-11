// Package run is one review: lease a pod, run the project's setup, the harness (the model reads the branch and writes
// findings and catching tests), the tests and the triage there, bring the record back, scrub it and publish it,
// release the lease and write the result. Everything it touches (the pool, the pod, git, the clock) is an interface,
// so a run is tested without any of them.
package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"regexp"
	"sync"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/harness"
	"github.com/efi0ng/agent-factory-tooling/internal/review/result"
	"github.com/efi0ng/agent-factory-tooling/internal/review/scrub"
)

// Exit statuses.
const (
	ExitRan     = 0 // the review ran (red tests and findings included: that is what it is for)
	ExitNotRun  = 1 // a pod was leased and the review did not run; the result file says why and what it cost
	ExitUsage   = 2
	ExitRefused = 3 // nothing was leased: nothing is paid and no result is written
)

// Pool is the lease services.
type Pool interface {
	Request(ctx context.Context, in pool.RequestIn) (pool.Reply, error)
	Renew(ctx context.Context, in pool.LeaseIn) (pool.Reply, error)
	Release(ctx context.Context, in pool.LeaseIn) (pool.Reply, error)
}

// Pod is one leased pod: a command (its output goes to out as it comes; the exit status is returned, an error is a
// command that could not run or a lost connection) and a file upload that never puts the data in a command line.
type Pod interface {
	Exec(ctx context.Context, command string, stdin []byte, out io.Writer) (int, error)
	Upload(ctx context.Context, path string, data []byte) error
}

// Publisher pushes a record's files into a folder of the records branch.
type Publisher interface {
	Publish(ctx context.Context, folder string, files map[string][]byte, message string) error
}

// Clock is time that a test moves by hand.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Deps is everything a run reaches outside itself.
type Deps struct {
	Pool      Pool
	Dial      func(pool.PodAccess) Pod
	Publisher Publisher
	Clock     Clock
	Say       func(string) // progress, for the person watching

	RoundDeadline time.Duration // how long a pool request round may take; zero is 90 s
}

// Job is one review.
type Job struct {
	Config               config.Config
	Plan, Branch, Head   string
	Prompt, TriagePrompt string // the files' text
	ModelKey, DeployKey  string
	ResultPath           string
	HeartbeatPath        string       // optional: a JSON file replaced once a minute and at each stage change
	Trial                bool         // marks the record, so the rates leave it out
	Origin               *pool.Origin // where the request came from, for the pod's record

	// Session is `review session`: no writer, tests or triage; Prompt is the one pass's, and the project's after
	// command runs once the pass ended within its caps and limits.
	Session   bool
	AfterArgs []string // the after command's positional parameters
	Secrets   []Secret // further keys, uploaded as files for the after command
}

// Secret is a key (its text) and the file on the pod that holds it.
type Secret struct{ File, Value string }

var headRe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// stopped is why the job was ended from outside its own steps.
type stopped struct {
	reason   string
	podCap   bool
	inactive bool // the pod is then released for removal
}

func (s stopped) Error() string { return s.reason }

// Run is the whole review; the exit status.
func Run(ctx context.Context, d Deps, j Job) int {
	j.ModelKey, j.DeployKey = scrub.Clean(j.ModelKey), scrub.Clean(j.DeployKey)
	keys := []string{j.ModelKey, j.DeployKey}
	secrets := make([]Secret, len(j.Secrets))
	for i, sec := range j.Secrets {
		secrets[i] = Secret{sec.File, scrub.Clean(sec.Value)}
		keys = append(keys, secrets[i].Value)
	}
	j.Secrets = secrets
	say := func(text string) { d.Say(scrub.Text(text, keys...)) }
	if refusal := refusal(j); refusal != "" {
		say("review: refused: " + refusal)
		return ExitRefused
	}
	cfg := j.Config
	kind := "-review-"
	if j.Session {
		kind = "-session-"
	}
	runID := d.Clock.Now().UTC().Format("20060102-150405") + kind + j.Plan + "-" + j.Head[:7]
	meter := &harness.Meter{Cap: cfg.ModelCapUSD}
	prog := newProgress(j.HeartbeatPath, d, say, j, runID, func() float64 { return meter.State().Spent })
	prog.enter(stageWaiting)
	stopBeat, beatDone := make(chan struct{}), make(chan struct{})
	go func() { defer close(beatDone); prog.beat(stopBeat) }()
	endBeat := func(outcome string) {
		close(stopBeat)
		<-beatDone
		prog.end(outcome)
	}
	reply, code := requestPod(ctx, d, j, runID, say)
	if code != 0 {
		outcome := "not_run"
		if code == ExitRefused {
			outcome = "refused"
		}
		endBeat(outcome)
		return code
	}
	granted := d.Clock.Now()
	prog.leased(reply.Pod.Name, reply.PricePerH)
	prog.enter(stageSetup)
	say(fmt.Sprintf("review %s on %s (%s), pod %s at $%.2f an hour", runID, j.Branch, j.Head[:7], reply.Pod.Name, reply.PricePerH))

	jobCtx, stop := context.WithCancelCause(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); keepLease(jobCtx, stop, d, cfg, reply) }()
	go func() { defer wg.Done(); capPod(jobCtx, stop, d, cfg, reply.PricePerH) }()
	if cfg.Inactive() > 0 {
		wg.Add(1)
		go func() { defer wg.Done(); watchInactive(jobCtx, stop, d, cfg.Inactive(), prog) }()
	}
	s := &session{d: d, j: j, say: say, pod: d.Dial(*reply.Pod), runID: runID, root: cfg.WorkDir + "/" + runID,
		meter: meter, keys: keys, prog: prog}
	s.work(jobCtx)
	cause := context.Cause(jobCtx)
	stop(nil)
	wg.Wait()

	facts := s.facts()
	var st stopped
	if errors.As(cause, &st) {
		facts.NotRun, facts.PodCapStopped = st.reason, st.podCap
	} else if ctx.Err() != nil && facts.NotRun == "" {
		facts.NotRun = "the review was interrupted"
	}
	prog.enter(stageReleasing)
	relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	rel, err := d.Pool.Release(relCtx, pool.LeaseIn{V: pool.ProtocolVersion, Lease: reply.Lease, Remove: st.inactive, Ran: ranOf(facts), Trial: j.Trial})
	if err == nil && !rel.OK {
		err = errors.New(rel.Error)
	}
	if err != nil {
		// the pool's figure is unknown: the pod's own time at its price, to the moment of the release call
		own := math.Round(reply.PricePerH*d.Clock.Now().Sub(granted).Hours()*1e6) / 1e6
		facts.ReleaseError, facts.Lease = err.Error(), result.Cost{PodUSD: own, TotalUSD: own, ChargedUSD: own}
		say("review: the lease was not released (" + err.Error() + "); it ends by itself when it expires")
	} else if rel.Cost != nil {
		facts.Lease = result.Cost{PodUSD: rel.Cost.Own, IdleUSD: rel.Cost.Idle, TotalUSD: rel.Cost.Total, IdleBoundUSD: rel.Cost.IdleBound,
			ChargedUSD: math.Round((rel.Cost.Own+rel.Cost.Idle+rel.Cost.IdleBound)*1e6) / 1e6}
	}
	res := result.Of(facts)
	res.Published, res.PublishNote = s.publish(ctx, res)
	code = write(j, res, say, keys)
	outcome := "not_run"
	if res.Ran {
		outcome = "ran"
	}
	endBeat(outcome)
	return code
}

func refusal(j Job) string {
	switch {
	case scrub.Clean(j.ModelKey) == "" || scrub.Clean(j.DeployKey) == "":
		return "the model key and the deploy key must both be set"
	case emptySecret(j.Secrets):
		return "a secret file's key is empty"
	case !config.SafeName(j.Plan) || !headRe.MatchString(j.Head):
		return "the plan must be a plain name and the head a commit id"
	}
	if _, err := os.Stat(j.ResultPath); err == nil {
		return fmt.Sprintf("%s already has a result (%s); a paid run is not repeated for a head", j.Head[:7], j.ResultPath)
	}
	return ""
}

func emptySecret(secrets []Secret) bool {
	for _, s := range secrets {
		if scrub.Clean(s.Value) == "" {
			return true
		}
	}
	return false
}

func orElse(s, other string) string {
	if s != "" {
		return s
	}
	return other
}

// keepLease renews the lease every renew period; a renewal the pool refuses ends the job.
func keepLease(ctx context.Context, stop context.CancelCauseFunc, d Deps, cfg config.Config, grant pool.Reply) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.Clock.After(cfg.Renew()):
		}
		r, err := d.Pool.Renew(ctx, pool.LeaseIn{V: pool.ProtocolVersion, Lease: grant.Lease})
		switch {
		case ctx.Err() != nil:
			return
		case err != nil || !r.OK:
			if err == nil {
				err = errors.New(r.Error)
			}
			stop(stopped{reason: "the lease could not be renewed (" + err.Error() + ")"})
			return
		}
	}
}

// watchInactive ends the job when the pod's command has printed nothing, and no stage has begun, for the window.
func watchInactive(ctx context.Context, stop context.CancelCauseFunc, d Deps, window time.Duration, prog *progress) {
	for {
		stage, last := prog.last()
		wait := window - d.Clock.Now().Sub(last)
		if wait <= 0 {
			stop(stopped{reason: fmt.Sprintf("no activity for %d minutes in %s", int(window.Minutes()), stage), inactive: true})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-d.Clock.After(wait):
		}
	}
}

// capPod ends the job when the pod, at its real price, has cost the cap since the grant.
func capPod(ctx context.Context, stop context.CancelCauseFunc, d Deps, cfg config.Config, pricePerHour float64) {
	if pricePerHour <= 0 {
		return
	}
	select {
	case <-ctx.Done():
	case <-d.Clock.After(time.Duration(cfg.PodCapUSD / pricePerHour * float64(time.Hour))):
		stop(podCap(cfg))
	}
}

func podCap(cfg config.Config) stopped {
	return stopped{reason: fmt.Sprintf("the lease's pod cost reached the $%.2f cap; the job was stopped", cfg.PodCapUSD), podCap: true}
}

// publish pushes the record (the pod's files, scrubbed, and the result) when there is one that the scrub can clear.
func (s *session) publish(ctx context.Context, res result.Result) (bool, string) {
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return false, err.Error()
	}
	files := map[string][]byte{}
	for name, content := range s.record {
		files[name] = content
	}
	files[result.ResultFile] = data
	clean, err := scrub.Files(files, s.keys...)
	if err != nil {
		clean = map[string][]byte{} // an unscrubbable record is not published: only the outcome goes
		if data, err2 := json.Marshal(map[string]any{"run_id": s.runID, "ran": false, "outcome": "scrub_failed", "plan": s.j.Plan}); err2 == nil {
			clean[result.ResultFile] = data
		}
		s.say("review: the record could not be scrubbed (" + err.Error() + "); only its outcome is published")
		err = fmt.Errorf("the record could not be scrubbed (%w)", err)
	}
	if perr := s.d.Publisher.Publish(ctx, path.Join(s.j.Config.Git.RecordFolder, s.runID), clean, s.runID+": review record"); perr != nil {
		return false, "the record was not published: " + perr.Error()
	}
	if err != nil {
		return false, err.Error()
	}
	return true, ""
}

// write puts the result, scrubbed, at the path the caller gave and says it in a line; the exit status.
func write(j Job, res result.Result, say func(string), keys []string) int {
	data, err := json.MarshalIndent(res, "", "  ")
	if err == nil {
		err = os.WriteFile(j.ResultPath, scrub.Bytes(data, keys...), 0o644)
	}
	say(res.Summary())
	if err != nil {
		say("review: the result could not be written: " + err.Error())
		return ExitNotRun
	}
	say("review: result in " + j.ResultPath + ", record " + res.Record)
	if res.Ran {
		return ExitRan
	}
	return ExitNotRun
}

// ranOf is what the pool is told when the lease is released, for the pod's record: whether the work ran, the harness that
// did it and the model and what it cost. A run that failed or was stopped says so the same way.
func ranOf(f result.Facts) *pool.Ran {
	r := result.Of(f)
	out := &pool.Ran{Result: "not run", Harness: r.HarnessVersion, Model: f.Model, ModelUSD: r.Cost.ModelUSD}
	if r.Ran {
		out.Result = "ran"
	}
	return out
}
