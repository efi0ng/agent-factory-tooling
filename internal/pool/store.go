package pool

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// pod is a pool pod. It is written to the bucket once rented, so a restart of the service finds it again.
type pod struct {
	Name      string    `json:"name"`
	Provider  string    `json:"provider"`
	Machine   Machine   `json:"machine"`
	Started   time.Time `json:"started"`
	IdleSince time.Time `json:"idle_since"` // zero while leased
	Lease     string    `json:"lease"`      // hash of the holder's lease id; empty when unleased
	LastLease string    `json:"last_lease"` // the lease that left it idle: the idle time is charged to it

	// Removing marks a pod to be removed: never granted, and removed at the next list of its provider that answers.
	// It is saved, so a restart keeps it.
	Removing bool `json:"removing,omitempty"`

	// Kind is "dev" for a dev pod and CPU is a pod without a card. Found marks a dev pod the pool recorded from a
	// provider's list, not one it rented: it is never granted.
	Kind  string `json:"kind,omitempty"`
	CPU   bool   `json:"cpu,omitempty"`
	Found bool   `json:"found,omitempty"`
	// Pending marks a dev pod being rented, saved so a restart finds it: a record loaded still pending is marked for
	// removal (the pod may exist at the provider).
	Pending bool `json:"pending,omitempty"`

	// What the pod's record is made of (all optional, so an older saved entry loads). Ready is when it became reachable;
	// Listed is when its provider last listed it, saved at most once a minute: a pod that vanished ran to then. Reason is
	// why it ended, the first one known (saved, so a removal that fails and a restart keep it). Uses holds the leases it
	// has ended and settled, Tries the rentals that failed on the way to it.
	Ready  time.Time `json:"ready,omitzero"`
	Listed time.Time `json:"listed,omitzero"`
	Reason string    `json:"reason,omitempty"`
	Uses   []lease   `json:"uses,omitempty"`
	Tries  []Try     `json:"tries,omitempty"`

	ready     bool      // rented and reachable; a pod still being rented is in memory only
	busy      bool      // a removal is in flight
	listSaved time.Time // when Listed was last saved
}

func (p *pod) dev() bool { return p.Kind == KindDev }

func (p *pod) sort() Sort { return Sort{Dev: p.dev(), CPU: p.CPU} }

func (p *pod) status() string {
	switch {
	case !p.ready:
		return StatusStarting
	case p.Lease != "" || p.Found: // a found pod is somebody's session
		return StatusRunning
	}
	return StatusIdle
}

// lease is one holder's time on one pod. It is kept under the hash of its id, so the bucket never holds the id itself.
type lease struct {
	Plan      string    `json:"plan"`
	Branch    string    `json:"branch"`
	Run       string    `json:"run"`
	Pod       string    `json:"pod"`
	Granted   time.Time `json:"granted"`
	Expires   time.Time `json:"expires"`
	Released  time.Time `json:"released"`            // zero while held
	Price     float64   `json:"price"`               // dollars an hour of its pod
	Confirmed bool      `json:"confirmed,omitempty"` // a dev lease whose holder renewed once: it runs to the cap
	IdleCost  float64   `json:"idle_cost"`
	Origin    *Origin   `json:"origin,omitempty"`
	Ran       *Ran      `json:"ran,omitempty"`
	Trial     bool      `json:"trial,omitempty"`
}

func (l *lease) held() bool { return l.Released.IsZero() }

// The bucket's keys: pod.<name>, lease.<hash> and box.
const (
	podPrefix   = "pod."
	leasePrefix = "lease."
	boxKey      = "box"
)

type store struct{ kv jetstream.KeyValue }

func openStore(ctx context.Context, js jetstream.JetStream) (*store, error) {
	kv, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: Bucket})
	if err != nil {
		return nil, err
	}
	return &store{kv}, nil
}

func (s *store) put(ctx context.Context, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.kv.Put(ctx, key, data)
	return err
}

func (s *store) del(ctx context.Context, key string) error {
	err := s.kv.Delete(ctx, key)
	if errors.Is(err, jetstream.ErrKeyNotFound) {
		return nil
	}
	return err
}

// state is everything the bucket holds.
type state struct {
	box    string
	pods   map[string]*pod
	leases map[string]*lease
}

// load reads the bucket; a blank bucket (a new box) gets a new box id from r.
func (s *store) load(ctx context.Context, r io.Reader) (state, error) {
	st := state{pods: map[string]*pod{}, leases: map[string]*lease{}}
	keys, err := s.kv.Keys(ctx)
	if err != nil && !errors.Is(err, jetstream.ErrNoKeysFound) {
		return st, err
	}
	for _, key := range keys {
		entry, err := s.kv.Get(ctx, key)
		if errors.Is(err, jetstream.ErrKeyNotFound) {
			continue
		}
		if err != nil {
			return st, err
		}
		switch {
		case key == boxKey:
			st.box = string(entry.Value())
		case strings.HasPrefix(key, podPrefix):
			p := &pod{ready: true}
			if json.Unmarshal(entry.Value(), p) == nil {
				p.Removing = p.Removing || p.Pending
				p.Pending = false
				st.pods[p.Name] = p
			}
		case strings.HasPrefix(key, leasePrefix):
			l := &lease{}
			if json.Unmarshal(entry.Value(), l) == nil {
				st.leases[strings.TrimPrefix(key, leasePrefix)] = l
			}
		}
	}
	if st.box == "" {
		if st.box, err = randomID(r, 8); err != nil {
			return st, err
		}
		if _, err = s.kv.Put(ctx, boxKey, []byte(st.box)); err != nil {
			return st, err
		}
	}
	return st, nil
}
