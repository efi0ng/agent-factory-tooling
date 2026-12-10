// Package podssh is the pool's SSH, in pure Go so a CGO_ENABLED=0 build needs no OpenSSH on any machine. A pod's host
// key is taken on first contact (Probe) and every later call refuses a pod that shows another.
package podssh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	ctx, cancel := context.WithTimeout(ctx, c.Timeout) // the whole command, not only the handshake
	defer cancel()
	var out lockedBuffer // the session copies stdout and stderr on two goroutines
	code, err := c.exec(ctx, t, check, command, stdin, &out)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit status %d: %s", code, tail(out.String()))
	}
	return out.String(), err
}

// Exec is Run for a long command: what it prints goes to out as it comes, and a command that ran and failed is its exit status, not an error. The error is for a
// command that could not be run or a connection that was lost; ctx ending closes the connection.
func (c *Client) Exec(ctx context.Context, t Target, hostKey, command string, stdin []byte, out io.Writer) (int, error) {
	if hostKey == "" {
		return 0, errors.New("no host key is kept for the pod")
	}
	check := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		if encode(key) != hostKey {
			return ErrHostKeyChanged
		}
		return nil
	}
	return c.exec(ctx, t, check, command, stdin, out)
}

// Upload writes data to path on the pod, readable by its user only, creating the folder. The data travels as the
// command's input, never in the command line, so it is the way to put a key on a pod.
func (c *Client) Upload(ctx context.Context, t Target, hostKey, path string, data []byte) error {
	command := "umask 077 && mkdir -p " + Quote(dir(path)) + " && cat > " + Quote(path)
	var out lockedBuffer
	code, err := c.Exec(ctx, t, hostKey, command, data, &out)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit status %d: %s", code, tail(out.String()))
	}
	return err
}

func dir(path string) string {
	if i := strings.LastIndex(path, "/"); i > 0 {
		return path[:i]
	}
	return "."
}

// Quote is s as one word for the pod's shell.
func Quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (c *Client) exec(ctx context.Context, t Target, check ssh.HostKeyCallback, command string, stdin []byte, out io.Writer) (int, error) {
	addr := net.JoinHostPort(t.Address, strconv.Itoa(t.Port))
	conn, err := (&net.Dialer{Timeout: c.Timeout}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() }) // ends a handshake or a command that outlives ctx
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(c.Timeout)) // the handshake only
	cc, chans, reqs, err := ssh.NewClientConn(conn, addr, &ssh.ClientConfig{
		User: t.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(c.signer)}, HostKeyCallback: check, Timeout: c.Timeout})
	if err != nil {
		return 0, err
	}
	_ = conn.SetDeadline(time.Time{})
	client := ssh.NewClient(cc, chans, reqs)
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return 0, err
	}
	defer session.Close()
	w := &syncWriter{w: out} // stdout and stderr are copied on two goroutines; a bytes.Buffer's ReadFrom is not safe for that
	session.Stdout, session.Stderr = w, w
	if stdin != nil {
		session.Stdin = bytes.NewReader(stdin)
	}
	err = session.Run(command)
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return exit.ExitStatus(), nil
	}
	return 0, err
}

// syncWriter lets two goroutines write to one writer, and hides the writer's ReadFrom so io.Copy writes in plain chunks.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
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

// Pod is one pod reached with one client, pinned to a host key: the commands a caller runs on it.
type Pod struct {
	Client  *Client
	Target  Target
	HostKey string
}

func (p Pod) Exec(ctx context.Context, command string, stdin []byte, out io.Writer) (int, error) {
	return p.Client.Exec(ctx, p.Target, p.HostKey, command, stdin, out)
}

func (p Pod) Upload(ctx context.Context, path string, data []byte) error {
	return p.Client.Upload(ctx, p.Target, p.HostKey, path, data)
}

// AsUser is command run as that user (a plain user name) with the user's own home, from a root login.
func AsUser(user, command string) string {
	return "setpriv --reuid=" + user + " --regid=" + user + " --init-groups env HOME=\"$(getent passwd " + user + " | cut -d: -f6)\" USER=" + user + " LOGNAME=" + user + " " + command
}
