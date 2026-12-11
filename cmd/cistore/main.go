// cistore is the one program that talks to a project's CI/CD bucket (S3-compatible). Generic: the names of the keys
// that hold the bucket's settings come from the project's config file, their values from its secrets files.
//
// Exit 0: done (including "exists" for put --if-absent). Exit 1: the operation failed (a refused request, a hash
// mismatch, a wait that timed out). Exit 2: usage, config or missing-key error.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/efi0ng/agent-factory-tooling/internal/s3"
	"github.com/efi0ng/agent-factory-tooling/internal/secretfile"
	"github.com/efi0ng/agent-factory-tooling/internal/sigv4"
)

const usage = `usage: cistore <command> [args] [--config FILE] [--secrets-file FILE]...
  put KEY FILE [--if-absent]              upload a file; --if-absent writes nothing when KEY exists
  put-dir PREFIX FOLDER [--no-overwrite]  upload a folder's regular files (links are skipped), skipping what is stored unchanged
  get KEY [OUT] [--sha256 HEX]            download to OUT (stdout when omitted); refuses content with another hash
  list PREFIX                             print key and size of every object under PREFIX
  sync PREFIX FOLDER [--only GLOBS]       download what is missing or changed (GLOBS: comma separated, matched against the name under PREFIX)
  presign put|get KEY --ttl DURATION [--sha256 HEX] [--md5 BASE64]  print a URL that allows that one call (DURATION such as 15m, at most 168h); the headers given are signed into it
  wait KEY --timeout SECONDS              wait for KEY: prints "event SHA" or "stored SHA" (the bucket's own hash)
  serve                                   run the job broker service on the CI box (see README)
  token --kind KIND --job ID --out FILE [--ttl D]  ask serve for a job's token and Tailscale key, written to FILE (mode 0600)
  report FILE                             send the job's report (one JSON object, at most 8 KB; see README) through its session
  needs-you [--open-file F] -- COMMAND...  run COMMAND (a pod's needs-you sync, as the work user) and forward its needs-you requests through the session; root only
  end                                     end the job's session (the pod script's last call); removes the job file
  --version
--config: the file naming the four keys (default tools/cistore.toml under the current directory), see README.
--secrets-file: a file holding the key values (repeatable, a later one wins); else the files SECRETS_FILES names
(";" separated, %NAME% and a leading ~ expanded). The process environment holds no key values.`

// suiteVersion is the agent-factory-tooling version in build info, as the other tools say it.
func suiteVersion(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" {
		return "(devel)"
	}
	return info.Main.Version
}

func versionLine() string {
	info, ok := debug.ReadBuildInfo()
	return fmt.Sprintf("cistore v%s (agent-factory-tooling %s)", Version, suiteVersion(info, ok))
}

// usageError is a mistake in how the program was called or configured: exit 2.
type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

func usageErr(format string, args ...any) error { return usageError{fmt.Sprintf(format, args...)} }

// app holds what a run needs from outside, so a test can give it fakes.
type app struct {
	out, errs    io.Writer
	environ      []string // the process environment
	home         string
	waiter       Waiter                         // nil: the event wait when the config names a broker, else polling
	join         joinFunc                       // client mode's tailnet join; joinTailnet when nil
	startSession func(jobPath string) error     // starts the job's session; a detached `cistore session` when nil
	now          func() time.Time               // serve's clock; time.Now when nil
	recordsEvery time.Duration                  // how often serve stores the pod records; 10 s when 0
	ready        func()                         // called once serve is subscribed
	peerUID      func(net.Conn) (uint32, error) // who is on the other end of a session socket; socketPeerUID when nil
}

func main() {
	home, _ := os.UserHomeDir()
	a := &app{out: os.Stdout, errs: os.Stderr, environ: os.Environ(), home: home}
	os.Exit(a.run(os.Args[1:]))
}

func (a *app) run(args []string) int {
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(a.out, versionLine())
		return 0
	}
	if len(args) == 0 {
		fmt.Fprintln(a.errs, usage)
		return 2
	}
	commands := map[string]func([]string) error{
		"put": a.put, "put-dir": a.putDir, "get": a.get, "list": a.list, "sync": a.sync,
		"presign": a.presign, "wait": a.wait, "serve": a.serve, "token": a.token, "end": a.end, "report": a.report, "session": a.session, "needs-you": a.needsYou,
	}
	command, ok := commands[args[0]]
	if !ok {
		fmt.Fprintln(a.errs, "cistore: unknown command "+args[0]+"\n"+usage)
		return 2
	}
	err := command(args[1:])
	var uerr usageError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &uerr):
		fmt.Fprintln(a.errs, "cistore: "+uerr.msg)
		return 2
	default:
		fmt.Fprintln(a.errs, "cistore: "+err.Error())
		return 1
	}
}

// common holds the flags every command takes.
type common struct {
	config  string
	secrets stringList
}

