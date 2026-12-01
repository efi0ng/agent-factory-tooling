package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// connect reaches the broker with the login in the config, or the one --credentials names.
func connect(cfg pool.Config, credentials string) (*nats.Conn, error) {
	if credentials == "" {
		credentials = cfg.Broker.CredentialsFile
	}
	if cfg.Broker.URL == "" || credentials == "" {
		return nil, errors.New("broker.url and broker.credentials_file (or --credentials) are needed")
	}
	login, err := brokerconf.LoadCredentials(credentials)
	if err != nil {
		return nil, err
	}
	return nats.Connect(cfg.Broker.URL, nats.UserInfo(login.User, login.Password), nats.Name("pod-pool"))
}

// providers are the pool's providers in the order they are tried. None is built in yet.
func providers(pool.Config) ([]pool.Provider, error) {
	return nil, errors.New("no provider is built in yet")
}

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
	provs, err := providers(cfg)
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
	log := slog.New(slog.NewTextHandler(errs, nil))
	p, err := pool.Open(ctx, pool.Options{Config: cfg, Providers: provs, JS: js, Log: log})
	if err != nil {
		return err
	}
	defer p.Wait()
	if err := p.Sweep(ctx); err != nil {
		return err
	}
	unserve, err := p.Serve(nc)
	if err != nil {
		return err
	}
	defer unserve()
	log.Info("serving", "prefix", cfg.Prefix, "max_pods", cfg.MaxPods)
	p.Run(ctx)
	return nil
}
