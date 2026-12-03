// Package config is the project's review file: the commands, limits, names and git places the review uses. Every
// value is the project's to give (nothing has a default), unknown keys are refused, and no key is ever in the file:
// it names the environment variables that hold them.
package config

import (
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is the review file.
type Config struct {
	Model        string   `toml:"model"`          // told to the commands as $REVIEW_MODEL and named in the result
	SSHKeyFile   string   `toml:"ssh_key_file"`   // this machine's private key; the pool puts its public key on every pod
	ModelKeyEnv  string   `toml:"model_key_env"`  // the variable holding the model key
	DeployKeyEnv string   `toml:"deploy_key_env"` // the variable holding the repository's deploy key (its text)
	WaitMinutes  int      `toml:"wait_minutes"`   // how long to wait for a pod
	RenewMinutes int      `toml:"renew_minutes"`  // how often the lease is renewed
	ModelCapUSD  float64  `toml:"model_cap_usd"`  // the model's spend, both passes together, past which the pass is stopped
	PodCapUSD    float64  `toml:"pod_cap_usd"`    // the lease's own pod cost past which the job is stopped
	WorkDir      string   `toml:"work_dir"`       // on the pod; every run gets a fresh folder in it
	CatchDir     string   `toml:"catch_dir"`      // in the clone: where the catching tests go
	BaseBranch   string   `toml:"base_branch"`    // what the branch is reviewed against: origin/<base_branch>
	WorkUser     string   `toml:"work_user"`      // optional: the pod user the harness, report, tests and the review's own git run as; setup, install and check stay root
	Pool         Pool     `toml:"pool"`
	Git          Git      `toml:"git"`
	Commands     Commands `toml:"commands"`
	Limits       Limits   `toml:"limits"`
}

// Pool is how to reach the pod pool's broker.
type Pool struct {
	URL             string `toml:"url"`
	CredentialsFile string `toml:"credentials_file"` // the agent login `pod-pool broker-config` wrote
}

// Git is the repository and where records go.
type Git struct {
	RepoURL      string `toml:"repo_url"`      // cloned on the pod with the deploy key
	RecordRef    string `toml:"record_ref"`    // the branch records are pushed to
	RecordFolder string `toml:"record_folder"` // the folder on it; a run's record is <folder>/<run id>/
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
	Test    string `toml:"test"`    // runs the catching tests; its output is read as pytest's (-rfE)
}

// Limits are seconds a command may run before the pod stops it.
type Limits struct {
	SetupS   int `toml:"setup_seconds"` // the clone and the setup together
	InstallS int `toml:"install_seconds"`
	HarnessS int `toml:"harness_seconds"`
	TestS    int `toml:"test_seconds"`
	TriageS  int `toml:"triage_seconds"`
}

var nameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Load reads a review file and refuses unknown keys and missing or unusable values.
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
	for name, v := range map[string]string{
		"model": c.Model, "ssh_key_file": c.SSHKeyFile, "model_key_env": c.ModelKeyEnv, "deploy_key_env": c.DeployKeyEnv,
		"work_dir": c.WorkDir, "catch_dir": c.CatchDir, "base_branch": c.BaseBranch,
		"pool.url": c.Pool.URL, "pool.credentials_file": c.Pool.CredentialsFile,
		"git.repo_url": c.Git.RepoURL, "git.record_ref": c.Git.RecordRef, "git.record_folder": c.Git.RecordFolder,
		"git.author_name": c.Git.AuthorName, "git.author_email": c.Git.AuthorEmail,
		"commands.setup": c.Commands.Setup, "commands.install": c.Commands.Install, "commands.check": c.Commands.Check,
		"commands.run": c.Commands.Run, "commands.report": c.Commands.Report, "commands.test": c.Commands.Test,
	} {
		if v == "" {
			return fmt.Errorf("%s is needed", name)
		}
	}
	for name, v := range map[string]int{
		"wait_minutes": c.WaitMinutes, "renew_minutes": c.RenewMinutes, "limits.setup_seconds": c.Limits.SetupS,
		"limits.install_seconds": c.Limits.InstallS, "limits.harness_seconds": c.Limits.HarnessS,
		"limits.test_seconds": c.Limits.TestS, "limits.triage_seconds": c.Limits.TriageS,
	} {
		if v <= 0 {
			return fmt.Errorf("%s is needed and must be above 0", name)
		}
	}
	if c.ModelCapUSD <= 0 || c.PodCapUSD <= 0 {
		return errors.New("model_cap_usd and pod_cap_usd are needed and must be above 0")
	}
	if c.WorkUser != "" && !SafeName(c.WorkUser) {
		return errors.New("work_user is a user name: letters, digits, . _ -")
	}
	if c.WorkDir[0] != '/' || c.CatchDir[0] == '/' {
		return errors.New("work_dir is an absolute path on the pod and catch_dir is relative to the clone")
	}
	return nil
}

func (c Config) Wait() time.Duration  { return time.Duration(c.WaitMinutes) * time.Minute }
func (c Config) Renew() time.Duration { return time.Duration(c.RenewMinutes) * time.Minute }

// SafeName is whether a plan or branch can be part of a path and a shell word on the pod.
func SafeName(s string) bool { return nameRe.MatchString(s) }
