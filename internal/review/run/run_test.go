package run_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/review/result"
	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
	"github.com/efi0ng/agent-factory-tooling/internal/review/scrub"
)

const noTests = "collected 0 items\n=== no tests ran in 0.06s ===\n"

// Claim 1: both keys reach the pod only as files; no command line, pool request, record, result or output holds them,
// even a key with whitespace around it, and a record the scrub cannot clear is not published.
func TestTheKeysReachThePodOnlyAsFilesAndLeaveNoTraceInWhatIsKept(t *testing.T) {
	leak := "the harness printed " + sentinel + " and " + deploySent
	check := func(t *testing.T, r *rig) {
		t.Helper()
		var kept []string
		for _, files := range r.pub.files {
			for _, data := range files {
				kept = append(kept, string(data))
			}
		}
		data, _ := os.ReadFile(r.job.ResultPath)
		for _, where := range append(kept, string(data), r.output()) {
			if strings.Contains(where, sentinel) || strings.Contains(where, deploySent) {
				t.Fatalf("a key is in what is kept or shown: %.200s", where)
			}
		}
	}
	t.Run("uploaded as files, scrubbed everywhere else", func(t *testing.T) {
		r := newRig(t)
		r.job.ModelKey = " \t" + sentinel + " \n"
		r.pod.on["writer"] = writes(message(0.1, 100), leak+"\n")
		r.pod.record["harness.out"] = []byte(leak)
		r.pod.record["findings.json"] = []byte(`{"correctness":[{"id":"c1","title":"` + leak + `","test":""}]}`)
		if code, _ := r.run(); code != run.ExitRan {
			t.Fatalf("exit %d: %s", code, r.output())
		}
		if r.pod.uploads["/work/review/"+r.pool.requests[0].Run+"/keys/model_key"] != sentinel ||
			r.pod.uploads["/work/review/"+r.pool.requests[0].Run+"/keys/deploy_key"] != deploySent+"\n" {
			t.Fatalf("the keys were not uploaded as files: %v", r.pod.uploads)
		}
		for _, cmd := range r.pod.cmds {
			if strings.Contains(cmd, sentinel) || strings.Contains(cmd, deploySent) {
				t.Fatalf("a key is on a command line: %s", cmd)
			}
		}
		if got := r.pool.requests[0]; strings.Contains(got.Plan+got.Branch+got.Run, "SENTINEL") {
			t.Fatalf("a key is in the pool request: %+v", got)
		}
		if !strings.Contains(string(r.pub.files[0]["harness.out"]), scrub.Replacement) {
			t.Fatal("the record's text was not scrubbed in place")
		}
		check(t, r)
	})
	t.Run("a record too large to scrub is not published", func(t *testing.T) {
		r := newRig(t)
		r.pod.record["harness.out"] = append([]byte(sentinel), make([]byte, scrub.MaxFileBytes)...)
		code, res := r.run()
		if code != run.ExitRan || res.Published || !strings.Contains(res.PublishNote, "scrub") {
			t.Fatalf("exit %d, published %v, note %q", code, res.Published, res.PublishNote)
		}
		if len(r.pub.files) != 1 || len(r.pub.files[0]) != 1 || r.pub.files[0]["result.json"] == nil || !strings.Contains(string(r.pub.files[0]["result.json"]), "scrub_failed") {
			t.Fatalf("more than the outcome was published: %v", r.pub.files)
		}
		check(t, r)
	})
}

