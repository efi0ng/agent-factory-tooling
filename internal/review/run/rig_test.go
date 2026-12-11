package run_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/result"
	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
)

const (
	head       = "0123456789abcdef0123456789abcdef01234567"
	podPrice   = 0.6
	sentinel   = "sk-SENTINEL-model-key-0001"
	deploySent = "SENTINEL-deploy-key-0002"
)

// clock moves only when told to; every After is announced on Registered, so a test advances only after the run waits.
type clock struct {
	mu         sync.Mutex
	now        time.Time
	timers     []timer
	Registered chan struct{}
}

type timer struct {
	at time.Time
	ch chan time.Time
}

func newClock() *clock {
	return &clock{now: time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC), Registered: make(chan struct{}, 64)}
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, timer{c.now.Add(d), ch})
	c.mu.Unlock()
	c.Registered <- struct{}{}
	return ch
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	kept := c.timers[:0]
	for _, t := range c.timers {
		if t.at.After(c.now) {
			kept = append(kept, t)
		} else {
			t.ch <- c.now
		}
	}
	c.timers = kept
}

// fakePool grants one pod at podPrice, counts renewals and releases and reports the lease's cost by the fake clock.
type fakePool struct {
	mu          sync.Mutex
	clock       *clock
	requests    []pool.RequestIn
	renews      int
	releases    int
	grantedAt   time.Time
	refuse      bool // refuse renewals
	noPod       bool
	full        bool // the "no pod" carries the pool's full mark
	down        bool // the pool does not answer
	releaseErr  error
	noPodRounds int          // the first this many requests get "no pod"
	deadlines   []bool       // whether each request came with a deadline
	hang        bool         // Request waits for its context to end
	onRequest   func(n int)  // called with the request's number, before it is answered
	removed     bool         // the last release asked for the pod's removal
	released    pool.LeaseIn // the last release
}

func (p *fakePool) Request(ctx context.Context, in pool.RequestIn) (pool.Reply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = append(p.requests, in)
	_, hasDeadline := ctx.Deadline()
	p.deadlines = append(p.deadlines, hasDeadline)
	if p.onRequest != nil {
		p.onRequest(len(p.requests))
	}
	if p.hang {
		p.mu.Unlock()
		<-ctx.Done()
		p.mu.Lock()
		return pool.Reply{}, ctx.Err()
	}
	if p.down {
		return pool.Reply{}, errors.New("the pool did not answer")
	}
	if p.noPod || len(p.requests) <= p.noPodRounds {
		p.clock.Advance(time.Duration(in.WaitS) * time.Second) // the pool answers "no pod" after the wait it was given
		return pool.Reply{V: 1, NoPod: true, Full: p.full, Error: "no pod"}, nil
	}
	p.grantedAt = p.clock.Now()
	return pool.Reply{V: 1, OK: true, Lease: "lease-1", PricePerH: podPrice,
		Pod: &pool.PodAccess{Name: "pool-1", Address: "192.0.2.1", Port: 22, User: "root", HostKey: "ssh-ed25519 AAAA"}}, nil
}

func (p *fakePool) cost() *pool.Cost {
	own := podPrice * p.clock.Now().Sub(p.grantedAt).Hours()
	if own == 0 {
		own = 0.07 // a run that took no fake time still cost something
	}
	return &pool.Cost{Own: own, Total: own, IdleBound: 0.05}
}

func (p *fakePool) Renew(_ context.Context, in pool.LeaseIn) (pool.Reply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if in.Lease != "lease-1" || p.refuse {
		return pool.Reply{V: 1, Error: "no such lease"}, nil
	}
	p.renews++
	return pool.Reply{V: 1, OK: true, Cost: p.cost()}, nil
}

func (p *fakePool) Release(_ context.Context, in pool.LeaseIn) (pool.Reply, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.releases++
	p.removed = in.Remove
	p.released = in
	if p.releaseErr != nil {
		return pool.Reply{}, p.releaseErr
	}
	return pool.Reply{V: 1, OK: true, Cost: p.cost()}, nil
}

func (p *fakePool) Releases() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.releases
}

func (p *fakePool) Renews() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.renews
}

// fakePod records every command and upload and answers by the kind of command it recognises in the line.
type fakePod struct {
	mu      sync.Mutex
	cmds    []string
	stdins  []string
	uploads map[string]string
	on      map[string]func(ctx context.Context, out io.Writer) (int, error)
	record  map[string][]byte
	rawTar  []byte // sent instead of the record's tar when set
	killed  chan struct{}
	prints  int // fingerprint calls
	edit    bool
}

func kindOf(cmd string) string {
	switch {
	case strings.Contains(cmd, "tar -cf -"):
		return "fetch"
	case strings.Contains(cmd, "kill -TERM"):
		return "kill"
	case strings.Contains(cmd, "sha1sum"):
		return "fingerprint"
	case strings.Contains(cmd, "SETUP-CMD"):
		return "setup"
	case strings.Contains(cmd, "INSTALL-CMD"):
		return "install"
	case strings.Contains(cmd, "AFTER-CMD"):
		return "after"
	case strings.Contains(cmd, "REPORT-CMD"):
		return "report"
	case strings.Contains(cmd, "TEST-CMD"):
		return "tests"
	case strings.Contains(cmd, "HARNESS-CMD") && strings.Contains(cmd, "triage-input.md"):
		return "triage"
	case strings.Contains(cmd, "HARNESS-CMD"):
		return "writer"
	}
	return "other"
}

