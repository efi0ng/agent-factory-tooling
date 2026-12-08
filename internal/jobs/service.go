package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// callTimeout bounds one call's work on the store: a job's own run is never waited for.
const callTimeout = 20 * time.Second

// Serve answers the four services on nc until the returned stop is called. Each call runs on its own goroutine.
func (m *Manager) Serve(nc *nats.Conn) (stop func(), err error) {
	handlers := map[string]func(ctx context.Context, data []byte) Reply{
		SubjectStart: func(ctx context.Context, d []byte) Reply {
			return call(d, func(in StartIn) Reply { return m.Start(ctx, in) })
		},
		SubjectGet: func(ctx context.Context, d []byte) Reply {
			return call(d, func(in GetIn) Reply { return m.Get(ctx, in.ID) })
		},
		SubjectList: func(ctx context.Context, d []byte) Reply {
			return call(d, func(in ListIn) Reply { return m.List(ctx) })
		},
		SubjectStop: func(ctx context.Context, d []byte) Reply {
			return call(d, func(in StopIn) Reply { return m.Stop(ctx, in.ID) })
		},
	}
	var (
		subs  []*nats.Subscription
		calls sync.WaitGroup
	)
	stop = func() {
		for _, s := range subs {
			_ = s.Unsubscribe()
		}
		calls.Wait()
	}
	for subject, handle := range handlers {
		sub, err := nc.Subscribe(subject, func(msg *nats.Msg) {
			calls.Add(1)
			go func() {
				defer calls.Done()
				ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
				defer cancel()
				data, _ := json.Marshal(handle(ctx, msg.Data))
				_ = msg.Respond(data)
			}()
		})
		if err != nil {
			stop()
			return nil, err
		}
		subs = append(subs, sub)
	}
	return stop, nc.Flush()
}

// versioned is a request that carries its protocol version.
type versioned interface{ version() int }

func (in StartIn) version() int { return in.V }
func (in GetIn) version() int   { return in.V }
func (in ListIn) version() int  { return in.V }
func (in StopIn) version() int  { return in.V }

// call decodes a request and hands it to f, unless it is of another protocol version (a request that is not JSON
// reads as version 0): nothing is done for it.
func call[T versioned](data []byte, f func(T) Reply) Reply {
	var in T
	_ = json.Unmarshal(data, &in)
	if v := in.version(); v != ProtocolVersion {
		return refuse(fmt.Sprintf("protocol version %d is not served; this is %d", v, ProtocolVersion))
	}
	return f(in)
}
