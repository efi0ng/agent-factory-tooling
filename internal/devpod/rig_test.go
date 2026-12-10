package devpod_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod"
	"github.com/efi0ng/agent-factory-tooling/internal/devpod/config"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// call is one command or upload a pod was given.
type call struct {
	role    devpod.Role
	command string // an upload's path is "upload " + path
	stdin   []byte
}

// fakePod answers each command by the handler; a nil handler answers success with no output.
type fakePod struct {
	mu    sync.Mutex
	calls []call
	on    func(c call) (rc int, out string, err error)
}

func (p *fakePod) record(c call) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, c)
}

func (p *fakePod) handle(c call) (int, string, error) {
	p.record(c)
	if p.on == nil {
		return 0, "", nil
	}
	return p.on(c)
}

type rolePod struct {
	p    *fakePod
	role devpod.Role
}

func (r rolePod) Exec(_ context.Context, command string, stdin []byte, out io.Writer) (int, error) {
	rc, text, err := r.p.handle(call{r.role, command, stdin})
	io.WriteString(out, text)
	return rc, err
}

func (r rolePod) Upload(_ context.Context, path string, data []byte) error {
	_, _, err := r.p.handle(call{r.role, "upload " + path, data})
	return err
}

func (p *fakePod) with(match func(c call) bool) []call {
	var out []call
	for _, c := range p.calls {
		if match(c) {
			out = append(out, c)
		}
	}
	return out
}

// fakePool grants the pod it is given and records what it is asked.
type fakePool struct {
	mu       sync.Mutex
	grant    pool.Reply
	renew    pool.Reply
	requests []pool.RequestIn
	renews   int
	releases []pool.LeaseIn
	release  pool.Reply
	relErr   error
	list     pool.ListReply
	listErr  error
}

func (f *fakePool) Request(_ context.Context, in pool.RequestIn) (pool.Reply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, in)
	return f.grant, nil
}

func (f *fakePool) Renew(context.Context, pool.LeaseIn) (pool.Reply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renews++
	return f.renew, nil
}

func (f *fakePool) Release(_ context.Context, in pool.LeaseIn) (pool.Reply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releases = append(f.releases, in)
	return f.release, f.relErr
}

func (f *fakePool) List(context.Context, pool.ListIn) (pool.ListReply, error) {
	return f.list, f.listErr
}

// memState is the records of pods, in memory.
type memState map[string]devpod.Access

func (m memState) Save(name string, a devpod.Access) error { m[name] = a; return nil }
func (m memState) Load(name string) (devpod.Access, bool)  { a, ok := m[name]; return a, ok }
func (m memState) Delete(name string)                      { delete(m, name) }

// clock never waits: a request that is not granted is not asked again in these tests.
type clock struct{}

func (clock) Now() time.Time                       { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) }
func (clock) After(time.Duration) <-chan time.Time { c := make(chan time.Time); close(c); return c }

const (
	guardedText = "alpha-beta-gamma"
	guardedFile = "/home/agent/.guarded/note"
	callerKey   = "ssh-ed25519 AAAAcaller caller"
)

type rig struct {
	pool  *fakePool
	pod   *fakePod
	state memState
	cfg   config.Config
}

func newRig() *rig {
	access := &pool.PodAccess{Name: "dev-pod-1", Provider: "runpod", Address: "203.0.113.5", Port: 22022, User: "root", HostKey: "ssh-ed25519 AAAAhost"}
	return &rig{
		pool: &fakePool{
			grant:   pool.Reply{OK: true, Lease: "lease-1", Pod: access, PricePerH: 0.14, Kind: pool.KindDev, CPU: true},
			renew:   pool.Reply{OK: true},
			release: pool.Reply{OK: true},
		},
		pod:   &fakePod{},
		state: memState{},
		cfg: config.Config{WorkUser: "agent", WaitMinutes: 10, IdleMinutes: 30, Repos: []string{"/home/agent/project"}, IdleIgnore: []string{"bash", "sshd"},
			SetupSeconds: 600, UpdateSeconds: 300,
			Commands: config.Commands{Setup: "setup-cmd", Update: map[string]string{"claude": "update-claude"}}},
	}
}

func (r *rig) deps() devpod.Deps {
	return devpod.Deps{Agent: r.pool, Monitor: r.pool, Clock: clock{}, State: r.state,
		Dial: func(role devpod.Role, _ devpod.Access) devpod.Pod { return rolePod{r.pod, role} }}
}

func (r *rig) up(ctx context.Context, secrets ...devpod.Secret) (devpod.Up, error) {
	return devpod.Bring(ctx, r.deps(), r.cfg, devpod.UpRequest{Plan: "p1", Harness: "claude", PublicKey: callerKey, Secrets: secrets})
}

func has(calls []call, role devpod.Role, substr string) bool {
	for _, c := range calls {
		if c.role == role && strings.Contains(c.command, substr) {
			return true
		}
	}
	return false
}

var errLost = errors.New("connection lost")
