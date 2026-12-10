package provider_test

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/podssh/sshtest"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/provider"
	"github.com/efi0ng/agent-factory-tooling/internal/provider/runpod"
	"github.com/efi0ng/agent-factory-tooling/internal/provider/vast"
)

const (
	prefix     = "x-review-"
	accountKey = "SENTINEL-ACCOUNT-KEY-0123456789"
)

// card is one card on offer at a price.
type card struct {
	name  string
	price float64
}

// cloud is a provider's API as an HTTP server, for RunPod ("runpod") or Vast.ai ("vast"): it serves the cards it was
// given, makes a pod that runs at once and reachable at the test's SSH server, and records what it was sent.
type cloud struct {
	kind string
	srv  *httptest.Server
	ssh  *sshtest.Server

	mu       sync.Mutex
	cards    []card
	podCost  float64 // what the pod it makes charges; 0: the card's price
	pods     map[string]string
	prices   map[string]float64
	other    map[string]string // pods of the account that are not the pool's
	created  []string          // the create request's body, one per pod
	asked    []string          // the card each create asked for
	removed  []string
	auths    []string
	bodies   []string
	keyPosts int // Vast.ai: public keys posted to an instance
	page     int // Vast.ai: instances a page of the list; 0: all in one
}

func newCloud(t *testing.T, kind string, ssh *sshtest.Server, cards ...card) *cloud {
	c := &cloud{kind: kind, ssh: ssh, cards: cards, pods: map[string]string{}, prices: map[string]float64{}, other: map[string]string{}}
	c.srv = httptest.NewServer(http.HandlerFunc(c.handle))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *cloud) handle(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.auths = append(c.auths, r.Header.Get("Authorization"))
	c.bodies = append(c.bodies, string(body))
	path := r.URL.Path
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	switch {
	case c.kind == "runpod" && r.Method == "GET" && path == "/catalog/gpus":
		var gpus []map[string]any
		for _, k := range c.cards {
			gpus = append(gpus, map[string]any{"id": k.name, "secure": true, "price": map[string]any{"secure": k.price},
				"dataCenters": []map[string]any{{"id": "EU-1", "availability": "HIGH"}}})
		}
		reply(map[string]any{"gpus": gpus})
	case c.kind == "runpod" && r.Method == "GET" && path == "/catalog/cpus":
		// A card's price is a vCPU's; cpu3c holds 10 GB of disk a vCPU and every other flavour 15.
		var cpus []map[string]any
		for _, k := range c.cards {
			disk := 15
			if k.name == "cpu3c" {
				disk = 10
			}
			cpus = append(cpus, map[string]any{"id": k.name, "price": map[string]any{"securePerVcpu": k.price}, "ramGbPerVcpu": 2,
				"maxContainerDiskGbPerVcpu": disk, "vcpu": map[string]any{"min": 2, "max": 32},
				"dataCenters": []map[string]any{{"id": "EU-1", "availability": "HIGH"}}})
		}
		reply(map[string]any{"cpus": cpus})
	case c.kind == "runpod" && r.Method == "POST" && path == "/pods":
		var req struct {
			Name string `json:"name"`
			GPU  struct{ ID string }
			CPU  struct {
				ID        string
				VCPUCount int `json:"vcpuCount"`
			}
		}
		_ = json.Unmarshal(body, &req)
		flavour := cmp.Or(req.GPU.ID, req.CPU.ID)
		id := "pod" + strconv.Itoa(len(c.created)+1)
		c.pods[id], c.prices[id] = req.Name, c.priceOf(flavour)*float64(max(1, req.CPU.VCPUCount))
		c.created, c.asked = append(c.created, string(body)), append(c.asked, flavour)
		reply(map[string]any{"id": id})
	case c.kind == "runpod" && r.Method == "GET" && path == "/pods":
		var pods []map[string]any
		for id, name := range c.all() {
			pods = append(pods, map[string]any{"id": id, "name": name})
		}
		reply(map[string]any{"pods": pods, "pagination": map[string]any{"hasNextPage": false}})
	case c.kind == "runpod" && r.Method == "GET" && strings.HasPrefix(path, "/pods/"):
		id := strings.TrimPrefix(path, "/pods/")
		reply(map[string]any{"id": id, "name": c.pods[id], "status": "RUNNING", "cloud": "SECURE", "dataCenterId": "EU-1",
			"cost": c.cost(id), "ssh": map[string]any{"direct": map[string]any{"host": c.ssh.Address, "port": c.ssh.Port, "username": "root"}}})
	case c.kind == "runpod" && r.Method == "DELETE" && strings.HasPrefix(path, "/pods/"):
		c.remove(strings.TrimPrefix(path, "/pods/"))
	case c.kind == "vast" && r.Method == "GET" && path == "/v0/bundles/":
		var offers []map[string]any
		for i, k := range c.cards {
			offers = append(offers, map[string]any{"id": i + 1, "gpu_name": k.name, "dph_total": k.price})
		}
		reply(map[string]any{"offers": offers})
	case c.kind == "vast" && r.Method == "PUT" && strings.HasPrefix(path, "/v0/asks/"):
		var req struct{ Label string }
		_ = json.Unmarshal(body, &req)
		id := strconv.Itoa(700 + len(c.created))
		offer, _ := strconv.Atoi(strings.Trim(strings.TrimPrefix(path, "/v0/asks/"), "/"))
		c.pods[id], c.prices[id] = req.Label, c.cards[offer-1].price
		c.created, c.asked = append(c.created, string(body)), append(c.asked, c.cards[offer-1].name)
		contract, _ := strconv.Atoi(id)
		reply(map[string]any{"new_contract": contract})
	case c.kind == "vast" && r.Method == "POST" && strings.HasPrefix(path, "/v0/instances/") && strings.HasSuffix(path, "/ssh/"):
		c.keyPosts++
		reply(map[string]any{"success": true})
	case c.kind == "vast" && r.Method == "GET" && path == "/v1/instances/":
		// As Vast.ai's v1 list: in id order, c.page instances a page (0: all), next_token naming the last one sent.
		all := c.all()
		ids := slices.Sorted(maps.Keys(all))
		if after := r.URL.Query().Get("after_token"); after != "" {
			ids = ids[slices.Index(ids, after)+1:]
		}
		var next any
		if c.page > 0 && len(ids) > c.page {
			ids, next = ids[:c.page], ids[c.page-1]
		}
		instances := []map[string]any{}
		for _, id := range ids {
			n, _ := strconv.Atoi(id)
			instances = append(instances, map[string]any{"id": n, "label": all[id], "actual_status": "running", "public_ipaddr": c.ssh.Address,
				"dph_total": c.cost(id), "ports": map[string]any{"22/tcp": []map[string]any{{"HostPort": strconv.Itoa(c.ssh.Port)}}}})
		}
		reply(map[string]any{"instances": instances, "next_token": next})
	case c.kind == "vast" && r.Method == "DELETE" && strings.HasPrefix(path, "/v0/instances/"):
		c.remove(strings.Trim(strings.TrimPrefix(path, "/v0/instances/"), "/"))
	default:
		http.Error(w, fmt.Sprintf("unexpected %s %s", r.Method, path), http.StatusNotFound)
	}
}