func (f *fakePod) Exec(ctx context.Context, command string, stdin []byte, out io.Writer) (int, error) {
	kind := kindOf(command)
	f.mu.Lock()
	f.cmds = append(f.cmds, command)
	f.stdins = append(f.stdins, string(stdin))
	handler := f.on[kind]
	f.mu.Unlock()
	if handler != nil {
		return handler(ctx, out)
	}
	switch kind {
	case "tests":
		fmt.Fprint(out, "=== 2 passed in 1.00s ===\n")
	case "kill":
		select {
		case <-f.killed:
		default:
			close(f.killed)
		}
	case "fingerprint":
		f.mu.Lock()
		f.prints++
		n := f.prints
		f.mu.Unlock()
		if f.edit && n > 1 {
			fmt.Fprint(out, "changed\n")
		} else {
			fmt.Fprint(out, "same\n")
		}
	case "fetch":
		if f.rawTar != nil {
			_, _ = out.Write(f.rawTar)
		} else {
			_, _ = out.Write(tarOf(f.record))
		}
	}
	return 0, nil
}

func (f *fakePod) Upload(_ context.Context, path string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uploads[path] = string(data)
	return nil
}

func (f *fakePod) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.cmds {
		if kindOf(c) == kind {
			n++
		}
	}
	return n
}

func tarOf(files map[string][]byte) []byte {
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for name, data := range files {
		_ = w.WriteHeader(&tar.Header{Name: "./" + name, Mode: 0o600, Size: int64(len(data)), Typeflag: tar.TypeReg})
		_, _ = w.Write(data)
	}
	_ = w.Close()
	return b.Bytes()
}

type publisher struct {
	mu      sync.Mutex
	before  func() // called first in every publish
	folders []string
	files   []map[string][]byte
}

func (p *publisher) Publish(_ context.Context, folder string, files map[string][]byte, _ string) error {
	if p.before != nil {
		p.before()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.folders = append(p.folders, folder)
	p.files = append(p.files, files)
	return nil
}

// rig is one run's world.
type rig struct {
	t      *testing.T
	clock  *clock
	pool   *fakePool
	pod    *fakePod
	pub    *publisher
	job    run.Job
	said   []string
	saidMu sync.Mutex
}

func testConfig() config.Config {
	return config.Config{Model: "model-1", ModelKeyEnv: "MODEL_KEY", DeployKeyEnv: "DEPLOY_KEY", WaitMinutes: 20, RenewMinutes: 5,
		ModelCapUSD: 2, PodCapUSD: 0.5, WorkDir: "/work/review", CatchDir: "test/catch", BaseBranch: "main", SSHKeyFile: "k", Pool: config.Pool{URL: "u", CredentialsFile: "c"},
		Git:      config.Git{RepoURL: "git@example.com:o/r.git", RecordRef: "records", RecordFolder: "review", AuthorName: "a", AuthorEmail: "a@example.com"},
		Commands: config.Commands{Setup: "SETUP-CMD", Install: "INSTALL-CMD", Check: "CHECK-CMD", Run: "HARNESS-CMD", Report: "REPORT-CMD", Test: "TEST-CMD"},
		Limits:   config.Limits{SetupS: 600, InstallS: 300, HarnessS: 600, TestS: 120, TriageS: 300}}
}

func newRig(t *testing.T) *rig {
	t.Helper()
	c := newClock()
	r := &rig{t: t, clock: c, pool: &fakePool{clock: c}, pub: &publisher{},
		pod: &fakePod{uploads: map[string]string{}, on: map[string]func(context.Context, io.Writer) (int, error){}, killed: make(chan struct{}),
			record: map[string][]byte{"harness.txt": []byte("harness 1.2.3\nnode v24\n"), "pytest.out": []byte("x")}}}
	r.job = run.Job{Config: testConfig(), Plan: "demo-plan", Branch: "wip/demo-plan", Head: head, Prompt: "REVIEW PROMPT", TriagePrompt: "TRIAGE PROMPT",
		ModelKey: sentinel, DeployKey: deploySent, ResultPath: filepath.Join(t.TempDir(), "review-0123456.json")}
	return r
}

func (r *rig) deps() run.Deps {
	return run.Deps{Pool: r.pool, Dial: func(pool.PodAccess) run.Pod { return r.pod }, Publisher: r.pub, Clock: r.clock,
		Say: func(s string) { r.saidMu.Lock(); r.said = append(r.said, s); r.saidMu.Unlock() }}
}

func (r *rig) run() (int, result.Result) {
	r.t.Helper()
	code := run.Run(context.Background(), r.deps(), r.job)
	return code, r.result()
}

func (r *rig) result() result.Result {
	r.t.Helper()
	data, err := os.ReadFile(r.job.ResultPath)
	if err != nil {
		r.t.Fatalf("no result file: %v", err)
	}
	var res result.Result
	if err := json.Unmarshal(data, &res); err != nil {
		r.t.Fatal(err)
	}
	return res
}

func (r *rig) output() string {
	r.saidMu.Lock()
	defer r.saidMu.Unlock()
	return strings.Join(r.said, "\n")
}

// message is a PI stream line that ends an assistant message at a price.
func message(cost float64, tokens int) string {
	return fmt.Sprintf(`{"type":"message_end","message":{"role":"assistant","usage":{"input":%d,"output":5,"cacheRead":0,"cacheWrite":0,"cost":{"total":%g}}}}`+"\n", tokens, cost)
}

func writes(lines ...string) func(context.Context, io.Writer) (int, error) {
	return func(_ context.Context, out io.Writer) (int, error) {
		for _, l := range lines {
			fmt.Fprint(out, l)
		}
		return 0, nil
	}
}

func exits(rc int, text string) func(context.Context, io.Writer) (int, error) {
	return func(_ context.Context, out io.Writer) (int, error) { fmt.Fprint(out, text); return rc, nil }
}
