// Package config is the project's review file: the commands, limits, names and git places the review uses. Every
// value is the project's to give (nothing has a default), unknown keys are refused, and no key is ever in the file:
// it names the environment variables that hold them.
package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is the review file.
type Config struct {
	Model        string       `toml:"model"`          // told to the commands as $REVIEW_MODEL and named in the result
	SSHKeyFile   string       `toml:"ssh_key_file"`   // this machine's private key; the pool puts its public key on every pod
	ModelKeyEnv  string       `toml:"model_key_env"`  // the variable holding the model key
	DeployKeyEnv string       `toml:"deploy_key_env"` // the variable holding the repository's deploy key (its text)
	WaitMinutes  int          `toml:"wait_minutes"`   // how long to wait for a pod
	RefuseIfFull bool         `toml:"refuse_if_full"` // optional: a full pool (no idle pod, max_pods reached) says "no pod" at once, and that is final (exit 3)
	RenewMinutes int          `toml:"renew_minutes"`  // how often the lease is renewed
	ModelCapUSD  float64      `toml:"model_cap_usd"`  // the model's spend, both passes together, past which the pass is stopped
	PodCapUSD    float64      `toml:"pod_cap_usd"`    // the lease's own pod cost past which the job is stopped
	WorkDir      string       `toml:"work_dir"`       // on the pod; every run gets a fresh folder in it
	CatchDir     string       `toml:"catch_dir"`      // one test entry's folder (with commands.test); see Tests
	BaseBranch   string       `toml:"base_branch"`    // what the branch is reviewed against: origin/<base_branch>
	RecordDir    string       `toml:"record_dir"`     // without git.record_ref: the local folder a run's record is written to, as <record_dir>/<run id>/
	WorkUser     string       `toml:"work_user"`      // optional: the pod user the harness, report, tests and the review's own git run as; setup, install and check stay root
	Tests        []Test       `toml:"tests"`          // the test entries, instead of catch_dir and commands.test
	SecretFiles  []SecretFile `toml:"secret_files"`   // `review session` only: further keys uploaded as files for the after command
	Pool         Pool         `toml:"pool"`
	Git          Git          `toml:"git"`
	Commands     Commands     `toml:"commands"`
	Limits       Limits       `toml:"limits"`

	// InactiveMinutes is optional: with a pod leased, that long without a byte of output from the stage's command and
	// without a stage change stops the job. It must be longer than every limit; without it there is no inactivity stop.
	InactiveMinutes int `toml:"inactive_minutes"`
}

// Test formats: how an entry's output is read.
const (
	FormatPytest = "pytest" // pytest's output with -rfE
	FormatGoTest = "gotest" // `go test -json`
)

// Test is one place the writer puts catching tests and the command that runs them.
type Test struct {
	Dir     string `toml:"dir"`     // in the clone: where this entry's catching tests go
	Command string `toml:"command"` // runs them (with $REVIEW_CATCH_DIR set to Dir); its output is read as Format
	Format  string `toml:"format"`  // pytest or gotest
}

// SecretFile is a key the caller holds in an environment variable, uploaded to File on the pod (mode 600, never on a
// command line) and handed to the work user.
type SecretFile struct {
	Env  string `toml:"env"`  // the caller's variable holding the key's text
	File string `toml:"file"` // an absolute path on the pod
}

// Pool is how to reach the pod pool's broker.
type Pool struct {
	URL             string `toml:"url"`
	CredentialsFile string `toml:"credentials_file"` // the agent login `pod-pool broker-config` wrote
}

// Git is the repository and where records go.
type Git struct {
	RepoURL      string `toml:"repo_url"`      // cloned on the pod with the deploy key
	RecordRef    string `toml:"record_ref"`    // optional: the branch records are pushed to; without it nothing is pushed
	RecordFolder string `toml:"record_folder"` // the folder on that branch (needed with record_ref); a run's record is <folder>/<run id>/
	AuthorName   string `toml:"author_name"`
	AuthorEmail  string `toml:"author_email"`
}

// Commands run on the pod with bash, in the clone, with the variables the README lists. A command's own failure is a
// nonzero exit.
type Commands struct {
	Setup   string `toml:"setup"`   // makes the clone ready to run its tests
	Install string `toml:"install"` // installs the harness
	Check   string `toml:"check"`   // fails when the installed harness is not the one wanted, before the model is called
	Run     string `toml:"run"`     // one harness pass: the prompt on stdin, the model key in $REVIEW_MODEL_KEY_FILE
	Report  string `toml:"report"`  // prints the harness version on its first line, then what else to record
	Test    string `toml:"test"`    // runs the catching tests of the one entry given by catch_dir; its output is read as pytest's (-rfE)
	After   string `toml:"after"`   // `review session` only: runs as the work user in the clone the pass left
}

