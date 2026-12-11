package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou/local"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou/relay"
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
	args := []string{"answer", "--config", file, "--source", "pc.laptop", "--session", "s", "--key", "keep-rules", "--rev", "r", "--text", "1"}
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

// A pod's `sync --bus-stdio` holds no login: its requests are lines on its output for root's relay, the replies come on its
// input, the output holds nothing else (no list), and it exits 0 when the relay answered.
func TestSyncOnAPodSendsItsRequestsAsLinesForTheRelayAndPrintsNoList(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "pod.toml")
	text := fmt.Sprintf("source = \"pod.j1\"\nstate_dir = %q\n", filepath.ToSlash(filepath.Join(dir, "state")))
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir) // no hc: the sessions cannot be read, the list is empty
	reqR, reqW := io.Pipe()
	repR, repW := io.Pipe()
	stdin = repR
	t.Cleanup(func() { stdin = os.Stdin })
	subjects := make(chan string, 10)
	go relay.Serve(context.Background(), reqR, repW, func(_ context.Context, subject string, _ []byte) ([]byte, error) {
		subjects <- subject
		return []byte(`{"v":1,"ok":true}`), nil
	})
	var errs bytes.Buffer
	code := run([]string{"sync", "--bus-stdio", "--config", file}, reqW, &errs)
	reqW.Close()
	close(subjects)
	var got []string
	for s := range subjects {
		got = append(got, s)
	}
	if code != 0 || len(got) == 0 || got[0] != "needsyou.pod.j1.put" || !slices.Contains(got, "needsyou.pod.j1.collect") {
		t.Fatalf("exit %d, requests %v: %s", code, got, errs.String())
	}
}

// The computer's file no longer takes `persistent_label`: it is refused, so an old file is noticed.
func TestAComputerFileWithAnOldKeyIsRefused(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "computer.toml")
	body := "source = \"pc.laptop\"\nstate_dir = \"x\"\n[broker]\nurl = \"nats://127.0.0.1:1\"\ncredentials_file = \"c\"\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := local.LoadComputerConfig(file); err != nil {
		t.Fatalf("the file without it: %v", err)
	}
	if err := os.WriteFile(file, []byte("persistent_label = \"x\"\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := local.LoadComputerConfig(file); err == nil || !strings.Contains(err.Error(), "persistent_label") {
		t.Errorf("a file with persistent_label: %v", err)
	}
}

// `answer` takes exactly one of --text and --dismiss: both, or neither, is a usage error before the service is asked.
func TestAnswerNeedsExactlyOneOfTextAndDismiss(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "computer.toml")
	body := fmt.Sprintf("source = \"pc.laptop\"\nstate_dir = %q\n[broker]\nurl = \"nats://127.0.0.1:1\"\ncredentials_file = %q\n",
		filepath.ToSlash(filepath.Join(dir, "state")), filepath.ToSlash(filepath.Join(dir, "none")))
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	base := []string{"answer", "--config", file, "--source", "pc.laptop", "--session", "s1", "--key", "k1", "--rev", "r1"}
	for _, extra := range [][]string{{"--text", "yes", "--dismiss"}, {}} {
		var out, errs bytes.Buffer
		if code := run(append(slices.Clone(base), extra...), &out, &errs); code != exitUsage {
			t.Errorf("answer %v exited %d: %s", extra, code, errs.String())
		}
	}
}
