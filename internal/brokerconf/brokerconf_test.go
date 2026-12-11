package brokerconf_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// Claim: the generated config, loaded by a real broker, gives three accounts. The agent account cannot touch the
// bucket; the monitor can call pods.list and not pods.request, pods.renew or pods.release, even with a lease id in hand.
// The pool runs on its own login, so its narrowed rights are enough for the whole service.
func TestGeneratedConfigSeparatesThePoolAgentsAndTheMonitor(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "pool.toml")
	text := fmt.Sprintf("prefix = \"pool-\"\nmax_pods = 2\nlease_minutes = 25\nidle_minutes = 5\nbackstop_minutes = 15\n"+
		"[broker]\nlisten = \"127.0.0.1:-1\"\nstore_dir = %q\n", filepath.ToSlash(filepath.Join(dir, "js")))
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := pool.LoadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "broker")
	if err := brokerconf.Write(out, cfg.Broker, nil); err != nil {
		t.Fatal(err)
	}
	srv := pooltest.Server(t, filepath.Join(out, brokerconf.ConfigFile))
	login := func(file string) *nats.Conn {
		c, err := brokerconf.LoadCredentials(filepath.Join(out, file))
		if err != nil {
			t.Fatal(err)
		}
		return pooltest.Connect(t, srv, nats.UserInfo(c.User, c.Password))
	}
	poolConn, agent, monitor := login(brokerconf.PoolCred), login(brokerconf.AgentCred), login(brokerconf.MonitorCred)

	ctx, cancel := context.WithCancel(context.Background())
	js, err := jetstream.New(poolConn)
	if err != nil {
		t.Fatal(err)
	}
	p, err := pool.Open(ctx, pool.Options{Config: cfg, Providers: []pool.Provider{pooltest.NewFake(1)}, JS: js})
	if err != nil {
		t.Fatal(err)
	}
	stop, err := p.Serve(poolConn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(); cancel(); p.Wait() })

	call := func(nc *nats.Conn, subject string, request any) (pool.Reply, error) {
		data, _ := json.Marshal(request)
		msg, err := nc.Request(subject, data, 10*time.Second)
		var reply pool.Reply
		if err == nil {
			err = json.Unmarshal(msg.Data, &reply)
		}
		return reply, err
	}
	grant, err := call(agent, pool.SubjectRequest, pool.RequestIn{V: 1, Plan: "p", Branch: "b", WaitS: 60})
	if err != nil || !grant.OK || grant.Lease == "" {
		t.Fatalf("the agent could not get a pod: %+v %v", grant, err)
	}
	lease := pool.LeaseIn{V: 1, Lease: grant.Lease}

	agentJS, err := jetstream.New(agent)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agentJS.KeyValue(ctx, pool.Bucket); err == nil {
		t.Error("the agent account reached the bucket")
	}
	if _, err := agentJS.CreateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: pool.Bucket}); err == nil {
		t.Error("the agent account made a bucket")
	}
	if _, err := agent.Request(pool.SubjectList, []byte(`{"v":1}`), time.Second); !errors.Is(err, nats.ErrNoResponders) {
		t.Errorf("the agent called pods.list: %v", err)
	}

	msg, err := monitor.Request(pool.SubjectList, []byte(`{"v":1}`), 10*time.Second)
	var listing pool.ListReply
	if err != nil || json.Unmarshal(msg.Data, &listing) != nil || len(listing.Pods) != 1 {
		t.Fatalf("the monitor's listing: %v %v", msg, err)
	}
	for _, subject := range []string{pool.SubjectRequest, pool.SubjectRenew, pool.SubjectRelease, pool.SubjectMine} {
		body, _ := json.Marshal(map[string]any{"v": 1, "lease": grant.Lease, "plan": "p", "branch": "b", "wait_s": 5})
		if _, err := monitor.Request(subject, body, time.Second); !errors.Is(err, nats.ErrNoResponders) {
			t.Errorf("the monitor called %s: %v", subject, err)
		}
	}
	if mine, err := call(agent, pool.SubjectMine, lease); err != nil || mine.State != "held" {
		t.Errorf("the lease did not stay held: %+v %v", mine, err)
	}
}

