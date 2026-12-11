package pool_test

import (
	"bytes"
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// lockedBuffer is a log sink that tests read while the pool writes.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// price is what the fake's pods cost an hour: 1.20, so a minute is 2 cents.
const price = 1.2

var testConfig = pool.Config{Prefix: "pool-", MaxPods: 2, LeaseMinutes: 25, IdleMinutes: 5, BackstopMinutes: 15}

// rig is a pool on an in-process broker with two fake providers (fake, tried first, and other) and a clock moved by hand.
type rig struct {
	t     *testing.T
	ctx   context.Context
	pool  *pool.Pool
	fake  *pooltest.Fake
	other *pooltest.Fake
	clock *pooltest.Clock
	nc    *nats.Conn
	js    jetstream.JetStream
	logs  *lockedBuffer
	// records is the folder the pool hands its records to.
	records string
}

func newRig(t *testing.T, cfg pool.Config) *rig {
	t.Helper()
	srv := pooltest.Server(t, "")
	nc := pooltest.Connect(t, srv)
	js, err := jetstream.New(nc)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, fake: pooltest.NewFake(price), other: pooltest.NewFake(price), clock: pooltest.NewClock(), nc: nc, js: js, logs: &lockedBuffer{}, records: t.TempDir()}
	r.other.Label = "other"
	r.open(cfg)
	return r
}

// open starts a pool on the rig's bucket: the first, or a restart of the service.
func (r *rig) open(cfg pool.Config) {
	r.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	p, err := pool.Open(ctx, pool.Options{Config: cfg, Providers: []pool.Provider{r.fake, r.other}, JS: r.js, Now: r.clock.Now, Records: r.records,
		Log: slog.New(slog.NewTextHandler(r.logs, nil))})
	if err != nil {
		cancel()
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { cancel(); p.Wait() })
	r.ctx, r.pool = ctx, p
}

func (r *rig) request(plan string) pool.Reply {
	r.t.Helper()
	return r.pool.Request(r.ctx, pool.RequestIn{V: pool.ProtocolVersion, Plan: plan, Branch: "work-" + plan, Run: "run-" + plan, WaitS: 60})
}

func (r *rig) lease(id string) pool.LeaseIn { return pool.LeaseIn{V: pool.ProtocolVersion, Lease: id} }

func (r *rig) release(id string) pool.Reply { return r.pool.Release(r.ctx, r.lease(id)) }

// podOf is the listing's pod of that name.
func (r *rig) podOf(name string) (pool.PodView, bool) {
	for _, v := range r.pool.List(pool.ListIn{V: pool.ProtocolVersion}).Pods {
		if v.Name == name {
			return v, true
		}
	}
	return pool.PodView{}, false
}
