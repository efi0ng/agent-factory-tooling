package provider

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/watchdog"
)

// tries is how many offers one rental may use before it gives up: each is a pod that is paid for until removed.
const tries = 3

// Rental is a provider as the pool's Provider.
type Rental struct {
	API    API
	SSH    *podssh.Client
	Prefix string
	Config pool.Rental
	Idle   time.Duration // the pod's watchdog removes it this long without a lease
	Log    *slog.Logger

	// CPU and Dev are the pool file's tables, nil without them: a CPU pod or a dev pod is then not rented.
	CPU *pool.CPU
	Dev *pool.Dev

	// Timeouts and the pause between looks; the owner's rulings for the pods, a test shortens them.
	StartTimeout time.Duration // a pod not running after this is removed
	ReadyTimeout time.Duration // a pod not reachable this long after it runs is removed
	Poll         time.Duration
}

// New is a rental with the pool's usual timings.
func New(api API, ssh *podssh.Client, prefix string, cfg pool.Rental, idle time.Duration, log *slog.Logger) *Rental {
	return &Rental{API: api, SSH: ssh, Prefix: prefix, Config: cfg, Idle: idle, Log: log,
		StartTimeout: 5 * time.Minute, ReadyTimeout: 2 * time.Minute, Poll: 5 * time.Second}
}

func (r *Rental) Name() string { return r.API.Name() }

func (r *Rental) want(cards []string) Want {
	return Want{Cards: cards, MinVCPUs: r.Config.MinVCPUs, MinRAMGB: r.Config.MinRAMGB, MinCUDA: r.Config.MinCUDA}
}

// Rent rents the cheapest allowed card (or CPU flavour) that fits the price cap, tries the next when a pod does not come
// up, and removes every pod it made and did not hand over. An error wraps pool.ErrPodLeft when a pod it made could not
// be removed.
func (r *Rental) Rent(ctx context.Context, name string, s pool.Sort) (pool.Machine, error) {
	pl, err := r.planFor(s)
	if err != nil {
		return pool.Machine{}, err
	}
	if !strings.HasPrefix(name, pl.prefix) {
		return pool.Machine{}, fmt.Errorf("%q does not start with the prefix of its sort of pod", name)
	}
	offers, err := r.offers(ctx, pl.want)
	if err != nil {
		return pool.Machine{}, err
	}
	var usable []Offer
	for _, o := range offers {
		if slices.Contains(pl.want.Cards, o.Card) && Fits(o.Price, pl.maxPrice) {
			usable = append(usable, o)
		}
	}
	slices.SortStableFunc(usable, func(a, b Offer) int { return cmpFloat(a.Price, b.Price) })
	if len(usable) == 0 {
		return pool.Machine{}, errors.New("no allowed card is on offer at or under the price cap")
	}
	var last error
	left := false
	for _, o := range usable[:min(tries, len(usable))] {
		m, err := r.rentOne(ctx, name, o, pl)
		if err == nil {
			return m, nil
		}
		if ctx.Err() != nil {
			return pool.Machine{}, errors.Join(ctx.Err(), leftIf(left || errors.Is(err, pool.ErrPodLeft)))
		}
		last, left = err, left || errors.Is(err, pool.ErrPodLeft)
		r.Log.Warn("a pod did not come up; trying the next card", "provider", r.Name(), "card", o.Card, "err", err)
	}
	return pool.Machine{}, errors.Join(last, leftIf(left))
}

func leftIf(left bool) error {
	if left {
		return pool.ErrPodLeft
	}
	return nil
}

func (r *Rental) offers(ctx context.Context, w Want) ([]Offer, error) {
	if w.CPU {
		return r.API.(CPUAPI).CPUOffers(ctx, w)
	}
	return r.API.Offers(ctx, w)
}

