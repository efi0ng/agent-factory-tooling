package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/nats-io/nats.go/jetstream"
)

const jobPrefix = "job."

type store struct{ kv jetstream.KeyValue }

func openStore(ctx context.Context, js jetstream.JetStream) (*store, error) {
	kv, err := js.CreateOrUpdateKeyValue(ctx, jetstream.KeyValueConfig{Bucket: Bucket})
	if err != nil {
		return nil, err
	}
	return &store{kv}, nil
}

func (s *store) put(ctx context.Context, j Job) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	_, err = s.kv.Put(ctx, jobPrefix+j.ID, data)
	return err
}

// get is the record of id; found is false when there is none.
func (s *store) get(ctx context.Context, id string) (j Job, found bool, err error) {
	entry, err := s.kv.Get(ctx, jobPrefix+id)
	if errors.Is(err, jetstream.ErrKeyNotFound) {
		return j, false, nil
	}
	if err != nil {
		return j, false, err
	}
	return j, true, json.Unmarshal(entry.Value(), &j)
}

func (s *store) all(ctx context.Context) ([]Job, error) {
	keys, err := s.kv.Keys(ctx)
	if errors.Is(err, jetstream.ErrNoKeysFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Job
	for _, key := range keys {
		if !strings.HasPrefix(key, jobPrefix) {
			continue
		}
		j, found, err := s.get(ctx, strings.TrimPrefix(key, jobPrefix))
		if err != nil {
			return nil, err
		}
		if found {
			out = append(out, j)
		}
	}
	return out, nil
}
