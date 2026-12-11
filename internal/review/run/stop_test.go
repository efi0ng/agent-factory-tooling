package run_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
)

// finished fails the test when done does not close at once: a release that waits for a stuck command shows as a hang.
func finished(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not finish: the lease was not released")
	}
}

// silent is a pod command that prints nothing until its context ends; entered closes when it starts.
func silent(entered chan struct{}) func(context.Context, io.Writer) (int, error) {
	return func(ctx context.Context, _ io.Writer) (int, error) {
		close(entered)
		<-ctx.Done()
		return 0, ctx.Err()
	}
}

func (r *rig) drain(n int) {
	for i := 0; i < n; i++ {
		<-r.clock.Registered
	}
}

func (r *rig) async(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() { defer close(done); run.Run(ctx, r.deps(), r.job) }()
	return done
}

func readBeat(t *testing.T, path string) (map[string]any, string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no heartbeat: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("the heartbeat is not JSON: %v\n%s", err, data)
	}
	return m, string(data)
}

// Claims: the heartbeat is written in every stage, waiting included, and once a minute, with the pod's spend as price
// times time held; it never holds the lease id, the pod's address or a key; it ends with the outcome.
func TestTheHeartbeatIsWrittenEachMinuteInEveryStageAndNeverHoldsTheLeaseAddressOrAKey(t *testing.T) {
	r := newRig(t)
	r.job.HeartbeatPath = filepath.Join(t.TempDir(), "heartbeat.json")
	var waiting string
	r.pool.onRequest = func(int) { b, _ := readBeat(t, r.job.HeartbeatPath); waiting = b["stage"].(string) }
	entered, release := make(chan struct{}), make(chan struct{})
	r.pod.on["writer"] = func(ctx context.Context, out io.Writer) (int, error) {
		_, _ = io.WriteString(out, message(0.25, 10))
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return 0, nil
	}
	done := r.async(context.Background())
	<-entered
	r.drain(3) // the minute beat, the renewal and the pod cap
	beat, text := readBeat(t, r.job.HeartbeatPath)
	if waiting != "waiting" || beat["stage"] != "model" || beat["pod_usd_so_far"] != 0.0 {
		t.Fatalf("stage while asking %q; beat %s", waiting, text)
	}
	r.clock.Advance(time.Minute)
	r.drain(1)
	beat, text = readBeat(t, r.job.HeartbeatPath)
	if beat["model_usd_so_far"] != 0.25 || beat["pod_usd_so_far"] != podPrice/60 || beat["time"] != "2030-01-01T12:01:00Z" || beat["stage_since"] != "2030-01-01T12:00:00Z" {
		t.Fatalf("a minute on: %s", text)
	}
	for _, key := range []string{"run", "plan", "head", "last_activity"} {
		if beat[key] == nil {
			t.Errorf("no %s in %s", key, text)
		}
	}
	close(release)
	finished(t, done)
	beat, text = readBeat(t, r.job.HeartbeatPath)
	if beat["stage"] != "ended" || beat["outcome"] != "ran" {
		t.Fatalf("the last beat: %s", text)
	}
	for _, secret := range []string{"lease-1", "192.0.2.1", sentinel, deploySent, "AAAA"} {
		if strings.Contains(text, secret) {
			t.Fatalf("the heartbeat holds %q: %s", secret, text)
		}
	}
}

// Claim: a heartbeat that cannot be written is said once, and the run goes on to its result.
func TestAHeartbeatThatCannotBeWrittenIsSaidOnceAndTheRunGoesOn(t *testing.T) {
	r := newRig(t)
	r.job.HeartbeatPath = filepath.Join(t.TempDir(), "no-such-folder", "heartbeat.json")
	code, res := r.run()
	if code != run.ExitRan || !res.Ran || strings.Count(r.output(), "heartbeat file cannot be written") != 1 {
		t.Fatalf("exit %d, ran %v, output:\n%s", code, res.Ran, r.output())
	}
}

