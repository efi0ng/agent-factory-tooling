package pool

import (
	"encoding/json"

	"github.com/nats-io/nats.go"
)

// call decodes a request and hands it to f; a request that is not JSON is read as an empty one, which every service
// refuses for want of a protocol version.
func call[T any](data []byte, f func(T) any) any {
	var in T
	_ = json.Unmarshal(data, &in)
	return f(in)
}

// Serve answers the five services on nc until the returned stop is called. Each call runs on its own goroutine: a
// request may wait for minutes.
func (p *Pool) Serve(nc *nats.Conn) (stop func(), err error) {
	handlers := map[string]func(data []byte) any{
		SubjectRequest: func(d []byte) any { return call(d, func(in RequestIn) any { return p.Request(p.ctx, in) }) },
		SubjectRenew:   func(d []byte) any { return call(d, func(in LeaseIn) any { return p.Renew(p.ctx, in) }) },
		SubjectMine:    func(d []byte) any { return call(d, func(in LeaseIn) any { return p.Mine(in) }) },
		SubjectRelease: func(d []byte) any { return call(d, func(in LeaseIn) any { return p.Release(p.ctx, in) }) },
		SubjectList:    func(d []byte) any { return call(d, func(in ListIn) any { return p.List(in) }) },
	}
	var subs []*nats.Subscription
	stop = func() {
		for _, s := range subs {
			_ = s.Unsubscribe()
		}
	}
	for subject, handle := range handlers {
		sub, err := nc.Subscribe(subject, func(m *nats.Msg) {
			p.wg.Add(1)
			go func() {
				defer p.wg.Done()
				data, _ := json.Marshal(handle(m.Data))
				_ = m.Respond(data)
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
