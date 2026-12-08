package jobs_test

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
)

// Claim: over the broker, a request of another protocol version is refused and starts nothing; get of an id the service
// has no record of says so (Unknown), which no answer at all does not; stop with no id stops every running job.
func TestTheServicesAnswerBySubject(t *testing.T) {
	marks := t.TempDir()
	r := newRig(t, 1, map[string]jobs.Kind{"sleep": kind(120, nil, "sleep"),
		"one": kind(120, nil, "beat", filepath.Join(marks, "one")), "two": kind(120, nil, "beat", filepath.Join(marks, "two"))})
	stop, err := r.m.Serve(r.nc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	ask := func(subject string, request any) jobs.Reply {
		data, _ := json.Marshal(request)
		msg, err := r.nc.Request(subject, data, 10*time.Second)
		if err != nil {
			t.Fatalf("%s: %v", subject, err)
		}
		var reply jobs.Reply
		if err := json.Unmarshal(msg.Data, &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	if reply := ask(jobs.SubjectStart, map[string]any{"v": 2, "id": "old", "kind": "sleep"}); reply.OK || reply.Error == "" {
		t.Errorf("another protocol version: %+v", reply)
	}
	if reply := ask(jobs.SubjectGet, jobs.GetIn{V: 1, ID: "old"}); reply.OK || !reply.Unknown {
		t.Errorf("get of an id never started: %+v", reply)
	}
	for _, id := range []string{"one", "two"} {
		if reply := ask(jobs.SubjectStart, jobs.StartIn{V: 1, ID: id, Kind: id}); !reply.OK || reply.V != 1 {
			t.Fatalf("start %s: %+v", id, reply)
		}
		grows(t, filepath.Join(marks, id)) // running and past its start-up: the interrupt is ignored from here
	}
	if reply := ask(jobs.SubjectStop, jobs.StopIn{V: 1}); !reply.OK || len(reply.Jobs) != 2 {
		t.Errorf("stop of all: %+v", reply)
	}
	for _, id := range []string{"one", "two"} {
		if done := r.await(id); done.State != jobs.StateStopped {
			t.Errorf("%s: %+v", id, done)
		}
	}
	if reply := ask(jobs.SubjectList, jobs.ListIn{V: 1}); len(reply.Jobs) != 2 {
		t.Errorf("list: %+v", reply)
	}
}
