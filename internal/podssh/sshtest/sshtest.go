// Package sshtest is an in-process SSH server for tests of anything that reaches a pod: it takes one client key and
// records every command with the input it was sent. It runs nothing unless Shell is set, when each command is run by
// the local bash, as a pod's sshd would. Only tests import it.
package sshtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

// Command is one command a client ran, and the input it sent.
type Command struct {
	Line  string
	Stdin string
}

// Server is a pod's SSH as far as a test can see.
type Server struct {
	Address string
	Port    int
	// HostKey is the key it shows, as an authorized_keys line.
	HostKey string
	// Shell, set before the first client connects, runs every command with this bash (stdout and stderr on the two
	// channel streams, the exit status sent back) instead of answering 0 to it.
	Shell string

	mu       sync.Mutex
	commands []Command
}

// NewKey is a private key in PEM form for a test client, and its public key as an authorized_keys line.
func NewKey(t testing.TB) (private []byte, public string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

// Start listens on a free local port and lets in the client that holds the key whose public line is allowed.
func Start(t testing.TB, allowed string) *Server {
	t.Helper()
	_, hostPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostPriv)
	if err != nil {
		t.Fatal(err)
	}
	want, _, _, _, err := ssh.ParseAuthorizedKey([]byte(allowed))
	if err != nil {
		t.Fatal(err)
	}
	config := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if bytes.Equal(key.Marshal(), want.Marshal()) {
			return &ssh.Permissions{}, nil
		}
		return nil, io.ErrUnexpectedEOF
	}}
	config.AddHostKey(hostSigner)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	addr := ln.Addr().(*net.TCPAddr)
	s := &Server{Address: addr.IP.String(), Port: addr.Port,
		HostKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(hostSigner.PublicKey())))}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(conn, config)
		}
	}()
	return s
}

// Commands is what clients ran, in order.
func (s *Server) Commands() []Command {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Command(nil), s.commands...)
}

func (s *Server) serve(conn net.Conn, config *ssh.ServerConfig) {
	defer conn.Close()
	sc, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "sessions only")
			continue
		}
		ch, requests, err := nc.Accept()
		if err != nil {
			return
		}
		go s.session(ch, requests)
	}
}

// session answers an exec request: it reads the client's input to its end, records both and exits 0.
func (s *Server) session(ch ssh.Channel, requests <-chan *ssh.Request) {
	defer ch.Close()
	for req := range requests {
		if req.Type != "exec" || len(req.Payload) < 4 {
			_ = req.Reply(false, nil)
			continue
		}
		line := string(req.Payload[4 : 4+binary.BigEndian.Uint32(req.Payload)])
		_ = req.Reply(true, nil)
		stdin, _ := io.ReadAll(ch)
		s.mu.Lock()
		s.commands = append(s.commands, Command{Line: line, Stdin: string(stdin)})
		shell := s.Shell
		s.mu.Unlock()
		code := uint32(0)
		if shell != "" {
			cmd := exec.Command(shell, "-c", line)
			cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(stdin), ch, ch.Stderr()
			if err := cmd.Run(); err != nil {
				code = 255
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					code = uint32(exit.ExitCode())
				}
			}
		}
		_, _ = ch.SendRequest("exit-status", false, binary.BigEndian.AppendUint32(nil, code))
		return
	}
}
