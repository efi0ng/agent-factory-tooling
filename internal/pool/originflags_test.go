package pool_test

import (
	"flag"
	"io"
	"os"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// Claim: --asked-by and --asked-for, with this machine's host name, make the request's origin; neither flag, no origin;
// a "by" that is none of the three is refused.
func TestOriginFlagsGiveTheOriginWithTheHostName(t *testing.T) {
	parse := func(args ...string) (*pool.Origin, error) {
		f := flag.NewFlagSet("x", flag.ContinueOnError)
		f.SetOutput(io.Discard)
		origin := pool.OriginFlags(f)
		if err := f.Parse(args); err != nil {
			t.Fatal(err)
		}
		return origin()
	}
	host, _ := os.Hostname()
	if o, err := parse("--asked-by", "schedule", "--asked-for", "PR 7"); err != nil || o == nil || *o != (pool.Origin{By: "schedule", Machine: host, For: "PR 7"}) {
		t.Errorf("origin %+v, %v", o, err)
	}
	if o, err := parse(); err != nil || o != nil {
		t.Errorf("no flags: %+v, %v", o, err)
	}
	if _, err := parse("--asked-by", "me"); err == nil {
		t.Error("an unknown asked-by was accepted")
	}
}
