package harness

import (
	"bytes"
	"sync"
)

// Meter adds the model's spend over every pass of a run and says when a pass crossed the cap. Spend is the harness's
// own estimate, counted per finished message, so a pass overshoots by at most the message in flight.
type Meter struct {
	Cap float64

	mu       sync.Mutex
	spent    float64
	in, out  int
	seen     bool
	unpriced bool // tokens with no cost: the harness has no price for the model, so the cap cannot apply
	cut      string
}

// State is what a result says of the meter.
type State struct {
	Cap      float64 `json:"cap_usd"`
	Spent    float64 `json:"spent_usd"`
	Cut      string  `json:"cut,omitempty"` // the pass that was stopped
	Unpriced bool    `json:"unpriced,omitempty"`
	Input    int     `json:"input_tokens"`
	Output   int     `json:"output_tokens"`
	Seen     bool    `json:"-"` // any usage at all
}

// State is a snapshot.
func (m *Meter) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	return State{Cap: m.Cap, Spent: m.spent, Cut: m.cut, Unpriced: m.unpriced, Input: m.in, Output: m.out, Seen: m.seen}
}

// Start is whether a pass may run: not when the cap is already passed, which is then the cut.
func (m *Meter) Start(pass string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.spent > m.Cap {
		if m.cut == "" {
			m.cut = pass
		}
		return false
	}
	return true
}

// Line counts one line of a pass's output and says whether the pass has crossed the cap (the pass is then recorded as
// cut, once).
func (m *Meter) Line(pass, line string) bool {
	u, ok := UsageOf(line)
	if !ok {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.spent += u.Cost
	m.in, m.out, m.seen = m.in+u.Input, m.out+u.Output, true
	if u.Cost == 0 && (u.Input > 0 || u.Output > 0) {
		m.unpriced = true
	}
	if m.spent > m.Cap && m.cut == "" {
		m.cut = pass
		return true
	}
	return false
}

// Lines is an io.Writer that hands each whole line to f and keeps all it was given.
type Lines struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	rest []byte
	F    func(line string)
}

func (l *Lines) Write(p []byte) (int, error) {
	l.mu.Lock()
	l.buf.Write(p)
	l.rest = append(l.rest, p...)
	var lines []string
	for {
		i := bytes.IndexByte(l.rest, '\n')
		if i < 0 {
			break
		}
		lines = append(lines, string(l.rest[:i]))
		l.rest = l.rest[i+1:]
	}
	l.mu.Unlock()
	for _, line := range lines {
		l.F(line)
	}
	return len(p), nil
}

// String is everything written so far.
func (l *Lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}
