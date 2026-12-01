// Package provider turns a GPU provider's API into the pool's Provider: it picks a card that is allowed and affordable,
// rents it with the pool's name and keys, waits until it can be reached over SSH, takes its host key, puts the watchdog
// on it, and removes only pods with the pool's prefix.
package provider

import (
	"context"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
)

// Want is what a pod must be: the cards allowed (as the provider spells them) and the host's least resources.
type Want struct {
	Cards    []string
	MinVCPUs int
	MinRAMGB int
	MinCUDA  string
}

// Offer is one card on offer, and what it costs an hour.
type Offer struct {
	ID    string // the listing, for a provider that rents out listings
	Card  string
	Price float64
	Sites []string
}

// Spec is what a pod is made from.
type Spec struct {
	Name       string
	Image      string
	DiskGB     int
	Want       Want
	PublicKeys []string // the keys the pod lets in
	Boot       string   // its start script (watchdog.Boot with the provider's OwnSSH)
	KeysB64    string   // watchdog.EncodeKeys of PublicKeys, for a pod that installs them itself
}

// Found is a pod that runs and has an SSH port.
type Found struct {
	Target podssh.Target
	Price  float64 // dollars an hour as the provider charges it
}

// Listed is a pod of the account as the provider lists it.
type Listed struct{ ID, Name string }

// API is one provider's calls. An error never carries a key.
type API interface {
	Name() string
	// OwnSSH is whether the pod's start script installs the SSH server (false where the provider runs its own).
	OwnSSH() bool
	// SelfRemoval is shell, run on the pod with pod_env defined, that removes the pod with the pod's own credentials.
	SelfRemoval() string
	Offers(ctx context.Context, w Want) ([]Offer, error)
	Create(ctx context.Context, o Offer, s Spec) (id string, err error)
	// Find is nil while the pod starts; an error when it stopped or is not what was asked for.
	Find(ctx context.Context, id string, o Offer) (*Found, error)
	List(ctx context.Context) ([]Listed, error)
	// Remove removes a pod; one already gone is not an error.
	Remove(ctx context.Context, id string) error
}

// Fits is whether a card may be rented at that price: above zero and at most max an hour.
func Fits(price, max float64) bool { return price > 0 && price <= max }
