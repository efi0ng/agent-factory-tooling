package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
)

const base = `model = "m"
ssh_key_file = "k"
model_key_env = "M"
deploy_key_env = "D"
wait_minutes = 1
renew_minutes = 1
model_cap_usd = 1
pod_cap_usd = 1
work_dir = "/work"
base_branch = "main"
%s
[pool]
url = "u"
credentials_file = "c"
[git]
repo_url = "r"
record_ref = "records"
record_folder = "review"
author_name = "a"
author_email = "a@example.com"
[commands]
setup = "s"
install = "i"
check = "c"
run = "r"
report = "p"
%s
[limits]
setup_seconds = 1
install_seconds = 1
harness_seconds = 1
test_seconds = 1
triage_seconds = 1
`

func load(t *testing.T, top, commands string) (config.Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "review.toml")
	if err := os.WriteFile(path, []byte(strings.NewReplacer("\r", "").Replace(sprintf(top, commands))), 0o600); err != nil {
		t.Fatal(err)
	}
	return config.Load(path)
}

func sprintf(top, commands string) string {
	return strings.Replace(strings.Replace(base, "%s", top, 1), "%s", commands, 1)
}

// Claim: a file with catch_dir and commands.test is one pytest entry as before; [[tests]] lists entries of either format;
// the two forms are not mixed, and a folder or format the review cannot use is refused before anything is leased.
func TestOneEntryStillWorksAndTheListTakesPytestAndGotestEntries(t *testing.T) {
	old, err := load(t, `catch_dir = "test/catch"`, `test = "pytest x"`)
	if err != nil {
		t.Fatal(err)
	}
	if got := old.Entries(); len(got) != 1 || got[0] != (config.Test{Dir: "test/catch", Command: "pytest x", Format: "pytest"}) {
		t.Fatalf("the single entry is %+v", got)
	}
	list := `[[tests]]
dir = "test/catch"
command = "pytest x"
format = "pytest"

[[tests]]
dir = "go/catch"
command = "cd go && go test -json ./catch/..."
format = "gotest"
`
	c, err := load(t, list, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Entries(); len(got) != 2 || got[1].Format != "gotest" || got[1].Dir != "go/catch" {
		t.Fatalf("the list is %+v", got)
	}
	for name, bad := range map[string]struct{ top, commands, why string }{
		"both forms":     {"catch_dir = \"x\"\n" + list, "test = \"t\"", "give one or the other"},
		"neither form":   {"", "", "are needed"},
		"unknown format": {strings.Replace(list, `"gotest"`, `"junit"`, 1), "", "is not pytest or gotest"},
		"absolute dir":   {strings.Replace(list, `"go/catch"`, `"/go/catch"`, 1), "", "plain path"},
		"dir climbs":     {strings.Replace(list, `"go/catch"`, `"../catch"`, 1), "", "plain path"},
		"dir used twice": {strings.Replace(list, `"go/catch"`, `"test/catch"`, 1), "", "used twice"},
		"no command":     {strings.Replace(list, `command = "cd go && go test -json ./catch/..."`, "", 1), "", "are needed"},
	} {
		if _, err := load(t, bad.top, bad.commands); err == nil || !strings.Contains(err.Error(), bad.why) {
			t.Errorf("%s: want an error with %q, got %v", name, bad.why, err)
		}
	}
}

// Claim: inactive_minutes is optional (an older file loads, with no inactivity stop) and must be longer than every
// stage's own limit, so a silent stage always ends by its own limit first.
func TestTheInactivityWindowMustBeLongerThanEveryStageLimit(t *testing.T) {
	older, err := load(t, `catch_dir = "c"`, `test = "t"`)
	if err != nil || older.Inactive() != 0 {
		t.Fatalf("a file without inactive_minutes: %v, window %v", err, older.Inactive())
	}
	c, err := load(t, "catch_dir = \"c\"\ninactive_minutes = 1", `test = "t"`) // every limit is 1 s
	if err != nil || c.Inactive().Minutes() != 1 {
		t.Fatalf("a window past every limit: %v", err)
	}
	for _, field := range []*int{&c.Limits.SetupS, &c.Limits.InstallS, &c.Limits.HarnessS, &c.Limits.TestS, &c.Limits.TriageS} {
		saved := *field
		for seconds, ok := range map[int]bool{59: true, 60: false, 61: false} {
			*field = seconds
			if err := c.Validate(); (err == nil) != ok {
				t.Errorf("a limit of %d s against a 60 s window: %v", seconds, err)
			}
		}
		*field = saved
	}
	c.InactiveMinutes = -1
	if err := c.Validate(); err == nil {
		t.Error("a negative window was accepted")
	}
}

// Claim: refuse_if_full is optional and off without it (an older file keeps the rounds).
func TestRefuseIfFullIsOptionalAndOffByDefault(t *testing.T) {
	older, err := load(t, `catch_dir = "c"`, `test = "t"`)
	on, err2 := load(t, "catch_dir = \"c\"\nrefuse_if_full = true", `test = "t"`)
	if err != nil || err2 != nil || older.RefuseIfFull || !on.RefuseIfFull {
		t.Fatalf("older %v (%v), set %v (%v)", older.RefuseIfFull, err, on.RefuseIfFull, err2)
	}
}