// Claim: with the auth callout set, every static login still connects (the callout is never asked: nothing answers it
// here, so a login that went through it would be refused), and the serve and driver logins hold exactly their rights:
// the driver publishes token requests and hears written events, nothing else; serve is the only one that relays.
func TestCalloutKeepsEveryStaticLoginAndServeAndDriverHoldTheirRights(t *testing.T) {
	dir := t.TempDir()
	if err := brokerconf.Write(dir, pool.Broker{Listen: "127.0.0.1:-1", StoreDir: filepath.Join(dir, "js")}, nil); err != nil {
		t.Fatal(err)
	}
	if seed, err := os.ReadFile(filepath.Join(dir, brokerconf.IssuerSeedFile)); err != nil || len(seed) < 50 {
		t.Fatalf("issuer seed file: %q %v", seed, err)
	}
	srv := pooltest.Server(t, filepath.Join(dir, brokerconf.ConfigFile))
	denied := make(chan error, 10)
	login := func(file string) *nats.Conn {
		c, err := brokerconf.LoadCredentials(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		return pooltest.Connect(t, srv, nats.UserInfo(c.User, c.Password),
			nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { denied <- err }))
	}
	for _, file := range []string{brokerconf.PoolCred, brokerconf.AgentCred, brokerconf.MonitorCred} {
		login(file)
	}
	serve, driver := login(brokerconf.ServeCred), login(brokerconf.DriverCred)

	requests, _ := serve.SubscribeSync("cistore.token.request")
	jobs, _ := serve.SubscribeSync("cistore.job.*.link")
	lookups, _ := serve.SubscribeSync("cistore.lookup")
	written, _ := driver.SubscribeSync("cistore.written.>")
	serve.Flush()
	driver.Flush()
	driver.Publish("cistore.token.request", []byte("t"))
	serve.Publish("cistore.written.a.b", []byte("w"))
	driver.Publish("cistore.lookup", []byte("k"))
	driver.Publish("cistore.job.x.link", []byte("no"))
	driver.Publish("cistore.written.x", []byte("no"))
	driver.Flush()
	if m, err := requests.NextMsg(2 * time.Second); err != nil || string(m.Data) != "t" {
		t.Errorf("serve did not get the token request: %v", err)
	}
	if m, err := lookups.NextMsg(2 * time.Second); err != nil || string(m.Data) != "k" {
		t.Errorf("serve did not get the driver's lookup: %v", err)
	}
	if m, err := written.NextMsg(2 * time.Second); err != nil || string(m.Data) != "w" {
		t.Errorf("the driver did not hear written: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := <-denied; !strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
			t.Errorf("denial %d: %v", i, err)
		}
	}
	if m, err := jobs.NextMsg(200 * time.Millisecond); err == nil {
		t.Errorf("the driver reached a job subject: %s", m.Subject)
	}
	if m, err := written.NextMsg(200 * time.Millisecond); err == nil {
		t.Errorf("the driver published a written event: %s", m.Subject)
	}
}

