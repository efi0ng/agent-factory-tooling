package run

import (
	"context"
	"io"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
)

// SSHPod is a leased pod over the pool's SSH, pinned to the host key the grant gave.
type SSHPod struct {
	Client  *podssh.Client
	Target  podssh.Target
	HostKey string
}

func (p SSHPod) Exec(ctx context.Context, command string, stdin []byte, out io.Writer) (int, error) {
	return p.Client.Exec(ctx, p.Target, p.HostKey, command, stdin, out)
}

func (p SSHPod) Upload(ctx context.Context, path string, data []byte) error {
	return p.Client.Upload(ctx, p.Target, p.HostKey, path, data)
}
