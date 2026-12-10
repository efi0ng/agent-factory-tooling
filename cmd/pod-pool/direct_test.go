package main

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
)

// Claim: `list --provider` and `sweep` use only the providers, with no broker (the file names none, so a connection
// would fail), and touch only names with the prefix: "x-ci-1", "x-abc123-1" and "x-reviewer-1" are neither shown nor
// removed.
func TestListAndSweepUseOnlyTheProvidersAndOnlyThePrefix(t *testing.T) {
	fake := pooltest.NewFake(1)
	for _, name := range []string{"x-review-1", "x-review-2", "x-ci-1", "x-abc123-1", "x-reviewer-1"} {
		fake.Add(name)
	}
	was := buildProviders
	buildProviders = func(pool.Config, bool, *slog.Logger) ([]pool.Provider, error) { return []pool.Provider{fake}, nil }
	t.Cleanup(func() { buildProviders = was })
	config := filepath.Join(t.TempDir(), "pool.toml")
	text := "prefix = \"x-review-\"\nmax_pods = 2\nlease_minutes = 25\nidle_minutes = 5\nbackstop_minutes = 15\n"
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	if code := run([]string{"list", "--config", config, "--provider"}, &out, &errs); code != 0 {
		t.Fatalf("list: %d %s", code, errs.String())
	}
	if want := "x-review-1\tfake\nx-review-2\tfake\n"; out.String() != want {
		t.Fatalf("listed %q, want %q", out.String(), want)
	}
	out.Reset()
	if code := run([]string{"sweep", "--config", config}, &out, &errs); code != 0 {
		t.Fatalf("sweep: %d %s", code, errs.String())
	}
	if want := []string{"x-review-1", "x-review-2"}; !slices.Equal(fake.Removed(), want) || strings.Count(out.String(), "removed") != 2 {
		t.Fatalf("removed %v: %s", fake.Removed(), out.String())
	}
	for _, name := range []string{"x-ci-1", "x-abc123-1", "x-reviewer-1"} {
		if !fake.Has(name) {
			t.Errorf("%s was removed", name)
		}
	}
}

// Claim: `list --provider` prints every provider that answers, then fails naming the one that did not.
func TestListProviderPrintsWhatAnswersThenFailsNamingTheRest(t *testing.T) {
	bad, good := pooltest.NewFake(1), pooltest.NewFake(1)
	bad.Label, good.Label = "bad", "good"
	bad.ListErr = errors.New("boom")
	good.Add("x-review-1")
	was := buildProviders
	buildProviders = func(pool.Config, bool, *slog.Logger) ([]pool.Provider, error) { return []pool.Provider{bad, good}, nil }
	t.Cleanup(func() { buildProviders = was })
	config := filepath.Join(t.TempDir(), "pool.toml")
	text := "prefix = \"x-review-\"\nmax_pods = 2\nlease_minutes = 25\nidle_minutes = 5\nbackstop_minutes = 15\n"
	if err := os.WriteFile(config, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	code := run([]string{"list", "--config", config, "--provider"}, &out, &errs)
	if code == 0 || out.String() != "x-review-1\tgood\n" || !strings.Contains(errs.String(), "bad: boom") {
		t.Fatalf("exit %d, out %q, errs %q", code, out.String(), errs.String())
	}
}
