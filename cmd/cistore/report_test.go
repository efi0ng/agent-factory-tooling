package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
)

const goodReport = `{"v":1,"kind":"dev","every_s":60,"body":{"state":"idle"}}`

func (e *env) login(file string) *nats.Conn {
	e.t.Helper()
	c, err := brokerconf.LoadCredentials(filepath.Join(e.broker, file))
	if err != nil {
		e.t.Fatal(err)
	}
	return pooltest.Connect(e.t, e.srv, nats.UserInfo(c.User, c.Password))
}

// reports asks serve, as the monitor, for the last report of each job.
func (e *env) reports() map[string]reportedJob {
	e.t.Helper()
	msg, err := e.login(brokerconf.MonitorCred).Request(subjectReports, []byte(`{"v":1}`), 5*time.Second)
	var r reportsReply
	if err != nil {
		e.t.Fatalf("the monitor's reports: %v", err)
	}
	if json.Unmarshal(msg.Data, &r) != nil || !r.OK {
		e.t.Fatalf("the monitor's reports: %s", msg.Data)
	}
	out := map[string]reportedJob{}
	for _, j := range r.Reports {
		out[j.Job] = j
	}
	return out
}

// publish sends data on a job's report subject and returns serve's answer.
func report(t *testing.T, nc *nats.Conn, job, data string) reply {
	t.Helper()
	msg, err := nc.Request("cistore.job."+job+".report", []byte(data), 5*time.Second)
	if err != nil {
		t.Fatalf("report for %s: %v", job, err)
	}
	var r reply
	json.Unmarshal(msg.Data, &r)
	return r
}

// Claim: a job's report is answered under the id in its subject, whatever its body says; another job's subject is
// refused by the broker; an oversized or non-JSON report never replaces the last good one.
func TestAReportIsAnsweredUnderTheIdOfItsSubject(t *testing.T) {
	e := newEnv(t)
	nc, perms := e.job("j1")
	lying := `{"v":1,"kind":"dev","every_s":60,"job":"j2","body":{"job":"j2"}}`
	if r := report(t, nc, "j1", lying); !r.OK {
		t.Fatalf("report: %+v", r)
	}
	e.clock.advance(90 * time.Second)
	got := e.reports()
	if len(got) != 1 || got["j1"].Kind != "dev" || got["j1"].ReceivedS != 90 || string(got["j1"].Report) != lying {
		t.Errorf("reports: %+v", got)
	}

	nc.Publish("cistore.job.j2.report", []byte(goodReport))
	nc.Flush()
	select {
	case err := <-perms:
		if !strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
			t.Errorf("another job's subject: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("another job's subject was not refused")
	}

	for name, bad := range map[string]string{"not JSON": "state: idle", "no kind": `{"v":1}`, "other version": `{"v":2,"kind":"dev"}`,
		"over 8 KB": `{"v":1,"kind":"dev","body":"` + strings.Repeat("x", reportMax) + `"}`} {
		if r := report(t, nc, "j1", bad); r.OK || r.Error == "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if got := e.reports(); len(got) != 1 || string(got["j1"].Report) != lying {
		t.Errorf("a refused report replaced the last good one: %+v", got)
	}
}

// countNet is the "tailnet" of a test that counts the dials made through it.
type countNet struct {
	plainNet
	dials atomic.Int32
}

func (n *countNet) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	n.dials.Add(1)
	return n.plainNet.Dial(ctx, network, address)
}

// reporter is a pod's `cistore` for a report-only job: its app, how many sessions it started and a report file.
func (e *env) reporter(job string, tailnet *countNet) (a *app, starts *atomic.Int32, file string) {
	dir := shortDir(e.t)
	tok := e.token("dev", job, 0)
	jobPath := filepath.Join(dir, "job.json")
	data, _ := json.Marshal(jobFile{Token: tok.Token, TSAuthKey: tok.TSAuthKey, Broker: e.srv.ClientURL()})
	write(e.t, jobPath, string(data))
	join := func(context.Context, string, string, string) (network, error) { return tailnet, nil }
	ctx, cancel := context.WithCancel(context.Background())
	e.t.Cleanup(cancel)
	starts = &atomic.Int32{}
	a = &app{out: &syncBuffer{}, errs: &syncBuffer{}, home: dir, environ: []string{jobFileEnv + "=" + jobPath}, join: join,
		startSession: func(p string) error {
			starts.Add(1)
			go (&app{join: join, peerUID: e.peerUID}).runSession(ctx, p)
			return nil
		}}
	file = filepath.Join(dir, "r.json")
	write(e.t, file, goodReport)
	return a, starts, file
}

