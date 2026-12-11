package local

import (
	"context"
	"time"
)

// Read is the merged list from the service, or the last one sync kept, marked offline, when the service cannot be
// reached. It changes nothing.
func Read(ctx context.Context, bus Bus, store Store) (Merged, error) {
	sources, err := bus.List(ctx)
	if err == nil {
		return Merged{At: time.Now(), Sources: MergeSources(sources)}, nil
	}
	last, lerr := store.Listed()
	if lerr != nil {
		return Merged{}, lerr
	}
	return offline(last.Merged, err), nil
}
