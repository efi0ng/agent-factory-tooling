package pool

import (
	"context"
	"time"
)

// Machine is a rented pod as the provider gives it: where to reach it and its price.
type Machine struct {
	Address      string  `json:"address"`
	Port         int     `json:"port"`
	User         string  `json:"user"`
	HostKey      string  `json:"host_key"`
	PricePerHour float64 `json:"price_per_hour"`
}

// Provider rents pods, one provider each. Its errors and logs must never carry a key.
type Provider interface {
	Name() string
	// Rent makes a pod called name and returns it once it can be reached.
	Rent(ctx context.Context, name string) (Machine, error)
	// List is the names of the provider's pods; the pool removes only those with its own prefix.
	List(ctx context.Context) ([]string, error)
	Remove(ctx context.Context, name string) error
	// Mark writes the pod's lease marker carrying the lease's expiry (called again to renew it); Unmark removes it.
	Mark(ctx context.Context, name string, m Machine, expires time.Time) error
	Unmark(ctx context.Context, name string, m Machine) error
}
