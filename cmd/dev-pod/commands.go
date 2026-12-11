package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod"
	"github.com/efi0ng/agent-factory-tooling/internal/devpod/config"
	"github.com/efi0ng/agent-factory-tooling/internal/interrupt"
	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// upOut is what `up` prints with --json: the pod and how to log in to it.
type upOut struct {
	devpod.Up
	KeyFile string `json:"key_file"`
	SSH     string `json:"ssh"`
}

func upCommand(args []string, out io.Writer) error {
	var cfgFile, plan, harness string
	var gpu, latest, asJSON bool
	var origin func() (*pool.Origin, error)
	if _, err := parse("up", args, func(f *flag.FlagSet) {
		origin = pool.OriginFlags(f)
		f.StringVar(&cfgFile, "config", "", "the project's dev-pod file")
		f.StringVar(&plan, "plan", "", "the plan's name (a plain name)")
		f.StringVar(&harness, "harness", "", strings.Join(config.Harnesses, ", "))
		f.BoolVar(&gpu, "gpu", false, "a pod with a graphics card, not a CPU pod")
		f.BoolVar(&latest, "latest", false, "run the project's update command for the harness on the pod")
		f.BoolVar(&asJSON, "json", false, "print the result as JSON")
	}, "config", "plan", "harness"); err != nil {
		return err
	}
	cfg, err := config.Load(cfgFile)
	if err != nil {
		return usageError(err.Error())
	}
	asked, err := origin()
	if err != nil {
		return usageError(err.Error())
	}
	var secrets []devpod.Secret
	for _, sf := range cfg.SecretFiles {
		value := os.Getenv(sf.Env)
		if value == "" {
			return fmt.Errorf("%s must be set", sf.Env)
		}
		secrets = append(secrets, devpod.Secret{File: sf.File, Value: value})
	}
	deps, own, err := newDeps(cfg, connection{agent: true}, true)
	if err != nil {
		return err
	}
	ctx, stop := interrupt.Context()
	defer stop()
	up, err := devpod.Bring(ctx, deps, cfg, devpod.UpRequest{Plan: plan, Harness: harness, GPU: gpu, Latest: latest, PublicKey: own.PublicKey(), Secrets: secrets, Origin: asked})
	if err != nil {
		return err
	}
	key := config.Path(cfg.SSHKeyFile)
	line := fmt.Sprintf("ssh -i %s -o StrictHostKeyChecking=accept-new -p %d %s@%s", podssh.Quote(key), up.Port, up.User, up.Address)
	if asJSON {
		return json.NewEncoder(out).Encode(upOut{Up: up, KeyFile: key, SSH: line})
	}
	_, err = fmt.Fprintf(out, "%s $%.2f an hour\n%s\n", up.Name, up.PricePerH, line)
	if err == nil && !up.Reports {
		_, err = fmt.Fprintf(out, "the pod will not report (%s)\n", up.ReportNote)
	}
	return err
}

func dropCommand(args []string, out io.Writer) error {
	var cfgFile string
	var force bool
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") { // the name may come first
		name, args = args[0], args[1:]
	}
	rest, err := parse("drop", args, func(f *flag.FlagSet) {
		f.StringVar(&cfgFile, "config", "", "the project's dev-pod file")
		f.BoolVar(&force, "force", false, "drop it without looking for unpushed work")
	}, "config")
	if err != nil {
		return err
	}
	if name == "" && len(rest) == 1 {
		name = rest[0]
	} else if len(rest) > 0 {
		return usageError("one pod name is needed")
	}
	if name == "" {
		return usageError("the pod's name is needed")
	}
	cfg, err := config.Load(cfgFile)
	if err != nil {
		return usageError(err.Error())
	}
	deps, _, err := newDeps(cfg, connection{agent: true, monitor: true}, false)
	if err != nil {
		return err
	}
	ctx, stop := interrupt.Context()
	defer stop()
	msg, err := devpod.Drop(ctx, deps, cfg, name, force)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, msg)
	return err
}

func listCommand(args []string, out io.Writer) error {
	var cfgFile string
	var asJSON bool
	if _, err := parse("list", args, func(f *flag.FlagSet) {
		f.StringVar(&cfgFile, "config", "", "the project's dev-pod file")
		f.BoolVar(&asJSON, "json", false, "print the pods as JSON")
	}, "config"); err != nil {
		return err
	}
	cfg, err := config.Load(cfgFile)
	if err != nil {
		return usageError(err.Error())
	}
	deps, _, err := newDeps(cfg, connection{monitor: true}, false)
	if err != nil {
		return err
	}
	ctx, stop := interrupt.Context()
	defer stop()
	rows, err := devpod.List(ctx, deps, cfg)
	if err != nil {
		return err
	}
	if rows == nil {
		rows = []devpod.Row{}
	}
	if asJSON {
		return json.NewEncoder(out).Encode(rows)
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "NAME\tPLAN\tAGE\tPRICE\tCOST\tSESSION\tUNPUSHED")
	for _, r := range rows {
		fmt.Fprintf(table, "%s\t%s\t%s\t$%.2f/h\t$%.2f\t%s\t%s\n", r.Name, r.Plan, (time.Duration(r.AgeS) * time.Second).Round(time.Minute), r.PricePerH, r.Cost,
			orCantTell(r.State), unpushedWord(r))
	}
	return table.Flush()
}

func orCantTell(s string) string {
	if s == "" {
		return "can't tell"
	}
	return s
}

func unpushedWord(r devpod.Row) string {
	switch {
	case r.Unpushed == nil:
		return "can't tell"
	case *r.Unpushed:
		return "yes"
	}
	return "no"
}
