package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou/local"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// With the service out of reach `list` still prints the last list sync kept and its time, marked offline; `answer`
// fails and says what it could; a wrong command line or file exits 2.
func TestListWithTheServiceOutOfReachPrintsTheLastListAndItsTime(t *testing.T) {
	dir := t.TempDir()
	if err := brokerconf.Write(dir, pool.Broker{Listen: "127.0.0.1:-1", StoreDir: filepath.Join(dir, "js")}, nil); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state")
	file := filepath.Join(dir, "computer.toml")
	text := fmt.Sprintf("source = \"pc.laptop\"\nstate_dir = %q\n[broker]\nurl = \"nats://127.0.0.1:1\"\ncredentials_file = %q\n",
		filepath.ToSlash(state), filepath.ToSlash(filepath.Join(dir, brokerconf.OwnerCred)))
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2030, 1, 1, 10, 0, 0, 0, time.UTC)
	last := local.Listed{Merged: local.Merged{At: at, Sources: []needsyou.SourceView{{Source: "pc.laptop",
		Questions: []needsyou.QuestionView{{Question: needsyou.Question{Session: "s", Title: "Keep the rules?"}}}}}}}
	if err := (local.Store{Dir: state}).SaveListed(last); err != nil {
		t.Fatal(err)
	}

	var out, errs bytes.Buffer
	if code := run([]string{"list", "--config", file}, &out, &errs); code != 0 {
		t.Fatalf("list: %d %s", code, errs.String())
	}
	var got local.Merged
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || !got.Offline || !got.At.Equal(at) || got.Sources[0].Questions[0].Title != "Keep the rules?" {
		t.Errorf("list printed %s (%v)", out.String(), err)
	}
	out.Reset()
	args := []string{"answer", "--config", file, "--source", "pc.laptop", "--session", "s", "--title", "Keep the rules?", "--rev", "r", "--text", "1"}
	if code := run(args, &out, &errs); code != exitFailed || !strings.Contains(out.String(), `"ok":false`) || !strings.Contains(out.String(), "Keep the rules?") {
		t.Errorf("answer: %d %s", code, out.String())
	}
	errs.Reset()
	if code := run([]string{"sync"}, &out, &errs); code != exitUsage || !strings.Contains(errs.String(), "--config is needed") {
		t.Errorf("sync with no config: %d %s", code, errs.String())
	}
	bad := filepath.Join(dir, "bad.toml")
	os.WriteFile(bad, []byte(strings.Replace(text, `source = "pc.laptop"`, `source = "laptop"`, 1)), 0o600)
	errs.Reset()
	if code := run([]string{"list", "--config", bad}, &out, &errs); code == 0 || !strings.Contains(errs.String(), "source is needed") {
		t.Errorf("a source that is not kind.name: %d %s", code, errs.String())
	}
}