func (c *cloud) keysPosted() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.keyPosts
}

func (c *cloud) all() map[string]string {
	all := map[string]string{}
	for id, name := range c.pods {
		all[id] = name
	}
	for id, name := range c.other {
		all[id] = name
	}
	return all
}

func (c *cloud) cost(id string) float64 {
	if c.podCost > 0 {
		return c.podCost
	}
	return c.prices[id]
}

func (c *cloud) priceOf(name string) float64 {
	for _, k := range c.cards {
		if k.name == name {
			return k.price
		}
	}
	return 0
}

func (c *cloud) remove(id string) {
	c.removed = append(c.removed, id)
	delete(c.pods, id)
	delete(c.other, id)
}

func (c *cloud) snapshot() (created, asked, removed []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.created...), append([]string(nil), c.asked...), append([]string(nil), c.removed...)
}

// rental is the provider of that kind against the cloud, with a client key its SSH server accepts.
func rental(t *testing.T, kind string, cards ...card) (*provider.Rental, *cloud) {
	t.Helper()
	private, _ := sshtest.NewKey(t)
	client, err := podssh.NewClient(private)
	if err != nil {
		t.Fatal(err)
	}
	ssh := sshtest.Start(t, client.PublicKey())
	c := newCloud(t, kind, ssh, cards...)
	var api provider.API = runpod.New(c.srv.URL, accountKey)
	if kind == "vast" {
		api = vast.New(c.srv.URL, accountKey)
	}
	cfg := pool.Rental{MaxPricePerHour: 1.10, CapHours: 12, Image: "img", DiskGB: 20, MinVCPUs: 4, MinRAMGB: 8, MinCUDA: "12.8",
		SSHKeyFile: "unused", PublicKeys: []string{"ssh-ed25519 AAAAagent agent"},
		Providers: []pool.Endpoint{{Name: api.Name(), KeyEnv: "UNUSED", Cards: []string{"card-a", "card-b"}}}}
	r := provider.New(api, client, prefix, cfg, 5*time.Minute, slog.New(slog.DiscardHandler))
	r.Poll, r.StartTimeout, r.ReadyTimeout = time.Millisecond, 5*time.Second, 5*time.Second
	return r, c
}