func cmpFloat(a, b float64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// cards are the cards this provider may rent: the endpoint's list.
func (r *Rental) cards() []string {
	for _, e := range r.Config.Providers {
		if e.Name == r.API.Name() {
			return e.Cards
		}
	}
	return nil
}

func (r *Rental) rentOne(ctx context.Context, name string, o Offer, pl plan) (m pool.Machine, err error) {
	keys := append([]string{r.SSH.PublicKey()}, r.Config.PublicKeys...)
	id, err := r.API.Create(ctx, o, Spec{Name: name, Image: pl.image, DiskGB: pl.disk, Want: pl.want, Registry: pl.registry,
		PublicKeys: keys, Boot: watchdog.Boot(r.API.OwnSSH()), KeysB64: watchdog.EncodeKeys(keys)})
	if err != nil {
		return m, err
	}
	created := time.Now()
	defer func() {
		if err == nil {
			return
		}
		gone, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute) // also when ctx is what ended it
		defer cancel()
		if rerr := r.API.Remove(gone, id); rerr != nil {
			r.Log.Error("cannot remove a pod that did not come up", "provider", r.Name(), "pod", name, "err", rerr)
			err = errors.Join(err, pool.ErrPodLeft)
		}
	}()
	found, err := r.waitRunning(ctx, id, o)
	if err != nil {
		return m, err
	}
	if !Fits(found.Price, pl.maxPrice) {
		return m, fmt.Errorf("the pod costs %.2f an hour, above the cap", found.Price)
	}
	target := found.Target
	hostKey, err := r.waitReachable(ctx, target)
	if err != nil {
		return m, err
	}
	m = pool.Machine{Address: target.Address, Port: target.Port, User: target.User, HostKey: hostKey, PricePerHour: found.Price}
	script := watchdog.Script(r.API.SelfRemoval())
	remaining := pl.cap - time.Since(created)
	if _, err := r.SSH.Run(ctx, target, hostKey, watchdog.InstallCommand(pl.idle, remaining), []byte(script)); err != nil {
		return m, fmt.Errorf("cannot put the watchdog on the pod: %w", err)
	}
	return m, nil
}

// waitRunning polls until the provider says the pod runs with an SSH port.
func (r *Rental) waitRunning(ctx context.Context, id string, o Offer) (*Found, error) {
	ctx, cancel := context.WithTimeout(ctx, r.StartTimeout)
	defer cancel()
	for {
		f, err := r.API.Find(ctx, id, o)
		if err != nil {
			return nil, err
		}
		if f != nil {
			return f, nil
		}
		if err := pause(ctx, r.Poll); err != nil {
			return nil, errors.New("the pod did not start in time")
		}
	}
}

// waitReachable polls until the pod takes our key, and returns the host key it showed.
func (r *Rental) waitReachable(ctx context.Context, t podssh.Target) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.ReadyTimeout)
	defer cancel()
	for {
		key, err := r.SSH.Probe(ctx, t)
		if err == nil {
			return key, nil
		}
		if err := pause(ctx, r.Poll); err != nil {
			return "", errors.New("the pod did not answer in time")
		}
	}
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ours is whether a pod's name has the pool's prefix or the dev prefix: the pool is shown, and removes, no other.
func (r *Rental) ours(name string) bool {
	return strings.HasPrefix(name, r.Prefix) || (r.Dev != nil && strings.HasPrefix(name, r.Dev.NamePrefix))
}

// List is the account's pods with the pool's prefix or the dev prefix: the pool is shown no other.
func (r *Rental) List(ctx context.Context) ([]string, error) {
	listed, err := r.API.List(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range listed {
		if r.ours(l.Name) {
			names = append(names, l.Name)
		}
	}
	return names, nil
}

// Inspect is a pod as the provider lists it, with its host key from its SSH server; a pod that does not answer has none.
func (r *Rental) Inspect(ctx context.Context, name string) (pool.Machine, time.Time, error) {
	listed, err := r.API.List(ctx)
	if err != nil {
		return pool.Machine{}, time.Time{}, err
	}
	for _, l := range listed {
		if l.Name != name || !r.ours(name) {
			continue
		}
		m := pool.Machine{Address: l.Target.Address, Port: l.Target.Port, User: l.Target.User, PricePerHour: l.Price}
		if r.SSH != nil && l.Target.Address != "" {
			key, err := r.SSH.Probe(ctx, l.Target)
			if err != nil {
				r.Log.Warn("a dev pod with no record does not answer over SSH", "provider", r.Name(), "pod", name, "err", err)
			}
			m.HostKey = key
		}
		return m, l.Created, nil
	}
	return pool.Machine{}, time.Time{}, errors.New("the pod is no longer listed")
}

// Remove removes the pod of that name when it has the pool's prefix or the dev prefix, and refuses any other: a key may
// see more than the pool's pods. A pod that is already gone is not an error.
func (r *Rental) Remove(ctx context.Context, name string) error {
	if !r.ours(name) {
		return fmt.Errorf("%q is not one of the pool's pods, so it is left alone", name)
	}
	listed, err := r.API.List(ctx)
	if err != nil {
		return err
	}
	for _, l := range listed {
		if l.Name == name {
			return r.API.Remove(ctx, l.ID)
		}
	}
	return nil
}

func (r *Rental) Mark(ctx context.Context, _ string, m pool.Machine, expires time.Time) error {
	_, err := r.SSH.Run(ctx, podssh.Target{Address: m.Address, Port: m.Port, User: m.User}, m.HostKey, watchdog.MarkCommand(expires), nil)
	return err
}

func (r *Rental) Unmark(ctx context.Context, _ string, m pool.Machine) error {
	_, err := r.SSH.Run(ctx, podssh.Target{Address: m.Address, Port: m.Port, User: m.User}, m.HostKey, watchdog.UnmarkCommand(), nil)
	return err
}
