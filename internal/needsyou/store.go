package needsyou

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

const (
	sourcePrefix = "src."
	answerPrefix = "ans."
)

// source is a source's record: its last whole list and when it was last heard from.
type source struct {
	Name      string     `json:"name"` // kind.name
	LastSeen  time.Time  `json:"last_seen"`
	Questions []Question `json:"questions"`
}

type store struct{ kv jetstream.KeyValue }

func openStore(ctx context.Context, js jetstream.JetStream) (*store, error) {
	kv, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: Bucket})
	if err != nil {
		return nil, err
	}
	return &store{kv}, nil
}

func (s *store) put(ctx context.Context, key string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.kv.Put(ctx, key, data)
	return err
}

// get reads key into v; found is false when there is no such key.
func (s *store) get(ctx context.Context, key string, v any) (found bool, err error) {
	entry, err := s.kv.Get(ctx, key)
	if errors.Is(err, jetstream.ErrKeyNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(entry.Value(), v)
}

func (s *store) delete(ctx context.Context, key string) error {
	return s.kv.Delete(ctx, key)
}

// keys are the keys that start with prefix.
func (s *store) keys(ctx context.Context, prefix string) ([]string, error) {
	all, err := s.kv.Keys(ctx)
	if errors.Is(err, jetstream.ErrNoKeysFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, k := range all {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, nil
}

func (s *store) source(ctx context.Context, name string) (src source, found bool, err error) {
	found, err = s.get(ctx, sourcePrefix+name, &src)
	return src, found, err
}

func (s *store) sources(ctx context.Context) ([]source, error) {
	keys, err := s.keys(ctx, sourcePrefix)
	if err != nil {
		return nil, err
	}
	var out []source
	for _, k := range keys {
		var src source
		if found, err := s.get(ctx, k, &src); err != nil {
			return nil, err
		} else if found {
			out = append(out, src)
		}
	}
	return out, nil
}

func (s *store) answers(ctx context.Context) ([]Answer, error) {
	keys, err := s.keys(ctx, answerPrefix)
	if err != nil {
		return nil, err
	}
	var out []Answer
	for _, k := range keys {
		var a Answer
		if found, err := s.get(ctx, k, &a); err != nil {
			return nil, err
		} else if found {
			out = append(out, a)
		}
	}
	return out, nil
}