// Claim 2: after a grant, whichever way the job fails, the lease is released and the result says why with the pod's and
// the model's cost.
func TestAJobThatFailsAfterTheGrantReleasesTheLeaseAndWritesTheResultWithItsCosts(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(r *rig)
		reason string
		model  float64
	}{
		{"the harness fails", func(r *rig) {
			r.pod.on["writer"] = func(_ context.Context, out io.Writer) (int, error) {
				_, _ = io.WriteString(out, message(0.25, 10)+"Error: the key is refused\n")
				return 1, nil
			}
			r.pod.on["tests"] = exits(0, noTests)
		}, "the harness failed (exit 1): Error: the key is refused", 0.25},
		{"the model cap cuts the writer", func(r *rig) {
			r.pod.on["writer"] = func(_ context.Context, out io.Writer) (int, error) {
				_, _ = io.WriteString(out, message(1.5, 10)+message(1.5, 10))
				<-r.pod.killed
				return 143, nil
			}
			r.pod.on["tests"] = exits(0, noTests)
		}, "the model spend cap ($2.00) was reached before any test was written", 3},
		{"the connection is lost mid-run", func(r *rig) {
			r.pod.on["writer"] = func(_ context.Context, out io.Writer) (int, error) {
				_, _ = io.WriteString(out, message(0.25, 10))
				return 0, errors.New("connection reset")
			}
			r.pod.on["fetch"] = func(context.Context, io.Writer) (int, error) { return 0, errors.New("connection reset") }
		}, "the pod could not be used (connection reset)", 0.25},
		{"the tests time out", func(r *rig) {
			r.pod.on["writer"] = writes(message(0.25, 10))
			r.pod.on["tests"] = exits(124, "")
		}, "the tests did not finish within 120 s", 0.25},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			c.setup(r)
			r.job.Trial, r.job.Origin = true, &pool.Origin{By: pool.OriginDaemon, Machine: "host-1", For: "VRL-1"}
			code, res := r.run()
			if code != run.ExitNotRun || res.Ran || !strings.Contains(res.NotRun, c.reason) {
				t.Fatalf("exit %d, ran %v, not_run %q, want %q", code, res.Ran, res.NotRun, c.reason)
			}
			if r.pool.releases != 1 || res.Cost.PodUSD != 0.07 || res.Cost.ModelUSD != c.model || res.Cost.IdleBoundUSD != 0.05 || res.Cost.ChargedUSD != 0.12 {
				t.Fatalf("releases %d, costs %+v", r.pool.releases, res.Cost)
			}
			// a failed run still tells the pool what ran, and the request said where it came from
			if got := r.pool.released; got.Ran == nil || got.Ran.Result != "not run" || got.Ran.Model != res.Model || got.Ran.ModelUSD != c.model || !got.Trial {
				t.Errorf("released with %+v %+v", got, got.Ran)
			}
			if o := r.pool.requests[0].Origin; o == nil || *o != (pool.Origin{By: pool.OriginDaemon, Machine: "host-1", For: "VRL-1"}) {
				t.Errorf("asked with origin %+v", o)
			}
		})
	}
}

// Claim 3: a correctness finding is confirmed only when its catching test failed and the triage judged a code bug.
func TestACorrectnessFindingIsConfirmedOnlyByAFailingTestJudgedACodeBug(t *testing.T) {
	findings := `{"correctness":[
	 {"id":"c1","title":"bug","test":"t::bug","evidence":"e"}, {"id":"c2","title":"wrong","test":"t::wrong","evidence":"e"},
	 {"id":"c3","title":"unjudged","test":"t::unjudged","evidence":"e"}, {"id":"c4","title":"undecided","test":"t::undecided","evidence":"e"},
	 {"id":"c5","title":"passes","test":"t::passing","evidence":"e"}, {"id":"c6","title":"no test","test":"","evidence":"e"},
	 {"id":"c7","title":"odd word","test":"t::odd","evidence":"e"}, {"id":"c8","title":"no evidence","test":"t::bare","evidence":"e"}]}`
	verdicts := `[{"test":"t::bug","verdict":"code_bug","evidence":"x.go:1 is wrong"},{"test":"t::wrong","verdict":"wrong_test","reason":"never claimed"},
	 {"test":"t::undecided","verdict":"undecided","reason":"cannot see the fixture"},
	 {"test":"t::odd","verdict":"maybe","evidence":"x"},{"test":"t::bare","verdict":"code_bug","evidence":""}]`
	pytestOut := "=== short test summary info ===\nFAILED t::bug - assert\nFAILED t::wrong - assert\nFAILED t::unjudged - assert\nFAILED t::undecided - assert\nFAILED t::odd - assert\nFAILED t::bare - assert\n=== 6 failed, 3 passed in 1.00s ===\n"
	for _, edited := range []bool{false, true} {
		name := "the triage left the repository alone"
		if edited {
			name = "the triage edited the repository"
		}
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			r.pod.edit = edited
			r.pod.record["findings.json"], r.pod.record["verdicts.json"] = []byte(findings), []byte(verdicts)
			r.pod.on["tests"] = exits(1, pytestOut)
			code, res := r.run()
			if code != run.ExitRan {
				t.Fatalf("exit %d: %s", code, r.output())
			}
			if edited {
				if len(res.Confirmed) != 0 || res.Counts.Unconfirmed != 8 || !strings.Contains(res.Triage.Note, "edited") {
					t.Fatalf("an edited repository confirmed something: %+v %s", res.Counts, res.Triage.Note)
				}
				return
			}
			if len(res.Confirmed) != 1 || res.Confirmed[0].ID != "c1" || res.Counts.Unconfirmed != 7 {
				t.Fatalf("confirmed %+v, counts %+v", res.Confirmed, res.Counts)
			}
			why := map[string]string{}
			for _, u := range res.Unconfirmed {
				why[u.ID] = u.Why
			}
			for id, want := range map[string]string{"c2": "judged wrong", "c3": "not judged", "c4": "not judged", "c5": "passed", "c6": "no test", "c7": "not judged", "c8": "not judged"} {
				if !strings.Contains(why[id], want) {
					t.Errorf("%s: %q, want %q", id, why[id], want)
				}
			}
			if res.Tests.Written != 9 || res.Tests.CodeBugs != 1 || res.Tests.Wrong != 1 || res.Tests.Untriaged != 4 {
				t.Fatalf("tests %+v", res.Tests)
			}
		})
	}
}

