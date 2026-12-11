package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou/relay"
)

// needsYou is `cistore needs-you [--open-file F] -- COMMAND...`, run by a pod's guard as root. It starts COMMAND (as the
// work user, which has no login of its own) and answers the requests the command writes on its output through the job's
// session, which holds the token and the broker connection; the session takes them from root only. With --open-file it
// keeps in F how many questions the last list the service accepted held, for the guard.
func (a *app) needsYou(args []string) error {
	own, command := args, []string(nil)
	if i := slices.Index(args, "--"); i >= 0 {
		own, command = args[:i], args[i+1:]
	}
	fs, _ := newFlags("needs-you")
	openFile := fs.String("open-file", "", "")
	if _, err := parse(fs, own, 0, 0); err != nil {
		return err
	}
	if len(command) == 0 {
		return usageErr("needs-you: a command is needed after --")
	}
	job := a.jobFileOf()
	if job == "" {
		return usageErr("needs-you: needs a job's session (CISTORE_JOB_FILE names the job file)")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Stderr = a.errs
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("needs-you: %w", err)
	}
	answered := 0
	serveErr := relay.Serve(ctx, out, in, func(ctx context.Context, subject string, data []byte) ([]byte, error) {
		reply, err := a.forwardNeedsYou(job, *openFile, subject, data)
		if r, ok := serviceReply(reply); err == nil && ok && r.OK {
			answered++
		}
		return reply, err
	})
	in.Close()
	if serveErr != nil {
		cmd.Process.Kill()
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("needs-you: %w", err)
	}
	if serveErr == nil && answered == 0 {
		// `sync` itself exits 0 with the service out of reach; the guard must not take that run for a good one.
		return errors.New("needs-you: the service answered no request")
	}
	return serveErr
}

func serviceReply(data []byte) (needsyou.Reply, bool) {
	var r needsyou.Reply
	return r, json.Unmarshal(data, &r) == nil
}

// forwardNeedsYou sends one request through the session. Only the operation is taken from the subject: the session
// makes the subject from its own job, so the command cannot speak as another source.
func (a *app) forwardNeedsYou(job, openFile, subject string, data []byte) ([]byte, error) {
	tokens := strings.Split(subject, ".")
	if len(tokens) != 4 || tokens[0] != "needsyou" || tokens[1] != needsyou.KindPod {
		return nil, errors.New("not a pod's needs-you subject")
	}
	op := tokens[3]
	rep, err := a.callSessionReply(job, sessionRequest{Op: "needsyou", NeedsOp: op, Body: data})
	if err != nil {
		return nil, err
	}
	if op == needsyou.OpPut && openFile != "" {
		noteOpen(openFile, data, rep.Data)
	}
	return rep.Data, nil
}

// noteOpen writes the number of questions in a list the service accepted, replacing the file whole.
func noteOpen(file string, put, reply []byte) {
	var p needsyou.PutIn
	if r, ok := serviceReply(reply); !ok || !r.OK || json.Unmarshal(put, &p) != nil {
		return
	}
	tmp := filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".new")
	if os.WriteFile(tmp, []byte(fmt.Sprintln(len(p.Questions))), 0o600) == nil {
		os.Rename(tmp, file)
	}
}