// waitDials waits until the session has made n more attempts than before.
func waitDials(t *testing.T, tailnet *countNet, before, n int32) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); tailnet.dials.Load() < before+n; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the session made %d attempts, want %d", tailnet.dials.Load()-before, n)
		}
	}
}

// restartBroker stops the broker and starts it again on the same port and config, with no serve.
func (e *env) restartBroker() {
	e.t.Helper()
	port := e.srv.Addr().(*net.TCPAddr).Port
	e.srv.Shutdown()
	e.srv.WaitForShutdown()
	opts, err := server.ProcessConfigFile(filepath.Join(e.broker, brokerconf.ConfigFile))
	if err != nil {
		e.t.Fatal(err)
	}
	opts.Port, opts.NoLog, opts.NoSigs = port, true, true
	opts.AuthTimeout = 0.1 // how long the broker waits for the callout: a refusal without serve is quick
	srv, err := server.NewServer(opts)
	if err != nil {
		e.t.Fatal(err)
	}
	go srv.Start()
	if !srv.ReadyForConnections(10 * time.Second) {
		e.t.Fatal("the broker did not come back")
	}
	e.t.Cleanup(srv.Shutdown)
	e.t.Cleanup(func() { e.stop(); e.stop = func() {} }) // serve ends before the broker it drains into
	e.srv = srv
}

// Claim: a job's own session, the one process started before, reports after the broker came back before serve: its
// login is refused while serve is down (more than twice, where the client's default gives up), and once serve runs
// again with the same token key the session reconnects with the same token and the report is answered.
func TestASessionReportsAfterTheBrokerCameBackBeforeServe(t *testing.T) {
	e := newEnv(t)
	old := reconnectWait
	reconnectWait = 20 * time.Millisecond
	t.Cleanup(func() { reconnectWait = old })
	tailnet := &countNet{}
	a, starts, file := e.reporter("pod-1", tailnet)
	if code := a.run([]string{"report", file}); code != 0 {
		t.Fatalf("first report: %d %s", code, a.errs.(*syncBuffer))
	}

	e.stop()
	e.restartBroker()
	waitDials(t, tailnet, tailnet.dials.Load(), 4)
	e.startServe()
	if code := a.run([]string{"report", file}); code != 0 || starts.Load() != 1 {
		t.Fatalf("report after the restart: exit %d, sessions started %d: %s", code, starts.Load(), a.errs.(*syncBuffer))
	}
	if got := e.reports(); got["pod-1"].Kind != "dev" || got["pod-1"].ReceivedS != 0 {
		t.Errorf("reports: %+v", got)
	}
	a.run([]string{"end"})
}

// Claim: a pod whose first report finds serve down does not lose its session (its Tailscale key is spent by then): the
// session keeps trying and the report goes through once serve is back.
func TestAFirstReportWaitsForServe(t *testing.T) {
	e := newEnv(t)
	old := reconnectWait
	reconnectWait = 20 * time.Millisecond
	t.Cleanup(func() { reconnectWait = old })
	tailnet := &countNet{}
	a, starts, file := e.reporter("pod-4", tailnet)
	e.stop()
	e.restartBroker()
	done := make(chan int, 1)
	go func() { done <- a.run([]string{"report", file}) }()
	waitDials(t, tailnet, 0, 4)
	e.startServe()
	if code := <-done; code != 0 || starts.Load() != 1 {
		t.Fatalf("report: exit %d, sessions started %d: %s", code, starts.Load(), a.errs.(*syncBuffer))
	}
	if got := e.reports(); got["pod-4"].Kind != "dev" {
		t.Errorf("reports: %+v", got)
	}
	a.run([]string{"end"})
}

// Claim: the key file is made with mode 0600 when missing, read back as the same key, and a file that holds no key is
// refused rather than replaced.
func TestSigningKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token.key")
	a := &app{}
	first, err := a.signingKey(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(path); runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", info.Mode())
	}
	if again, err := a.signingKey(path); err != nil || !again.Equal(first) {
		t.Errorf("read back: %v", err)
	}
	other, _ := a.signingKey("")
	if other.Equal(first) {
		t.Error("no file: the key is not new")
	}
	write(t, path, "not a key\n")
	if _, err := a.signingKey(path); err == nil {
		t.Error("a file with no key was accepted")
	}
}

