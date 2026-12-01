package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// list asks the service for its pods; --json prints the reply as received, what monitors read.
func list(args []string, out, errs io.Writer) error {
	var credentials *string
	var asJSON *bool
	_, config, err := flagsFor("list", args, errs, func(f *flag.FlagSet) {
		credentials = f.String("credentials", "", "the broker login (default: broker.credentials_file)")
		asJSON = f.Bool("json", false, "print the service's reply")
	})
	if err != nil {
		return err
	}
	cfg, err := pool.LoadConfig(*config)
	if err != nil {
		return err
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
	return table.Flush()
}
