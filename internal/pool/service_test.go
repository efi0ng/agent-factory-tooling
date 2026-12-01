package pool_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// ask calls a service over the broker and returns the raw reply.
func (r *rig) ask(subject string, request any) []byte {
	r.t.Helper()
	data, err := json.Marshal(request)
	if err != nil {
		r.t.Fatal(err)
	}
	msg, err := r.nc.Request(subject, data, 10*time.Second)
	if err != nil {
		r.t.Fatalf("%s: %v", subject, err)
	}
	return msg.Data
}

// served is a rig whose pool answers on its broker.
func served(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, testConfig)
	stop, err := r.pool.Serve(r.nc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return r
}

// keyPaths are the dotted names of every field in a JSON document.
func keyPaths(t *testing.T, doc []byte) map[string]bool {
	t.Helper()
	var tree map[string]any
	if err := json.Unmarshal(doc, &tree); err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	paths := map[string]bool{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch v := v.(type) {
		case map[string]any:
			for k, child := range v {
				paths[prefix+k] = true
				walk(prefix+k+".", child)
			}
		case []any:
			for _, child := range v {
				walk(prefix, child)
			}
		}
	}
	walk("", tree)
	return paths
}

func onlyAllowed(t *testing.T, what string, doc []byte, allowed string) {
	t.Helper()
	ok := map[string]bool{}
	for _, name := range strings.Fields(allowed) {
		ok[name] = true
	}
	for path := range keyPaths(t, doc) {
		if !ok[path] {
			t.Errorf("%s carries %q", what, path)
		}
	}
}

// Claim: no grant, reply, listing entry, bucket entry or log line carries a key of any kind, and the lease id is in the
// grant and nowhere else. The sentinels stand for the provider, deploy and model keys: they are in this process's
// environment, which the pool must never read into anything it says or keeps.
func TestNoKeyAndNoLeaseIDWhereTheyMustNotBe(t *testing.T) {
	sentinels := []string{"SENTINEL-PROVIDER-KEY-91f3", "SENTINEL-DEPLOY-KEY-4b7a", "SENTINEL-MODEL-KEY-c20d", "PRIVATE KEY"}
	for i, s := range sentinels[:3] {
		t.Setenv(fmt.Sprintf("SENTINEL_KEY_%d", i), s)
	}
	r := served(t)
	granted := r.ask(pool.SubjectRequest, pool.RequestIn{V: pool.ProtocolVersion, Plan: "p", Branch: "b", Run: "r", WaitS: 60})
	var grant pool.Reply
	if err := json.Unmarshal(granted, &grant); err != nil || !grant.OK || grant.Lease == "" {
		t.Fatalf("grant: %s %v", granted, err)
	}
	id := pool.LeaseIn{V: pool.ProtocolVersion, Lease: grant.Lease}
	list := r.ask(pool.SubjectList, pool.ListIn{V: pool.ProtocolVersion})
	others := [][]byte{list, r.ask(pool.SubjectRenew, id), r.ask(pool.SubjectMine, id), r.ask(pool.SubjectRelease, id)}

	onlyAllowed(t, "the grant", granted, "v ok lease state plan branch run since_s expires_in_s cost_per_hour "+
		"pod pod.name pod.provider pod.address pod.port pod.user pod.host_key cost cost.own cost.idle cost.total cost.idle_bound")
	for i, doc := range others[1:] {
		onlyAllowed(t, fmt.Sprintf("reply %d", i+1), doc, "v ok state plan branch run since_s expires_in_s cost_per_hour "+
			"pod pod.name pod.provider pod.address pod.port pod.user pod.host_key cost cost.own cost.idle cost.total cost.idle_bound")
	}
	onlyAllowed(t, "the listing", list, "protocol box pods pods.name pods.provider pods.status pods.age_s pods.idle_s "+
		"pods.cost_per_hour pods.cost pods.leased pods.leased.plan pods.leased.branch pods.leased.since_s")

	kv, err := r.js.KeyValue(r.ctx, pool.Bucket)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := kv.Keys(r.ctx)
	if err != nil || len(keys) == 0 {
		t.Fatalf("bucket keys %v: %v", keys, err)
	}
	var bucket []string
	for _, key := range keys {
		entry, err := kv.Get(r.ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		bucket = append(bucket, key, string(entry.Value()))
	}
	everything := append([]string{string(granted), r.logs.String()}, bucket...)
	for _, doc := range others {
		everything = append(everything, string(doc))
	}
	for _, text := range everything {
		for _, s := range sentinels {
			if strings.Contains(text, s) {
				t.Errorf("%q is in: %.200s", s, text)
			}
		}
	}
	for _, text := range append([]string{r.logs.String()}, append(bucket, string(others[0]), string(others[1]), string(others[2]), string(others[3]))...) {
		if strings.Contains(text, grant.Lease) {
			t.Errorf("the lease id is in: %.200s", text)
		}
	}
}

// Claim: a request of another protocol version, or of none, is refused with words naming both versions, and nothing is
// rented for it.
func TestAnotherProtocolVersionIsRefusedNamingBothVersions(t *testing.T) {
	r := served(t)
	wrong := map[string][]byte{
		pool.SubjectRequest: []byte(`{"v":2,"plan":"p","branch":"b","wait_s":5}`),
		pool.SubjectRenew:   []byte(`{"v":2,"lease":"x"}`),
		pool.SubjectMine:    []byte(`{"v":2,"lease":"x"}`),
		pool.SubjectRelease: []byte(`{"v":2,"lease":"x"}`),
		pool.SubjectList:    []byte(`{"v":2}`),
	}
	for subject, payload := range wrong {
		msg, err := r.nc.Request(subject, payload, 10*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var reply struct{ Error string }
		_ = json.Unmarshal(msg.Data, &reply)
		if !strings.Contains(reply.Error, "version 2") || !strings.Contains(reply.Error, "version 1") {
			t.Errorf("%s answered %s", subject, msg.Data)
		}
	}
	msg, err := r.nc.Request(pool.SubjectRequest, []byte(`{"plan":"p","branch":"b","wait_s":5}`), 10*time.Second)
	if err != nil || !strings.Contains(string(msg.Data), "no protocol version") || !strings.Contains(string(msg.Data), "version 1") {
		t.Errorf("no version: %s %v", msg.Data, err)
	}
	if r.fake.Rented() != 0 {
		t.Errorf("%d pods rented for refused requests", r.fake.Rented())
	}
}
