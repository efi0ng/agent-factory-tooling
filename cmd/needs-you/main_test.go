package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
)

// Claim (the Done when): against a real broker, a list, an answer and its delivery go round through `needs-you serve`
// and survive a restart of it; a wrong command line exits 2 and a config with a limit left out is refused.
func TestAListAnAnswerAndItsDeliveryGoRoundAndSurviveARestartOfServe(t *testing.T) {
	dir := t.TempDir()
	if err := brokerconf.Write(dir, pool.Broker{Listen: "127.0.0.1:-1", StoreDir: filepath.Join(dir, "js")}, nil); err != nil {
		t.Fatal(err)
	}
	srv := pooltest.Server(t, filepath.Join(dir, brokerconf.ConfigFile))
	file := filepath.Join(dir, "needs-you.toml")
	text := fmt.Sprintf("out_of_reach_seconds = 60\npod_list_hours = 12\nanswer_hours = 12\ncontext_max_chars = 200\n[broker]\nurl = %q\ncredentials_file = %q\n",
		srv.ClientURL(), filepath.ToSlash(filepath.Join(dir, brokerconf.NeedsYouCred)))
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	creds, err := brokerconf.LoadCredentials(filepath.Join(dir, brokerconf.OwnerCred))
	if err != nil {
		t.Fatal(err)
	}
	owner := pooltest.Connect(t, srv, nats.UserInfo(creds.User, creds.Password))
	pc := needsyou.Client{Conn: owner, Kind: needsyou.KindPC, Name: "laptop"}
	ownerClient := needsyou.Client{Conn: owner}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// serving starts `serve` and returns what ends it: cancel the context, then read the exit code.
	serving := func() (end func() int) {
		sctx, stop := context.WithCancel(ctx)
		code := make(chan int, 1)
		var errs bytes.Buffer
		go func() { code <- runUntil(sctx, []string{"serve", "--config", file}, &bytes.Buffer{}, &errs) }()
		for ready := time.Now().Add(10 * time.Second); ; {
			if _, err := ownerClient.List(ctx); err == nil {
				break
			} else if time.Now().After(ready) {
				t.Fatalf("serve did not answer: %v %s", err, errs.String())
			}
			time.Sleep(50 * time.Millisecond)
		}
		return func() int { stop(); return <-code }
	}
	end := serving()
	asked := needsyou.Question{Session: "s1", AgentKey: "keep-rules", Title: "Keep the rules?", Group: needsyou.GroupNow, Kind: needsyou.QuestionKind, AskedAt: time.Now()}
	if _, err := pc.Put(ctx, []needsyou.Question{asked}); err != nil {
		t.Fatal(err)
	}
	sources, err := ownerClient.List(ctx)
	if err != nil || len(sources) != 1 {
		t.Fatalf("list: %+v %v", sources, err)
	}
	q := sources[0].Questions[0]
	if _, err := ownerClient.Answer(ctx, needsyou.AnswerIn{Source: "pc.laptop", Session: q.Session, AgentKey: q.AgentKey, Rev: q.Rev, Text: "1"}); err != nil {
		t.Fatal(err)
	}
	if code := end(); code != 0 {
		t.Fatalf("serve ended with %d", code)
	}
	end = serving()
	got, err := pc.Collect(ctx)
	if err != nil || len(got) != 1 || got[0].Text != "1" || got[0].Title != "Keep the rules?" {
		t.Fatalf("after the restart: %+v %v", got, err)
	}
	if err := pc.Confirm(ctx, got[0].ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if left, _ := pc.Collect(ctx); len(left) != 0 {
		t.Errorf("a delivered answer is still there: %+v", left)
	}
	// The command line answers and dismisses a question by its key: the source collects a text and a dismissal.
	computerFile := filepath.Join(dir, "computer.toml")
	computer := fmt.Sprintf("source = \"pc.laptop\"\nstate_dir = %q\n[broker]\nurl = %q\ncredentials_file = %q\n",
		filepath.ToSlash(filepath.Join(dir, "state")), srv.ClientURL(), filepath.ToSlash(filepath.Join(dir, brokerconf.OwnerCred)))
	if err := os.WriteFile(computerFile, []byte(computer), 0o600); err != nil {
		t.Fatal(err)
	}
	two := []needsyou.Question{{Session: "s1", AgentKey: "k1", Title: "One?"}, {Session: "s1", AgentKey: "k2", Title: "Two?"}}
	for i := range two {
		two[i].Group, two[i].Kind, two[i].AskedAt = needsyou.GroupNow, needsyou.QuestionKind, time.Now()
	}
	if _, err := pc.Put(ctx, two); err != nil {
		t.Fatal(err)
	}
	sources, _ = ownerClient.List(ctx)
	revs := map[string]string{}
	for _, q := range sources[0].Questions {
		revs[q.AgentKey] = q.Rev
	}
	base := []string{"answer", "--config", computerFile, "--source", "pc.laptop", "--session", "s1"}
	var out, cliErrs bytes.Buffer
	for _, extra := range [][]string{{"--key", "k1", "--rev", revs["k1"], "--text", "yes"}, {"--key", "k2", "--rev", revs["k2"], "--dismiss"}} {
		if code := run(append(slices.Clone(base), extra...), &out, &cliErrs); code != 0 {
			t.Fatalf("answer %v: %d %s %s", extra, code, out.String(), cliErrs.String())
		}
	}
	if code := run(append(slices.Clone(base), "--key", "k1", "--rev", revs["k1"]), &out, &cliErrs); code != exitUsage {
		t.Errorf("an answer with neither text nor --dismiss exited %d", code)
	}
	got, err = pc.Collect(ctx)
	if err != nil || len(got) != 2 || got[0].AgentKey != "k1" || got[0].Dismiss || got[0].Text != "yes" || got[1].AgentKey != "k2" || !got[1].Dismiss || got[1].Text != "" {
		t.Errorf("the answer and the dismissal as the source collects them: %+v %v", got, err)
	}
	if code := end(); code != 0 {
		t.Errorf("serve ended with %d", code)
	}

	var errs bytes.Buffer
	if code := run([]string{"serve"}, &bytes.Buffer{}, &errs); code != exitUsage || !strings.Contains(errs.String(), "--config is needed") {
		t.Errorf("serve with no config: %d %s", code, errs.String())
	}
	bad := filepath.Join(dir, "bad.toml")
	os.WriteFile(bad, []byte(strings.Replace(text, "pod_list_hours = 12\n", "", 1)), 0o600)
	errs.Reset()
	if code := run([]string{"serve", "--config", bad}, &bytes.Buffer{}, &errs); code != exitFailed || !strings.Contains(errs.String(), "pod_list_hours is needed") {
		t.Errorf("a config with a limit left out: %d %s", code, errs.String())
	}
}
