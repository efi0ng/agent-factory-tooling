package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/efi0ng/agent-factory-tooling/internal/jobtoken"
)

// token asks serve for a job's token and Tailscale key and writes both to --out (mode 0600): never to stdout, stderr
// or a log.
func (a *app) token(args []string) error {
	fs, c := newFlags("token")
	kind := fs.String("kind", "", "")
	job := fs.String("job", "", "")
	out := fs.String("out", "", "")
	ttl := fs.Duration("ttl", 0, "")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	if *kind == "" || *job == "" || *out == "" {
		return usageErr("token: --kind, --job and --out are needed")
	}
	cfg, err := loadConfig(c.config)
	if err != nil {
		return err
	}
	if cfg.Broker.URL == "" {
		return usageErr("config: token needs [broker] url")
	}
	creds, err := a.readLogin(cfg.Broker.DriverCredentials)
	if err != nil {
		return err
	}
	f, err := jobtoken.Ask(context.Background(), cfg.Broker.URL, creds.User, creds.Password, jobtoken.Request{Kind: *kind, Job: *job, TTLS: int64(ttl.Seconds())})
	if err != nil {
		return err
	}
	data, _ := json.Marshal(f)
	if err := os.WriteFile(*out, data, 0o600); err != nil {
		return errors.New("token: cannot write " + *out)
	}
	return os.Chmod(*out, 0o600)
}
