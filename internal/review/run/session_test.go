package run_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
	"github.com/efi0ng/agent-factory-tooling/internal/review/scrub"
)

const (
	appKey  = "SENTINEL-app-key-0003"
	appFile = "/work/review/keys/app.pem"
)

// sessionRig is a rig for `review session`: one pass and an after command, as the work user, with one secret file.
func sessionRig(t *testing.T) *rig {
	r := newRig(t)
	r.job.Session = true
	r.job.Config.WorkUser = "agent"
	r.job.Config.Commands.After = "AFTER-CMD"
	r.job.Config.Limits.AfterS = 120
	r.job.Config.SecretFiles = []config.SecretFile{{Env: "APP_KEY", File: appFile}}
	r.job.Secrets = []run.Secret{{File: appFile, Value: appKey}}
	return r
}

func (r *rig) index(kind string) int {
	for i, c := range r.pod.cmds {
		if kindOf(c) == kind {
			return i
		}
	}
	return -1
}

// Claim 1: the after command runs once, after the pass, as the work user in the clone, with the caller's arguments and
// the secret file handed over; no writer, test or triage stage runs; its exit status and output, the pass's output and
// the cost are in the result and the record.
func TestTheSessionRunsTheAfterCommandOnceAsTheWorkUserInTheCloneAfterThePass(t *testing.T) {
	r := sessionRig(t)
	r.job.AfterArgs = []string{"trial", "x y"}
	r.pod.on["writer"] = writes(message(0.2, 10), "pass edited the clone\n")
	r.pod.on["after"] = exits(3, "pushed nothing\n")
	r.pod.record["session.out"] = []byte("pass edited the clone\n")
	r.pod.record["after.out"] = []byte("pushed nothing\n")
	code, res := r.run()
	if code != run.ExitRan || !res.Ran || res.Session == nil {
		t.Fatalf("exit %d, ran %v: %s", code, res.Ran, r.output())
	}
	if res.Session.AfterExit != 3 || !res.Session.AfterRan || !strings.Contains(res.Session.AfterOutput, "pushed nothing") || res.Session.PassExit != 0 {
		t.Fatalf("session: %+v", res.Session)
	}
	if r.pod.count("after") != 1 || r.pod.count("writer") != 1 || r.pod.count("tests")+r.pod.count("triage")+r.pod.count("fingerprint")+r.pod.count("report") != 0 {
		t.Fatalf("stages: %q", r.pod.cmds)
	}
	if !(r.index("writer") < r.index("after") && r.index("after") < r.index("fetch")) {
		t.Fatalf("order: %q", r.pod.cmds)
	}
	after := r.pod.cmds[r.index("after")]
	run1 := "/work/review/" + r.pool.requests[0].Run
	// the command is quoted twice (the shell word, then the limit's): check the pieces and their order
	for _, want := range []string{"setpriv --reuid=agent ", "set -- ", "trial", "x y", "AFTER-CMD", "out/after.out"} {
		if !strings.Contains(after, want) {
			t.Errorf("the after command lacks %q: %s", want, after)
		}
	}
	before, _, _ := strings.Cut(after, "AFTER-CMD")
	if cd := strings.LastIndex(before, "; cd "); cd < 0 || !strings.Contains(before[cd:], run1+"/repo") {
		t.Errorf("the after command does not run in the clone: %s", after)
	}
	if r.pod.uploads[appFile] != appKey+"\n" || r.pod.uploads[run1+"/out/prompt.md"] != "REVIEW PROMPT" {
		t.Errorf("uploads: %v", r.pod.uploads)
	}
	if !strings.Contains(strings.Join(r.pod.cmds, "\n"), `chown '\''agent'\'' '\''`+appFile) {
		t.Error("the secret file was not handed to the work user")
	}
	if res.Cost.PodUSD < 0.07 || res.Cost.ModelUSD != 0.2 || r.pool.Releases() != 1 {
		t.Errorf("cost %+v, releases %d", res.Cost, r.pool.Releases())
	}
	if string(r.pub.files[0]["after.out"]) != "pushed nothing\n" || string(r.pub.files[0]["session.out"]) == "" {
		t.Errorf("the record lacks the outputs: %v", r.pub.files[0])
	}
}

// Claim 2 (model cap): a pass that takes the model's spend past its cap is stopped and no after command runs; the result
// says the cap stopped it.
func TestAPassThatReachesTheModelCapRunsNoAfterCommand(t *testing.T) {
	r := sessionRig(t)
	r.pod.on["writer"] = writes(message(1.5, 10), message(1.5, 10))
	code, res := r.run()
	if code != run.ExitNotRun || res.Ran || !strings.Contains(res.NotRun, "model spend cap") || res.ModelSpend.Cut != "session" || r.pod.count("after") != 0 {
		t.Fatalf("exit %d, ran %v, not_run %q, cut %q, after %d", code, res.Ran, res.NotRun, res.ModelSpend.Cut, r.pod.count("after"))
	}
	if r.pool.Releases() != 1 || res.Cost.ModelUSD != 3 {
		t.Fatalf("releases %d, cost %+v", r.pool.Releases(), res.Cost)
	}
}

