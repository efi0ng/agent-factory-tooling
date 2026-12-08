// job-runner is the job service: it runs a project's long jobs as child processes and keeps their state in a JetStream
// bucket of the pod pool's broker. `serve` answers jobs.start, jobs.get, jobs.list and jobs.stop; `start`, `get`, `list`
// and `stop` are the callers. Every name and limit comes from a config file the project gives (--config), for example:
//
//	grace_seconds = 60                       # stop and the time limit interrupt a job, then kill it after this long
//	log_dir = "/var/lib/job-runner/logs"     # each job's output: <log_dir>/<id>.log
//
//	[broker]
//	url = "nats://100.64.0.1:4222"
//	credentials_file = "/etc/pod-pool/jobs.json"   # serve: jobs.json; the callers: jobcaller.json (pod-pool broker-config)
//
//	[kinds.audit]                            # a start names a kind; it never carries a command
//	command = ["/srv/venv/bin/python", "-m", "tools.map_audit"]
//	dir = "/srv/jobs-work"                   # its working folder
//	time_limit_seconds = 2100                # a job running longer is interrupted, then killed
//	args = ["--dry-run"]                     # the only arguments a start may add, each exactly as written here
//
// A job's states are running, ended (with its exit code), killed (at its time limit), stopped and unknown (it was
// recorded as running and its process was gone when the service started).
//
// Exit codes: 0 done; 1 the call failed, was refused or got no answer; 2 usage or config; 3 get or stop named an id the
// service has no record of.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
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
	return fmt.Sprintf("job-runner v%s (agent-factory-tooling %s)", Version, suiteVersion(info, ok))
}

const usage = `usage: job-runner serve --config F [--credentials F]
       job-runner start --config F [--credentials F] [--json] [--timeout S] ID KIND [ARG...]
       job-runner get --config F [--credentials F] [--json] [--timeout S] ID
       job-runner list --config F [--credentials F] [--json] [--timeout S]
       job-runner stop --config F [--credentials F] [--json] [--timeout S] [ID]   (no ID: every running job)
       job-runner --version`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

const (
	exitFailed  = 1
	exitUsage   = 2
	exitUnknown = 3
)

func run(args []string, out, errs io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errs, usage)
		return exitUsage
	}
	if args[0] == "--version" {
		fmt.Fprintln(out, versionLine())
		return 0
	}
	commands := map[string]func([]string, io.Writer, io.Writer) error{
		"serve": serve, "start": start, "get": get, "list": list, "stop": stop}
	command, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(errs, "job-runner: unknown command %q\n%s\n", args[0], usage)
		return exitUsage
	}
	err := command(args[1:], out, errs)
	var bad usageError
	var missing unknownJob
	switch {
	case err == nil:
		return 0
	case errors.As(err, &bad):
		fmt.Fprintf(errs, "job-runner: %v\n%s\n", err, usage)
		return exitUsage
	case errors.As(err, &missing):
		fmt.Fprintf(errs, "job-runner: %v\n", err)
		return exitUnknown
	}
	fmt.Fprintf(errs, "job-runner: %v\n", err)
	return exitFailed
}

// usageError is a wrong command line, as opposed to a command that failed.
type usageError string

func (e usageError) Error() string { return string(e) }

// unknownJob is the service's answer that it has no record of the id.
type unknownJob string

func (e unknownJob) Error() string { return string(e) }

// flagsFor parses a command's flags; --config is always needed.
func flagsFor(name string, args []string, errs io.Writer, set func(*flag.FlagSet)) (*flag.FlagSet, jobs.Config, string, error) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(errs)
	config := flags.String("config", "", "the project's job file")
	credentials := flags.String("credentials", "", "the broker login (default: broker.credentials_file)")
	set(flags)
	if err := flags.Parse(args); err != nil {
		return nil, jobs.Config{}, "", usageError(err.Error())
	}
	if *config == "" {
		return nil, jobs.Config{}, "", usageError("--config is needed")
	}
	cfg, err := jobs.LoadConfig(*config)
	if err != nil {
		return nil, cfg, "", err
	}
	if *credentials == "" {
		*credentials = cfg.Broker.CredentialsFile
	}
	return flags, cfg, *credentials, nil
}

func connect(cfg jobs.Config, credentials string) (*nats.Conn, error) {
	return client.Connect(cfg.Broker.URL, credentials, "job-runner")
}

// result is a call's answer: the reply as received, decoded, and whether --json asked for it printed.
type result struct {
	json  bool
	raw   []byte
	reply jobs.Reply
}

