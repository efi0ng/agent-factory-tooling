package devpod_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod"
	"github.com/efi0ng/agent-factory-tooling/internal/devpod/config"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// Claim 4: a secret file's text is only ever the input of its upload: it is in no command, no other upload's data, no
// message `up` returns, and a failed set-up's output (which printed the text) comes back with it removed.
func TestASecretIsNeverInACommandAMessageOrAFailedSetUpsOutput(t *testing.T) {
	secret := devpod.Secret{File: guardedFile, Value: guardedText}
	r := newRig()
	if _, err := r.up(context.Background(), secret); err != nil {
		t.Fatal(err)
	}
	uploaded := 0
	for _, c := range r.pod.calls {
		if c.command == "upload "+guardedFile {
			uploaded++
			if string(c.stdin) != guardedText+"\n" {
				t.Errorf("the secret file holds %q", c.stdin)
			}
			continue
		}
		if strings.Contains(c.command, guardedText) || strings.Contains(string(c.stdin), guardedText) {
			t.Errorf("the secret reached %q", c.command)
		}
	}
	if len(r.pod.with(func(c call) bool {
		return strings.HasPrefix(c.command, "setpriv --reuid=agent") && strings.Contains(c.command, "mkdir -p")
	})) != 1 {
		t.Error("the secret file's folders are not made as the work user")
	}
	if uploaded != 1 || !has(r.pod.calls, devpod.AsPool, "chown 'agent' '"+guardedFile+"' && chmod 600") {
		t.Errorf("the file was uploaded %d times, or not handed to the work user", uploaded)
	}

	for name, fail := range map[string]func(c call) (int, string, error){
		"the set-up prints it": func(c call) (int, string, error) {
			if strings.Contains(c.command, "setup-cmd") {
				return 1, "login failed for " + guardedText + " at line 3", nil
			}
			return 0, "", nil
		},
		"the upload's error holds it": func(c call) (int, string, error) {
			if strings.HasPrefix(c.command, "upload "+guardedFile) {
				return 0, "", errors.New("cannot write " + guardedText)
			}
			return 0, "", nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig()
			r.pod.on = fail
			_, err := r.up(context.Background(), secret)
			if err == nil || strings.Contains(err.Error(), guardedText) {
				t.Fatalf("the error is %v", err)
			}
			if name == "the set-up prints it" && !strings.Contains(err.Error(), "login failed for [key removed] at line 3") {
				t.Errorf("the failed set-up's output is not shown, scrubbed: %v", err)
			}
		})
	}
}

// Claim 5: an `up` that fails at any stage after the grant, or is interrupted, releases the pod with removal, names the
// stage, keeps no record of it, and says plainly when even the release failed.
func TestAnUpThatFailsAfterTheGrantReleasesThePodWithRemovalAndNamesTheStage(t *testing.T) {
	for _, c := range []struct {
		stage  string
		break_ func(r *rig, cancel func())
	}{
		{"grant", func(r *rig, _ func()) { r.pool.grant.CPU = false }}, // a pool that granted a card pod to a CPU request
		{"grant", func(r *rig, _ func()) { r.pool.grant.Kind = "" }},
		{"confirm", func(r *rig, _ func()) { r.pool.renew = pool.Reply{Error: "no such lease"} }},
		{"login", func(r *rig, _ func()) { r.pod.on = failOn("true", 0, errLost) }},
		{"keys", func(r *rig, _ func()) { r.pod.on = failOn("authorized_keys", 1, nil) }},
		{"set-up", func(r *rig, _ func()) { r.pod.on = failOn("setup-cmd", 1, nil) }},
		{"secrets", func(r *rig, _ func()) { r.pod.on = failOn("upload "+guardedFile, 0, errLost) }},
		{"guard", func(r *rig, _ func()) { r.pod.on = failOn("dev-guard.sh >", 1, nil) }},
		{"interrupted", func(r *rig, cancel func()) {
			r.pod.on = func(call) (int, string, error) { cancel(); return 0, "", context.Canceled }
		}},
	} {
		t.Run(c.stage, func(t *testing.T) {
			r := newRig()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c.break_(r, cancel)
			_, err := r.up(ctx, devpod.Secret{File: guardedFile, Value: guardedText})
			if err == nil || !strings.Contains(err.Error(), c.stage) || !strings.Contains(err.Error(), "dev-pod-1 was removed") {
				t.Fatalf("the error is %v", err)
			}
			if len(r.pool.releases) != 1 || r.pool.releases[0].Lease != "lease-1" || !r.pool.releases[0].Remove {
				t.Errorf("releases: %+v", r.pool.releases)
			}
			if len(r.state) != 0 {
				t.Errorf("a record is kept: %v", r.state)
			}
		})
	}
	t.Run("the release fails too", func(t *testing.T) {
		r := newRig()
		r.pod.on = failOn("setup-cmd", 1, nil)
		r.pool.relErr = errLost
		_, err := r.up(context.Background())
		if err == nil || !strings.Contains(err.Error(), "still running") {
			t.Fatalf("the error is %v", err)
		}
	})
}

