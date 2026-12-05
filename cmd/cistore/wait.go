package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/efi0ng/agent-factory-tooling/internal/s3"
)

// pollEvery is the least gap between two polls of the bucket in one process (the bucket is not
// otherwise polled; this fallback is the one exception).
const pollEvery = 10 * time.Second

// hit is what a wait found: where the hash came from ("event": the written event serve relayed; "stored": the hash
// the bucket's object holds, from a HEAD) and the hash, empty when the object stores none.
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

// eventWaiter hears serve's written events. It subscribes first, then looks at the bucket once (a write made before
// the subscription is gone from the broker, which keeps no history), then waits for the event; after every
// reconnect it looks at the bucket again (an event sent while the connection was down is lost too). While the
// connection is down it also looks every recheck, so a broker that never comes back cannot stop a result from being
// found. When the broker cannot be reached at all it hands over to fallback.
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
	if h, found, err := check(ctx); found || err != nil {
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
		if h, found, err := check(ctx); found || err != nil {
			return h, found, err
		}
	}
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
		opts = append(opts, nats.UserInfo(creds.User, creds.Password), nats.Name("cistore-wait"), nats.Timeout(tokenLimit))
		return nats.Connect(cfg.Broker.URL, opts...)
	}
	return &eventWaiter{connect: connect, fallback: poll}, nil
}
