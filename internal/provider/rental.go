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

// Rent rents the cheapest allowed card that fits the price cap, tries the next when a pod does not come up, and
// removes every pod it made and did not hand over.
func (r *Rental) Rent(ctx context.Context, name string) (pool.Machine, error) {
	if !strings.HasPrefix(name, r.Prefix) {
		return pool.Machine{}, fmt.Errorf("%q does not start with the pool's prefix", name)
	}
	cards := r.cards()
	offers, err := r.API.Offers(ctx, r.want(cards))
	if err != nil {
		return pool.Machine{}, err
	}
	var usable []Offer
	for _, o := range offers {
		if slices.Contains(cards, o.Card) && Fits(o.Price, r.Config.MaxPricePerHour) {
			usable = append(usable, o)
		}
	}
	slices.SortStableFunc(usable, func(a, b Offer) int { return cmpFloat(a.Price, b.Price) })
	if len(usable) == 0 {
		return pool.Machine{}, errors.New("no allowed card is on offer at or under the price cap")
	}
	var last error
	for _, o := range usable[:min(tries, len(usable))] {
		m, err := r.rentOne(ctx, name, o)
		if err == nil {
			return m, nil
		}
		if ctx.Err() != nil {
			return pool.Machine{}, ctx.Err()
		}
		last = err
		r.Log.Warn("a pod did not come up; trying the next card", "provider", r.Name(), "card", o.Card, "err", err)
	}
	return pool.Machine{}, last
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

func (r *Rental) rentOne(ctx context.Context, name string, o Offer) (m pool.Machine, err error) {
	keys := append([]string{r.SSH.PublicKey()}, r.Config.PublicKeys...)
	id, err := r.API.Create(ctx, o, Spec{Name: name, Image: r.Config.Image, DiskGB: r.Config.DiskGB, Want: r.want(r.cards()),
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
		}
	}()
	found, err := r.waitRunning(ctx, id, o)
	if err != nil {
		return m, err
	}
	if !Fits(found.Price, r.Config.MaxPricePerHour) {
		return m, fmt.Errorf("the pod costs %.2f an hour, above the cap", found.Price)
	}
	target := found.Target
	hostKey, err := r.waitReachable(ctx, target)
	if err != nil {
		return m, err
	}
	m = pool.Machine{Address: target.Address, Port: target.Port, User: target.User, HostKey: hostKey, PricePerHour: found.Price}
	script := watchdog.Script(r.API.SelfRemoval())
	remaining := time.Duration(r.Config.CapHours)*time.Hour - time.Since(created)
	if _, err := r.SSH.Run(ctx, target, hostKey, watchdog.InstallCommand(r.Idle, remaining), []byte(script)); err != nil {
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

// List is the account's pods with the pool's prefix: the pool is shown no other.
func (r *Rental) List(ctx context.Context) ([]string, error) {
	listed, err := r.API.List(ctx)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, l := range listed {
		if strings.HasPrefix(l.Name, r.Prefix) {
			names = append(names, l.Name)
		}
	}
	return names, nil
}

// Remove removes the pod of that name when it has the pool's prefix, and refuses any other: a key may see more than
// the pool's pods. A pod that is already gone is not an error.
func (r *Rental) Remove(ctx context.Context, name string) error {
	if !strings.HasPrefix(name, r.Prefix) {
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
