package pool_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// Claim: the pool file is read as given; an unknown key, a prefix that could match other pods, or a limit left out is
// refused, naming it.
func TestConfigIsReadAsGivenAndRefusedWhenUnsafe(t *testing.T) {
	const good = "prefix = \"pool-\"\nmax_pods = 2\nlease_minutes = 25\nidle_minutes = 5\nbackstop_minutes = 15\n" +
		"[broker]\nlisten = \"127.0.0.1:4222\"\nstore_dir = \"/data\"\nurl = \"nats://h:4222\"\ncredentials_file = \"c.json\"\n"
	load := func(text string) (pool.Config, error) {
		path := filepath.Join(t.TempDir(), "pool.toml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return pool.LoadConfig(path)
	}
	c, err := load(good)
	if err != nil || c != (pool.Config{Prefix: "pool-", MaxPods: 2, LeaseMinutes: 25, IdleMinutes: 5, BackstopMinutes: 15,
		Broker: pool.Broker{Listen: "127.0.0.1:4222", StoreDir: "/data", URL: "nats://h:4222", CredentialsFile: "c.json"}}) {
		t.Fatalf("%+v, %v", c, err)
	}
	for name, bad := range map[string]struct{ text, want string }{
		"an unknown key":    {good + "max_pod = 3\n", "max_pod"},
		"no prefix":         {strings.Replace(good, "prefix = \"pool-\"\n", "", 1), "prefix"},
		"no trailing dash":  {strings.Replace(good, "pool-", "pool", 1), "prefix"},
		"a space in prefix": {strings.Replace(good, "pool-", "my pool-", 1), "prefix"},
		"no max_pods":       {strings.Replace(good, "max_pods = 2\n", "", 1), "max_pods"},
	} {
		if _, err := load(bad.text); err == nil || !strings.Contains(err.Error(), bad.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// The rental settings are read the same way: all of them are needed by the commands that rent.
	const rental = "[rental]\nmax_price_per_hour = 1.1\ncap_hours = 12\nimage = \"img\"\ndisk_gb = 20\nmin_vcpus = 4\nmin_ram_gb = 8\n" +
		"min_cuda = \"12.8\"\nssh_key_file = \"k\"\npublic_keys = [\"ssh-ed25519 AAAA a\"]\n" +
		"[[rental.providers]]\nname = \"runpod\"\nkey_env = \"K\"\ncards = [\"c\"]\n"
	c, err = load(good + rental)
	if err != nil || c.Rental.Validate() != nil || c.Rental.Providers[0].Cards[0] != "c" {
		t.Fatalf("%+v, %v", c.Rental, err)
	}
	for name, bad := range map[string]string{"no price cap": "max_price_per_hour = 1.1\n", "no keys": "public_keys = [\"ssh-ed25519 AAAA a\"]\n",
		"no providers": "[[rental.providers]]\nname = \"runpod\"\nkey_env = \"K\"\ncards = [\"c\"]\n"} {
		c, err := load(good + strings.Replace(rental, bad, "", 1))
		if err != nil || c.Rental.Validate() == nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if c, err := load(good); err != nil || c.Rental.Validate() == nil {
		t.Errorf("a file with no [rental]: %v", err)
	}
}

// Claim 6: the optional [cpu] and [dev] tables are read, none leaves them nil, and a file whose two name prefixes begin one
// another (either way, or equal), whose keep_free is not below max_pods, or with an unknown key in a table is refused.
func TestCPUAndDevTablesAreReadAndOverlappingPrefixesRefused(t *testing.T) {
	const base = "prefix = \"pool-\"\nmax_pods = 8\nlease_minutes = 25\nidle_minutes = 5\nbackstop_minutes = 15\n"
	const tables = "[cpu]\nmax_price_per_hour = 0.2\ndisk_gb = 40\nflavours = [\"cpu5c\"]\nvcpus = 4\nram_gb = 8\n" +
		"[dev]\nname_prefix = \"dev-\"\nkeep_free = 2\ncap_hours = 12\nimage = \"ghcr.io/x/y\"\nregistry_id = \"abc\"\n"
	load := func(text string) (pool.Config, error) {
		path := filepath.Join(t.TempDir(), "pool.toml")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return pool.LoadConfig(path)
	}
	c, err := load(base + tables)
	if err != nil || c.Dev == nil || c.CPU == nil || c.Dev.KeepFree != 2 || c.Dev.RegistryID != "abc" || c.CPU.Flavours[0] != "cpu5c" || c.CPU.VCPUs != 4 {
		t.Fatalf("%+v %+v, %v", c.Dev, c.CPU, err)
	}
	if c, err = load(base); err != nil || c.Dev != nil || c.CPU != nil {
		t.Fatalf("no tables: %+v, %v", c, err)
	}
	for name, bad := range map[string]struct{ from, to string }{
		"dev begins pool":  {"name_prefix = \"dev-\"", "name_prefix = \"pool-dev-\""},
		"pool begins dev":  {"prefix = \"pool-\"", "prefix = \"dev-pool-\""},
		"equal":            {"name_prefix = \"dev-\"", "name_prefix = \"pool-\""},
		"keep_free is max": {"keep_free = 2", "keep_free = 8"},
		"unknown in dev":   {"cap_hours = 12", "cap_hours = 12\nlifetime = 3"},
		"no flavour":       {"flavours = [\"cpu5c\"]", "flavours = []"},
	} {
		if _, err := load(strings.Replace(base+tables, bad.from, bad.to, 1)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