// Claim 4: a stream crossing the model cap is stopped and the cut is in the result; one under it is untouched.
func TestAStreamCrossingTheModelCapIsStoppedAndOneUnderItIsLeftAlone(t *testing.T) {
	t.Run("over", func(t *testing.T) {
		r := newRig(t)
		r.pod.on["writer"] = func(_ context.Context, out io.Writer) (int, error) {
			_, _ = io.WriteString(out, message(1.2, 10))
			_, _ = io.WriteString(out, message(1.2, 10))
			<-r.pod.killed // the pass is stopped by the tool, not by running out
			return 143, nil
		}
		_, res := r.run()
		if res.ModelSpend.Cut != "writer" || res.ModelSpend.Spent != 2.4 || r.pod.count("kill") != 1 {
			t.Fatalf("spend %+v, kills %d", res.ModelSpend, r.pod.count("kill"))
		}
		if !res.Ran || res.Tests.Written != 2 || !strings.Contains(r.output(), "pass is stopped") {
			t.Fatalf("the tests written so far were not run: %+v %s", res.Tests, r.output())
		}
	})
	t.Run("under", func(t *testing.T) {
		r := newRig(t)
		r.pod.on["writer"] = writes(message(0.5, 10), message(0.5, 10))
		_, res := r.run()
		if res.ModelSpend.Cut != "" || res.ModelSpend.Spent != 1 || r.pod.count("kill") != 0 {
			t.Fatalf("spend %+v, kills %d", res.ModelSpend, r.pod.count("kill"))
		}
	})
}

