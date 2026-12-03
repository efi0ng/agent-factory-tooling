package run_test

import (
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
)

const failingTest = "=== short test summary info ===\nFAILED t::one - assert\n=== 1 failed in 1.00s ===\n"

// Claim: with a work user, every command after install (both passes, the report, the tests, the triage fingerprint
// that runs git in the clone, the record's packing) runs as that user, setup and install stay root; with none,
// nothing is switched.
func TestTheWorkUserRunsEveryCommandAfterInstallAndNoneIsSwitchedWithoutOne(t *testing.T) {
	asUser := "setpriv --reuid=agent --regid=agent --init-groups env HOME="
	for _, user := range []string{"agent", ""} {
		r := newRig(t)
		r.job.Config.WorkUser = user
		r.pod.on["tests"] = exits(1, failingTest)
		if code, _ := r.run(); code != run.ExitRan {
			t.Fatalf("exit %d: %s", code, r.output())
		}
		seen := map[string]int{}
		for _, cmd := range r.pod.cmds {
			kind := kindOf(cmd)
			switched := strings.HasPrefix(cmd, asUser)
			rootKind := kind == "setup" || kind == "install" || kind == "other"
			if user == "" || rootKind {
				if switched {
					t.Errorf("work user %q: %s command was switched: %.80s", user, kind, cmd)
				}
			} else if !switched {
				t.Errorf("work user %q: %s command was not switched: %.80s", user, kind, cmd)
			}
			seen[kind]++
		}
		for _, kind := range []string{"setup", "install", "writer", "report", "tests", "fingerprint", "triage", "fetch"} {
			if seen[kind] == 0 {
				t.Errorf("work user %q: no %s command ran", user, kind)
			}
		}
		if user != "" && !strings.Contains(strings.Join(r.pod.cmds, "\n"), `chown '\''agent'\'' `) {
			t.Error("the triage input was not handed to the work user")
		}
	}
}

// Claim: a work user that is not a plain user name is refused before anything is leased.
func TestAWorkUserThatIsNotAPlainNameIsRefused(t *testing.T) {
	for _, bad := range []string{"a b", "agent;id", "$(id)"} {
		c := testConfig()
		c.WorkUser = bad
		if c.Validate() == nil {
			t.Errorf("work_user %q was accepted", bad)
		}
	}
	c := testConfig()
	c.WorkUser = "agent"
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}
