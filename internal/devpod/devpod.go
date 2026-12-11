// Package devpod is a dev pod's life from the caller's side: bring one up with a session's set-up and secrets on it,
// drop it (refusing on unpushed work), list them. The pool, the pod, the clock and the folder of records are
// interfaces, so each is tested without them.
package devpod

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/rounds"
)

// Pool is the agents' services of the pool.
type Pool interface {
	Request(ctx context.Context, in pool.RequestIn) (pool.Reply, error)
	Renew(ctx context.Context, in pool.LeaseIn) (pool.Reply, error)
	Release(ctx context.Context, in pool.LeaseIn) (pool.Reply, error)
}

// Lister is the monitor's service of the pool.
type Lister interface {
	List(ctx context.Context, in pool.ListIn) (pool.ListReply, error)
}

// Pod is one pod: a command (its output goes to out; the exit status is returned, an error is a command that could not
// run or a lost connection) and a file upload that never puts the data in a command line.
type Pod interface {
	Exec(ctx context.Context, command string, stdin []byte, out io.Writer) (int, error)
	Upload(ctx context.Context, path string, data []byte) error
}

// Role is which login a pod is reached with.
type Role int

const (
	AsPool Role = iota // root, with the pool's key: the only key a new pod holds
	AsRoot             // root, with the caller's own key
	AsWork             // the work user, with the caller's own key
)

// Access is where a pod's SSH listens, as the pool tells it. Any part may be empty: the caller then cannot tell.
type Access struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	User    string `json:"user"` // the pool's login user (root)
	HostKey string `json:"host_key"`
}

// Usable is whether the pod can be reached at all: SSH is never tried without a host key to hold it to.
func (a Access) Usable() bool { return a.Address != "" && a.Port > 0 && a.HostKey != "" }

// State keeps what `drop` needs when the pool does not answer: where the pods this machine brought up are.
type State interface {
	Save(name string, a Access) error
	Load(name string) (Access, bool)
	Delete(name string)
}

// Tokens asks for a job token for a pod: the text of the job file `cistore report` reads on the pod. It is a secret: it is
// never printed, logged or put in a command line.
type Tokens interface {
	Token(ctx context.Context, kind, job string) ([]byte, error)
}

// Deps is everything a command reaches outside itself.
type Deps struct {
	Agent   Pool
	Monitor Lister
	Dial    func(Role, Access) Pod
	Clock   rounds.Clock
	State   State
	Tokens  Tokens // nil: the project asks for none
}

// Refused is a drop stopped for the caller to decide: the exit status 1.
type Refused struct{ Reason string }

func (r Refused) Error() string { return r.Reason }

// IsRefused is whether err is a Refused.
func IsRefused(err error) bool { var r Refused; return errors.As(err, &r) }

// unreachable stands for a broker that could not be reached: every call fails the way an unanswered one does.
type unreachable struct{ err error }

// Login is one login's connection to the pool: the services its login may call (the others are refused by the broker).
type Login interface {
	Pool
	Lister
}

// Unreachable is the pool when connecting to its broker failed.
func Unreachable(err error) Login { return unreachable{err} }

func (u unreachable) Request(context.Context, pool.RequestIn) (pool.Reply, error) {
	return pool.Reply{}, u.err
}
func (u unreachable) Renew(context.Context, pool.LeaseIn) (pool.Reply, error) {
	return pool.Reply{}, u.err
}
func (u unreachable) Release(context.Context, pool.LeaseIn) (pool.Reply, error) {
	return pool.Reply{}, u.err
}
func (u unreachable) List(context.Context, pool.ListIn) (pool.ListReply, error) {
	return pool.ListReply{}, u.err
}

// lookLimit is how long the look at unpushed work may run on a pod.
const lookLimit = time.Minute

// tailLines is out's last n lines.
func tailLines(out string, n int) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) > n {
		lines = append([]string{"..."}, lines[len(lines)-n:]...)
	}
	return strings.Join(lines, "\n")
}
