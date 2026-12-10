package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/podssh/sshtest"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/provider"
	"github.com/efi0ng/agent-factory-tooling/internal/provider/vast"
)

// listing is a provider API that lists given pods and records what it is asked to remove.
type listing struct {
	provider.API
	pods    []provider.Listed
	removed []string
}

func (l *listing) Name() string                                    { return "stub" }
func (l *listing) List(context.Context) ([]provider.Listed, error) { return l.pods, nil }
func (l *listing) Remove(_ context.Context, id string) error {
	l.removed = append(l.removed, id)
	return nil
}

// Claim: removal touches only names that begin with the pool's prefix. With prefix "x-review-", "x-ci-1",
// "x-abc123-1" and "x-reviewer-1" are neither listed nor removed, whatever else the key can see; a pod already gone is
// no error.
func TestRemovalTouchesOnlyNamesWithThePrefix(t *testing.T) {
	api := &listing{}
	for _, name := range []string{"x-review-1", "x-ci-1", "x-abc123-1", "x-reviewer-1", "x-review-2"} {
		api.pods = append(api.pods, provider.Listed{ID: "id-" + name, Name: name})
	}
	r := provider.New(api, nil, prefix, pool.Rental{}, time.Minute, slog.New(slog.DiscardHandler))
	if names, err := r.List(context.Background()); err != nil || !slices.Equal(names, []string{"x-review-1", "x-review-2"}) {
		t.Fatalf("listed %v, %v", names, err)
	}
	for _, p := range api.pods {
		err := r.Remove(context.Background(), p.Name)
		if strings.HasPrefix(p.Name, prefix) != (err == nil) {
			t.Errorf("Remove(%s): %v", p.Name, err)
		}
	}
	if err := r.Remove(context.Background(), "x-review-gone"); err != nil {
		t.Errorf("a pod already gone: %v", err)
	}
	if want := []string{"id-x-review-1", "id-x-review-2"}; !slices.Equal(api.removed, want) {
		t.Fatalf("removed %v, want %v", api.removed, want)
	}
	// An earlier try may have left a second pod under the same name: both go.
	api.removed, api.pods = nil, []provider.Listed{{ID: "a", Name: "x-review-9"}, {ID: "b", Name: "x-review-9"}}
	if err := r.Remove(context.Background(), "x-review-9"); err != nil || !slices.Equal(api.removed, []string{"a", "b"}) {
		t.Fatalf("removed %v: %v", api.removed, err)
	}
}

// Claim: Vast.ai's pods are listed from /api/v1/instances/ (the fake answers no other list address; v0 is refused, 410)
// and from every page of it: with five pods at two a page, the pool's four are all listed and the other's is not.
func TestVastListReadsEveryPageOfTheV1List(t *testing.T) {
	r, c := rental(t, "vast")
	c.page = 2
	c.pods = map[string]string{"701": prefix + "1", "702": prefix + "2", "704": prefix + "3", "705": prefix + "4"}
	c.other["703"] = "x-ci-1"
	names, err := r.List(context.Background())
	slices.Sort(names)
	if want := []string{prefix + "1", prefix + "2", prefix + "3", prefix + "4"}; err != nil || !slices.Equal(names, want) {
		t.Fatalf("listed %v, want %v: %v", names, want, err)
	}
}

// Claim: a card above max_price_per_hour (1.10 here), a price of zero, a card that is not on the allowed list, or a pod
// that charges more than its card was listed at is never kept; the cheapest allowed card within the cap is rented. The
// cases are those of the old landing's card_fits (inside the cap, exactly at it, a cent over). Both providers.
func TestOnlyAnAllowedCardWithinThePriceCapIsRented(t *testing.T) {
	cases := []struct {
		name    string
		cards   []card
		podCost float64
		want    string // the card rented; "" none
	}{
		{"inside the cap", []card{{"card-a", 0.57}}, 0, "card-a"},
		{"exactly at the cap", []card{{"card-a", 1.10}}, 0, "card-a"},
		{"a cent over", []card{{"card-a", 1.11}}, 0, ""},
		{"free is not a price", []card{{"card-a", 0}}, 0, ""},
		{"not an allowed card", []card{{"card-z", 0.30}}, 0, ""},
		{"the cheapest allowed wins", []card{{"card-b", 0.90}, {"card-z", 0.10}, {"card-a", 0.60}}, 0, "card-a"},
		{"the pod charges over the cap", []card{{"card-a", 0.60}}, 1.50, ""},
	}
	for _, kind := range []string{"runpod", "vast"} {
		for _, tc := range cases {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				r, c := rental(t, kind, tc.cards...)
				c.podCost = tc.podCost
				m, err := r.Rent(context.Background(), prefix+"1", pool.Sort{})
				_, asked, removed := c.snapshot()
				if tc.want == "" {
					if err == nil {
						t.Fatalf("rented %+v", m)
					}
					if tc.podCost > 0 && len(removed) != 1 { // a pod made and found too dear is removed
						t.Errorf("removed %v", removed)
					}
					if tc.podCost == 0 && len(asked) != 0 {
						t.Errorf("a pod was asked for: %v", asked)
					}
					return
				}
				if err != nil || !slices.Equal(asked, []string{tc.want}) || len(removed) != 0 {
					t.Fatalf("rented %q (%+v), asked %v, removed %v: %v", tc.want, m, asked, removed, err)
				}
			})
		}
	}
}

