package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Claim: the callers' commands read what the service answers: exit 0 with --json printing the reply as received; exit 3
// for an id the service has no record of (told apart from exit 1, no answer at all, and from a refused start); exit 2
// for a wrong command line.
func TestCommandsTellAnUnknownJobFromNoAnswer(t *testing.T) {
	dir := t.TempDir()
	if err := brokerconf.Write(dir, pool.Broker{Listen: "127.0.0.1:-1", StoreDir: filepath.Join(dir, "js")}, nil); err != nil {
		t.Fatal(err)
	}
	srv := pooltest.Server(t, filepath.Join(dir, brokerconf.ConfigFile))
	creds := func(file string) brokerconf.Credentials {
		c, err := brokerconf.LoadCredentials(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	service := pooltest.Connect(t, srv, nats.UserInfo(creds(brokerconf.JobsCred).User, creds(brokerconf.JobsCred).Password))
	exe, _ := os.Executable()
	file := filepath.Join(dir, "jobs.toml")
	text := fmt.Sprintf("grace_seconds = 1\nlog_dir = %q\n[broker]\nurl = %q\ncredentials_file = %q\n[kinds.noop]\ncommand = [%q, \"-test.run=^$\"]\ndir = %q\ntime_limit_seconds = 30\n",
		filepath.ToSlash(filepath.Join(dir, "logs")), srv.ClientURL(), filepath.ToSlash(filepath.Join(dir, brokerconf.CallerCred)),
		filepath.ToSlash(exe), filepath.ToSlash(dir))
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := jobs.LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	js, _ := jetstream.New(service)
	ctx, cancel := context.WithCancel(context.Background())
	m, err := jobs.Open(ctx, jobs.Options{Config: cfg, JS: js})
	if err != nil {
		t.Fatal(err)
	}
	stop, err := m.Serve(service)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); m.Wait() })

	do := func(args ...string) (int, string) {
		var out, errs bytes.Buffer
		code := run(append(args[:1:1], append([]string{"--config", file, "--timeout", "3"}, args[1:]...)...), &out, &errs)
		return code, out.String() + errs.String()
	}
	if code, out := do("start", "--json", "j1", "noop"); code != 0 || !strings.Contains(out, `"ok":true`) || !strings.Contains(out, `"id":"j1"`) {
		t.Errorf("start: %d %s", code, out)
	}
	if code, out := do("get", "--json", "j1"); code != 0 {
		t.Errorf("get: %d %s", code, out)
	} else if err := json.Unmarshal([]byte(out), &jobs.Reply{}); err != nil {
		t.Errorf("get --json is not the reply: %s", out)
	}
	if code, out := do("list"); code != 0 || !strings.Contains(out, "j1 noop") {
		t.Errorf("list: %d %s", code, out)
	}
	if code, out := do("get", "--json", "never"); code != exitUnknown || !strings.Contains(out, `"unknown":true`) {
		t.Errorf("get of an unknown id: %d %s", code, out)
	}
	if code, out := do("stop", "never"); code != exitUnknown {
		t.Errorf("stop of an unknown id: %d %s", code, out)
	}
	if code, out := do("start", "j2", "no-such-kind"); code != exitFailed || !strings.Contains(out, "no job kind") {
		t.Errorf("a refused start: %d %s", code, out)
	}
	if code, _ := do("start", "j3"); code != exitUsage {
		t.Errorf("start with no kind: %d", code)
	}
	stop()
	if code, out := do("get", "j1"); code != exitFailed || !strings.Contains(out, "did not answer") {
		t.Errorf("no answer: %d %s", code, out)
	}
}
