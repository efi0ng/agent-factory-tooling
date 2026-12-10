package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/provider"
	"github.com/efi0ng/agent-factory-tooling/internal/provider/runpod"
	"github.com/efi0ng/agent-factory-tooling/internal/provider/vast"
)

// buildProviders makes the configured providers in the order tried. Commands that only list and remove need no SSH
// key (withSSH false), so they run on a machine that has the provider keys and nothing else. A test replaces it.
var buildProviders = providersFromConfig

func providersFromConfig(cfg pool.Config, withSSH bool, log *slog.Logger) ([]pool.Provider, error) {
	if err := cfg.Rental.Validate(); err != nil {
		return nil, err
	}
	var ssh *podssh.Client
	if withSSH {
		raw, err := os.ReadFile(cfg.Rental.SSHKeyFile)
		if err != nil {
			return nil, fmt.Errorf("rental.ssh_key_file: %w", err)
		}
		if ssh, err = podssh.NewClient(raw); err != nil {
			return nil, err
		}
	}
	var provs []pool.Provider
	for _, e := range cfg.Rental.Providers {
		key := os.Getenv(e.KeyEnv)
		if key == "" {
			return nil, fmt.Errorf("%s is not set, so %s cannot be used", e.KeyEnv, e.Name)
		}
		var api provider.API
		switch e.Name {
		case "runpod":
			api = runpod.New(runpod.BaseURL, key)
		case "vast":
			v := vast.New(vast.BaseURL, key)
			if err := v.SetLaunchMode(e.LaunchMode); err != nil {
				return nil, fmt.Errorf("rental.providers: %w", err)
			}
			api = v
		default:
			return nil, errors.New(`rental.providers: name must be "runpod" or "vast"`)
		}
		rental := provider.New(api, ssh, cfg.Prefix, *cfg.Rental, time.Duration(cfg.IdleMinutes)*time.Minute, log)
		rental.CPU, rental.Dev = cfg.CPU, cfg.Dev
		provs = append(provs, rental)
	}
	return provs, nil
}
