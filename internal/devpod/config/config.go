// Package config is the project's dev-pod file: who the pod's session is, what is set up on it and which files it is
// given. Every value is the project's to give (nothing has a default, except where the key says), unknown keys are refused, and no secret is ever
// in the file: a secret file names the environment variable that holds its text.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Harnesses are the sessions a pod can be brought up for.
var Harnesses = []string{"claude", "pi", "opencode"}

// Config is the dev-pod file.
type Config struct {
	SSHKeyFile     string   `toml:"ssh_key_file"`      // the caller's own private key, made when missing; its public key goes on the pod
	PoolSSHKeyFile string   `toml:"pool_ssh_key_file"` // the pool's private key: `up` logs in with it first, as root (it is the only key a new pod holds)
	WorkUser       string   `toml:"work_user"`         // the pod user the session runs as: never root
	WaitMinutes    int      `toml:"wait_minutes"`      // how long `up` waits for a pod
	IdleMinutes    int      `toml:"idle_minutes"`      // idle this long with nothing unpushed, and the pod goes
	Repos          []string `toml:"repos"`             // absolute paths on the pod; the look reads each and all its worktrees
	IdleIgnore     []string `toml:"idle_ignore"`       // names of the work user's programs that are no work: the harness, its servers, shells
	// IdleIgnoreChildren are those of IdleIgnore that run commands of their own with nobody working (a terminal server).
	IdleIgnoreChildren []string     `toml:"idle_ignore_children"`
	SetupSeconds       int          `toml:"setup_seconds"`
	UpdateSeconds      int          `toml:"update_seconds"` // with `--latest`
	Commands           Commands     `toml:"commands"`
	SecretFiles        []SecretFile `toml:"secret_files"`
	Pool               Pool         `toml:"pool"`
	Report             *Report      `toml:"report"`    // absent: the pod does not report
	NeedsYou           *NeedsYou    `toml:"needs_you"` // absent: the pod sends no questions to the owner (it needs [report]: the session that holds the login)
}

// Commands run on the pod as the work user, with bash. A command's own failure is a nonzero exit.
type Commands struct {
	Setup  string            `toml:"setup"`  // makes the pod ready: the clone, the settings, the folders
	Update map[string]string `toml:"update"` // for `--latest`: one command for each harness it can bring up
}

// SecretFile is a key the caller holds in an environment variable, uploaded to File on the pod (mode 600, owned by the
// work user, never on a command line).
type SecretFile struct {
	Env  string `toml:"env"`
	File string `toml:"file"` // an absolute path on the pod
}

// Pool is how to reach the pod pool's broker: the agents' login (request, release) and the monitor's (list).
type Pool struct {
	URL                    string `toml:"url"`
	CredentialsFile        string `toml:"credentials_file"`
	MonitorCredentialsFile string `toml:"monitor_credentials_file"`
}

// Report is how a pod's guard reports its state to whoever watches the pods, through cistore: `up` asks the broker (with
// the driver login, from this machine) for a job token named for the pod, and puts it where only root can read it.
type Report struct {
	Broker                string `toml:"broker"`                  // the broker's address as the pod reaches it (its tailnet address), and this machine too
	DriverCredentialsFile string `toml:"driver_credentials_file"` // the driver login that may ask for tokens
	Kind                  string `toml:"kind"`                    // a report-only kind of cistore serve
	Cistore               string `toml:"cistore"`                 // cistore on the pod; DefaultCistore when empty
	Status                string `toml:"status"`                  // optional: a command that prints one JSON line, run as the work user
}

// NeedsYou is how a pod's guard keeps the owner's list of what waits on them: it runs `needs-you sync` as the work user, its
// broker calls going through cistore's session (root's), and keeps a pod with an unanswered question past idle_minutes.
type NeedsYou struct {
	Binary         string `toml:"binary"`          // needs-you on the pod; DefaultNeedsYou when empty
	File           string `toml:"file"`            // the pod's needs-you file: source = "pod.<id>" and a state_dir the work user may write; no [broker] is read
	EverySeconds   int    `toml:"every_seconds"`   // how often `sync` runs
	TimeoutSeconds int    `toml:"timeout_seconds"` // a run is stopped after this; it must leave sync's wait of up to 60 s to type an answer
	KeepHours      int    `toml:"keep_hours"`      // a pod with an unanswered question is kept this long idle (the pool's own limit is the hard one)
}

// DefaultNeedsYou is where the project's image holds needs-you.
const DefaultNeedsYou = "/usr/local/bin/needs-you"

// BinaryPath is needs-you on the pod.
func (n NeedsYou) BinaryPath() string {
	if n.Binary == "" {
		return DefaultNeedsYou
	}
	return n.Binary
}

// minNeedsTimeout leaves the typing's wait of 60 s room to finish, and the calls before and after it.
const minNeedsTimeout = 90

// DefaultCistore is where the project's image holds cistore.
const DefaultCistore = "/usr/local/bin/cistore"

// CistorePath is cistore on the pod.
func (r Report) CistorePath() string {
	if r.Cistore == "" {
		return DefaultCistore
	}
	return r.Cistore
}

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	progRe = regexp.MustCompile(`^[A-Za-z0-9._+:-]+$`)
	idRe   = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	envRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	pathRe = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

