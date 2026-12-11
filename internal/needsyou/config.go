package needsyou

import (
	"errors"
	"fmt"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is the project's file. Every limit is the project's to give: nothing here has a default.
type Config struct {
	OutOfReachSeconds int `toml:"out_of_reach_seconds"` // a source not heard from for this long is shown as out of reach
	PodListHours      int `toml:"pod_list_hours"`       // a pod's list goes this long after it was last heard from
	AnswerHours       int `toml:"answer_hours"`         // an answer not delivered is given up, and then kept, this long
	ContextMaxChars   int `toml:"context_max_chars"`    // a question's why and each option's detail are cut to this

	Broker Broker `toml:"broker"`
}

// Broker is how the service and its callers reach the broker.
type Broker struct {
	URL             string `toml:"url"`
	CredentialsFile string `toml:"credentials_file"`
}

// LoadConfig reads the file and refuses unknown keys and a missing or unusable limit.
func LoadConfig(path string) (Config, error) {
	var c Config
	meta, err := toml.DecodeFile(path, &c)
	if err != nil {
		return Config{}, err
	}
	if keys := meta.Undecoded(); len(keys) > 0 {
		return Config{}, fmt.Errorf("%s: unknown key %s", path, keys[0])
	}
	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Validate refuses a limit left out.
func (c Config) Validate() error {
	for _, limit := range []struct {
		name  string
		value int
	}{{"out_of_reach_seconds", c.OutOfReachSeconds}, {"pod_list_hours", c.PodListHours},
		{"answer_hours", c.AnswerHours}, {"context_max_chars", c.ContextMaxChars}} {
		if limit.value <= 0 {
			return errors.New(limit.name + " is needed and must be above 0")
		}
	}
	return nil
}

func (c Config) outOfReach() time.Duration { return time.Duration(c.OutOfReachSeconds) * time.Second }
func (c Config) podList() time.Duration    { return time.Duration(c.PodListHours) * time.Hour }
func (c Config) answerLife() time.Duration { return time.Duration(c.AnswerHours) * time.Hour }