// Claim: a token of a kind that only reports needs no bucket, gets no upload link and no written event, and reports.
func TestAReportOnlyJobGetsNoUploadLink(t *testing.T) {
	e := newEnv(t)
	tok := e.token("dev", "pod-2", 0)
	if !tok.OK || decodeClaims(t, tok.Token).Folder != "" {
		t.Fatalf("token: %+v", tok)
	}
	nc, perms, err := e.jobConn(tok.Token, "pod-2")
	if err != nil {
		t.Fatal(err)
	}
	if r := report(t, nc, "pod-2", goodReport); !r.OK {
		t.Fatalf("report: %+v", r)
	}
	for _, what := range []string{"link", "written"} {
		if _, err := nc.Request("cistore.job.pod-2."+what, []byte(`{"key":"ci-logs/dev/pod-2/x"}`), 500*time.Millisecond); err == nil {
			t.Errorf("%s was answered", what)
		}
		select {
		case err := <-perms:
			if !strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(3 * time.Second):
			t.Errorf("%s: not refused", what)
		}
	}
	// serve itself refuses too, should the broker's grant ever widen.
	s := &jobServer{issued: map[string]issuedJob{"pod-2": {exp: time.Now().Add(time.Hour)}}, now: time.Now}
	if _, _, why := s.jobOf("cistore.job.pod-2.link"); why == "" {
		t.Error("serve would sign a link for a report-only job")
	}
}

// Claim: the monitor login reaches cistore.reports and nothing else of cistore's; the agents' login reaches none of it.
func TestTheMonitorReachesOnlyItsTwoSubjects(t *testing.T) {
	e := newEnv(t)
	monitor, agent := e.login(brokerconf.MonitorCred), e.login(brokerconf.AgentCred)
	if _, err := agent.Request(subjectReports, []byte(`{"v":1}`), time.Second); !errors.Is(err, nats.ErrNoResponders) {
		t.Errorf("the agent asked for reports: %v", err)
	}
	for _, subject := range []string{subjectTokenRequest, subjectLookup, "cistore.job.j1.report", "cistore.job.j1.link"} {
		if _, err := monitor.Request(subject, []byte(`{"v":1,"kind":"runs","job":"j1"}`), time.Second); !errors.Is(err, nats.ErrNoResponders) {
			t.Errorf("the monitor called %s: %v", subject, err)
		}
	}
	// pods.list: a pool service that answers, on the pool's own login.
	poolConn := e.login(brokerconf.PoolCred)
	poolConn.Subscribe(pool.SubjectList, func(m *nats.Msg) { m.Respond([]byte(`{"ok":true}`)) })
	poolConn.Flush()
	if _, err := monitor.Request(pool.SubjectList, []byte(`{"v":1}`), 5*time.Second); err != nil {
		t.Errorf("the monitor's pods.list: %v", err)
	}
	if r := e.reports(); len(r) != 0 {
		t.Errorf("reports of nobody: %+v", r)
	}
}

// Claim: `cistore report FILE` sends the file through the job's session; a file over 8 KB or not JSON is refused
// before any session starts, and with no job file the command is a usage error.
func TestReportCommandSendsTheFileThroughTheSession(t *testing.T) {
	e := newEnv(t)
	dir := shortDir(t)
	tok := e.token("dev", "pod-3", 0)
	jobPath := filepath.Join(dir, "job.json")
	data, _ := json.Marshal(jobFile{Token: tok.Token, TSAuthKey: tok.TSAuthKey, Broker: e.srv.ClientURL()})
	write(t, jobPath, string(data))
	join := func(context.Context, string, string, string) (network, error) { return plainNet{}, nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	starts := 0
	a := &app{out: &syncBuffer{}, errs: &syncBuffer{}, home: dir, environ: []string{jobFileEnv + "=" + jobPath}, join: join,
		startSession: func(p string) error {
			starts++
			go (&app{join: join, peerUID: e.peerUID}).runSession(ctx, p)
			return nil
		}}
	for name, content := range map[string]string{"big.json": `{"v":1,"kind":"dev","body":"` + strings.Repeat("x", reportMax) + `"}`, "text.json": "idle"} {
		write(t, filepath.Join(dir, name), content)
		if code := a.run([]string{"report", filepath.Join(dir, name)}); code != 1 || starts != 0 {
			t.Errorf("%s: exit %d, sessions started %d", name, code, starts)
		}
	}
	write(t, filepath.Join(dir, "r.json"), goodReport)
	if code := a.run([]string{"report", filepath.Join(dir, "r.json")}); code != 0 {
		t.Fatalf("report: %d %s", code, a.errs.(*syncBuffer))
	}
	if got := e.reports(); string(got["pod-3"].Report) != goodReport {
		t.Errorf("reports: %+v", got)
	}
	if code, _, _ := run(t, nil, "report", filepath.Join(dir, "r.json")); code != 2 {
		t.Errorf("no job file: exit %d, want 2", code)
	}
	a.run([]string{"end"})
}
