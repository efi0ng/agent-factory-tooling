package main

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
)

func serve(args []string, _, errs io.Writer) error {
	_, cfg, credentials, err := flagsFor("serve", args, errs, func(*flag.FlagSet) {})
	if err != nil {
		return err
	}
	nc, err := connect(cfg, credentials)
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
	m, err := jobs.Open(ctx, jobs.Options{Config: cfg, JS: js, Log: log})
	if err != nil {
		return err
	}
	defer m.Wait()
	unserve, err := m.Serve(nc)
	if err != nil {
		return err
	}
	defer unserve()
	log.Info("serving", "kinds", len(cfg.Kinds), "grace_seconds", cfg.GraceSeconds)
	<-ctx.Done()
	return nil
}
