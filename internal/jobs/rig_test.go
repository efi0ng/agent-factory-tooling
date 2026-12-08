package jobs_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// TestMain lets the test binary be the jobs' program: `<test binary> helper MODE ARG...` is a job.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "helper" {
		helper(os.Args[2:])
		return
	}
	os.Exit(m.Run())
}

// helper is a job. Every mode but exit and echo ignores the interrupt, as a job that does not release anything would,
// so only the kill can end it.
func helper(args []string) {
	switch args[0] {
	case "exit": // exit CODE: says hello, ends with CODE
		code, _ := strconv.Atoi(args[1])
		fmt.Println("hello from the job")
		os.Exit(code)
	case "echo": // echo ARG...: prints its arguments
		fmt.Println(args[1:])
	case "sleep":
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
		time.Sleep(time.Minute)
	case "beat": // beat FILE: appends a byte every 20 ms, so a test sees whether it still runs
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
		beat(args[1])
	case "tree": // tree FILE: starts a child that beats FILE.child, and beats FILE itself
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
		child := exec.Command(self(), "helper", "beat", args[1]+".child")
		if err := child.Start(); err != nil {
			os.Exit(9)
		}
		beat(args[1])
	case "graceful": // graceful FILE: on the interrupt, writes "released" to FILE and ends
		interrupted := make(chan os.Signal, 1)
		signal.Notify(interrupted, os.Interrupt)
		_ = os.WriteFile(args[1]+".ready", []byte("."), 0o600)
		<-interrupted
		_ = os.WriteFile(args[1], []byte("released"), 0o600)
	}
}

func beat(file string) {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(9)
	}
	for {
		_, _ = f.Write([]byte{'.'})
		time.Sleep(20 * time.Millisecond)
	}
}

// kind is a kind that runs the test binary as a job.
func kind(limitSeconds int, allowed []string, helperArgs ...string) jobs.Kind {
	return jobs.Kind{Command: append([]string{self(), "helper"}, helperArgs...), Dir: os.TempDir(),
		TimeLimitSeconds: limitSeconds, Args: allowed}
}

type rig struct {
	t       *testing.T
	cfg     jobs.Config
	nc      *nats.Conn
	js      jetstream.JetStream
	m       *jobs.Manager
	cancel  context.CancelFunc
	started time.Time
}

// newRig is a manager on an in-process broker. Its jobs end with the test.
func newRig(t *testing.T, graceSeconds int, kinds map[string]jobs.Kind) *rig {
	t.Helper()
	srv := pooltest.Server(t, "")
	nc := pooltest.Connect(t, srv)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, nc: nc, js: js, cfg: jobs.Config{GraceSeconds: graceSeconds, LogDir: filepath.Join(t.TempDir(), "logs"), Kinds: kinds}}
	r.open()
	return r
}

// open starts a manager on the rig's bucket, as a service restart does; the earlier one is stopped first.
func (r *rig) open() {
	r.t.Helper()
	if r.cancel != nil {
		r.cancel()
		r.m.Wait()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m, err := jobs.Open(ctx, jobs.Options{Config: r.cfg, JS: r.js})
	if err != nil {
		cancel()
		r.t.Fatal(err)
	}
	r.m, r.cancel = m, cancel
	r.t.Cleanup(func() { cancel(); m.Wait() })
}

func (r *rig) start(id, kind string, args ...string) jobs.Reply {
	return r.m.Start(context.Background(), jobs.StartIn{V: jobs.ProtocolVersion, ID: id, Kind: kind, Args: args})
}

// await is the job's record once it is no longer running.
func (r *rig) await(id string) jobs.Job {
	r.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		reply := r.m.Get(context.Background(), id)
		if reply.OK && reply.Job.State != jobs.StateRunning {
			return *reply.Job
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("job %s did not end: %+v", id, reply)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// grows waits for the file to hold something and returns its size.
func grows(t *testing.T, file string) int64 {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if info, err := os.Stat(file); err == nil && info.Size() > 0 {
			return info.Size()
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s never grew", file)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// stays is whether the file holds one size over a period well past a beat.
func stays(file string) bool {
	a, _ := os.Stat(file)
	time.Sleep(300 * time.Millisecond)
	b, _ := os.Stat(file)
	return a != nil && b != nil && a.Size() == b.Size()
}

// seed writes a job record as an earlier run of the service left it.
func (r *rig) seed(j jobs.Job) {
	r.t.Helper()
	kv, err := r.js.KeyValue(context.Background(), jobs.Bucket)
	if err != nil {
		r.t.Fatal(err)
	}
	data, _ := json.Marshal(j)
	if _, err := kv.Put(context.Background(), "job."+j.ID, data); err != nil {
		r.t.Fatal(err)
	}
}

// self is the test binary's absolute path: a job runs in another folder.
func self() string {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return exe
}
