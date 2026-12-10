package pool

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/BurntSushi/toml"
)

var prefixRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*-$`)

// Config is the project's pool file. Every limit is the project's to give: nothing here has a default.
type Config struct {
	Prefix          string `toml:"prefix"`           // every pool pod's name starts with it; ends in "-"
	MaxPods         int    `toml:"max_pods"`         // most pods at once, starting or in use
	LeaseMinutes    int    `toml:"lease_minutes"`    // a lease not renewed within this is released
	IdleMinutes     int    `toml:"idle_minutes"`     // an unleased pod is removed after this (on the pod, by its watchdog)
	BackstopMinutes int    `toml:"backstop_minutes"` // the service removes one idle this much longer than that

	Broker Broker `toml:"broker"`
	// Rental is nil until the file has a [rental] table; the commands that rent check it (Rental.Validate).
	Rental *Rental `toml:"rental"`
	// CPU and Dev are nil without their tables: no CPU pod is rented and every dev request is refused.
	CPU *CPU `toml:"cpu"`
	Dev *Dev `toml:"dev"`
}

// Broker is where the broker listens (broker-config) and how a client reaches it.
type Broker struct {
	Listen          string `toml:"listen"`           // host:port the broker binds
	StoreDir        string `toml:"store_dir"`        // JetStream's folder
	URL             string `toml:"url"`              // what serve and list connect to
	CredentialsFile string `toml:"credentials_file"` // the login serve and list use (see brokerconf.Credentials)
}

// LoadConfig reads a pool file and refuses unknown keys and missing or unusable values.
func LoadConfig(path string) (Config, error) {
	var c Config
	meta, err := toml.DecodeFile(path, &c)
	if err != nil {
		return Config{}, err
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return Config{}, fmt.Errorf("%s: unknown key %s", path, keys[0])
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Validate refuses a prefix that could match more than the pool's own pods, and any limit left out.
func (c Config) Validate() error {
	if !prefixRe.MatchString(c.Prefix) {
		return errors.New(`prefix is needed: letters, digits, _ and -, ending in "-"`)
	}
	for name, v := range map[string]int{"max_pods": c.MaxPods, "lease_minutes": c.LeaseMinutes,
		"idle_minutes": c.IdleMinutes, "backstop_minutes": c.BackstopMinutes} {
		if v <= 0 {
			return fmt.Errorf("%s is needed and must be above 0", name)
		}
	}
	if c.CPU != nil {
		if err := c.CPU.validate(); err != nil {
			return err
		}
	}
	if c.Dev != nil {
		return c.validateDev()
	}
	return nil
}

func (c Config) lease() time.Duration { return time.Duration(c.LeaseMinutes) * time.Minute }

// removeAfter is how long a pod may sit idle before the service itself removes it.
func (c Config) removeAfter() time.Duration {
	return time.Duration(c.IdleMinutes+c.BackstopMinutes) * time.Minute
}
