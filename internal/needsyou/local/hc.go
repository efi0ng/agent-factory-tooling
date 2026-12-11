package local

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Runner runs a program and reports what it wrote and its exit code. An error is only a program that could not be run.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (Result, error)
}

// Result is a finished program.
type Result struct {
	Out, Err []byte
	Code     int
}

// ExecRunner runs real programs. HC_TERMINAL_ID is taken out of their environment: with it set from an agent's
// terminal, `hc send` wraps the text as `<hc from=...>`, and the session would take an answer for another agent's note.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) (Result, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "HC_TERMINAL_ID=") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return Result{out.Bytes(), errs.Bytes(), exit.ExitCode()}, nil
	case err != nil:
		return Result{}, err
	}
	return Result{Out: out.Bytes(), Err: errs.Bytes()}, nil
}

// Terminal is a live terminal of hc with what a session needs of it.
type Terminal struct {
	Address, Name, Agent, Cwd string
	PID                       int // the program in the foreground: the harness
	CreatedMS                 int64
	Status                    string // idle, working, done, blocked, error, or "" for a program that reports none
	StatusKind, StatusMsg     string // what a blocked terminal waits for
	StatusAt                  time.Time
	Labels                    map[string]string
}

// Blocked says a person is needed: a permission prompt or a question box. Nothing is ever typed into it.
func (t Terminal) Blocked() bool { return t.Status == "blocked" }

// ErrBlocked, ErrGone are what a send could not do: the terminal waits on a dialog, or is no more.
var (
	ErrBlocked = errors.New("the session waits on a permission prompt or a question box")
	ErrGone    = errors.New("the session is closed")
)

// HC is the one part that types into sessions, so another can take its place.
type HC interface {
	// Terminals lists the live terminals of this computer that run a program in agents.
	Terminals(ctx context.Context, agents []string) ([]Terminal, error)
	// Get reads one terminal again.
	Get(ctx context.Context, address string) (Terminal, error)
	// Send types text into the terminal as a prompt and presses enter; it waits for the owner's unfinished draft.
	Send(ctx context.Context, address, text string) error
}

// HCCommand is hc itself.
type HCCommand struct {
	Run Runner
	Bin string // "hc" when empty
}

func (h HCCommand) run(ctx context.Context, args ...string) (Result, error) {
	bin := h.Bin
	if bin == "" {
		bin = "hc"
	}
	return h.Run.Run(ctx, bin, args...)
}

func (h HCCommand) json(ctx context.Context, out any, args ...string) error {
	r, err := h.run(ctx, args...)
	if err != nil {
		return err
	}
	if r.Code != 0 {
		return fmt.Errorf("hc %s failed (%d): %s", args[0], r.Code, strings.TrimSpace(string(r.Err)))
	}
	return json.Unmarshal(r.Out, out)
}

func (h HCCommand) Terminals(ctx context.Context, agents []string) ([]Terminal, error) {
	var ls struct {
		Terminals []struct {
			Address, Agent, State string
		} `json:"terminals"`
	}
	if err := h.json(ctx, &ls, "ls", "--json"); err != nil {
		return nil, err
	}
	var out []Terminal
	for _, l := range ls.Terminals {
		if l.State != "live" || strings.Contains(l.Address, "/") || !contains(agents, l.Agent) {
			continue // a terminal on another machine has its records there
		}
		t, err := h.Get(ctx, l.Address)
		if err != nil {
			continue // it ended between the two calls
		}
		t.Agent = l.Agent // a program that reports no status has none in `get`
		out = append(out, t)
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (h HCCommand) Get(ctx context.Context, address string) (Terminal, error) {
	var g struct {
		Address    string `json:"address"`
		Name       string `json:"name"`
		PID        int    `json:"pid"`
		CreatedMS  int64  `json:"created_ms"`
		State      string `json:"state"`
		StatusMS   int64  `json:"status_ms"`
		Labels     map[string]string
		Foreground struct {
			Name string `json:"name"`
			PID  int    `json:"pid"`
			Cwd  string `json:"cwd"`
		} `json:"foreground"`
		CWD    string `json:"cwd"`
		Status struct {
			App, State, Kind, Msg string
		} `json:"status"`
	}
	if err := h.json(ctx, &g, "get", "--json", address); err != nil {
		return Terminal{}, err
	}
	if g.State != "live" {
		return Terminal{}, ErrGone
	}
	t := Terminal{Address: address, Name: g.Name, Agent: g.Status.App, PID: g.Foreground.PID, CreatedMS: g.CreatedMS,
		Status: g.Status.State, StatusKind: g.Status.Kind, StatusMsg: g.Status.Msg, Labels: g.Labels,
		StatusAt: time.UnixMilli(g.StatusMS)}
	if t.PID == 0 {
		t.PID = g.PID
	}
	if t.Cwd = g.Foreground.Cwd; t.Cwd == "" {
		t.Cwd = g.CWD
	}
	return t, nil
}

func (h HCCommand) Send(ctx context.Context, address, text string) error {
	r, err := h.run(ctx, "send", address, "--", text)
	if err != nil {
		return err
	}
	switch r.Code {
	case 0:
		return nil
	case 9: // blocked
		return ErrBlocked
	case 3, 11: // not found, finished
		return ErrGone
	}
	return fmt.Errorf("hc send failed (%d): %s", r.Code, strings.TrimSpace(string(r.Err)))
}
