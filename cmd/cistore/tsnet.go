package main

import (
	"context"
	"errors"
	"os"

	"tailscale.com/tsnet"
)

// joinTailnet joins as an ephemeral node with the job's one-use key. The state stays in stateDir (inside the session's
// private folder, removed at the end); nothing is sent to Tailscale's log service.
func joinTailnet(ctx context.Context, authKey, hostname, stateDir string) (network, error) {
	os.Setenv("TS_NO_LOGS_NO_SUPPORT", "true")
	srv := &tsnet.Server{Dir: stateDir, Hostname: hostname, AuthKey: authKey, Ephemeral: true, UserLogf: func(string, ...any) {}}
	if _, err := srv.Up(ctx); err != nil {
		srv.Close()
		return nil, errors.New("join failed")
	}
	return srv, nil
}
