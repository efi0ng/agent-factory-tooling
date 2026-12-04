package pool

import (
	"errors"
	"fmt"
	"math"
)

// Rental is what the providers rent and how: the project's to give, and every value is needed. It is read by `serve`,
// `sweep` and `list --provider`, which are the commands that rent or remove.
type Rental struct {
	MaxPricePerHour float64    `toml:"max_price_per_hour"` // a pod costing more is never rented
	CapHours        int        `toml:"cap_hours"`          // a pod removes itself this long after it was rented
	Image           string     `toml:"image"`
	DiskGB          int        `toml:"disk_gb"`
	MinVCPUs        int        `toml:"min_vcpus"`
	MinRAMGB        int        `toml:"min_ram_gb"`
	MinCUDA         string     `toml:"min_cuda"`     // the driver's CUDA version at least, e.g. "12.8"
	SSHKeyFile      string     `toml:"ssh_key_file"` // the service's private key, to reach its pods
	PublicKeys      []string   `toml:"public_keys"`  // keys let in beside the service's own: those of the agents
	Providers       []Endpoint `toml:"providers"`    // in the order they are tried
}

// Endpoint is one provider: its name, the environment variable holding its key, and the cards it may rent.
type Endpoint struct {
	Name   string   `toml:"name"`    // "runpod" or "vast"
	KeyEnv string   `toml:"key_env"` // the key is read from this variable, never from the file
	Cards  []string `toml:"cards"`   // as the provider spells them
	// LaunchMode is how "vast" pods are launched: "ssh_direc" (the default) is Vast's SSH launcher, which installs the
	// pod's SSH server; "args" runs the boot script as the image's entrypoint with the pool's own SSH server, for an
	// image that already holds one. Not for "runpod".
	LaunchMode string `toml:"launch_mode"`
}

// Validate refuses a rental with any value left out.
func (r *Rental) Validate() error {
	if r == nil {
		return errors.New("[rental] is needed")
	}
	if !(r.MaxPricePerHour > 0) || math.IsInf(r.MaxPricePerHour, 0) {
		return errors.New("rental.max_price_per_hour is needed and must be above 0")
	}
	for name, v := range map[string]int{"cap_hours": r.CapHours, "disk_gb": r.DiskGB, "min_vcpus": r.MinVCPUs, "min_ram_gb": r.MinRAMGB} {
		if v <= 0 {
			return fmt.Errorf("rental.%s is needed and must be above 0", name)
		}
	}
	for name, v := range map[string]string{"image": r.Image, "min_cuda": r.MinCUDA, "ssh_key_file": r.SSHKeyFile} {
		if v == "" {
			return fmt.Errorf("rental.%s is needed", name)
		}
	}
	if len(r.PublicKeys) == 0 {
		return errors.New("rental.public_keys needs at least one key")
	}
	if len(r.Providers) == 0 {
		return errors.New("rental.providers needs at least one provider")
	}
	for _, e := range r.Providers {
		if e.Name == "" || e.KeyEnv == "" || len(e.Cards) == 0 {
			return fmt.Errorf("rental.providers: %q needs a name, a key_env and cards", e.Name)
		}
		if e.LaunchMode != "" && e.Name != "vast" {
			return fmt.Errorf("rental.providers: launch_mode is for \"vast\" only, not %q", e.Name)
		}
	}
	return nil
}
