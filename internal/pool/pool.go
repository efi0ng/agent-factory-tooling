package pool

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// Options is the pool's outside world; the clock, the randomness and the log are injected so tests need no waiting.
type Options struct {
	Config    Config
	Providers []Provider // in the order they are tried when renting
	JS        jetstream.JetStream
	Now       func() time.Time
	Rand      io.Reader
	Log       *slog.Logger
	Records   string // a folder the pool hands each gone pod's record to as a file; none, no record is written
}

// Pool owns the pods and leases. All its state changes under one lock, and each is written to the bucket before the
// lock is let go, so two callers at once never get one pod, and a restart finds what was held. Calls to a provider
// (a rental, a removal, a marker) are made outside the lock.
type Pool struct {
	cfg       Config
	providers []Provider
	byName    map[string]Provider
	store     *store
	now       func() time.Time
	rand      io.Reader
	log       *slog.Logger
	records   string
	ctx       context.Context // rentals and writes stop with it
	wg        sync.WaitGroup  // rentals and in-flight service calls

	mu      sync.Mutex
	box     string
	pods    map[string]*pod
	leases  map[string]*lease // by the hash of the lease id
	waiters []*waiter         // arrival order

	health map[string]*health // by provider name
}

// Open makes the bucket on first use and loads what it holds.
func Open(ctx context.Context, o Options) (*Pool, error) {
	if err := o.Config.Validate(); err != nil {
		return nil, err
	}
	if len(o.Providers) == 0 {
		return nil, errors.New("no provider is configured")
	}
	p := &Pool{cfg: o.Config, providers: o.Providers, byName: map[string]Provider{}, now: o.Now, rand: o.Rand, log: o.Log, records: o.Records, ctx: ctx}
	if p.now == nil {
		p.now = time.Now
	}
	if p.rand == nil {
		p.rand = rand.Reader
	}
	if p.log == nil {
		p.log = slog.New(slog.DiscardHandler)
	}
	p.health = map[string]*health{}
	for _, prov := range o.Providers {
		p.byName[prov.Name()] = prov
		p.health[prov.Name()] = &health{}
	}
	var err error
	if p.store, err = openStore(ctx, o.JS); err != nil {
		return nil, err
	}
	st, err := p.store.load(ctx, p.rand)
	if err != nil {
		return nil, err
	}
	p.box, p.pods, p.leases = st.box, st.pods, st.leases
	for hash, l := range p.leases { // a held lease whose pod record is gone cannot be served
		if l.held() && p.pods[l.Pod] == nil {
			p.endLeaseLocked(hash, p.now())
		}
	}
	return p, nil
}

// Wait returns once every rental and service call in flight has finished.
func (p *Pool) Wait() { p.wg.Wait() }

func randomID(r io.Reader, n int) (string, error) {
	raw := make([]byte, n)
	if _, err := io.ReadFull(r, raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// hashID is the key of a lease: the bucket never holds an id, only this.
func hashID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])
}

func refuse(format string, args ...any) Reply {
	return Reply{V: ProtocolVersion, Error: fmt.Sprintf(format, args...)}
}

func versionError(v int) string {
	switch v {
	case ProtocolVersion:
		return ""
	case 0:
		return fmt.Sprintf("the request names no protocol version; this pool speaks version %d", ProtocolVersion)
	}
	return fmt.Sprintf("the request speaks protocol version %d; this pool speaks version %d", v, ProtocolVersion)
}

// The writes below log a failure and go on: the service's own state is what it answers from, the bucket is for a
// restart and for readers.
func (p *Pool) savePod(pd *pod) {
	if err := p.store.put(p.ctx, podPrefix+pd.Name, pd); err != nil {
		p.log.Error("cannot write a pod to the bucket", "pod", pd.Name, "err", err)
	}
}

func (p *Pool) saveLease(hash string, l *lease) {
	if err := p.store.put(p.ctx, leasePrefix+hash, l); err != nil {
		p.log.Error("cannot write a lease to the bucket", "pod", l.Pod, "err", err)
	}
}

func (p *Pool) dropKey(key string) {
	if err := p.store.del(p.ctx, key); err != nil {
		p.log.Error("cannot delete from the bucket", "key", key, "err", err)
	}
}

// ours is whether a provider's pod name is a review pod's: the pool removes such a pod it has no record of.
func (p *Pool) ours(name string) bool { return strings.HasPrefix(name, p.cfg.Prefix) }

// devName is whether a provider's pod name is a dev pod's.
func (p *Pool) devName(name string) bool {
	return p.cfg.Dev != nil && strings.HasPrefix(name, p.cfg.Dev.NamePrefix)
}
