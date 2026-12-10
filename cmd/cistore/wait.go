package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/efi0ng/agent-factory-tooling/internal/jobtoken"
	"github.com/efi0ng/agent-factory-tooling/internal/s3"
)

// pollEvery is the least gap between two polls of the bucket in one process (the bucket is not
// otherwise polled; this fallback is the one exception).
const pollEvery = 10 * time.Second

// hit is what a wait found: where the hash came from ("event": a written event serve relayed, live or from its record
// of the key; "stored": the hash the bucket's object holds, from a HEAD, when serve has no event for it) and the hash, empty when the object stores none.
type hit struct{ source, sha string }

// checkFunc looks at the bucket once.
type checkFunc func(ctx context.Context) (hit, bool, error)

// Waiter waits for a key: true when it exists, false when the timeout passes first. Polling is the fallback; the
// event waiter falls back to it only when the broker cannot be reached.
type Waiter interface {
	Wait(ctx context.Context, key string, timeout time.Duration, check checkFunc) (hit, bool, error)
}

type clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// pollWaiter is the process's one funnel to the bucket for waiting: it holds the lock while it sleeps and polls, so
// however many waits run at once the process polls at most once per pollEvery.
type pollWaiter struct {
	clock clock
	mu    sync.Mutex
	last  time.Time
}

func newPollWaiter(c clock) *pollWaiter { return &pollWaiter{clock: c} }

func (w *pollWaiter) Wait(ctx context.Context, _ string, timeout time.Duration, check checkFunc) (hit, bool, error) {
	deadline := w.clock.Now().Add(timeout)
	w.mu.Lock()
	defer w.mu.Unlock()
	for {
		if !w.last.IsZero() {
			if next := w.last.Add(pollEvery); next.After(w.clock.Now()) {
				if next.After(deadline) {
					return hit{}, false, w.clock.Sleep(ctx, deadline.Sub(w.clock.Now()))
				}
				if err := w.clock.Sleep(ctx, next.Sub(w.clock.Now())); err != nil {
					return hit{}, false, err
				}
			}
		}
		w.last = w.clock.Now()
		h, found, err := check(ctx)
		if found || err != nil {
			return h, found, err
		}
		if !w.clock.Now().Before(deadline) {
			return hit{}, false, nil
		}
	}
}

// eventWaiter hears serve's written events. It subscribes first, then asks serve's record of the key (a write made
// before the subscription is gone from the broker, which keeps no history; serve keeps the last event per key) and
// looks at the bucket once, then waits for the event; after every reconnect it asks and looks again (an event sent
// while the connection was down is lost too). While the connection is down it also looks at the bucket every
// recheck, so a broker that never comes back cannot stop a result from being found. When the broker cannot be reached at all it hands over to fallback.
type eventWaiter struct {
	connect  func(opts ...nats.Option) (*nats.Conn, error)
	fallback Waiter
	recheck  time.Duration // zero: pollEvery
}

func (w *eventWaiter) Wait(ctx context.Context, key string, timeout time.Duration, check checkFunc) (hit, bool, error) {
	reconnected := make(chan struct{}, 1)
	nc, err := w.connect(nats.MaxReconnects(-1), nats.ReconnectWait(500*time.Millisecond),
		nats.ReconnectHandler(func(*nats.Conn) {
			select {
			case reconnected <- struct{}{}:
			default:
			}
		}))
	if err != nil {
		return w.fallback.Wait(ctx, key, timeout, check)
	}
	defer nc.Close()
	events := make(chan *nats.Msg, 16)
	sub, err := nc.ChanSubscribe(writtenSubject(key), events)
	if err == nil {
		err = nc.Flush()
	}
	if err != nil {
		return w.fallback.Wait(ctx, key, timeout, check)
	}
	defer sub.Unsubscribe()
	// probe asks serve's record of the key, then the bucket: a hash that serve relayed is the only trusted one.
	probe := func() (hit, bool, error) {
		if nc.IsConnected() {
			if h, found := lookup(nc, key); found {
				return h, true, nil
			}
		}
		return check(ctx)
	}
	if h, found, err := probe(); found || err != nil {
		return h, found, err
	}
	every := w.recheck
	if every == 0 {
		every = pollEvery
	}
	tick := time.NewTicker(every)
	defer tick.Stop()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case msg := <-events:
			var ev writtenEvent
			if json.Unmarshal(msg.Data, &ev) == nil && ev.Key == key && validSHA256(ev.SHA256) {
				return hit{"event", ev.SHA256}, true, nil
			}
		case <-reconnected:
		case <-tick.C:
			if nc.IsConnected() {
				continue
			}
		case <-deadline.C:
			return hit{}, false, nil
		case <-ctx.Done():
			return hit{}, false, ctx.Err()
		}
		if h, found, err := probe(); found || err != nil {
			return h, found, err
		}
	}
}

// lookupLimit is how long serve gets to answer a lookup.
const lookupLimit = 5 * time.Second

// lookup asks serve for the last written event it relayed for key.
func lookup(nc *nats.Conn, key string) (hit, bool) {
	data, _ := json.Marshal(keyRequest{Key: key})
	msg, err := nc.Request(subjectLookup, data, lookupLimit)
	var r reply
	if err != nil || json.Unmarshal(msg.Data, &r) != nil || !r.OK || !validSHA256(r.SHA256) {
		return hit{}, false
	}
	return hit{"event", r.SHA256}, true
}

func (a *app) wait(args []string) error {
	fs, c := newFlags("wait")
	seconds := fs.Int("timeout", 0, "")
	pos, err := parse(fs, args, 1, 0)
	if err != nil {
		return err
	}
	if *seconds < 1 {
		return usageErr("wait: --timeout is a number of seconds, at least 1")
	}
	cfg, err := loadConfig(c.config)
	if err != nil {
		return err
	}
	cl, err := a.openWith(c, cfg)
	if err != nil {
		return err
	}
	waiter, err := a.waiterFor(cfg)
	if err != nil {
		return err
	}
	key := pos[0]
	timeout := time.Duration(*seconds) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), timeout+callLimit)
	defer cancel()
	h, found, err := waiter.Wait(ctx, key, timeout, func(ctx context.Context) (hit, bool, error) {
		callCtx, cancel := context.WithTimeout(ctx, callLimit)
		defer cancel()
		obj, err := cl.Head(callCtx, key)
		if errors.Is(err, s3.ErrNotFound) {
			return hit{}, false, nil
		}
		return hit{"stored", obj.SHA256}, err == nil, err
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("wait %s: not there after %d s", key, *seconds)
	}
	if h.sha == "" {
		h.sha = "-"
	}
	fmt.Fprintln(a.out, h.source+" "+h.sha)
	return nil
}

// waiterFor is the injected waiter, else the event wait when the config names a broker and the driver login, else
// polling.
func (a *app) waiterFor(cfg config) (Waiter, error) {
	if a.waiter != nil {
		return a.waiter, nil
	}
	poll := newPollWaiter(realClock{})
	if cfg.Broker.URL == "" {
		return poll, nil
	}
	creds, err := a.readLogin(cfg.Broker.DriverCredentials)
	if err != nil {
		return nil, err
	}
	connect := func(opts ...nats.Option) (*nats.Conn, error) {
		opts = append(opts, nats.UserInfo(creds.User, creds.Password), nats.Name("cistore-wait"), nats.Timeout(jobtoken.Limit))
		return nats.Connect(cfg.Broker.URL, opts...)
	}
	return &eventWaiter{connect: connect, fallback: poll}, nil
}
