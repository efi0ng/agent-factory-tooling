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
	var reply pool.Reply
	err := call(ctx, c.Conn, pool.SubjectRequest, in, &reply)
	return reply, err
}

// Renew keeps the lease for another lease period.
func (c NATS) Renew(ctx context.Context, in pool.LeaseIn) (pool.Reply, error) {
	return request(ctx, c.Conn, pool.SubjectRenew, in)
}

// Release ends the lease; its reply carries the lease's cost.
func (c NATS) Release(ctx context.Context, in pool.LeaseIn) (pool.Reply, error) {
	return request(ctx, c.Conn, pool.SubjectRelease, in)
}

// List reads the pool's pods; it is the monitor's service, so it needs the monitor's login.
func (c NATS) List(ctx context.Context, in pool.ListIn) (pool.ListReply, error) {
	var reply pool.ListReply
	err := call(ctx, c.Conn, pool.SubjectList, in, &reply)
	return reply, err
}

func request(ctx context.Context, nc *nats.Conn, subject string, in pool.LeaseIn) (pool.Reply, error) {
	var reply pool.Reply
	err := call(ctx, nc, subject, in, &reply)
	return reply, err
}

func call(ctx context.Context, nc *nats.Conn, subject string, in, reply any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	msg, err := nc.RequestWithContext(ctx, subject, data)
	if err != nil {
		return fmt.Errorf("the pool did not answer %s: %w", subject, err)
	}
	if err := json.Unmarshal(msg.Data, reply); err != nil {
		return fmt.Errorf("the pool's answer to %s is not a reply: %w", subject, err)
	}
	return nil
}
