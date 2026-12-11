package main

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/client"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// connect reaches the broker with the login in the config, or the one --credentials names.
func connect(cfg pool.Config, credentials string) (*nats.Conn, error) {
	if credentials == "" {
		credentials = cfg.Broker.CredentialsFile
	}
	return client.Connect(cfg.Broker.URL, credentials, "pod-pool")
}

// recordsEnv names the folder `serve` hands each gone pod's record to; without it no record is written.
const recordsEnv = "POD_POOL_RECORDS"

func serve(args []string, _, errs io.Writer) error {
	var credentials *string
	_, config, err := flagsFor("serve", args, errs, func(f *flag.FlagSet) {
		credentials = f.String("credentials", "", "the broker login (default: broker.credentials_file)")
	})
	if err != nil {
		return err
	}
	cfg, err := pool.LoadConfig(*config)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(errs, nil))
	provs, err := buildProviders(cfg, true, log)
	if err != nil {
		return err
	}
	nc, err := connect(cfg, *credentials)
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	p, err := pool.Open(ctx, pool.Options{Config: cfg, Providers: provs, JS: js, Log: log, Records: os.Getenv(recordsEnv)})
	if err != nil {
		return err
	}
	defer p.Wait()
	p.Sweep(ctx)
	unserve, err := p.Serve(nc)
	if err != nil {
		return err
	}
	defer unserve()
	log.Info("serving", "prefix", cfg.Prefix, "max_pods", cfg.MaxPods)
	p.Run(ctx)
	return nil
}
