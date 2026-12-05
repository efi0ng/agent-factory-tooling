package run_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/review/publish"
	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
)

// Claim: a config with no record_ref gets the local publisher (no git), and a run with it leaves its record in
// record_dir/<run id>/, the layout a push puts under <record_folder>/<run id>/, with nothing pushed.
func TestNoRecordRefKeepsTheRecordInALocalFolder(t *testing.T) {
	dir := t.TempDir()
	r := newRig(t)
	cfg := &r.job.Config
	cfg.Git.RecordRef, cfg.Git.RecordFolder, cfg.RecordDir = "", "", dir
	if err := cfg.Validate(); err != nil {
		t.Fatalf("a config with record_dir and no record_ref is refused: %v", err)
	}
	pub := publish.For(*cfg, deploySent)
	if _, local := pub.(publish.Local); !local {
		t.Fatalf("publisher is %T, want the local one: a git publisher would push", pub)
	}
	deps := r.deps()
	deps.Publisher = pub
	code := run.Run(t.Context(), deps, r.job)
	res := r.result()
	if code != run.ExitRan || !res.Published || res.Record != filepath.ToSlash(dir)+"/"+res.RunID {
		t.Fatalf("exit %d, published %v (%s), record %q", code, res.Published, res.PublishNote, res.Record)
	}
	for _, name := range []string{"result.json", "harness.txt"} {
		if data, err := os.ReadFile(filepath.Join(dir, res.RunID, name)); err != nil || len(data) == 0 {
			t.Errorf("%s is not in the local record: %v", name, err)
		}
	}
}
