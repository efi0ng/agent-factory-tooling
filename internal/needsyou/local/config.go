package local

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// Config is a computer's (or pod's) file for sync, watch, list and answer. The service's file (needsyou.Config) is a
// different one; the broker login is the same kind.
type Config struct {
	Source          string          `toml:"source"`           // pc.<computer> or pod.<id>: the name the lists go under
	StateDir        string          `toml:"state_dir"`        // where the locks and what was typed are kept; the user's cache folder when empty
	PersistentLabel string          `toml:"persistent_label"` // k=v: terminals with it (a long-running manager's) keep their questions until settled
	Broker          needsyou.Broker `toml:"broker"`
	PRs             PRs             `toml:"prs"`
}

// LoadComputerConfig reads the file and refuses unknown keys and a source that is not kind.name.
func LoadComputerConfig(path string) (Config, error) {
	var c Config
	meta, err := toml.DecodeFile(path, &c)
	if err != nil {
		return Config{}, err
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return Config{}, fmt.Errorf("%s: unknown key %s", path, keys[0])
	}
	kind, name, found := strings.Cut(c.Source, ".")
	if !found || name == "" || (kind != needsyou.KindPC && kind != needsyou.KindPod) {
		return Config{}, fmt.Errorf("%s: source is needed, as pc.<computer> or pod.<id>", path)
	}
	if c.PersistentLabel != "" && !strings.Contains(c.PersistentLabel, "=") {
		return Config{}, fmt.Errorf("%s: persistent_label is k=v", path)
	}
	if len(c.PRs.Repositories) > 0 && c.PRs.Owner == "" {
		return Config{}, fmt.Errorf("%s: prs.owner is needed with prs.repositories", path)
	}
	if c.StateDir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return Config{}, errors.New("state_dir is needed: this system has no cache folder")
		}
		c.StateDir = filepath.Join(cache, "needs-you", c.Source)
	}
	return c, nil
}

// Kind and Name are the two parts of Source.
func (c Config) Kind() string { k, _, _ := strings.Cut(c.Source, "."); return k }

func (c Config) Name() string { _, n, _ := strings.Cut(c.Source, "."); return n }

// Readers are the three harnesses' records, from their usual places on this computer.
func Readers(run Runner) []Reader {
	home, _ := os.UserHomeDir()
	claude, pi := os.Getenv("CLAUDE_CONFIG_DIR"), os.Getenv("PI_CODING_AGENT_DIR")
	if claude == "" {
		claude = filepath.Join(home, ".claude")
	}
	if pi == "" {
		pi = filepath.Join(home, ".pi", "agent")
	}
	return []Reader{Claude{Dir: claude}, &OpenCode{Run: run}, Pi{Dir: pi}}
}
