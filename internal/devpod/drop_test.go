package devpod_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

var listed = pool.PodView{Name: "dev-pod-1", Kind: pool.KindDev, Address: "203.0.113.5", Port: 22022, User: "root", HostKey: "ssh-ed25519 AAAAhost", Leased: &pool.Leased{Plan: "p1"}}

func dropRig(look func(c call) (int, string, error)) *rig {
	r := newRig()
	r.pool.list = pool.ListReply{Pods: []pool.PodView{listed}}
	r.pod.on = look
	return r
}

func lookRuns(r *rig) []call {
	return r.pod.with(func(c call) bool { return c.role == devpod.AsWork })
}

// Claim 2 (drop): without --force a drop stops, exit 1 (Refused), on unpushed work (named in the reason), on a look that
// failed and on a pod that does not answer, and releases nothing; a clean look drops by name with removal; --force skips
// the look.
func TestDropRefusesOnUnpushedWorkAFailedLookOrASilentPodAndForceSkipsTheLook(t *testing.T) {
	for name, look := range map[string]func(call) (int, string, error){
		"unpushed work": func(call) (int, string, error) {
			return 1, "/home/agent/project: branch x has 2 commit(s) on no remote branch", nil
		},
		"a failed look": func(call) (int, string, error) { return 124, "", nil },
		"a silent pod":  func(call) (int, string, error) { return 0, "", errLost },
	} {
		t.Run(name, func(t *testing.T) {
			r := dropRig(look)
			_, err := devpod.Drop(context.Background(), r.deps(), r.cfg, "dev-pod-1", false)
			if !devpod.IsRefused(err) || !strings.Contains(err.Error(), "--force") {
				t.Fatalf("the error is %v", err)
			}
			if name == "unpushed work" && !strings.Contains(err.Error(), "branch x has 2 commit(s)") {
				t.Errorf("the unpushed work is not named: %v", err)
			}
			if len(r.pool.releases) != 0 {
				t.Errorf("released: %+v", r.pool.releases)
			}
		})
	}
	r := dropRig(nil)
	r.state["dev-pod-1"] = devpod.Access{}
	msg, err := devpod.Drop(context.Background(), r.deps(), r.cfg, "dev-pod-1", false)
	if err != nil || msg != "dropped dev-pod-1" || len(lookRuns(r)) != 1 || !strings.Contains(lookRuns(r)[0].command, "timeout 60 sh -c") {
		t.Fatalf("a clean pod: %q %v", msg, err)
	}
	if len(r.pool.releases) != 1 || r.pool.releases[0].Pod != "dev-pod-1" || !r.pool.releases[0].Remove || r.pool.releases[0].Lease != "" || len(r.state) != 0 {
		t.Errorf("releases %+v, records %v", r.pool.releases, r.state)
	}
	r = dropRig(func(call) (int, string, error) { return 1, "unpushed", nil })
	if _, err := devpod.Drop(context.Background(), r.deps(), r.cfg, "dev-pod-1", true); err != nil || len(r.pod.calls) != 0 || len(r.pool.releases) != 1 {
		t.Errorf("--force: %v, %d calls on the pod, releases %+v", err, len(r.pod.calls), r.pool.releases)
	}
}

// With the pool silent, the pod's address comes from the record `up` kept, the look still runs, and the lease marker is
// cleared over SSH as root so the pod removes itself; when the pod is silent too, the error says it is still running.
func TestDropWithTheSilentPoolClearsTheMarkerByLoginAndSaysSoWhenNeitherAnswers(t *testing.T) {
	silent := func(r *rig) {
		r.pool.listErr, r.pool.relErr = errors.New("no answer"), errors.New("no answer")
		r.state["dev-pod-1"] = devpod.Access{Address: "203.0.113.5", Port: 22022, User: "root", HostKey: "ssh-ed25519 AAAAhost"}
	}
	r := dropRig(nil)
	silent(r)
	msg, err := devpod.Drop(context.Background(), r.deps(), r.cfg, "dev-pod-1", false)
	if err != nil || !strings.Contains(msg, "marker") || len(lookRuns(r)) != 1 || !has(r.pod.calls, devpod.AsRoot, "rm -f /var/lib/pod-pool/lease") || len(r.state) != 0 {
		t.Fatalf("%q %v; calls %+v", msg, err, r.pod.calls)
	}
	r = dropRig(func(call) (int, string, error) { return 0, "", errLost })
	silent(r)
	_, err = devpod.Drop(context.Background(), r.deps(), r.cfg, "dev-pod-1", true)
	if err == nil || devpod.IsRefused(err) || !strings.Contains(err.Error(), "still running") || !strings.Contains(err.Error(), "cap") || len(r.state) != 1 {
		t.Fatalf("%v", err)
	}
	r = dropRig(nil)
	silent(r)
	delete(r.state, "dev-pod-1")
	if _, err := devpod.Drop(context.Background(), r.deps(), r.cfg, "dev-pod-1", true); err == nil || !strings.Contains(err.Error(), "still running") {
		t.Fatalf("with no record: %v", err)
	}
}

// `list` shows each dev pod (never a review pod) with what the pod says: working or idle, unpushed or not; a pod with no
// host key or one that does not answer is "can't tell", not a failure.
func TestListAsksEachDevPodAndCallsAPodThatDoesNotAnswerCantTell(t *testing.T) {
	r := newRig()
	quiet := listed
	quiet.Name, quiet.HostKey = "dev-pod-2", ""
	review := listed
	review.Name, review.Kind = "review-pod", ""
	r.pool.list = pool.ListReply{Pods: []pool.PodView{listed, quiet, review}}
	r.pod.on = func(c call) (int, string, error) {
		switch {
		case c.role == devpod.AsRoot && strings.Contains(c.command, "work_active"):
			return 0, "working\n", nil
		case c.role == devpod.AsWork:
			return 1, "/home/agent/project: 1 stash(es)", nil
		}
		return 0, "", nil
	}
	rows, err := devpod.List(context.Background(), r.deps(), r.cfg)
	if err != nil || len(rows) != 2 {
		t.Fatalf("%v %+v", err, rows)
	}
	if a := rows[0]; a.Name != "dev-pod-1" || a.Plan != "p1" || a.State != "working" || a.Unpushed == nil || !*a.Unpushed || len(a.Detail) != 1 {
		t.Errorf("the pod that answers: %+v", a)
	}
	if b := rows[1]; b.State != "" || b.Unpushed != nil {
		t.Errorf("the pod with no host key: %+v", b)
	}
}