// Limits are seconds a command may run before the pod stops it.
type Limits struct {
	SetupS   int `toml:"setup_seconds"` // the clone and the setup together
	InstallS int `toml:"install_seconds"`
	HarnessS int `toml:"harness_seconds"`
	TestS    int `toml:"test_seconds"`
	TriageS  int `toml:"triage_seconds"`
	AfterS   int `toml:"after_seconds"` // `review session` only
}

var (
	nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	dirRe  = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

// Load reads a review file and refuses unknown keys and missing or unusable values.
func Load(path string) (Config, error) { return load(path, false) }

// LoadSession is Load for `review session`: it needs commands.after and limits.after_seconds, and no report, tests or
// triage.
func LoadSession(path string) (Config, error) { return load(path, true) }

func load(path string, session bool) (Config, error) {
	var c Config
	meta, err := toml.DecodeFile(path, &c)
	if err != nil {
		return Config{}, err
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return Config{}, fmt.Errorf("%s: unknown key %s", path, keys[0])
	}
	if err := c.validate(session); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Validate names the first value that is missing or not usable.
func (c Config) Validate() error { return c.validate(false) }

// ValidateSession is Validate for `review session`.
func (c Config) ValidateSession() error { return c.validate(true) }

func (c Config) validate(session bool) error {
	strs := map[string]string{
		"model": c.Model, "ssh_key_file": c.SSHKeyFile, "model_key_env": c.ModelKeyEnv, "deploy_key_env": c.DeployKeyEnv,
		"work_dir": c.WorkDir, "base_branch": c.BaseBranch,
		"pool.url": c.Pool.URL, "pool.credentials_file": c.Pool.CredentialsFile,
		"git.repo_url":    c.Git.RepoURL,
		"git.author_name": c.Git.AuthorName, "git.author_email": c.Git.AuthorEmail,
		"commands.setup": c.Commands.Setup, "commands.install": c.Commands.Install, "commands.check": c.Commands.Check,
		"commands.run": c.Commands.Run,
	}
	ints := map[string]int{
		"wait_minutes": c.WaitMinutes, "renew_minutes": c.RenewMinutes, "limits.setup_seconds": c.Limits.SetupS,
		"limits.install_seconds": c.Limits.InstallS, "limits.harness_seconds": c.Limits.HarnessS,
	}
	if session {
		strs["commands.after"], ints["limits.after_seconds"] = c.Commands.After, c.Limits.AfterS
	} else {
		strs["commands.report"], ints["limits.test_seconds"], ints["limits.triage_seconds"] = c.Commands.Report, c.Limits.TestS, c.Limits.TriageS
	}
	for name, v := range strs {
		if v == "" {
			return fmt.Errorf("%s is needed", name)
		}
	}
	for name, v := range ints {
		if v <= 0 {
			return fmt.Errorf("%s is needed and must be above 0", name)
		}
	}
	if err := c.validateInactive(); err != nil {
		return err
	}
	if c.ModelCapUSD <= 0 || c.PodCapUSD <= 0 {
		return errors.New("model_cap_usd and pod_cap_usd are needed and must be above 0")
	}
	if c.Git.RecordRef != "" && (c.Git.RecordFolder == "" || c.RecordDir != "") {
		return errors.New("git.record_ref needs git.record_folder and no record_dir")
	}
	if c.Git.RecordRef == "" && (c.RecordDir == "" || c.Git.RecordFolder != "") {
		return errors.New("record_dir is needed (with no git.record_ref, nothing is pushed), and git.record_folder is only for a record_ref")
	}
	if c.WorkUser != "" && !SafeName(c.WorkUser) {
		return errors.New("work_user is a user name: letters, digits, . _ -")
	}
	if c.WorkDir[0] != '/' {
		return errors.New("work_dir is an absolute path on the pod")
	}
	if err := c.validateSecretFiles(); err != nil {
		return err
	}
	if session {
		return nil
	}
	return c.validateTests()
}

var (
	envRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	fileRe = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
)

// validateSecretFiles holds each secret file to a variable name and an absolute plain path, both used once.
func (c Config) validateSecretFiles() error {
	envs, files := map[string]bool{c.ModelKeyEnv: true, c.DeployKeyEnv: true}, map[string]bool{}
	for i, f := range c.SecretFiles {
		switch {
		case !envRe.MatchString(f.Env) || !fileRe.MatchString(f.File) || strings.Contains(f.File, ".."):
			return fmt.Errorf("secret_files[%d]: env is a variable name and file an absolute path on the pod (letters, digits, . _ - and /, no ..)", i)
		case envs[f.Env] || files[f.File]:
			return fmt.Errorf("secret_files[%d]: %s or %s is used twice", i, f.Env, f.File)
		}
		envs[f.Env], files[f.File] = true, true
	}
	return nil
}

// validateInactive holds the inactivity window to be longer than every stage's own limit, so a silent stage always ends
// by its own limit first.
func (c Config) validateInactive() error {
	if c.InactiveMinutes < 0 {
		return errors.New("inactive_minutes must be above 0 when given")
	}
	l := c.Limits
	for name, seconds := range map[string]int{"setup_seconds": l.SetupS, "install_seconds": l.InstallS, "harness_seconds": l.HarnessS,
		"test_seconds": l.TestS, "triage_seconds": l.TriageS, "after_seconds": l.AfterS} {
		if c.InactiveMinutes > 0 && c.Inactive() <= time.Duration(seconds)*time.Second {
			return fmt.Errorf("inactive_minutes (%d) must be longer than limits.%s (%d)", c.InactiveMinutes, name, seconds)
		}
	}
	return nil
}

// validateTests holds the entries to their rules: either [[tests]] or the one entry catch_dir and commands.test give,
// never both; each folder is a plain relative path, used once, and each format one the review reads.
func (c Config) validateTests() error {
	if len(c.Tests) > 0 && (c.CatchDir != "" || c.Commands.Test != "") {
		return errors.New("[[tests]] replaces catch_dir and commands.test: give one or the other")
	}
	if len(c.Tests) == 0 && (c.CatchDir == "" || c.Commands.Test == "") {
		return errors.New("catch_dir and commands.test are needed, or at least one [[tests]] entry")
	}
	seen := map[string]bool{}
	for i, t := range c.Entries() {
		switch {
		case t.Dir == "" || t.Command == "" || t.Format == "":
			return fmt.Errorf("tests[%d]: dir, command and format are needed", i)
		case !plainDir(t.Dir):
			return fmt.Errorf("tests[%d]: dir %q must be a plain path relative to the clone (letters, digits, . _ - and /, no ..)", i, t.Dir)
		case t.Format != FormatPytest && t.Format != FormatGoTest:
			return fmt.Errorf("tests[%d]: format %q is not %s or %s", i, t.Format, FormatPytest, FormatGoTest)
		case seen[t.Dir]:
			return fmt.Errorf("tests[%d]: dir %q is used twice", i, t.Dir)
		}
		seen[t.Dir] = true
	}
	return nil
}

// Entries is the test entries: [[tests]], or the one pytest entry that catch_dir and commands.test give.
func (c Config) Entries() []Test {
	if len(c.Tests) > 0 {
		return c.Tests
	}
	return []Test{{Dir: c.CatchDir, Command: c.Commands.Test, Format: FormatPytest}}
}

func plainDir(d string) bool {
	if d[0] == '/' || !dirRe.MatchString(d) {
		return false
	}
	for _, part := range strings.Split(d, "/") {
		if part == "" || part == ".." {
			return false
		}
	}
	return true
}

// RecordPath is where a run's record is: the folder on the records branch, or on this machine with no record_ref.
func (c Config) RecordPath(runID string) string {
	if c.Git.RecordRef == "" {
		return strings.TrimRight(filepath.ToSlash(c.RecordDir), "/") + "/" + runID
	}
	return c.Git.RecordFolder + "/" + runID
}

func (c Config) Wait() time.Duration  { return time.Duration(c.WaitMinutes) * time.Minute }
func (c Config) Renew() time.Duration { return time.Duration(c.RenewMinutes) * time.Minute }

// Inactive is the inactivity window; zero means none.
func (c Config) Inactive() time.Duration { return time.Duration(c.InactiveMinutes) * time.Minute }

// SafeName is whether a plan or branch can be part of a path and a shell word on the pod.
func SafeName(s string) bool { return nameRe.MatchString(s) }
