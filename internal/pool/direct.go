package pool

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// Ours is the pool's pods one provider lists: only names with the prefix, whatever else the key can see.
func Ours(ctx context.Context, prov Provider, prefix string) ([]string, error) {
	names, err := prov.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", prov.Name(), err)
	}
	var ours []string
	for _, name := range names {
		if strings.HasPrefix(name, prefix) {
			ours = append(ours, name)
		}
	}
	return ours, nil
}

// RemoveOurs removes every pod with the prefix through the providers, with no broker and no records: what `sweep`
// does when the service is gone. It tries every pod and returns what it removed and every failure.
func RemoveOurs(ctx context.Context, provs []Provider, prefix string) ([]string, error) {
	var removed []string
	var errs []error
	for _, prov := range provs {
		names, err := Ours(ctx, prov, prefix)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		for _, name := range names {
			if err := prov.Remove(ctx, name); err != nil {
				errs = append(errs, fmt.Errorf("%s: %s: %w", prov.Name(), name, err))
				continue
			}
			removed = append(removed, name)
		}
	}
	return removed, errors.Join(errs...)
}
