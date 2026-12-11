package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/interrupt"
	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/client"
	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/publish"
	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
)

// runCommand reviews a branch's pushed head on a leased pod. The exit status is run's: 0 ran, 1 not run, 3 refused (the pool said there is no pod).
func runCommand(args []string, out, errs io.Writer) (int, error) {
	var q request
	if err := parse("run", args, errs, func(f *flag.FlagSet) {
		q.commonFlags(f)
		f.StringVar(&q.prompt, "prompt", "", "the review prompt")
		f.StringVar(&q.triagePrompt, "triage-prompt", "", "the triage prompt")
	}, "config", "plan", "branch", "head", "prompt", "triage-prompt", "result"); err != nil {
		return 0, err
	}
	return launch(q, errs)
}

// sessionCommand runs one headless pass on a branch's pushed head on a leased pod, then the project's after command.
// The exit status is run's.
func sessionCommand(args []string, out, errs io.Writer) (int, error) {
	q := request{session: true}
	if err := parse("session", args, errs, func(f *flag.FlagSet) {
		q.commonFlags(f)
		f.StringVar(&q.prompt, "prompt", "", "the pass's prompt")
		f.Func("after-arg", "an argument for the after command ($1, $2 ...); repeat for more; never a key (it is on the pod's command line)", func(v string) error {
			q.afterArgs = append(q.afterArgs, v)
			return nil
		})
	}, "config", "plan", "branch", "head", "prompt", "result"); err != nil {
		return 0, err
	}
	return launch(q, errs)
}

// request is a review's or a session's command line.
type request struct {
	configFile, plan, branch, head, resultPath, heartbeatPath string
	prompt, triagePrompt                                      string // files
	trial, session                                            bool
	afterArgs                                                 []string
	origin                                                    func() (*pool.Origin, error)
}

func (q *request) commonFlags(f *flag.FlagSet) {
	f.StringVar(&q.configFile, "config", "", "the project's review file")
	f.StringVar(&q.plan, "plan", "", "the plan's name (a plain name)")
	f.StringVar(&q.branch, "branch", "", "the branch to review")
	f.StringVar(&q.head, "head", "", "the commit the branch's head must be")
	f.StringVar(&q.resultPath, "result", "", "where the result goes; a head whose result exists is not run again")
	f.StringVar(&q.heartbeatPath, "heartbeat", "", "optional: a JSON file replaced once a minute and at each stage change")
	f.BoolVar(&q.trial, "trial", false, "mark the record a trial: the rates leave it out")
	q.origin = pool.OriginFlags(f)
}

func launch(q request, errs io.Writer) (int, error) {
	load := config.Load
	if q.session {
		load = config.LoadSession
	}
	cfg, err := load(q.configFile)
	if err != nil {
		return 0, usageError(err.Error())
	}
	asked, err := q.origin()
	if err != nil {
		return 0, usageError(err.Error())
	}
	text := map[string]string{}
	files := map[string]string{"prompt": q.prompt, "ssh key": cfg.SSHKeyFile}
	if !q.session {
		files["triage prompt"] = q.triagePrompt
	}
	for name, path := range files {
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
	var secrets []run.Secret
	if q.session {
		for _, sf := range cfg.SecretFiles {
			value := os.Getenv(sf.Env)
			if value == "" {
				return run.ExitRefused, fmt.Errorf("%s must be set", sf.Env)
			}
			secrets = append(secrets, run.Secret{File: sf.File, Value: value})
		}
	}
	if _, err := os.Stat(q.resultPath); err == nil { // before the broker is touched
		return run.ExitRefused, fmt.Errorf("%s already exists: a paid run is not repeated for a head", q.resultPath)
	}
	ctx, stop := interrupt.Context()
	defer stop()
	nc, err := client.Connect(cfg.Pool.URL, cfg.Pool.CredentialsFile, "review")
	if err != nil {
		return run.ExitRefused, err
	}
	defer nc.Close()
	deps := run.Deps{
		Pool: client.NATS{Conn: nc},
		Dial: func(a pool.PodAccess) run.Pod {
			return podssh.Pod{Client: ssh, Target: podssh.Target{Address: a.Address, Port: a.Port, User: a.User}, HostKey: a.HostKey}
		},
		Publisher: publish.For(cfg, deployKey),
		Clock:     realClock{},
		Say:       func(line string) { fmt.Fprintln(errs, line) },
	}
	code := run.Run(ctx, deps, run.Job{Config: cfg, Plan: q.plan, Branch: q.branch, Head: q.head, Prompt: text["prompt"], TriagePrompt: text["triage prompt"],
		ModelKey: modelKey, DeployKey: deployKey, ResultPath: q.resultPath, HeartbeatPath: q.heartbeatPath, Trial: q.trial, Origin: asked,
		Session: q.session, AfterArgs: q.afterArgs, Secrets: secrets})
	if code != run.ExitRan && code != run.ExitNotRun && code != run.ExitRefused {
		return code, errors.New("the review did not finish")
	}
	return code, nil
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
