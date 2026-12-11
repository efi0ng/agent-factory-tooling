// pod-pool leases rented pods one holder at a time over NATS. `serve` runs the pool service against a broker, `list`
// reads its pods, and `broker-config` writes the broker's config and logins. Every limit and name comes from a config
// file the project gives (--config), for example:
//
//	prefix = "pool-"        # every pool pod's name starts with it; must end in "-"
//	max_pods = 2            # most pods at once
//	lease_minutes = 25      # a lease not renewed within this ends
//	idle_minutes = 5        # an unleased pod is removed after this, on the pod
//	backstop_minutes = 15   # the service removes one idle this much longer than that
//
//	[rental]                                # serve, sweep and list --provider
//	max_price_per_hour = 1.10               # a pod costing more is never rented
//	cap_hours = 12                          # a pod removes itself this long after it was rented
//	image = "ubuntu:24.04"                  # what a pod is made from
//	disk_gb = 40
//	min_vcpus = 8
//	min_ram_gb = 16
//	min_cuda = "12.8"
//	ssh_key_file = "/etc/pod-pool/ssh_key"  # the service's private key, to reach its pods
//	public_keys = ["ssh-ed25519 AAAA... agent"]  # let in beside the service's own key
//
//	[[rental.providers]]                    # in the order tried
//	name = "runpod"                         # "runpod" or "vast"
//	key_env = "RUNPOD_API_KEY_FOR_POOL"     # the variable holding the account key; the file never holds a key
//	cards = ["NVIDIA GeForce RTX 4090"]     # as the provider spells them
//	launch_mode = "ssh_direc"               # vast only: "args" boots an image that holds sshd, with the pool's own sshd
//
//	[cpu]                                   # optional: a request may ask for a CPU pod (cpu = true); the provider derives the memory
//	max_price_per_hour = 0.20               # a CPU pod costing more is never rented
//	disk_gb = 40
//	flavours = ["cpu5c", "cpu3c"]           # as the provider spells them (RunPod only)
//	vcpus = 4
//	ram_gb = 8                              # a flavour that cannot give it at those vCPUs is no offer
//
//	[dev]                                   # optional: without it a dev request is refused
//	name_prefix = "dev-"                    # ends in "-"; neither prefix begins the other; sweep never removes these
//	keep_free = 2                           # places dev pods leave: they never pass max_pods less this
//	cap_hours = 12                          # the service removes a dev pod this long after it was rented
//	image = "registry.example/dev:1"        # a dev pod's image (RunPod only)
//	registry_id = "abc123"                  # the provider's registry credential for the image; omit for a public image
//
//	[broker]
//	listen = "100.64.0.1:4222"            # broker-config: where the broker binds
//	store_dir = "/var/lib/pod-pool/js"    # broker-config: JetStream's folder
//	url = "nats://100.64.0.1:4222"        # serve and list: where to connect
//	credentials_file = "/etc/pod-pool/pool.json"  # serve and list: the login (broker-config writes it)
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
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
	return fmt.Sprintf("pod-pool v%s (agent-factory-tooling %s)", Version, suiteVersion(info, ok))
}

const usage = `usage: pod-pool serve --config F [--credentials F]
       pod-pool list --config F [--credentials F] [--json]
       pod-pool list --config F --provider
       pod-pool sweep --config F
       pod-pool broker-config --config F --out DIR
       pod-pool --version`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, errs io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errs, usage)
		return 2
	}
	if args[0] == "--version" {
		fmt.Fprintln(out, versionLine())
		return 0
	}
	commands := map[string]func([]string, io.Writer, io.Writer) error{"serve": serve, "list": list, "broker-config": brokerConfig, "sweep": sweep}
	command, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(errs, "pod-pool: unknown command %q\n%s\n", args[0], usage)
		return 2
	}
	if err := command(args[1:], out, errs); err != nil {
		var bad usageError
		if errors.As(err, &bad) {
			fmt.Fprintf(errs, "pod-pool: %v\n%s\n", err, usage)
			return 2
		}
		fmt.Fprintf(errs, "pod-pool: %v\n", err)
		return 1
	}
	return 0
}

// usageError is a wrong command line, as opposed to a command that failed.
type usageError string

func (e usageError) Error() string { return string(e) }

// flagsFor parses a command's flags; --config is always needed.
func flagsFor(name string, args []string, errs io.Writer, set func(*flag.FlagSet)) (*flag.FlagSet, *string, error) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(errs)
	config := flags.String("config", "", "the project's pool file")
	set(flags)
	if err := flags.Parse(args); err != nil {
		return nil, nil, usageError(err.Error())
	}
	if *config == "" {
		return nil, nil, usageError("--config is needed")
	}
	return flags, config, nil
}

func brokerConfig(args []string, out, errs io.Writer) error {
	var dir *string
	_, config, err := flagsFor("broker-config", args, errs, func(f *flag.FlagSet) { dir = f.String("out", "", "folder for the config and the logins") })
	if err != nil {
		return err
	}
	if *dir == "" {
		return usageError("--out is needed")
	}
	cfg, err := pool.LoadConfig(*config)
	if err != nil {
		return err
	}
	if err := brokerconf.Write(*dir, cfg.Broker, nil); err != nil {
		return err
	}
	fmt.Fprintf(out, "wrote %s, the logins %s, %s, %s, %s, %s, %s (job-runner serve) and %s (job-runner start, get, list, stop), %s (needs-you serve), %s (the owner's computers) and %s in %s\n",
		brokerconf.ConfigFile, brokerconf.PoolCred, brokerconf.AgentCred, brokerconf.MonitorCred, brokerconf.ServeCred, brokerconf.DriverCred,
		brokerconf.JobsCred, brokerconf.CallerCred, brokerconf.NeedsYouCred, brokerconf.OwnerCred, brokerconf.IssuerSeedFile, *dir)
	return nil
}