// call sends the request build makes from the command's arguments to the subject and reads the reply.
func call(args []string, errs io.Writer, name, subject string, build func(*flag.FlagSet) (any, error)) (result, error) {
	var timeout *int
	var asJSON *bool
	flags, cfg, credentials, err := flagsFor(name, args, errs, func(f *flag.FlagSet) {
		timeout = f.Int("timeout", 10, "seconds to wait for the answer (1 to 30)")
		asJSON = f.Bool("json", false, "print the service's reply as received")
	})
	if err != nil {
		return result{}, err
	}
	if *timeout < 1 || *timeout > 30 {
		return result{}, usageError("--timeout is 1 to 30 seconds")
	}
	request, err := build(flags)
	if err != nil {
		return result{}, err
	}
	nc, err := connect(cfg, credentials)
	if err != nil {
		return result{}, err
	}
	defer nc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeout)*time.Second)
	defer cancel()
	data, _ := json.Marshal(request)
	msg, err := nc.RequestWithContext(ctx, subject, data)
	if err != nil {
		return result{}, fmt.Errorf("the job service did not answer %s: %w", subject, err)
	}
	res := result{json: *asJSON, raw: msg.Data}
	if err := json.Unmarshal(msg.Data, &res.reply); err != nil {
		return result{}, fmt.Errorf("the job service's answer to %s is not a reply: %w", subject, err)
	}
	return res, nil
}

// finish prints the reply (as received with --json, else through text) and turns a refusal into an error.
func (r result) finish(out io.Writer, text func(io.Writer, jobs.Reply)) error {
	if r.json {
		fmt.Fprintf(out, "%s\n", r.raw)
	}
	switch {
	case r.reply.Unknown:
		return unknownJob(r.reply.Error)
	case !r.reply.OK:
		return errors.New(r.reply.Error)
	case !r.json:
		text(out, r.reply)
	}
	return nil
}

func jobLine(out io.Writer, j jobs.Job) {
	code := ""
	if j.ExitCode != nil {
		code = fmt.Sprintf(" exit %d", *j.ExitCode)
	}
	ended := ""
	if !j.Ended.IsZero() {
		ended = " ended " + j.Ended.Format(time.RFC3339)
	}
	fmt.Fprintf(out, "%s %s %s%s started %s%s\n", j.ID, j.Kind, j.State, code, j.Started.Format(time.RFC3339), ended)
}

func oneJob(out io.Writer, r jobs.Reply) { jobLine(out, *r.Job) }

func manyJobs(out io.Writer, r jobs.Reply) {
	for _, j := range r.Jobs {
		jobLine(out, j)
	}
}

func start(args []string, out, errs io.Writer) error {
	res, err := call(args, errs, "start", jobs.SubjectStart, func(f *flag.FlagSet) (any, error) {
		if f.NArg() < 2 {
			return nil, usageError("start needs an ID and a KIND")
		}
		return jobs.StartIn{V: jobs.ProtocolVersion, ID: f.Arg(0), Kind: f.Arg(1), Args: f.Args()[2:]}, nil
	})
	if err != nil {
		return err
	}
	return res.finish(out, oneJob)
}

func get(args []string, out, errs io.Writer) error {
	res, err := call(args, errs, "get", jobs.SubjectGet, func(f *flag.FlagSet) (any, error) {
		if f.NArg() != 1 {
			return nil, usageError("get needs an ID")
		}
		return jobs.GetIn{V: jobs.ProtocolVersion, ID: f.Arg(0)}, nil
	})
	if err != nil {
		return err
	}
	return res.finish(out, oneJob)
}

func list(args []string, out, errs io.Writer) error {
	res, err := call(args, errs, "list", jobs.SubjectList, func(f *flag.FlagSet) (any, error) {
		if f.NArg() != 0 {
			return nil, usageError("list takes no arguments")
		}
		return jobs.ListIn{V: jobs.ProtocolVersion}, nil
	})
	if err != nil {
		return err
	}
	return res.finish(out, manyJobs)
}

func stop(args []string, out, errs io.Writer) error {
	res, err := call(args, errs, "stop", jobs.SubjectStop, func(f *flag.FlagSet) (any, error) {
		if f.NArg() > 1 {
			return nil, usageError("stop takes one ID, or none for every running job")
		}
		return jobs.StopIn{V: jobs.ProtocolVersion, ID: f.Arg(0)}, nil
	})
	if err != nil {
		return err
	}
	return res.finish(out, func(out io.Writer, r jobs.Reply) {
		if r.Job != nil {
			oneJob(out, r)
		}
		manyJobs(out, r)
	})
}
