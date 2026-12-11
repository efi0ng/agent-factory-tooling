package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod/config"
)

const good = `
ssh_key_file = "~/.ssh/dev-pod"
pool_ssh_key_file = "/keys/pool"
work_user = "agent"
wait_minutes = 10
idle_minutes = 30
repos = ["/home/agent/work/main"]
idle_ignore = ["bash", "sshd", "tmux:"]
setup_seconds = 600
update_seconds = 300
[commands]
setup = "git clone ..."
[commands.update]
claude = "npm update"
[[secret_files]]
env = "TOKEN"
file = "/home/agent/.secrets/token"
[pool]
url = "nats://broker.example:4222"
credentials_file = "/c/agent.json"
monitor_credentials_file = "/c/monitor.json"
`

// The project's file is refused for an unknown key, a work user of root, a repository or secret file path that is not a
// plain absolute one, a harness that does not exist and a missing value; the good file loads.
func TestTheProjectFileIsHeldToItsRules(t *testing.T) {
	load := func(text string) error {
		path := filepath.Join(t.TempDir(), "dev-pod.toml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := config.Load(path)
		return err
	}
	if err := load(good); err != nil {
		t.Fatal(err)
	}
	const report = "\n[report]\nbroker = \"nats://100.64.0.1:4222\"\ndriver_credentials_file = \"~/driver.json\"\nkind = \"dev-pod\"\nstatus = \"echo '{}'\"\n"
	if err := load(good + report); err != nil {
		t.Fatal(err)
	}
	const needs = "\n[needs_you]\nfile = \"/etc/needs-you.toml\"\nevery_seconds = 60\ntimeout_seconds = 120\nkeep_hours = 12\n"
	if err := load(good + report + needs); err != nil {
		t.Fatal(err)
	}
	for want, text := range map[string]string{
		"needs [report]":            good + needs,
		"every_seconds is needed":   good + report + strings.Replace(needs, "every_seconds = 60", "every_seconds = 5", 1),
		"timeout_seconds is needed": good + report + strings.Replace(needs, "timeout_seconds = 120", "timeout_seconds = 60", 1),
		"keep_hours is needed":      good + report + strings.Replace(needs, "keep_hours = 12", "keep_hours = 0", 1),
		"needs_you.file":            good + report + strings.Replace(needs, "/etc/needs-you.toml", "etc/x", 1),
		"unknown key":               good + "\nextra = 1\n",
		"report.kind is needed":     good + strings.Replace(report, `kind = "dev-pod"`, "", 1),
		"report.kind is a kind":     good + strings.Replace(report, `"dev-pod"`, `"Dev.Pod"`, 1),
		"report.cistore":            good + report + "cistore = \"bin/cistore\"\n",
		"never root":                strings.Replace(good, `work_user = "agent"`, `work_user = "root"`, 1),
		"absolute plain path":       strings.Replace(good, "/home/agent/work/main", "work/../main", 1),
		"used twice":                good + "[[secret_files]]\nenv = \"TOKEN\"\nfile = \"/x/y\"\n",
		"not a harness":             strings.Replace(good, "claude = ", "emacs = ", 1),
		"idle_minutes is needed":    strings.Replace(good, "idle_minutes = 30", "", 1),
		"not a program name":        strings.Replace(good, `"sshd"`, `"a b"`, 1),
		"is not in idle_ignore":     strings.Replace(good, "setup_seconds", "idle_ignore_children = [\"hc\"]\nsetup_seconds", 1),
	} {
		if err := load(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %q, got %v", want, err)
		}
	}
}