// Load reads a dev-pod file and refuses unknown keys and missing or unusable values.
func Load(path string) (Config, error) {
	var c Config
	meta, err := toml.DecodeFile(path, &c)
	if err != nil {
		return Config{}, err
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return Config{}, fmt.Errorf("%s: unknown key %s", path, keys[0])
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Validate names the first value that is missing or not usable.
func (c Config) Validate() error {
	for name, v := range map[string]string{"ssh_key_file": c.SSHKeyFile, "pool_ssh_key_file": c.PoolSSHKeyFile, "work_user": c.WorkUser,
		"commands.setup": c.Commands.Setup, "pool.url": c.Pool.URL, "pool.credentials_file": c.Pool.CredentialsFile,
		"pool.monitor_credentials_file": c.Pool.MonitorCredentialsFile} {
		if v == "" {
			return fmt.Errorf("%s is needed", name)
		}
	}
	for name, v := range map[string]int{"wait_minutes": c.WaitMinutes, "idle_minutes": c.IdleMinutes, "setup_seconds": c.SetupSeconds, "update_seconds": c.UpdateSeconds} {
		if v <= 0 {
			return fmt.Errorf("%s is needed and must be above 0", name)
		}
	}
	if !nameRe.MatchString(c.WorkUser) || c.WorkUser == "root" {
		return errors.New("work_user is a user name (letters, digits, . _ -), never root")
	}
	if len(c.Repos) == 0 {
		return errors.New("repos is needed: the repositories the look reads")
	}
	for _, r := range c.Repos {
		if !pathRe.MatchString(r) || strings.Contains(r, "..") {
			return fmt.Errorf("repos: %q is not an absolute plain path on the pod (letters, digits, . _ - and /, no ..)", r)
		}
	}
	for _, n := range c.IdleIgnore {
		if !progRe.MatchString(n) {
			return fmt.Errorf("idle_ignore: %q is not a program name", n)
		}
	}
	for _, n := range c.IdleIgnoreChildren {
		if !slices.Contains(c.IdleIgnore, n) {
			return fmt.Errorf("idle_ignore_children: %q is not in idle_ignore", n)
		}
	}
	for h := range c.Commands.Update {
		if !Known(h) {
			return fmt.Errorf("commands.update.%s: not a harness (%s)", h, strings.Join(Harnesses, ", "))
		}
	}
	if c.Report != nil {
		if err := c.Report.validate(); err != nil {
			return err
		}
	}
	if c.NeedsYou != nil {
		if err := c.validateNeedsYou(); err != nil {
			return err
		}
	}
	return c.validateSecretFiles()
}

func (c Config) validateNeedsYou() error {
	n := c.NeedsYou
	if c.Report == nil {
		return errors.New("[needs_you] needs [report]: the broker is reached through cistore's session")
	}
	for name, v := range map[string]string{"needs_you.file": n.File, "needs_you.binary": n.Binary} {
		if (v != "" || name == "needs_you.file") && (!pathRe.MatchString(v) || strings.Contains(v, "..")) {
			return fmt.Errorf("%s: %q is not an absolute plain path on the pod", name, v)
		}
	}
	if n.EverySeconds < 30 {
		return errors.New("needs_you.every_seconds is needed and must be at least 30")
	}
	if n.TimeoutSeconds < minNeedsTimeout {
		return fmt.Errorf("needs_you.timeout_seconds is needed and must be at least %d: `sync` may wait 60 s to type an answer", minNeedsTimeout)
	}
	if n.KeepHours <= 0 || time.Duration(n.KeepHours)*time.Hour < c.Idle() {
		return errors.New("needs_you.keep_hours is needed and must not be shorter than idle_minutes")
	}
	return nil
}

func (r Report) validate() error {
	for name, v := range map[string]string{"report.broker": r.Broker, "report.driver_credentials_file": r.DriverCredentialsFile, "report.kind": r.Kind} {
		if v == "" {
			return fmt.Errorf("%s is needed when the file has [report]", name)
		}
	}
	if !idRe.MatchString(r.Kind) {
		return errors.New("report.kind is a kind name (lower-case letters, digits and -)")
	}
	if r.Cistore != "" && (!pathRe.MatchString(r.Cistore) || strings.Contains(r.Cistore, "..")) {
		return fmt.Errorf("report.cistore: %q is not an absolute plain path on the pod", r.Cistore)
	}
	return nil
}

func (c Config) validateSecretFiles() error {
	envs, files := map[string]bool{}, map[string]bool{}
	for i, f := range c.SecretFiles {
		switch {
		case !envRe.MatchString(f.Env) || !pathRe.MatchString(f.File) || strings.Contains(f.File, ".."):
			return fmt.Errorf("secret_files[%d]: env is a variable name and file an absolute plain path on the pod (letters, digits, . _ - and /, no ..)", i)
		case envs[f.Env] || files[f.File]:
			return fmt.Errorf("secret_files[%d]: %s or %s is used twice", i, f.Env, f.File)
		}
		envs[f.Env], files[f.File] = true, true
	}
	return nil
}

// Known is whether a harness is one a pod can be brought up for.
func Known(harness string) bool {
	for _, h := range Harnesses {
		if h == harness {
			return true
		}
	}
	return false
}

// SafeName is whether a plan can be part of a pod's name and a shell word.
func SafeName(s string) bool { return nameRe.MatchString(s) }

func (c Config) Wait() time.Duration { return time.Duration(c.WaitMinutes) * time.Minute }
func (c Config) Idle() time.Duration { return time.Duration(c.IdleMinutes) * time.Minute }

// Path is a file name of this machine with a leading "~" expanded.
func Path(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}
