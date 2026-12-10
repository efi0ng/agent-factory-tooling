package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"text/tabwriter"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// list asks the service for its pods; --json prints the reply as received, what monitors read.
func list(args []string, out, errs io.Writer) error {
	var credentials *string
	var asJSON, direct *bool
	_, config, err := flagsFor("list", args, errs, func(f *flag.FlagSet) {
		credentials = f.String("credentials", "", "the broker login (default: broker.credentials_file)")
		asJSON = f.Bool("json", false, "print the service's reply")
		direct = f.Bool("provider", false, "read the providers directly: the pool's pods by name, no broker")
	})
	if err != nil {
		return err
	}
	cfg, err := pool.LoadConfig(*config)
	if err != nil {
		return err
	}
	if *direct {
		return listProviders(cfg, out, errs)
	}
	nc, err := connect(cfg, *credentials)
	if err != nil {
		return err
	}
	defer nc.Close()
	request, _ := json.Marshal(pool.ListIn{V: pool.ProtocolVersion})
	msg, err := nc.Request(pool.SubjectList, request, 10*time.Second)
	if err != nil {
		return fmt.Errorf("the pool did not answer: %w", err)
	}
	var reply pool.ListReply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return fmt.Errorf("the pool's answer is not a listing: %w", err)
	}
	if reply.Error != "" {
		return errors.New(reply.Error)
	}
	if *asJSON {
		fmt.Fprintf(out, "%s\n", msg.Data)
		return nil
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tPROVIDER\tSTATUS\tAGE\tIDLE\t$/H\t$\tLEASED")
	for _, p := range reply.Pods {
		holder := ""
		if p.Leased != nil {
			holder = p.Leased.Plan + " " + p.Leased.Branch
		}
		fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%s\t%.2f\t%.2f\t%s\n", p.Name, p.Provider, p.Status,
			time.Duration(p.AgeS)*time.Second, time.Duration(p.IdleS)*time.Second, p.CostPerHour, p.Cost, holder)
	}
	if err := table.Flush(); err != nil {
		return err
	}
	for _, f := range reply.FailedProviders {
		fmt.Fprintf(out, "provider %s is down: %s\n", f.Provider, f.Error)
	}
	return nil
}

// listProviders prints the pool's pods as the providers list them: what is left to see when the service is down. It
// prints what every provider that answers lists, then fails naming those that did not.
func listProviders(cfg pool.Config, out, errs io.Writer) error {
	provs, err := buildProviders(cfg, false, slog.New(slog.NewTextHandler(errs, nil)))
	if err != nil {
		return err
	}
	var failed []error
	for _, prov := range provs {
		names, err := pool.Ours(context.Background(), prov, cfg.Prefix)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		for _, name := range names {
			fmt.Fprintf(out, "%s\t%s\n", name, prov.Name())
		}
		if cfg.Dev == nil {
			continue
		}
		devs, err := pool.Ours(context.Background(), prov, cfg.Dev.NamePrefix)
		if err != nil {
			failed = append(failed, err)
			continue
		}
		for _, name := range devs {
			fmt.Fprintf(out, "%s\t%s\tdev\n", name, prov.Name())
		}
	}
	return errors.Join(failed...)
}