func failOn(substr string, rc int, err error) func(call) (int, string, error) {
	return func(c call) (int, string, error) {
		if strings.Contains(c.command, substr) {
			return rc, "boom", err
		}
		return 0, "", nil
	}
}

// A good `up`: a CPU dev pod is asked for, the lease is confirmed once after the guard runs, the caller's key
// reaches root and the work user, the update runs only with --latest, the guard is started and the pod is recorded.
func TestUpConfirmsTheLeaseOnceAndPutsTheCallersKeyOnRootAndTheWorkUser(t *testing.T) {
	r := newRig()
	renewedBefore := 0 // renews seen by any command on the pod: the lease is confirmed after the guard is running
	r.pod.on = func(c call) (int, string, error) {
		renewedBefore += r.pool.renews
		return 0, "", nil
	}
	up, err := devpod.Bring(context.Background(), r.deps(), r.cfg, devpod.UpRequest{Plan: "p1", Harness: "claude", Latest: true, PublicKey: callerKey, Secrets: []devpod.Secret{{File: guardedFile, Value: guardedText}}, Origin: &pool.Origin{By: pool.OriginSession, Machine: "host-1", For: "VRL-1"}})
	if err != nil {
		t.Fatal(err)
	}
	in := r.pool.requests[0]
	if in.Origin == nil || *in.Origin != (pool.Origin{By: pool.OriginSession, Machine: "host-1", For: "VRL-1"}) {
		t.Errorf("asked with origin %+v", in.Origin)
	}
	if in.Kind != pool.KindDev || !in.CPU || !in.RefuseIfFull || in.Plan != "p1" {
		t.Errorf("the request is %+v", in)
	}
	if r.pool.renews != 1 || renewedBefore != 0 {
		t.Errorf("renews: %d in all, %d seen by commands on the pod (the one renew comes after the guard starts)", r.pool.renews, renewedBefore)
	}
	keys := r.pod.with(func(c call) bool { return strings.Contains(c.command, "authorized_keys") })
	if len(keys) != 1 || keys[0].role != devpod.AsPool || string(keys[0].stdin) != callerKey+"\n" || !strings.Contains(keys[0].command, "/root") || !strings.Contains(keys[0].command, "getent passwd") {
		t.Errorf("the key was put on the pod as %+v", keys)
	}
	order := map[string]int{}
	for i, c := range r.pod.calls {
		for _, k := range []string{"upload " + guardedFile, "setup-cmd", "update-claude"} {
			if _, seen := order[k]; !seen && strings.Contains(c.command, k) {
				order[k] = i
			}
		}
	}
	if !(order["upload "+guardedFile] < order["setup-cmd"] && order["setup-cmd"] < order["update-claude"]) {
		t.Errorf("secret files must reach the pod before the set-up: %v", order)
	}
	if !has(r.pod.calls, devpod.AsPool, "update-claude") || !has(r.pod.calls, devpod.AsPool, "setpriv --reuid=agent") {
		t.Error("the set-up and the update do not run as the work user")
	}
	if !has(r.pod.calls, devpod.AsPool, "IDLE_S=1800 WORK_USER='agent' REPOS='/home/agent/project' IGNORE='bash sshd' IGNORE_CHILDREN='' CISTORE='' STATUS='' setsid nohup sh") {
		t.Error("the guard was not started with the project's idle time")
	}
	if got := r.state["dev-pod-1"]; got.Address != "203.0.113.5" || got.HostKey == "" {
		t.Errorf("the record is %+v", got)
	}
	if up.Name != "dev-pod-1" || up.PricePerH != 0.14 || up.User != "agent" || up.Port != 22022 || len(r.pool.releases) != 0 {
		t.Errorf("up is %+v, releases %v", up, r.pool.releases)
	}

	r = newRig()
	if _, err := r.up(context.Background()); err != nil || has(r.pod.calls, devpod.AsPool, "update-claude") {
		t.Errorf("without --latest the update ran (%v)", err)
	}
	r = newRig()
	r.pool.grant.CPU = false
	if _, err := devpod.Bring(context.Background(), r.deps(), r.cfg, devpod.UpRequest{Plan: "p1", Harness: "claude", GPU: true, PublicKey: callerKey}); err != nil || r.pool.requests[0].CPU {
		t.Errorf("--gpu: %v, %+v", err, r.pool.requests)
	}
}

// tokens is the broker's token service as `up` asks it: it grants the text it holds, or refuses with its error, and notes
// what it was asked for.
type tokens struct {
	text       string
	err        error
	kind, name string
}

func (k *tokens) Token(_ context.Context, kind, job string) ([]byte, error) {
	k.kind, k.name = kind, job
	return []byte(k.text), k.err
}

