// Package pooltest is what tests of the pool use: a fake provider, a clock they move by hand and an in-process
// nats-server. Only tests import it; no tool links the broker.
package pooltest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

// Clock is a clock that moves only when told to.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

func NewClock() *Clock { return &Clock{t: time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)} }

func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// Fake is a provider with no machines, called "fake" unless Label says otherwise. Hold, when set, makes Rent wait for it
// (after telling Entered), so a test decides when a rental ends. ListErr and RemoveErr make those calls fail.
type Fake struct {
	Label   string
	Price   float64
	Hold    chan struct{}
	Entered chan string

	mu         sync.Mutex
	pods       map[string]bool
	rented     []string
	removed    []string
	marks      map[string]time.Time
	RentErr    error
	MarkErr    error
	LeaveOnErr bool // a failed Rent leaves the pod it made, as a rental whose removal failed does
	// TriedFirst, when set, is a failed try inside Rent (another card) that the pool is told of before Rent goes on.
	TriedFirst error

	// NoDev makes the provider refuse to rent a dev or a CPU pod, as Vast.ai does. Sorts is the sort of each pod rented.
	NoDev bool
	sorts []pool.Sort
	found map[string]time.Time // when each pod added with AddDev was rented

	ListErr    error
	RemoveErr  error
	lists      int
	listWait   time.Duration
	removeWait time.Duration
}

// NewFake is a provider whose pods cost price an hour.
func NewFake(price float64) *Fake {
	return &Fake{Price: price, pods: map[string]bool{}, marks: map[string]time.Time{}}
}

func (f *Fake) Name() string {
	if f.Label != "" {
		return f.Label
	}
	return "fake"
}

// Rents is false for a dev or CPU pod when NoDev is set.
func (f *Fake) Rents(s pool.Sort) bool { return !f.NoDev || (!s.Dev && !s.CPU) }

func (f *Fake) Rent(ctx context.Context, name string, s pool.Sort) (pool.Machine, error) {
	if f.Entered != nil {
		f.Entered <- name
	}
	if f.Hold != nil {
		select {
		case <-f.Hold:
		case <-ctx.Done():
			return pool.Machine{}, ctx.Err()
		}
	}
	if f.TriedFirst != nil {
		pool.NoteTry(ctx, f.Name(), f.TriedFirst)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.RentErr != nil {
		if f.LeaveOnErr {
			f.pods[name] = true
		}
		return pool.Machine{}, f.RentErr
	}
	f.pods[name] = true
	f.rented = append(f.rented, name)
	f.sorts = append(f.sorts, s)
	return pool.Machine{Address: "192.0.2." + fmt.Sprint(len(f.rented)), Port: 22, User: "root",
		HostKey: "ssh-ed25519 AAAAfakehostkey", PricePerHour: f.Price}, nil
}

// Add puts a pod in the provider that the pool did not rent (an unknown or a foreign one).
func (f *Fake) Add(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pods[name] = true
}

// AddDev puts a dev pod in the provider that was rented at that time and that the pool has no record of.
func (f *Fake) AddDev(name string, rented time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pods[name] = true
	if f.found == nil {
		f.found = map[string]time.Time{}
	}
	f.found[name] = rented
}

// Inspect gives a pod added with AddDev its rental time and an address.
func (f *Fake) Inspect(_ context.Context, name string) (pool.Machine, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.pods[name] {
		return pool.Machine{}, time.Time{}, errors.New("no such pod")
	}
	return pool.Machine{Address: "198.51.100.7", Port: 2222, User: "root", HostKey: "ssh-ed25519 AAAAfound", PricePerHour: f.Price}, f.found[name], nil
}

// SortsRented is the sort of each pod rented, in order.
func (f *Fake) SortsRented() []pool.Sort {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]pool.Sort(nil), f.sorts...)
}

// List shows every pod, ours or not: the pool itself keeps to its prefix.
func (f *Fake) List(ctx context.Context) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists++
	f.listWait = within(ctx)
	if f.ListErr != nil {
		return nil, f.ListErr
	}
	names := make([]string, 0, len(f.pods))
	for name := range f.pods {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

func (f *Fake) Remove(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removeWait = within(ctx)
	if f.RemoveErr != nil {
		return f.RemoveErr
	}
	if !f.pods[name] {
		return errors.New("no such pod")
	}
	delete(f.pods, name)
	f.removed = append(f.removed, name)
	return nil
}

func (f *Fake) Mark(_ context.Context, name string, _ pool.Machine, expires time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.MarkErr != nil {
		return f.MarkErr
	}
	f.marks[name] = expires
	return nil
}

func (f *Fake) Unmark(_ context.Context, name string, _ pool.Machine) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.marks, name)
	return nil
}

// within is the time left to the context's deadline; 0 when it has none.
func within(ctx context.Context) time.Duration {
	if d, ok := ctx.Deadline(); ok {
		return time.Until(d)
	}
	return 0
}

// Lists is how many times the provider was asked to list.
func (f *Fake) Lists() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

// Waits is the time the last list and the last removal were given (0: no deadline), for a test of the pool's limits.
func (f *Fake) Waits() (list, remove time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listWait, f.removeWait
}

// Rented is how many pods were rented.
func (f *Fake) Rented() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rented)
}

// Removed is the names removed, in order.
func (f *Fake) Removed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.removed...)
}

// Has is whether the provider still has the pod.
func (f *Fake) Has(name string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.pods[name]
}

// MarkOf is the expiry the pod's lease marker carries, and whether it has one.
func (f *Fake) MarkOf(name string) (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.marks[name]
	return t, ok
}

// Server starts an in-process nats-server with JetStream on a free port; with configFile it takes that file's
// settings (the file picks the folder and the port).
func Server(t testing.TB, configFile string) *server.Server {
	t.Helper()
	opts := &server.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(), NoLog: true, NoSigs: true}
	if configFile != "" {
		var err error
		if opts, err = server.ProcessConfigFile(configFile); err != nil {
			t.Fatal(err)
		}
		opts.NoLog, opts.NoSigs = true, true
	}
	s, err := server.NewServer(opts)
	if err != nil {
		t.Fatal(err)
	}
	go s.Start()
	if !s.ReadyForConnections(10 * time.Second) {
		t.Fatal("the in-process broker did not start")
	}
	t.Cleanup(s.Shutdown)
	// A listener on another interface makes Windows Firewall prompt for every new test binary.
	if addr, ok := s.Addr().(*net.TCPAddr); !ok || !addr.IP.IsLoopback() {
		t.Fatalf("the in-process broker listens on %v; test brokers must listen on loopback", s.Addr())
	}
	return s
}

// Connect connects to s and closes the connection with the test.
func Connect(t testing.TB, s *server.Server, opts ...nats.Option) *nats.Conn {
	t.Helper()
	nc, err := nats.Connect(s.ClientURL(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nc.Close)
	return nc
}
