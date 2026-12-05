package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/s3"
)

// pollEvery is the least gap between two polls of the bucket in one process (the bucket is not
// otherwise polled; this fallback is the one exception).
const pollEvery = 10 * time.Second

// Waiter waits for a key: true when it exists, false when the timeout passes first. Polling is the fallback; an
// event-driven waiter is another implementation that falls back to this one.
type Waiter interface {
	Wait(ctx context.Context, key string, timeout time.Duration, exists func(context.Context) (bool, error)) (bool, error)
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

func (w *pollWaiter) Wait(ctx context.Context, _ string, timeout time.Duration, exists func(context.Context) (bool, error)) (bool, error) {
	deadline := w.clock.Now().Add(timeout)
	w.mu.Lock()
	defer w.mu.Unlock()
	for {
		if !w.last.IsZero() {
			if next := w.last.Add(pollEvery); next.After(w.clock.Now()) {
				if next.After(deadline) {
					return false, w.clock.Sleep(ctx, deadline.Sub(w.clock.Now()))
				}
				if err := w.clock.Sleep(ctx, next.Sub(w.clock.Now())); err != nil {
					return false, err
				}
			}
		}
		w.last = w.clock.Now()
		found, err := exists(ctx)
		if found || err != nil {
			return found, err
		}
		if !w.clock.Now().Before(deadline) {
			return false, nil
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
	cl, err := a.open(c)
	if err != nil {
		return err
	}
	key := pos[0]
	timeout := time.Duration(*seconds) * time.Second
	ctx, cancel := context.WithTimeout(context.Background(), timeout+callLimit)
	defer cancel()
	found, err := a.waiter.Wait(ctx, key, timeout, func(ctx context.Context) (bool, error) {
		callCtx, cancel := context.WithTimeout(ctx, callLimit)
		defer cancel()
		_, err := cl.Head(callCtx, key)
		if errors.Is(err, s3.ErrNotFound) {
			return false, nil
		}
		return err == nil, err
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("wait %s: not there after %d s", key, *seconds)
	}
	fmt.Fprintln(a.out, "found "+key)
	return nil
}