type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// parse reads args with flags allowed anywhere among the positionals (the flag package stops at the first one) and
// returns the positionals; want is how many are required, optional how many more may follow.
func parse(fs *flag.FlagSet, args []string, want, optional int) ([]string, error) {
	var pos []string
	for {
		fs.SetOutput(io.Discard)
		if err := fs.Parse(args); err != nil {
			return nil, usageErr("%s: %v", fs.Name(), err)
		}
		if fs.NArg() == 0 {
			break
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
	if len(pos) < want || len(pos) > want+optional {
		return nil, usageErr("%s: wrong number of arguments\n%s", fs.Name(), usage)
	}
	return pos, nil
}

func newFlags(name string) (*flag.FlagSet, *common) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	c := &common{}
	fs.StringVar(&c.config, "config", "", "")
	fs.Var(&c.secrets, "secrets-file", "")
	return fs, c
}

// config is the project's config: which key of the secrets files holds each setting, and for `serve` and `token`
// where the broker is and how a job's token is made. Only names, paths and addresses: no value of a secret.
type config struct {
	Keys struct {
		Endpoint string `toml:"endpoint"`
		Bucket   string `toml:"bucket"`
		KeyID    string `toml:"key_id"`
		Secret   string `toml:"secret"`
	} `toml:"keys"`
	Broker struct {
		URL               string `toml:"url"`
		ServeCredentials  string `toml:"serve_credentials"`
		DriverCredentials string `toml:"driver_credentials"`
	} `toml:"broker"`
	Serve struct {
		IssuerSeedFile string   `toml:"issuer_seed_file"`
		FolderPrefix   string   `toml:"folder_prefix"`
		Kinds          []string `toml:"kinds"`
		ReportKinds    []string `toml:"report_kinds"`   // kinds whose tokens only report: no folder, no upload link
		TokenKeyFile   string   `toml:"token_key_file"` // where the token-signing key rests (made, mode 0600, when missing); unset: new at each start
		PodTag         string   `toml:"pod_tag"`
		TailscaleAPI   string   `toml:"tailscale_api"`
		ClientID       string   `toml:"client_id"`     // the secrets key holding the pod OAuth client's id
		ClientSecret   string   `toml:"client_secret"` // ... and its secret
	} `toml:"serve"`
}

const defaultConfig = "tools/cistore.toml"

func loadConfig(path string) (config, error) {
	if path == "" {
		path = defaultConfig
	}
	var cfg config
	meta, err := toml.DecodeFile(path, &cfg)
	if err != nil {
		return cfg, usageErr("config %s: %s", path, tomlReason(err))
	}
	if u := meta.Undecoded(); len(u) > 0 {
		return cfg, usageErr("config %s: unknown key %s", path, u[0])
	}
	return cfg, nil
}

func tomlReason(err error) string {
	var perr toml.ParseError
	if errors.As(err, &perr) {
		return perr.Message
	}
	if errors.Is(err, fs.ErrNotExist) {
		return "not found"
	}
	return "cannot be read"
}

// secrets reads the secrets files now (each call, so a key written later is seen).
func (a *app) secrets(c *common) (map[string]string, error) {
	var paths []string
	if len(c.secrets) > 0 {
		for _, p := range c.secrets {
			paths = append(paths, secretfile.Paths(p, a.environ, a.home)...)
		}
	} else {
		pointer := ""
		for _, kv := range a.environ {
			if k, v, ok := strings.Cut(kv, "="); ok && strings.EqualFold(k, "SECRETS_FILES") {
				pointer = v
			}
		}
		paths = secretfile.Paths(pointer, a.environ, a.home)
	}
	if len(paths) == 0 {
		return nil, usageErr("no secrets files: give --secrets-file or set SECRETS_FILES")
	}
	values, err := secretfile.Load(paths)
	if err != nil {
		return nil, usageErr("%v", err)
	}
	return values, nil
}

// secretValues returns the values of the named keys, each of which must be set.
func secretValues(values map[string]string, names ...string) ([]string, error) {
	out := make([]string, len(names))
	for i, name := range names {
		if values[name] == "" {
			return nil, usageErr("%s is missing from the secrets files", name)
		}
		out[i] = values[name]
	}
	return out, nil
}

// open reads the config and the secrets files now and returns a bucket client.
func (a *app) open(c *common) (*s3.Client, error) {
	cfg, err := loadConfig(c.config)
	if err != nil {
		return nil, err
	}
	return a.openWith(c, cfg)
}

func (a *app) openWith(c *common, cfg config) (*s3.Client, error) {
	k := cfg.Keys
	if k.Endpoint == "" || k.Bucket == "" || k.KeyID == "" || k.Secret == "" {
		return nil, usageErr("config: [keys] needs endpoint, bucket, key_id and secret")
	}
	values, err := a.secrets(c)
	if err != nil {
		return nil, err
	}
	v, err := secretValues(values, k.Endpoint, k.Bucket, k.KeyID, k.Secret)
	if err != nil {
		return nil, err
	}
	client, err := s3.New(v[0], v[1], sigv4.Creds{KeyID: v[2], Secret: v[3]})
	if err != nil {
		return nil, usageErr("%s: %v", k.Endpoint, err)
	}
	return client, nil
}

// Time limits: an upload gets 120 s, a download of any size 15 minutes, a small call 120 s.
const (
	callLimit     = 120 * time.Second
	downloadLimit = 15 * time.Minute
)