// Claims: with a pod leased, a stage that prints nothing for the window stops the job, and the pod is released for
// removal; output restarts the window.
func TestASilentStageStopsTheJobAfterTheWindowAndOutputRestartsIt(t *testing.T) {
	pytestOut := "=== short test summary info ===\nFAILED t::bug - assert\n=== 1 failed in 1.00s ===\n"
	for _, stage := range []string{"setup", "install", "writer", "tests", "triage"} {
		t.Run(stage, func(t *testing.T) {
			r := newRig(t)
			r.job.Config.InactiveMinutes = 15
			entered := make(chan struct{})
			r.pod.on[stage] = silent(entered)
			if stage == "triage" {
				r.pod.on["tests"] = exits(1, pytestOut)
			}
			done := r.async(context.Background())
			<-entered
			r.drain(3) // the renewal, the pod cap and the inactivity window
			r.clock.Advance(15 * time.Minute)
			finished(t, done)
			want := map[string]string{"writer": "model", "triage": "triage"}[stage]
			if want == "" {
				want = stage
			}
			res := r.result()
			if res.Ran || !strings.Contains(res.NotRun, "no activity for 15 minutes in "+want) || r.pool.Releases() != 1 || !r.pool.removed {
				t.Fatalf("ran %v, not_run %q, releases %d, removed %v", res.Ran, res.NotRun, r.pool.Releases(), r.pool.removed)
			}
		})
	}
	t.Run("output restarts the window", func(t *testing.T) {
		r := newRig(t)
		r.job.Config.InactiveMinutes = 15
		entered, step, wrote := make(chan struct{}), make(chan struct{}), make(chan struct{})
		r.pod.on["writer"] = func(ctx context.Context, out io.Writer) (int, error) {
			close(entered)
			<-step
			_, _ = io.WriteString(out, "still working\n")
			close(wrote)
			<-ctx.Done()
			return 0, ctx.Err()
		}
		done := r.async(context.Background())
		<-entered
		r.drain(3)
		r.clock.Advance(14 * time.Minute) // the renewal only
		r.drain(1)
		close(step)
		<-wrote
		r.clock.Advance(2 * time.Minute) // the window's timer wakes, sees 2 quiet minutes, and waits for the rest
		r.drain(1)
		if r.pool.Releases() != 0 {
			t.Fatal("stopped after output")
		}
		r.clock.Advance(13 * time.Minute)
		finished(t, done)
		if res := r.result(); !strings.Contains(res.NotRun, "no activity for 15 minutes in model") || !r.pool.removed {
			t.Fatalf("not_run %q, removed %v", res.NotRun, r.pool.removed)
		}
	})
}

// Claims: after the pod cap or an interrupt the lease is released at once, though the kill command of the cut pass
// never returns, without removal and before the record is published; the result then carries the stop and the cost.
func TestAStopReleasesTheLeaseThoughTheKillCommandNeverReturns(t *testing.T) {
	for _, how := range []string{"pod cap", "interrupt"} {
		t.Run(how, func(t *testing.T) {
			r := newRig(t)
			block, entered := make(chan struct{}), make(chan struct{})
			t.Cleanup(func() { close(block) })
			r.pod.on["kill"] = func(context.Context, io.Writer) (int, error) { <-block; return 0, nil }
			r.pod.on["writer"] = func(ctx context.Context, out io.Writer) (int, error) {
				_, _ = io.WriteString(out, message(1.5, 10)+message(1.5, 10)) // over the model cap: its kill command hangs
				close(entered)
				<-ctx.Done()
				return 0, ctx.Err()
			}
			releasedFirst := true
			r.pub.before = func() { releasedFirst = releasedFirst && r.pool.Releases() == 1 }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := r.async(ctx)
			<-entered
			r.drain(2)
			if how == "interrupt" {
				cancel()
			} else {
				r.clock.Advance(51 * time.Minute)
			}
			finished(t, done)
			res := r.result()
			if res.Ran || r.pool.Releases() != 1 || r.pool.removed || !releasedFirst || res.Cost.PodUSD < 0.07 || (how == "pod cap" && !res.PodCap.Stopped) {
				t.Fatalf("ran %v, releases %d, removed %v, released before publish %v, cost %+v, pod cap %+v", res.Ran, r.pool.Releases(), r.pool.removed, releasedFirst, res.Cost, res.PodCap)
			}
			if ran := r.pool.released.Ran; ran == nil || ran.Result != "not run" || ran.ModelUSD != 3 {
				t.Fatalf("a stopped run released with %+v", ran)
			}
			if how == "pod cap" && res.Cost.PodUSD < 0.5 {
				t.Fatalf("the result's pod cost %v is not the stop's", res.Cost.PodUSD)
			}
		})
	}
}

