// needs-you keeps what waits on the owner in one list and takes the owner's answers back to the agents. `serve` is the
// service: it answers needsyou.pc.<computer>.put|collect|confirm, needsyou.pod.<pod>.put|collect|confirm,
// needsyou.list and needsyou.answer on the pod pool's broker, and keeps the lists and the answers in the JetStream
// bucket `needsyou`, which it alone writes. Who a request is from is the subject it was sent on, and the broker's
// login rights decide which subjects a login may use. Its settings come from a config file the project gives
// (--config), for example:
//
//	out_of_reach_seconds = 180   # a source not heard from for this long is shown as out of reach
//	pod_list_hours = 12          # a pod's list goes this long after it was last heard from
//	answer_hours = 12            # an answer not delivered is given up, then kept, this long
//	context_max_chars = 1000     # a question's why and each option's detail are cut to this
//
//	[broker]
//	url = "nats://100.64.0.1:4222"
//	credentials_file = "/etc/pod-pool/needsyou.json"   # pod-pool broker-config writes it
//
// On each of the owner's computers and on a pod, `sync`, `watch`, `list` and `answer` (--config is the computer's file,
// for example):
//
//	source = "pc.laptop"                      # the name its lists go under: pc.<computer> or pod.<id>
//	state_dir = "/var/lib/needs-you"          # locks and what was typed; the user's cache folder when left out
//	persistent_label = "role=pm"              # terminals with this label keep their questions until settled
//
//	[broker]
//	url = "nats://100.64.0.1:4222"
//	credentials_file = "/home/me/.config/needs-you/owner.json"
//
//	[prs]                                     # pull requests that wait on the owner's approval, read with gh
//	repositories = ["owner/repo"]
//	owner = "the-owner"
//
// `sync` reads every live session of `hc` (Claude Code, OpenCode, PI), sends this source's whole list when it changed,
// types waiting answers into the sessions that asked, and prints the merged list as JSON. `watch` runs sync every 10
// seconds in the background. `list` reads the merged list only. `answer` sends the owner's answer to one question.
//
// On a pod the work user never holds the pod's login: the guard runs `cistore needs-you -- needs-you sync --bus-stdio ...`
// as root, and `sync` writes each request as a line on its output and reads the reply from its input (package relay), so
// the file needs no [broker] and the output is not the list. Only root's `cistore` session reaches the broker.
//
// Exit codes: 0 done; 1 failed; 2 usage or config.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/nats-io/nats.go/jetstream"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/client"
)

// suiteVersion is the agent-factory-tooling version in build info: the release tag in a released or `go install`
// binary, "(devel)" under `go run`, a pseudo-version for `go build` in a checkout, and "(devel)" when there is none.
func suiteVersion(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" {
		return "(devel)"
	}
	return info.Main.Version
}

func versionLine() string {
	info, ok := debug.ReadBuildInfo()
	return fmt.Sprintf("needs-you v%s (agent-factory-tooling %s)", Version, suiteVersion(info, ok))
}

const usage = `usage: needs-you serve --config F [--credentials F]
       needs-you sync --config F [--only TERMINAL,...]
       needs-you watch --config F [--only TERMINAL,...] [--foreground]
       needs-you list --config F
       needs-you answer --config F --source S --session S --title T --rev R --text TEXT|-
       needs-you --version`

const (
	exitFailed = 1
	exitUsage  = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// usageError is a wrong command line, as opposed to a command that failed.
type usageError string

func (e usageError) Error() string { return string(e) }

func run(args []string, out, errs io.Writer) int {
	return runUntil(context.Background(), args, out, errs)
}

func runUntil(ctx context.Context, args []string, out, errs io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errs, usage)
		return exitUsage
	}
	if args[0] == "--version" {
		fmt.Fprintln(out, versionLine())
		return 0
	}
	commands := map[string]func(context.Context, []string, io.Writer, io.Writer) error{
		"serve": func(ctx context.Context, a []string, _, errs io.Writer) error { return serve(ctx, a, errs) },
		"sync":  syncCommand, "watch": watchCommand, "list": listCommand, "answer": answerCommand,
	}
	command, known := commands[args[0]]
	if !known {
		fmt.Fprintf(errs, "needs-you: unknown command %q\n%s\n", args[0], usage)
		return exitUsage
	}
	err := command(ctx, args[1:], out, errs)
	var bad usageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &bad):
		fmt.Fprintf(errs, "needs-you: %v\n%s\n", err, usage)
		return exitUsage
	}
	fmt.Fprintf(errs, "needs-you: %v\n", err)
	return exitFailed
}

// serve answers the service's subjects until ctx ends or the process is told to stop.
func serve(ctx context.Context, args []string, errs io.Writer) error {
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	flags.SetOutput(errs)
	config := flags.String("config", "", "the project's needs-you file")
	credentials := flags.String("credentials", "", "the broker login (default: broker.credentials_file)")
	if err := flags.Parse(args); err != nil {
		return usageError(err.Error())
	}
	if *config == "" {
		return usageError("--config is needed")
	}
	cfg, err := needsyou.LoadConfig(*config)
	if err != nil {
		return err
	}
	if *credentials == "" {
		*credentials = cfg.Broker.CredentialsFile
	}
	nc, err := client.Connect(cfg.Broker.URL, *credentials, "needs-you")
	if err != nil {
		return err
	}
	defer nc.Close()
	js, err := jetstream.New(nc)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(errs, nil))
	svc, err := needsyou.Open(ctx, needsyou.Options{Config: cfg, JS: js, Log: log})
	if err != nil {
		return err
	}
	unserve, err := svc.Serve(nc)
	if err != nil {
		return err
	}
	defer unserve()
	log.Info("serving", "out_of_reach_seconds", cfg.OutOfReachSeconds, "pod_list_hours", cfg.PodListHours)
	<-ctx.Done()
	return nil
}
