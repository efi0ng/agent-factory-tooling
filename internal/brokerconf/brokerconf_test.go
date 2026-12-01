package brokerconf_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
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