// Claim 2 (limits): a pass that ran past its time limit, failed, hit the pod cap or went silent runs no after command,
// and the result names the limit; the lease is released once.
func TestAPassStoppedByAnyOtherLimitRunsNoAfterCommandAndTheResultSaysWhich(t *testing.T) {
	cases := []struct {
		name, want string
		stop       func(r *rig, entered chan struct{})
	}{
		{"time limit", "ran past 600 s", nil},
		{"pass failed", "failed (exit 1)", nil},
		{"pod cap", "pod cost reached", func(r *rig, _ chan struct{}) { r.drain(2); r.clock.Advance(51 * time.Minute) }},
		{"silent", "no activity for 15 minutes in model", func(r *rig, _ chan struct{}) { r.drain(3); r.clock.Advance(15 * time.Minute) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := sessionRig(t)
			switch c.name {
			case "time limit":
				r.pod.on["writer"] = exits(124, "")
			case "pass failed":
				r.pod.on["writer"] = exits(1, "Error: no\n")
			case "silent":
				r.job.Config.InactiveMinutes = 15
			}
			entered := make(chan struct{})
			if c.stop != nil {
				r.pod.on["writer"] = silent(entered)
			}
			done := r.async(context.Background())
			if c.stop != nil {
				<-entered
				c.stop(r, entered)
			}
			finished(t, done)
			res := r.result()
			if res.Ran || !strings.Contains(res.NotRun, c.want) || r.pod.count("after") != 0 || r.pool.Releases() != 1 {
				t.Fatalf("ran %v, not_run %q, after %d, releases %d", res.Ran, res.NotRun, r.pod.count("after"), r.pool.Releases())
			}
		})
	}
}

// Claim 3: the model key and a secret file's key reach the pod only as files; no command line, pool request, result,
// record, output or said line holds them, though the pass and the after command print them.
func TestNoUploadedKeyIsOnACommandLineOrInWhatIsKept(t *testing.T) {
	r := sessionRig(t)
	leak := "the pass printed " + sentinel + " and " + appKey + " and " + deploySent + "\n"
	r.pod.on["writer"] = writes(message(0.1, 10), leak)
	r.pod.on["after"] = exits(1, "the after printed "+appKey+"\n")
	r.pod.record["session.out"] = []byte(leak)
	r.pod.record["after.out"] = []byte("the after printed " + appKey + "\n")
	if code, _ := r.run(); code != run.ExitRan {
		t.Fatalf("exit %d: %s", code, r.output())
	}
	var kept []string
	for _, files := range r.pub.files {
		for _, data := range files {
			kept = append(kept, string(data))
		}
	}
	data, _ := os.ReadFile(r.job.ResultPath)
	kept = append(kept, string(data), r.output(), strings.Join(r.pod.cmds, "\n"), r.pool.requests[0].Run+r.pool.requests[0].Plan)
	for _, where := range kept {
		for _, key := range []string{sentinel, deploySent, appKey} {
			if strings.Contains(where, key) {
				t.Fatalf("%s is in what is kept, shown or run: %.300s", key, where)
			}
		}
	}
	if !strings.Contains(string(data), "the after printed "+scrub.Replacement) || !strings.Contains(string(r.pub.files[0]["after.out"]), scrub.Replacement) {
		t.Fatal("the after output was not kept, scrubbed in place, in the result and the record")
	}
}

// Claim 4: a session that leased a pod and failed (its setup, or the pod lost during the after command) still releases
// the lease once and reports the pod's cost; a session with a secret key unset leases nothing.
func TestAFailedSessionStillReleasesTheLeaseAndReportsItsCost(t *testing.T) {
	for _, stage := range []string{"setup", "after"} {
		t.Run(stage, func(t *testing.T) {
			r := sessionRig(t)
			if stage == "setup" {
				r.pod.on["setup"] = exits(1, "Error: clone failed\n")
			} else {
				r.pod.on["after"] = func(context.Context, io.Writer) (int, error) { return 0, errors.New("connection lost") }
			}
			code, res := r.run()
			if code != run.ExitNotRun || res.Ran || r.pool.Releases() != 1 || res.Cost.PodUSD < 0.07 || res.Cost.ChargedUSD < res.Cost.PodUSD {
				t.Fatalf("exit %d, ran %v, not_run %q, releases %d, cost %+v", code, res.Ran, res.NotRun, r.pool.Releases(), res.Cost)
			}
			if stage == "after" && r.pod.count("after") != 1 {
				t.Fatalf("the after command ran %d times", r.pod.count("after"))
			}
		})
	}
	r := sessionRig(t)
	r.job.Secrets[0].Value = " \n"
	if code := run.Run(context.Background(), r.deps(), r.job); code != run.ExitRefused || len(r.pool.requests) != 0 {
		t.Fatalf("exit %d, %d requests", code, len(r.pool.requests))
	}
}