const jobText = `{"token":"tok-xyzzy","ts_auth_key":"tskey-xyzzy","broker":"nats://100.64.0.1:4222"}`

// Claim 6 and decision 1: the pod's job token is asked for under the pod's own name, uploaded to a folder that only root
// can enter (made, mode 700, before the token is written, and never handed to the work user), and is in no command line
// and no other upload; the guard is started with cistore's path and the project's status command.
func TestUpPutsTheJobTokenWhereOnlyRootCanReadItAndInNoCommand(t *testing.T) {
	r := newRig()
	r.cfg.Report = &config.Report{Broker: "nats://100.64.0.1:4222", DriverCredentialsFile: "/c/driver.json", Kind: "dev-pod", Status: "git -C /w status -sb | head -1"}
	k := &tokens{text: jobText}
	d := r.deps()
	d.Tokens = k
	up, err := devpod.Bring(context.Background(), d, r.cfg, devpod.UpRequest{Plan: "p1", Harness: "claude", PublicKey: callerKey})
	if err != nil || !up.Reports || up.ReportNote != "" {
		t.Fatalf("%+v, %v", up, err)
	}
	if k.kind != "dev-pod" || k.name != "dev-pod-1" {
		t.Errorf("the token was asked for as %q, %q", k.kind, k.name)
	}
	const folder, file = "/var/lib/pod-pool/dev-report", "/var/lib/pod-pool/dev-report/job"
	made, uploaded, closed := -1, -1, -1
	for i, c := range r.pod.calls {
		switch {
		case strings.Contains(c.command, "chmod 700 '"+folder+"'") && strings.Contains(c.command, "umask 077"):
			made = i
		case c.command == "upload "+file:
			uploaded = i
			if string(c.stdin) != jobText || c.role != devpod.AsPool {
				t.Errorf("the token file holds %q, put by role %d", c.stdin, c.role)
			}
		case strings.Contains(c.command, "chmod 600 '"+file+"'"):
			closed = i
		}
		if c.command != "upload "+file && (strings.Contains(c.command, "xyzzy") || strings.Contains(string(c.stdin), "xyzzy")) {
			t.Errorf("the token reached %q", c.command)
		}
		if strings.Contains(c.command, "dev-report") && (strings.Contains(c.command, "chown") || strings.Contains(c.command, "setpriv")) {
			t.Errorf("the token's folder is handed to the work user: %q", c.command)
		}
	}
	if !(0 <= made && made < uploaded && uploaded < closed) {
		t.Errorf("the folder is made (call %d) before the token is written (%d) and the file closed to others (%d)", made, uploaded, closed)
	}
	if !has(r.pod.calls, devpod.AsPool, "CISTORE='/usr/local/bin/cistore' STATUS='git -C /w status -sb | head -1' setsid nohup sh") || len(r.pod.with(func(c call) bool { return c.command == "upload /var/lib/pod-pool/report.sh" })) != 1 {
		t.Error("the guard was not given cistore's path, the status command and the report script")
	}
}

// Claim 5: `up` finishes, and says the pod will not report, when no token is granted (no [report], a refused or failed
// request, a token that could not be put on the pod); the guard then gets no cistore path, and no token file is left.
func TestUpGoesOnAndSaysSoWhenNoTokenIsGranted(t *testing.T) {
	report := &config.Report{Broker: "nats://100.64.0.1:4222", DriverCredentialsFile: "/c/driver.json", Kind: "dev-pod"}
	for name, c := range map[string]struct {
		report *config.Report
		tokens *tokens
		pod    func(call) (int, string, error)
		note   string
	}{
		"no [report] in the file": {nil, nil, nil, "no [report]"},
		"the broker refuses":      {report, &tokens{err: errors.New("token: refused: no such kind")}, nil, "no such kind"},
		"the broker is silent":    {report, &tokens{err: errors.New("token: serve did not answer in time")}, nil, "did not answer"},
		"the upload fails":        {report, &tokens{text: jobText}, failOn("upload /var/lib/pod-pool/dev-report/job", 0, errLost), "could not be put"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig()
			r.cfg.Report = c.report
			r.pod.on = c.pod
			d := r.deps()
			if c.tokens != nil {
				d.Tokens = c.tokens
			}
			up, err := devpod.Bring(context.Background(), d, r.cfg, devpod.UpRequest{Plan: "p1", Harness: "claude", PublicKey: callerKey})
			if err != nil || up.Reports || !strings.Contains(up.ReportNote, c.note) || strings.Contains(up.ReportNote, "xyzzy") {
				t.Fatalf("%+v, %v", up, err)
			}
			if !has(r.pod.calls, devpod.AsPool, "CISTORE='' STATUS='' setsid nohup sh") || len(r.pool.releases) != 0 || r.pool.renews != 1 {
				t.Error("the pod was not brought up as one that does not report")
			}
		})
	}
}
