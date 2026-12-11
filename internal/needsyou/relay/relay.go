// Package relay carries a pod's needs-you requests from the work user's `needs-you sync` to the broker without the work
// user ever holding the pod's token or a connection to the broker: the work user's process writes one JSON line for each
// request to its output and reads one line back, and root's side (`cistore needs-you`) forwards each through cistore's
// session, which holds the login. Only the request's subject and body cross; the session decides the subject it sends to.
package relay

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/nats-io/nats.go"
)

// MaxLine is the most one request or reply may hold: a list of questions is far below it.
const MaxLine = 1 << 20

// Request is one line from the work user's side; Response the line back.
type Request struct {
	Subject string          `json:"subject"`
	Data    json.RawMessage `json:"data"`
}

type Response struct {
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}

// Forward sends one request to the service and returns its reply.
type Forward func(ctx context.Context, subject string, data []byte) ([]byte, error)

// Serve answers the requests read from r on w until r ends. A request that cannot be forwarded is answered with an
// error line; only an unreadable line or a failed write ends it.
func Serve(ctx context.Context, r io.Reader, w io.Writer, forward Forward) error {
	in := bufio.NewScanner(r)
	in.Buffer(make([]byte, 0, 64*1024), MaxLine)
	for in.Scan() {
		var req Request
		var resp Response
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			resp.Error = "the request is not a request line"
		} else if data, err := forward(ctx, req.Subject, req.Data); err != nil {
			resp.Error = err.Error()
		} else {
			resp.Data = data
		}
		line, _ := json.Marshal(resp)
		if _, err := w.Write(append(line, '\n')); err != nil {
			return err
		}
	}
	return in.Err()
}

// Conn is a needsyou.Conn over the pipes to Serve. One request is in flight at a time; after one that ran out of time
// (its reply could still arrive and answer the next) it refuses every later request.
type Conn struct {
	out io.Writer
	in  *bufio.Reader
	mu  sync.Mutex
	bad error
}

// New is the work user's side: out carries the requests, in the replies.
func New(in io.Reader, out io.Writer) *Conn {
	return &Conn{out: out, in: bufio.NewReaderSize(in, 64*1024)}
}

func (c *Conn) RequestWithContext(ctx context.Context, subject string, data []byte) (*nats.Msg, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.bad != nil {
		return nil, c.bad
	}
	line, _ := json.Marshal(Request{Subject: subject, Data: data})
	if len(line) > MaxLine {
		return nil, errors.New("the request is too large")
	}
	if _, err := c.out.Write(append(line, '\n')); err != nil {
		c.bad = fmt.Errorf("the relay does not take requests: %w", err)
		return nil, c.bad
	}
	type result struct {
		line []byte
		err  error
	}
	got := make(chan result, 1)
	go func() {
		l, err := c.in.ReadBytes('\n')
		got <- result{l, err}
	}()
	select {
	case <-ctx.Done():
		c.bad = errors.New("the relay did not answer in time")
		return nil, c.bad
	case r := <-got:
		var resp Response
		if r.err != nil || len(r.line) > MaxLine || json.Unmarshal(r.line, &resp) != nil {
			c.bad = errors.New("the relay's answer is not usable")
			return nil, c.bad
		}
		if resp.Error != "" {
			return nil, errors.New(resp.Error)
		}
		return &nats.Msg{Subject: subject, Data: resp.Data}, nil
	}
}