// Claim 5: a head whose result exists is refused before a lease is requested; another head is not; a pool that is down or
// grants no pod refuses too, with nothing written.
func TestAHeadWithAResultIsRefusedBeforeALeaseIsRequested(t *testing.T) {
	r := newRig(t)
	if err := os.WriteFile(r.job.ResultPath, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := run.Run(context.Background(), r.deps(), r.job); code != run.ExitRefused || len(r.pool.requests) != 0 {
		t.Fatalf("exit %d, %d requests", code, len(r.pool.requests))
	}
	// the pool says there is no pod (refused), or does not answer (not run: it may have granted one): nothing written
	for _, down := range []bool{true, false} {
		r := newRig(t)
		r.pool.down, r.pool.noPod = down, !down
		want := run.ExitRefused
		if down {
			want = run.ExitNotRun
		}
		if code := run.Run(context.Background(), r.deps(), r.job); code != want || r.pool.releases != 0 {
			t.Fatalf("down %v: exit %d, %d releases", down, code, r.pool.releases)
		}
		if _, err := os.Stat(r.job.ResultPath); err == nil {
			t.Fatalf("down %v: a result was written for a run that never leased a pod", down)
		}
	}
	r.job.ResultPath += ".other"
	if code := run.Run(context.Background(), r.deps(), r.job); code != run.ExitRan || len(r.pool.requests) != 1 {
		t.Fatalf("exit %d, %d requests", code, len(r.pool.requests))
	}
}

// Claim 6: the lease is renewed while the run lasts (past lease_minutes), the job stops at the pod cap and says so,
// and a refused renewal ends the job.
func TestTheLeaseIsRenewedWhileTheRunLastsAndTheJobStopsAtThePodCapOrALostLease(t *testing.T) {
	// start runs the job with a writer that blocks until its context ends or release is closed; it returns once the
	// writer is in and both timers are registered, so a test moves the clock only when the run waits for it.
	start := func(t *testing.T) (r *rig, release chan struct{}, done chan struct{}) {
		r = newRig(t)
		release, done = make(chan struct{}), make(chan struct{})
		entered := make(chan struct{})
		r.pod.on["writer"] = func(ctx context.Context, _ io.Writer) (int, error) {
			close(entered)
			select {
			case <-release:
				return 0, nil
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
		go func() { defer close(done); run.Run(context.Background(), r.deps(), r.job) }()
		<-entered
		<-r.clock.Registered
		<-r.clock.Registered
		return
	}
	advance := func(r *rig, steps int) {
		for i := 0; i < steps; i++ {
			r.clock.Advance(5 * time.Minute)
			<-r.clock.Registered // the renewal asked for the next one
		}
	}
	t.Run("a run longer than the lease keeps its pod", func(t *testing.T) {
		r, release, done := start(t)
		advance(r, 6) // 30 minutes: past lease_minutes
		if r.pool.Renews() != 6 || r.pool.releases != 0 {
			t.Fatalf("renewals %d, releases %d", r.pool.Renews(), r.pool.releases)
		}
		close(release)
		<-done
		if res := r.result(); !res.Ran || res.PodCap.Stopped || r.pool.releases != 1 {
			t.Fatalf("ran %v, pod cap %+v, releases %d", res.Ran, res.PodCap, r.pool.releases)
		}
	})
	t.Run("the pod cap stops the job", func(t *testing.T) {
		r, _, done := start(t)
		advance(r, 9) // 45 minutes at $0.60 an hour is $0.45: under the $0.50 cap
		r.clock.Advance(5 * time.Minute)
		<-done
		res := r.result()
		if res.Ran || !res.PodCap.Stopped || !strings.Contains(res.NotRun, "$0.50 cap") || r.pool.releases != 1 {
			t.Fatalf("ran %v, not_run %q, pod cap %+v, releases %d", res.Ran, res.NotRun, res.PodCap, r.pool.releases)
		}
	})
	t.Run("a lost lease ends the job", func(t *testing.T) {
		r, _, done := start(t)
		r.pool.mu.Lock()
		r.pool.refuse = true
		r.pool.mu.Unlock()
		r.clock.Advance(5 * time.Minute)
		<-done
		if res := r.result(); res.Ran || !strings.Contains(res.NotRun, "could not be renewed") || r.pool.releases != 1 {
			t.Fatalf("ran %v, not_run %q, releases %d", res.Ran, res.NotRun, r.pool.releases)
		}
	})
}

// Claim 9: every case of the retired Python tests that is still a rule.
func TestTheRulesOfTheRetiredPythonCatchingRunStillHold(t *testing.T) {
	cases := []struct {
		name  string
		setup func(r *rig)
		check func(t *testing.T, r *rig, code int, res result.Result)
	}{
		{"the first error line is quoted, not a warning after it", func(r *rig) {
			r.pod.on["writer"] = exits(1, "Error: Unknown option: --no-mcp\nError: Failed to load extension \"x\"\nWarning: Model \"m\" not found.\n")
			r.pod.on["tests"] = exits(0, noTests)
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if res.NotRun != "the harness failed (exit 1): Error: Unknown option: --no-mcp" {
				t.Fatalf("%q", res.NotRun)
			}
		}},
		{"a key with whitespace around it is matched", func(r *rig) {
			r.job.ModelKey = "  " + sentinel + "\t"
			r.pod.on["writer"] = exits(1, "Error: refused for "+sentinel+"\n")
			r.pod.on["tests"] = exits(0, noTests)
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if strings.Contains(res.NotRun, sentinel) || !strings.Contains(res.NotRun, scrub.Replacement) {
				t.Fatalf("%q", res.NotRun)
			}
		}},
		{"tokens with no cost are unpriced", func(r *rig) {
			r.pod.on["writer"] = writes(message(0, 500))
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if !res.ModelSpend.Unpriced || res.ModelSpend.Input != 500 {
				t.Fatalf("%+v", res.ModelSpend)
			}
		}},
		{"a message whose usage lacks its cost adds nothing", func(r *rig) {
			r.pod.on["writer"] = writes(message(0.01, 10), `{"type":"message_end","message":{"role":"assistant","usage":{"input":500,"output":50}}}`+"\n")
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if res.ModelSpend.Input != 10 || res.ModelSpend.Spent != 0.01 {
				t.Fatalf("%+v", res.ModelSpend)
			}
		}},
		{"a pod image without git fails in plain words", func(r *rig) {
			r.pod.on["setup"] = exits(127, "Error: git is not installed on the pod image (it must provide git and an ssh client)\n")
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if !strings.Contains(res.NotRun, "git is not installed on the pod image") || !strings.Contains(strings.Join(r.pod.cmds, "\n"), "command -v $t") {
				t.Fatalf("%q", res.NotRun)
			}
		}},
		{"a release that fails after the record was read keeps the record and the pod's cost", func(r *rig) {
			r.pool.releaseErr = errors.New("the pool did not answer")
			r.pod.on["writer"] = func(_ context.Context, out io.Writer) (int, error) {
				r.clock.Advance(30 * time.Minute)
				return 0, nil
			}
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if code != run.ExitRan || !res.Ran || res.ReleaseError == "" || res.Cost.PodUSD != 0.3 || res.Cost.ChargedUSD != 0.3 || !res.Published || len(r.pub.files) != 1 {
				t.Fatalf("exit %d, ran %v, release error %q, cost %+v, published %v", code, res.Ran, res.ReleaseError, res.Cost, res.Published)
			}
		}},
		{"a record without the tool's own files says so", func(r *rig) {
			r.pod.record = map[string][]byte{"other.txt": []byte("x")}
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if !strings.Contains(res.RecordNote, "none of the tool's own files") {
				t.Fatalf("%q", res.RecordNote)
			}
		}},
		{"an empty record says so", func(r *rig) {
			r.pod.record = map[string][]byte{}
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if res.RecordNote != "the record came back empty" {
				t.Fatalf("%q", res.RecordNote)
			}
		}},
		{"failures counted but not named stay untriaged", func(r *rig) {
			r.pod.on["tests"] = exits(1, "=== 2 failed, 8 passed in 1.00s ===\n")
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if res.Triage.Status != "untriaged" || res.Triage.Unlisted != 2 || res.Tests.Written != 10 || res.Tests.Untriaged != 2 || r.pod.count("triage") != 0 {
				t.Fatalf("%+v %+v", res.Triage, res.Tests)
			}
		}},
		{"a writer cut before any test is written", func(r *rig) {
			r.pod.on["writer"] = func(_ context.Context, out io.Writer) (int, error) {
				_, _ = io.WriteString(out, message(2.5, 10))
				<-r.pod.killed
				return 143, nil
			}
			r.pod.on["tests"] = exits(0, noTests)
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if res.Ran || !strings.Contains(res.NotRun, "before any test was written") || res.ModelSpend.Cut != "writer" {
				t.Fatalf("%q %+v", res.NotRun, res.ModelSpend)
			}
		}},
		{"a setup failure after the grant writes the result with its cost", func(r *rig) {
			r.pod.on["setup"] = exits(2, "Error: pip could not install\n")
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if code != run.ExitNotRun || res.NotRun != "the clone and setup failed (exit 2): Error: pip could not install" || res.Cost.PodUSD != 0.07 || r.pool.releases != 1 {
				t.Fatalf("exit %d %q %+v", code, res.NotRun, res.Cost)
			}
			if r.pod.count("install") != 0 {
				t.Fatal("the run went on after a failed setup")
			}
		}},
		{"a harness that is not the one wanted fails before the model is called", func(r *rig) {
			r.pod.on["install"] = exits(1, "added 1 package\nError: installed pi 0.74.2 is not the latest 1.7.0\n")
		}, func(t *testing.T, r *rig, code int, res result.Result) {
			if res.NotRun != "the harness install failed (exit 1): Error: installed pi 0.74.2 is not the latest 1.7.0" || r.pod.count("writer") != 0 || res.Cost.ModelUSD != 0 {
				t.Fatalf("%q, %d model passes", res.NotRun, r.pod.count("writer"))
			}
			for _, cmd := range r.pod.cmds {
				if kindOf(cmd) == "install" && !strings.Contains(cmd, "INSTALL-CMD") || kindOf(cmd) == "install" && !strings.Contains(cmd, "CHECK-CMD") {
					t.Fatalf("the check does not gate the install: %s", cmd)
				}
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			c.setup(r)
			code, res := r.run()
			c.check(t, r, code, res)
		})
	}
}
