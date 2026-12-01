// Package podssh is the pool's SSH, in pure Go so a CGO_ENABLED=0 build needs no OpenSSH on any machine. A pod's host
// key is taken on first contact (Probe) and every later call refuses a pod that shows another.
package podssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// ErrHostKeyChanged is a pod showing a host key other than the one kept for it.
var ErrHostKeyChanged = errors.New("the pod's host key changed since first contact")

// Target is where a pod's SSH listens.
type Target struct {
	Address string
	Port    int
	User    string
}

// Client logs in with one key. Timeout bounds a connection and its handshake.
type Client struct {
	signer  ssh.Signer
	Timeout time.Duration
}

// NewClient reads a private key (PEM or OpenSSH format, no passphrase).
func NewClient(privateKey []byte) (*Client, error) {
	signer, err := ssh.ParsePrivateKey(privateKey)
	if err != nil {
		return nil, fmt.Errorf("the SSH key cannot be read: %w", err)
	}
	return &Client{signer: signer, Timeout: 30 * time.Second}, nil
}

// PublicKey is the client's public key as an authorized_keys line.
func (c *Client) PublicKey() string { return encode(c.signer.PublicKey()) }

func encode(key ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
}

// Probe logs in and runs `true`: the pod is reachable and takes our key. It returns the host key it showed, for the
// pod's record.
func (c *Client) Probe(ctx context.Context, t Target) (string, error) {
	var seen string
	_, err := c.run(ctx, t, func(_ string, _ net.Addr, key ssh.PublicKey) error { seen = encode(key); return nil }, "true", nil)
	return seen, err
}

// Run runs a command on the pod with stdin as its input and returns what it printed. A host key other than hostKey
// (or none kept) is refused before anything is sent. A failed command's error carries the tail of its output; the
// pool puts nothing secret in a command, a file or its output.
func (c *Client) Run(ctx context.Context, t Target, hostKey, command string, stdin []byte) (string, error) {
	if hostKey == "" {
		return "", errors.New("no host key is kept for the pod")
	}
	check := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if encode(key) != hostKey {
			return ErrHostKeyChanged
		}
		return nil
	}
	return c.run(ctx, t, check, command, stdin)
}

func (c *Client) run(ctx context.Context, t Target, check ssh.HostKeyCallback, command string, stdin []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	addr := net.JoinHostPort(t.Address, strconv.Itoa(t.Port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() }) // ends a handshake or a command that outlives ctx
	defer stop()
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: t.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(c.signer)}, HostKeyCallback: check, Timeout: c.Timeout})
	if err != nil {
		return "", err
	}
	client := ssh.NewClient(cc, chans, reqs)
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()
	var out lockedBuffer // the session copies stdout and stderr on two goroutines
	session.Stdout, session.Stderr = &out, &out
	if stdin != nil {
		session.Stdin = bytes.NewReader(stdin)
	}
	if err := session.Run(command); err != nil {
		return out.String(), fmt.Errorf("%w: %s", err, tail(out.String()))
	}
	return out.String(), nil
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		s = "..." + s[len(s)-300:]
	}
	return s
}
