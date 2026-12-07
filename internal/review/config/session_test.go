package config_test

import (
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
)

func sessionConfig() config.Config {
	return config.Config{Model: "m", ModelKeyEnv: "M", DeployKeyEnv: "D", WaitMinutes: 1, RenewMinutes: 1, ModelCapUSD: 1, PodCapUSD: 1,
		WorkDir: "/work", BaseBranch: "main", SSHKeyFile: "k", RecordDir: "/records", Pool: config.Pool{URL: "u", CredentialsFile: "c"},
		Git:         config.Git{RepoURL: "r", AuthorName: "a", AuthorEmail: "a@example.com"},
		Commands:    config.Commands{Setup: "s", Install: "i", Check: "c", Run: "r", After: "a"},
		Limits:      config.Limits{SetupS: 1, InstallS: 1, HarnessS: 1, AfterS: 1},
		SecretFiles: []config.SecretFile{{Env: "APP_KEY", File: "/work/keys/app.pem"}}}
}

// Claim: a session needs commands.after and limits.after_seconds but no report, tests or triage limit; the review's own
// file rules are unchanged; secret files are a variable name and an absolute plain path, each used once and never the
// model or deploy key's variable; the inactivity window must also outlast the after command.
func TestASessionFileNeedsAfterAndSecretFilesAreHeldToPlainNames(t *testing.T) {
	if err := sessionConfig().ValidateSession(); err != nil {
		t.Fatal(err)
	}
	if sessionConfig().Validate() == nil {
		t.Error("a session file passed as a review file")
	}
	cases := map[string]func(*config.Config){
		"commands.after":       func(c *config.Config) { c.Commands.After = "" },
		"limits.after_seconds": func(c *config.Config) { c.Limits.AfterS = 0 },
		"secret_files[0]":      func(c *config.Config) { c.SecretFiles[0].File = "relative/key" },
		"secret_files[0] ..":   func(c *config.Config) { c.SecretFiles[0].File = "/work/../etc/key" },
		"secret_files[0] name": func(c *config.Config) { c.SecretFiles[0].Env = "A B" },
		"secret_files[1] twice": func(c *config.Config) {
			c.SecretFiles = append(c.SecretFiles, config.SecretFile{Env: "OTHER", File: "/work/keys/app.pem"})
		},
		"secret_files[1] model": func(c *config.Config) {
			c.SecretFiles = append(c.SecretFiles, config.SecretFile{Env: "M", File: "/work/keys/x"})
		},
		"inactive_minutes (1) m": func(c *config.Config) { c.InactiveMinutes, c.Limits.AfterS = 1, 61 },
	}
	for want, mutate := range cases {
		c := sessionConfig()
		mutate(&c)
		if err := c.ValidateSession(); err == nil || !strings.Contains(err.Error(), strings.Fields(want)[0]) {
			t.Errorf("%s: got %v", want, err)
		}
	}
}
