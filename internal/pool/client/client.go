// Package client is the holder's side of the pod pool: connect to its broker and call the lease services.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/nats-io/nats.go"
)

// Connect reaches the broker with the login in the credentials file.
func Connect(url, credentialsFile, name string) (*nats.Conn, error) {
	if url == "" || credentialsFile == "" {
		return nil, errors.New("the broker's url and credentials file are needed")
	}
	login, err := brokerconf.LoadCredentials(credentialsFile)
	if err != nil {
		return nil, err
	}
	return nats.Connect(url, nats.UserInfo(login.User, login.Password), nats.Name(name))
}

// NATS calls the pool over a broker connection.
type NATS struct{ Conn *nats.Conn }

// Request asks for a pod and waits for the grant, or the pool's answer that there is none.
func (c NATS) Request(ctx context.Context, in pool.RequestIn) (pool.Reply, error) {
	return call(ctx, c.Conn, pool.SubjectRequest, in)
}

// Renew keeps the lease for another lease period.
func (c NATS) Renew(ctx context.Context, in pool.LeaseIn) (pool.Reply, error) {
	return call(ctx, c.Conn, pool.SubjectRenew, in)
}

// Release ends the lease; its reply carries the lease's cost.
func (c NATS) Release(ctx context.Context, in pool.LeaseIn) (pool.Reply, error) {
	return call(ctx, c.Conn, pool.SubjectRelease, in)
}

func call(ctx context.Context, nc *nats.Conn, subject string, in any) (pool.Reply, error) {
	data, err := json.Marshal(in)
	if err != nil {
		return pool.Reply{}, err
	}
	msg, err := nc.RequestWithContext(ctx, subject, data)
	if err != nil {
		return pool.Reply{}, fmt.Errorf("the pool did not answer %s: %w", subject, err)
	}
	var reply pool.Reply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return pool.Reply{}, fmt.Errorf("the pool's answer to %s is not a reply: %w", subject, err)
	}
	return reply, nil
}
