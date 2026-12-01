package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/client"
	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/publish"
	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
)

// runCommand reviews a branch's pushed head on a leased pod. The exit status is run's: 0 ran, 1 not run, 3 refused.
func runCommand(args []string, out, errs io.Writer) (int, error) {
	var configFile, plan, branch, head, prompt, triagePrompt, resultPath string
	var trial bool
	if err := parse("run", args, errs, func(f *flag.FlagSet) {
		f.StringVar(&configFile, "config", "", "the project's review file")
		f.StringVar(&plan, "plan", "", "the plan's name (a plain name)")
		f.StringVar(&branch, "branch", "", "the branch to review")
		f.StringVar(&head, "head", "", "the commit the branch's head must be")
		f.StringVar(&prompt, "prompt", "", "the review prompt")
		f.StringVar(&triagePrompt, "triage-prompt", "", "the triage prompt")
		f.StringVar(&resultPath, "result", "", "where the result goes; a head whose result exists is not run again")
		f.BoolVar(&trial, "trial", false, "mark the record a trial: the rates leave it out")
	}, "config", "plan", "branch", "head", "prompt", "triage-prompt", "result"); err != nil {
		return 0, err
	}
	cfg, err := config.Load(configFile)
	if err != nil {
		return 0, usageError(err.Error())
	}
	text := map[string]string{}
	for name, path := range map[string]string{"prompt": prompt, "triage prompt": triagePrompt, "ssh key": cfg.SSHKeyFile} {
		data, err := os.ReadFile(path)
		if err != nil {
			return run.ExitRefused, fmt.Errorf("the %s cannot be read: %w", name, err)
		}
		text[name] = string(data)
	}
	ssh, err := podssh.NewClient([]byte(text["ssh key"]))
	if err != nil {
		return run.ExitRefused, err
	}
	modelKey, deployKey := os.Getenv(cfg.ModelKeyEnv), os.Getenv(cfg.DeployKeyEnv)
	if modelKey == "" || deployKey == "" {
		return run.ExitRefused, fmt.Errorf("%s and %s must both be set", cfg.ModelKeyEnv, cfg.DeployKeyEnv)
	}
	if _, err := os.Stat(resultPath); err == nil { // before the broker is touched
		return run.ExitRefused, fmt.Errorf("%s already exists: a paid run is not repeated for a head", resultPath)
	}
	nc, err := client.Connect(cfg.Pool.URL, cfg.Pool.CredentialsFile, "review")
	if err != nil {
		return run.ExitRefused, err
	}
	defer nc.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	deps := run.Deps{
		Pool: client.NATS{Conn: nc},
		Dial: func(a pool.PodAccess) run.Pod {
			return sshPod{ssh, podssh.Target{Address: a.Address, Port: a.Port, User: a.User}, a.HostKey}
		},
		Publisher: publish.Git{RepoURL: cfg.Git.RepoURL, Ref: cfg.Git.RecordRef, AuthorName: cfg.Git.AuthorName, AuthorEmail: cfg.Git.AuthorEmail, DeployKey: deployKey},
		Clock:     realClock{},
		Say:       func(line string) { fmt.Fprintln(errs, line) },
	}
	code := run.Run(ctx, deps, run.Job{Config: cfg, Plan: plan, Branch: branch, Head: head, Prompt: text["prompt"], TriagePrompt: text["triage prompt"],
		ModelKey: modelKey, DeployKey: deployKey, ResultPath: resultPath, Trial: trial})
	if code != run.ExitRan && code != run.ExitNotRun && code != run.ExitRefused {
		return code, errors.New("the review did not finish")
	}
	return code, nil
}

// sshPod is a leased pod over the pool's SSH, pinned to the host key the grant gave.
type sshPod struct {
	client  *podssh.Client
	target  podssh.Target
	hostKey string
}

func (p sshPod) Exec(ctx context.Context, command string, stdin []byte, out io.Writer) (int, error) {
	return p.client.Exec(ctx, p.target, p.hostKey, command, stdin, out)
}

func (p sshPod) Upload(ctx context.Context, path string, data []byte) error {
	return p.client.Upload(ctx, p.target, p.hostKey, path, data)
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