// Claim 4: with the job service running on its own login, the agents' and the monitor's logins are refused every
// jobs. subject (no responder, as for the pool's services they are not given); the caller login reaches the four jobs.
// subjects and no pods. one; the job login reaches its own bucket and not the pool's, and the pool's login not the job's.
func TestJobLoginsHoldOnlyTheirRights(t *testing.T) {
	dir := t.TempDir()
	if err := brokerconf.Write(dir, pool.Broker{Listen: "127.0.0.1:-1", StoreDir: filepath.Join(dir, "js")}, nil); err != nil {
		t.Fatal(err)
	}
	srv := pooltest.Server(t, filepath.Join(dir, brokerconf.ConfigFile))
	login := func(file string) *nats.Conn {
		c, err := brokerconf.LoadCredentials(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		return pooltest.Connect(t, srv, nats.UserInfo(c.User, c.Password))
	}
	service, caller, agent, monitor, poolConn := login(brokerconf.JobsCred), login(brokerconf.CallerCred),
		login(brokerconf.AgentCred), login(brokerconf.MonitorCred), login(brokerconf.PoolCred)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	js, err := jetstream.New(service)
	if err != nil {
		t.Fatal(err)
	}
	cfg := jobs.Config{GraceSeconds: 1, LogDir: filepath.Join(dir, "logs"), Kinds: map[string]jobs.Kind{"x": {Command: []string{"x"}, Dir: dir, TimeLimitSeconds: 1}}}
	m, err := jobs.Open(ctx, jobs.Options{Config: cfg, JS: js})
	if err != nil {
		t.Fatalf("the job login could not open its bucket: %v", err)
	}
	stop, err := m.Serve(service)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { stop(); cancel(); m.Wait() }()

	for _, subject := range jobs.Services {
		if _, err := caller.Request(subject, []byte(`{"v":1,"id":"a"}`), 10*time.Second); err != nil {
			t.Errorf("the caller could not call %s: %v", subject, err)
		}
		for name, nc := range map[string]*nats.Conn{"agent": agent, "monitor": monitor} {
			if _, err := nc.Request(subject, []byte(`{"v":1,"id":"a","kind":"x"}`), time.Second); !errors.Is(err, nats.ErrNoResponders) {
				t.Errorf("the %s login called %s: %v", name, subject, err)
			}
		}
		// The pool's own login is in the service's account, so it is held by its publish rights, not by an import.
		if _, err := poolConn.Request(subject, []byte(`{"v":1,"id":"a","kind":"x"}`), 500*time.Millisecond); err == nil {
			t.Errorf("the pool login called %s", subject)
		}
	}
	for _, subject := range pool.Services {
		if _, err := caller.Request(subject, []byte(`{"v":1}`), time.Second); !errors.Is(err, nats.ErrNoResponders) {
			t.Errorf("the job caller called %s: %v", subject, err)
		}
	}
	if reply, err := caller.Request(jobs.SubjectGet, []byte(`{"v":1,"id":"a"}`), 10*time.Second); err != nil || !strings.Contains(string(reply.Data), `"unknown":true`) {
		t.Errorf("the caller's get: %v %v", reply, err)
	}
	denied := func() context.Context { // a refused call is never answered: each gets its own second
		c, cancel := context.WithTimeout(ctx, time.Second)
		t.Cleanup(cancel)
		return c
	}
	jobsJS, _ := jetstream.New(service)
	if _, err := jobsJS.KeyValue(denied(), pool.Bucket); err == nil {
		t.Error("the job login reached the pool's bucket")
	}
	if _, err := jobsJS.CreateKeyValue(denied(), jetstream.KeyValueConfig{Bucket: pool.Bucket}); err == nil {
		t.Error("the job login made the pool's bucket")
	}
	poolJS, _ := jetstream.New(poolConn)
	if _, err := poolJS.KeyValue(denied(), jobs.Bucket); err == nil {
		t.Error("the pool login reached the job bucket")
	}
	callerJS, _ := jetstream.New(caller)
	if _, err := callerJS.KeyValue(denied(), jobs.Bucket); err == nil {
		t.Error("the job caller reached the job bucket")
	}
}

// Claim 5: the needs-you service runs on its own login and reaches its own bucket only, and no other login reaches that
// bucket; the owner's login calls the service's owner subjects and a computer's own, never a pod's; the agents', the
// monitor's and the job callers' logins get no needsyou. subject at all. (The three tests above, unchanged, show every
// existing login keeps its rights.)
func TestNeedsYouLoginsHoldOnlyTheirRights(t *testing.T) {
	dir := t.TempDir()
	if err := brokerconf.Write(dir, pool.Broker{Listen: "127.0.0.1:-1", StoreDir: filepath.Join(dir, "js")}, nil); err != nil {
		t.Fatal(err)
	}
	srv := pooltest.Server(t, filepath.Join(dir, brokerconf.ConfigFile))
	logins := map[string]*nats.Conn{}
	for name, file := range map[string]string{"needsyou": brokerconf.NeedsYouCred, "owner": brokerconf.OwnerCred, "agent": brokerconf.AgentCred,
		"monitor": brokerconf.MonitorCred, "caller": brokerconf.CallerCred, "pool": brokerconf.PoolCred, "jobs": brokerconf.JobsCred} {
		c, err := brokerconf.LoadCredentials(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		logins[name] = pooltest.Connect(t, srv, nats.UserInfo(c.User, c.Password))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	js, _ := jetstream.New(logins["needsyou"])
	cfg := needsyou.Config{OutOfReachSeconds: 60, PodListHours: 12, AnswerHours: 12, ContextMaxChars: 100}
	svc, err := needsyou.Open(ctx, needsyou.Options{Config: cfg, JS: js})
	if err != nil {
		t.Fatalf("the needs-you login could not open its bucket: %v", err)
	}
	stop, err := svc.Serve(logins["needsyou"])
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	call := func(nc *nats.Conn, subject string) error {
		_, err := nc.Request(subject, []byte(`{"v":1}`), time.Second)
		return err
	}
	for _, subject := range []string{needsyou.SubjectList, needsyou.Subject("pc", "laptop", needsyou.OpCollect)} {
		if err := call(logins["owner"], subject); err != nil {
			t.Errorf("the owner could not call %s: %v", subject, err)
		}
	}
	for _, subject := range []string{needsyou.Subject("pod", "run-1", needsyou.OpCollect), needsyou.Subject("pod", "run-1", needsyou.OpPut)} {
		if err := call(logins["owner"], subject); !errors.Is(err, nats.ErrNoResponders) {
			t.Errorf("the owner called a pod's subject %s: %v", subject, err)
		}
	}
	for _, name := range []string{"agent", "monitor", "caller"} {
		for _, subject := range []string{needsyou.SubjectList, needsyou.SubjectAnswer, needsyou.Subject("pc", "laptop", needsyou.OpPut)} {
			if err := call(logins[name], subject); !errors.Is(err, nats.ErrNoResponders) {
				t.Errorf("the %s login called %s: %v", name, subject, err)
			}
		}
	}
	denied := func() context.Context {
		c, cancel := context.WithTimeout(ctx, time.Second)
		t.Cleanup(cancel)
		return c
	}
	for name, nc := range logins {
		njs, _ := jetstream.New(nc)
		if name != "needsyou" {
			if _, err := njs.KeyValue(denied(), needsyou.Bucket); err == nil {
				t.Errorf("the %s login reached the needs-you bucket", name)
			}
		}
	}
	for _, bucket := range []string{pool.Bucket, jobs.Bucket} {
		if _, err := js.KeyValue(denied(), bucket); err == nil {
			t.Errorf("the needs-you login reached the %s bucket", bucket)
		}
	}
}
