package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// sweep removes every pod with the pool's prefix through the providers: the way to end the pool's pods when the
// service is not there to do it.
func sweep(args []string, out, errs io.Writer) error {
	_, config, err := flagsFor("sweep", args, errs, func(*flag.FlagSet) {})
	if err != nil {
		return err
	}
	cfg, err := pool.LoadConfig(*config)
	if err != nil {
		return err
	}
	provs, err := buildProviders(cfg, false, slog.New(slog.NewTextHandler(errs, nil)))
	if err != nil {
		return err
	}
	removed, err := pool.RemoveOurs(context.Background(), provs, cfg.Prefix)
	for _, name := range removed {
		fmt.Fprintf(out, "removed %s\n", name)
	}
	return err
}