// Claim: the pool is asked in rounds of 60 s, each with its own deadline, until wait_minutes is used up; a pod granted in
// a later round is used, and only the pool's own "no pod" after the whole wait refuses.
func TestThePoolIsAskedInRoundsUntilTheWaitIsUsedUp(t *testing.T) {
	t.Run("a later round grants", func(t *testing.T) {
		r := newRig(t)
		r.pool.noPodRounds = 2
		code, res := r.run()
		if code != run.ExitRan || !res.Ran || len(r.pool.requests) != 3 {
			t.Fatalf("exit %d, %d requests", code, len(r.pool.requests))
		}
		for i, in := range r.pool.requests {
			if in.WaitS != 60 || !r.pool.deadlines[i] {
				t.Fatalf("round %d: %+v, deadline %v", i, in, r.pool.deadlines[i])
			}
		}
	})
	t.Run("the wait runs out", func(t *testing.T) {
		r := newRig(t)
		r.job.Config.WaitMinutes = 3
		r.pool.noPod = true
		if code := run.Run(context.Background(), r.deps(), r.job); code != run.ExitRefused || len(r.pool.requests) != 3 {
			t.Fatalf("exit %d, %d requests", code, len(r.pool.requests))
		}
	})
}

// Claim: only the pool's own "no pod" reply says that no pod was leased (exit 3). A request that ends any other way (its
// deadline, an interrupt, a lost connection) may have been granted a pod, so it never exits 2 or 3.
func TestOnlyThePoolsNoPodReplyIsNoPod(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *rig) context.Context
		want  int
	}{
		{"the pool says no pod", func(r *rig) context.Context { r.pool.noPod = true; return context.Background() }, run.ExitRefused},
		{"the round's deadline", func(r *rig) context.Context { r.pool.hang = true; return context.Background() }, run.ExitNotRun},
		{"an interrupt", func(r *rig) context.Context {
			r.pool.hang = true
			ctx, cancel := context.WithCancel(context.Background())
			r.pool.onRequest = func(int) { cancel() }
			return ctx
		}, run.ExitNotRun},
		{"a lost connection", func(r *rig) context.Context { r.pool.down = true; return context.Background() }, run.ExitNotRun},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			ctx := c.setup(r)
			deps := r.deps()
			deps.RoundDeadline = 20 * time.Millisecond
			code := run.Run(ctx, deps, r.job)
			if code != c.want || (c.want == run.ExitNotRun && strings.Contains(r.output(), "no pod:")) {
				t.Fatalf("exit %d, want %d; said:\n%s", code, c.want, r.output())
			}
			if _, err := os.Stat(r.job.ResultPath); err == nil {
				t.Fatal("a result was written for a run that leased nothing")
			}
		})
	}
}

// Claim: with refuse_if_full the pool is asked once, with the field set, and its "no pod" is final at once (exit 3,
// "no pod" said, nothing leased) however much wait_minutes is left; without it the rounds go on (the test above).
func TestRefuseIfFullMakesTheFirstNoPodFinal(t *testing.T) {
	r := newRig(t)
	r.job.Config.RefuseIfFull = true
	r.pool.noPod, r.pool.full = true, true
	if code := run.Run(context.Background(), r.deps(), r.job); code != run.ExitRefused || len(r.pool.requests) != 1 || !r.pool.requests[0].RefuseIfFull {
		t.Fatalf("exit %d, requests %+v", code, r.pool.requests)
	}
	if !strings.Contains(r.output(), "no pod") || r.pool.Releases() != 0 {
		t.Fatalf("said:\n%s\nreleases %d", r.output(), r.pool.Releases())
	}
}

// Claim: with refuse_if_full only the pool's "full" refusal is final. A "no pod" without the mark is a round that timed
// out on a pool with room (it is renting a pod), so the next round is asked and its grant is taken.
func TestRefuseIfFullWaitsForAPoolWithRoom(t *testing.T) {
	r := newRig(t)
	r.job.Config.RefuseIfFull = true
	r.pool.noPodRounds = 2
	code, res := r.run()
	if code != run.ExitRan || !res.Ran || len(r.pool.requests) != 3 {
		t.Fatalf("exit %d, %d requests", code, len(r.pool.requests))
	}
	for i, in := range r.pool.requests {
		if !in.RefuseIfFull || in.WaitS != 60 {
			t.Fatalf("round %d: %+v", i, in)
		}
	}
}
