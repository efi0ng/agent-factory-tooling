package devpod_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod"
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
	up, err := devpod.Bring(context.Background(), r.deps(), r.cfg, devpod.UpRequest{Plan: "p1", Harness: "claude", Latest: true, PublicKey: callerKey, Secrets: []devpod.Secret{{File: guardedFile, Value: guardedText}}})
	if err != nil {
		t.Fatal(err)
	}
	in := r.pool.requests[0]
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
