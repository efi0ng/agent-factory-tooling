package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/devpod"
	"github.com/efi0ng/agent-factory-tooling/internal/devpod/config"
	"github.com/efi0ng/agent-factory-tooling/internal/jobtoken"
	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/client"
)

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// stateDir is where this user's pods are recorded: what `drop` needs when the pool does not answer.
func stateDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("this user has no folder for the record of its pods: %w", err)
	}
	return filepath.Join(base, "dev-pod", "pods"), nil
}

// connection is what a command needs of the pool: the agents' login, the monitor's, or both. A login that cannot connect
// stands for a pool that does not answer, so `drop` can still clear a pod's marker by SSH.
type connection struct{ agent, monitor bool }

// newDeps opens the keys and the pool logins the command needs, and closes nothing: the process ends with the command.
// poolKey is for `up` only.
func newDeps(cfg config.Config, c connection, poolKey bool) (devpod.Deps, *podssh.Client, error) {
	dir, err := stateDir()
	if err != nil {
		return devpod.Deps{}, nil, err
	}
	own, err := devpod.EnsureKey(config.Path(cfg.SSHKeyFile))
	if err != nil {
		return devpod.Deps{}, nil, err
	}
	ownClient, err := podssh.NewClient(own)
	if err != nil {
		return devpod.Deps{}, nil, err
	}
	poolClient := ownClient
	if poolKey {
		data, err := os.ReadFile(config.Path(cfg.PoolSSHKeyFile))
		if err != nil {
			return devpod.Deps{}, nil, fmt.Errorf("the pool's SSH key cannot be read: %w", err)
		}
		if poolClient, err = podssh.NewClient(data); err != nil {
			return devpod.Deps{}, nil, err
		}
	}
	d := devpod.Deps{Clock: realClock{}, State: devpod.FileState{Dir: dir}, Agent: devpod.Unreachable(errNotUsed), Monitor: devpod.Unreachable(errNotUsed)}
	if poolKey && cfg.Report != nil {
		d.Tokens = cistoreTokens{*cfg.Report}
	}
	if c.agent {
		d.Agent = connect(cfg, cfg.Pool.CredentialsFile)
	}
	if c.monitor {
		d.Monitor = connect(cfg, cfg.Pool.MonitorCredentialsFile)
	}
	d.Dial = func(role devpod.Role, a devpod.Access) devpod.Pod {
		user, ssh := orRoot(a.User), ownClient
		switch role {
		case devpod.AsPool:
			ssh = poolClient
		case devpod.AsWork:
			user = cfg.WorkUser
		}
		return podssh.Pod{Client: ssh, Target: podssh.Target{Address: a.Address, Port: a.Port, User: user}, HostKey: a.HostKey}
	}
	return d, ownClient, nil
}

func orRoot(user string) string {
	if user == "" {
		return "root"
	}
	return user
}

func connect(cfg config.Config, credentials string) devpod.Login {
	nc, err := client.Connect(cfg.Pool.URL, config.Path(credentials), "dev-pod")
	if err != nil {
		return devpod.Unreachable(err)
	}
	return client.NATS{Conn: nc}
}

var errNotUsed = errors.New("this command does not use that login")

// cistoreTokens asks the broker for a pod's job token with the driver login, the way `cistore token` does.
type cistoreTokens struct{ r config.Report }

func (t cistoreTokens) Token(ctx context.Context, kind, job string) ([]byte, error) {
	login, err := brokerconf.LoadCredentials(config.Path(t.r.DriverCredentialsFile))
	if err != nil {
		return nil, errors.New("the driver login cannot be read")
	}
	f, err := jobtoken.Ask(ctx, t.r.Broker, login.User, login.Password, jobtoken.Request{Kind: kind, Job: job})
	if err != nil {
		return nil, err
	}
	return json.Marshal(f)
}
