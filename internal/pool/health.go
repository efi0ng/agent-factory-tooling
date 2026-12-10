package pool

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// providerWait is how long a provider gets to list its pods, and to remove one the pool removes by itself: a hanging
// provider must not use up the wait of a caller of the pool.
const providerWait = 10 * time.Second

// maxRetryWait is the longest wait before a failing provider is asked again.
const maxRetryWait = 120 * time.Second

// maxFails caps the count of failed lists in a row: past it the wait no longer grows.
const maxFails = 4

// health is what the pool knows of one provider from its lists. All of it is read and changed under the pool's lock.
type health struct {
	answered bool      // a list has answered
	fails    int       // failed lists in a row
	err      string    // the latest failure
	next     time.Time // when the provider is asked next; zero is now
}

// down is whether the pool stops using the provider: two failed lists in a row, or a failed list before any answered.
// One failure after an answer changes nothing.
func (h *health) down() bool { return h.fails >= 2 || (h.fails == 1 && !h.answered) }

// wait is the time to the next list: reconcileEvery, and after each failure double that, up to maxRetryWait.
func (h *health) wait() time.Duration {
	if h.fails == 0 {
		return reconcileEvery
	}
	return min(reconcileEvery<<(h.fails-1), maxRetryWait)
}

// downLocked is whether the provider is one the pool does not use. A pod still being rented has no provider: not down.
func (p *Pool) downLocked(provider string) bool {
	h := p.health[provider]
	return h != nil && h.down()
}

// recordLocked notes a provider's list (err nil when it answered) and logs a change of state, not each failure.
func (p *Pool) recordLocked(name string, err error) {
	h := p.health[name]
	was := h.down()
	if err == nil {
		h.answered, h.fails, h.err = true, 0, ""
	} else {
		h.fails, h.err = min(h.fails+1, maxFails), failureText(err)
	}
	h.next = p.now().Add(h.wait())
	switch {
	case h.down() && !was:
		p.log.Warn("a pod provider is down; the pool does not use it", "provider", name, "err", h.err)
	case !h.down() && was:
		p.log.Info("a pod provider answers again", "provider", name)
	}
}

func failureText(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf("no answer in %d s", int(providerWait.Seconds()))
	}
	return err.Error()
}

// failedLocked is the providers that are down, by name.
func (p *Pool) failedLocked() []FailedProvider {
	var out []FailedProvider
	for name, h := range p.health {
		if h.down() {
			out = append(out, FailedProvider{Provider: name, Error: h.err})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Provider < out[j].Provider })
	return out
}

// downNoteLocked is what a refusal adds so the caller sees an outage: "; down: a (why), b (why)", or nothing.
func (p *Pool) downNoteLocked() string {
	var parts []string
	for _, f := range p.failedLocked() {
		parts = append(parts, fmt.Sprintf("%s (%s)", f.Provider, f.Error))
	}
	if len(parts) == 0 {
		return ""
	}
	return "; down: " + strings.Join(parts, ", ")
}