// Claim: the account key is in nothing sent to a pod (the create request, the watchdog, the commands and what they
// carry) and reaches the provider only in the Authorization header; the watchdog removes the pod with the pod's own
// credentials, read from its environment. Both providers.
func TestTheAccountKeyNeverReachesAPod(t *testing.T) {
	for _, kind := range []string{"runpod", "vast"} {
		t.Run(kind, func(t *testing.T) {
			r, c := rental(t, kind, card{"card-a", 0.50})
			m, err := r.Rent(context.Background(), prefix+"1", pool.Sort{})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Mark(context.Background(), prefix+"1", m, time.Now().Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
			if err := r.Unmark(context.Background(), prefix+"1", m); err != nil {
				t.Fatal(err)
			}
			created, _, _ := c.snapshot()
			sent := strings.Join(created, "\n")
			for _, cmd := range c.ssh.Commands() {
				sent += "\n" + cmd.Line + "\n" + cmd.Stdin
			}
			if strings.Contains(sent, accountKey) {
				t.Fatal("the account key was sent to a pod")
			}
			c.mu.Lock()
			seen := slices.Contains(c.auths, "Bearer "+accountKey)
			c.mu.Unlock()
			if !seen {
				t.Fatal("the key did not reach the provider's API: the check proves nothing")
			}
			install := c.ssh.Commands()[1] // [0] is the probe
			ownKey := map[string]string{"runpod": "pod_env RUNPOD_API_KEY", "vast": "pod_env CONTAINER_API_KEY"}[kind]
			if !strings.Contains(install.Stdin, ownKey) || !strings.Contains(install.Line, "IDLE_S=300") {
				t.Errorf("the watchdog on the pod: %q\n%s", install.Line, install.Stdin)
			}
		})
	}
}

// Claim: a pod's host key is taken on first contact and kept in its record; a pod that shows another key later is
// refused before anything is sent.
func TestAPodWhoseHostKeyChangedIsRefused(t *testing.T) {
	r, c := rental(t, "runpod", card{"card-a", 0.50})
	m, err := r.Rent(context.Background(), prefix+"1", pool.Sort{})
	if err != nil || m.HostKey != c.ssh.HostKey {
		t.Fatalf("the record's host key %q, the pod's %q: %v", m.HostKey, c.ssh.HostKey, err)
	}
	if err := r.Mark(context.Background(), prefix+"1", m, time.Now().Add(time.Minute)); err != nil {
		t.Fatalf("the same pod: %v", err)
	}
	// Another machine now answers at the pod's address.
	other := sshtest.Start(t, r.SSH.PublicKey())
	swapped := m
	swapped.Address, swapped.Port = other.Address, other.Port
	err = r.Mark(context.Background(), prefix+"1", swapped, time.Now().Add(time.Minute))
	if !errors.Is(err, podssh.ErrHostKeyChanged) {
		t.Fatalf("got %v", err)
	}
	if got := other.Commands(); len(got) != 0 {
		t.Fatalf("the other machine was sent %v", got)
	}
}

// Claim: Vast.ai pods are created as before unless launch_mode is "args": the SSH launcher with onstart and a key
// posted per public key by default, and in "args" mode the boot as the entrypoint's arguments with port 22 mapped, the
// keys in the environment, no onstart and no key posted. A launch mode that is not known is refused.
func TestVastLaunchModeChoosesTheCreateRequest(t *testing.T) {
	for _, mode := range []string{"", "ssh_direc", "args"} {
		t.Run("mode="+mode, func(t *testing.T) {
			r, c := rental(t, "vast", card{"card-a", 0.50})
			api := r.API.(*vast.API)
			if err := api.SetLaunchMode(mode); err != nil {
				t.Fatal(err)
			}
			if _, err := r.Rent(context.Background(), prefix+"1", pool.Sort{}); err != nil {
				t.Fatal(err)
			}
			created, _, _ := c.snapshot()
			var got struct {
				Runtype string
				Onstart string
				Args    []string
				Env     map[string]string
			}
			if err := json.Unmarshal([]byte(created[0]), &got); err != nil {
				t.Fatal(err)
			}
			if mode != "args" {
				if got.Runtype != "ssh_direc" || got.Onstart == "" || got.Args != nil || got.Env["-p 22:22"] != "" || c.keysPosted() != 2 {
					t.Fatalf("default request changed: %s (keys posted %d)", created[0], c.keysPosted())
				}
				return
			}
			if got.Runtype != "args" || got.Onstart != "" || len(got.Args) != 3 || got.Args[0] != "bash" || got.Args[1] != "-c" ||
				!strings.Contains(got.Args[2], "sshd") || got.Env["-p 22:22"] != "1" || got.Env["POOL_SSH_KEYS_B64"] == "" || c.keysPosted() != 0 {
				t.Fatalf("args request wrong: %s (keys posted %d)", created[0], c.keysPosted())
			}
		})
	}
	if err := vast.New("http://unused", "k").SetLaunchMode("jupyter"); err == nil {
		t.Fatal("an unknown launch mode was accepted")
	}
}

// Claim 5: a CPU rental sends a cpu {id, vcpuCount} with the offer's data centres and no card, no memory and no CUDA
// condition, for the cheapest flavour that holds the disk and memory asked and costs at most the CPU ceiling; a dev
// rental sends the dev image and its registry credential id; and Vast.ai, which cannot, is never asked for either.
func TestACPUOrDevPodIsRentedAsACPUPodAndNeverFromVast(t *testing.T) {
	cpu := pool.CPU{MaxPricePerHour: 0.20, DiskGB: 50, Flavours: []string{"cpu5c", "cpu3c"}, VCPUs: 4, RAMGB: 8}
	dev := pool.Dev{NamePrefix: "x-dev-", KeepFree: 1, CapHours: 12, Image: "dev-img", RegistryID: "cred-1"}
	body := func(c *cloud) map[string]json.RawMessage {
		created, _, _ := c.snapshot()
		if len(created) != 1 {
			t.Fatalf("%d pods created", len(created))
		}
		var m map[string]json.RawMessage
		_ = json.Unmarshal([]byte(created[0]), &m)
		return m
	}
	r, c := rental(t, "runpod", card{"cpu5c", 0.035}, card{"cpu3c", 0.03})
	r.CPU, r.Dev = &cpu, &dev
	m, err := r.Rent(context.Background(), prefix+"1", pool.Sort{CPU: true})
	b := body(c)
	if err != nil || m.PricePerHour != 0.14 || string(b["cpu"]) != `{"id":"cpu5c","vcpuCount":4}` || b["gpu"] != nil ||
		b["registry"] != nil || string(b["image"]) != `"img"` || string(b["disk"]) != "50" || string(b["dataCenterIds"]) != `["EU-1"]` ||
		strings.Contains(c.bodies[len(c.bodies)-1], "minCuda") {
		t.Fatalf("%+v, %v, body %s", m, err, c.created)
	}
	r, c = rental(t, "runpod", card{"cpu5c", 0.035})
	r.CPU, r.Dev = &cpu, &dev
	if _, err := r.Rent(context.Background(), "x-dev-1", pool.Sort{Dev: true, CPU: true}); err != nil {
		t.Fatal(err)
	}
	if b := body(c); string(b["image"]) != `"dev-img"` || string(b["registry"]) != `"cred-1"` || b["gpu"] != nil {
		t.Fatalf("the dev body: %s", c.created)
	}
	if _, err := r.Rent(context.Background(), prefix+"2", pool.Sort{Dev: true}); err == nil {
		t.Error("a dev pod was named with the review prefix")
	}
	dear := cpu
	dear.MaxPricePerHour = 0.13
	r.CPU = &dear
	if _, err := r.Rent(context.Background(), "x-dev-3", pool.Sort{Dev: true, CPU: true}); err == nil {
		t.Error("a flavour over the ceiling was rented")
	}
	if created, _, _ := c.snapshot(); len(created) != 1 {
		t.Errorf("%d pods created", len(created))
	}

	v, vc := rental(t, "vast", card{"card-a", 0.5})
	v.CPU, v.Dev = &cpu, &dev
	for _, s := range []pool.Sort{{CPU: true}, {Dev: true}, {Dev: true, CPU: true}} {
		name := prefix + "1"
		if s.Dev {
			name = "x-dev-1"
		}
		if _, err := v.Rent(context.Background(), name, s); err == nil || v.Rents(s) {
			t.Errorf("Vast.ai rented %+v", s)
		}
	}
	if created, _, _ := vc.snapshot(); len(created) != 0 || !v.Rents(pool.Sort{}) {
		t.Errorf("created %v", created)
	}
}
