package run

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/podssh"
	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/harness"
	"github.com/efi0ng/agent-factory-tooling/internal/review/result"
	"github.com/efi0ng/agent-factory-tooling/internal/review/testrun"
)

const (
	setupOut  = "setup.out"
	killGrace = 10 // seconds a stopped pass has to exit before it is killed
)

// session is one run's work on its pod and what it found out.
type session struct {
	d     Deps
	j     Job
	say   func(string)
	pod   Pod
	runID string
	root  string
	meter *harness.Meter
	keys  []string
	prog  *progress

	record     map[string][]byte // the pod's record, as it came
	notRun     string
	tests      []testrun.Output // each test entry's output, in the order of the entries
	harnessOut string
	harnessRC  int
	timedOut   bool
	triageNote string
	last       string // the last pass's output
	lastRC     int
	afterRan   bool // a session's after command ran to its end, and with what exit status and output
	afterRC    int
	afterOut   string
}

func (s *session) dir(name string) string { return s.root + "/" + name }
func (s *session) repo() string           { return s.dir("repo") }
func (s *session) out(name string) string { return s.dir("out") + "/" + name }

func (s *session) facts() result.Facts {
	cfg := s.j.Config
	f := result.Facts{Plan: s.j.Plan, Branch: s.j.Branch, Head: s.j.Head, RunID: s.runID, Model: cfg.Model, Trial: s.j.Trial,
		Record: cfg.RecordPath(s.runID), NotRun: s.notRun, Tests: s.tests, HarnessOut: s.harnessOut,
		Report: string(s.record[result.ReportFile]), Findings: string(s.record[result.FindingsFile]),
		Verdicts: string(s.record[result.VerdictsFile]), TriageNote: s.triageNote, HarnessRC: s.harnessRC,
		RecordNote: s.recordNote(), TestsTimedOut: s.timedOut, TestLimitS: cfg.Limits.TestS, Spend: s.meter.State(), PodCapUSD: cfg.PodCapUSD}
	if s.j.Session {
		f.Session = &result.SessionFacts{PassRC: s.harnessRC, AfterRan: s.afterRan, AfterRC: s.afterRC, AfterOut: s.afterOut, AfterLimitS: cfg.Limits.AfterS}
	}
	return f
}

// env is what every command on the pod can read: paths and names, never a key's text.
func (s *session) env() string {
	cfg := s.j.Config
	pairs := [][2]string{{"REVIEW_ROOT", s.root}, {"REVIEW_REPO", s.repo()}, {"REVIEW_OUT", s.dir("out")}, {"REVIEW_MODEL", cfg.Model},
		{"REVIEW_MODEL_KEY_FILE", s.dir("keys/model_key")}, {"REVIEW_DEPLOY_KEY_FILE", s.dir("keys/deploy_key")},
		{"REVIEW_CATCH_DIR", cfg.Entries()[0].Dir}, {"REVIEW_BASE", "origin/" + cfg.BaseBranch}, {"REVIEW_BRANCH", s.j.Branch}, {"REVIEW_HEAD", s.j.Head}}
	var b strings.Builder
	for _, p := range pairs {
		b.WriteString("export " + p[0] + "=" + podssh.Quote(p[1]) + "; ")
	}
	return b.String()
}

// shell is a script as one command for the pod: the variables, then the script in the clone (when it exists).
func (s *session) shell(script string) string {
	return "bash -c " + podssh.Quote(s.env()+"set -o pipefail; "+script)
}

// workShell is shell run as the project's work user, with that user's home: the commands that run the branch's code or
// the model. With no work_user it is shell. The variables are set inside, so they survive the switch.
func (s *session) workShell(script string) string {
	u := s.j.Config.WorkUser
	if u == "" {
		return s.shell(script)
	}
	return "setpriv --reuid=" + u + " --regid=" + u + " --init-groups env HOME=\"$(getent passwd " + u + " | cut -d: -f6)\" USER=" + u + " LOGNAME=" + u + " " + s.shell(script)
}

// handOver gives the work user a file the review uploaded after setup (setup gave it everything before).
func (s *session) handOver(ctx context.Context, path string, data []byte) string {
	if err := s.pod.Upload(ctx, path, data); err != nil {
		return fmt.Sprintf("the pod could not be used (%v)", err)
	}
	if u := s.j.Config.WorkUser; u != "" {
		if _, _, why := s.run(ctx, "hand over "+path, 60, "chown "+podssh.Quote(u)+" "+podssh.Quote(path)); why != "" {
			return why
		}
	}
	return ""
}

func limited(seconds int, command string) string {
	return fmt.Sprintf("timeout -s INT %d bash -c %s", seconds, podssh.Quote(command))
}

// failed is why a stage failed, in the words of a result.
func (s *session) failed(what string, seconds, rc int, out string) string {
	if rc == 124 {
		return fmt.Sprintf("the %s ran past %d s", what, seconds)
	}
	return fmt.Sprintf("the %s failed (exit %d): %s", what, rc, harness.FailureLine(out))
}

// exec runs one command, keeping what it prints; a lost connection is a reason to stop.
func (s *session) exec(ctx context.Context, command string, stdin []byte, out io.Writer) (rc int, lost string) {
	rc, err := s.pod.Exec(ctx, command, stdin, touchWriter{out, s.prog})
	if err != nil {
		return 0, fmt.Sprintf("the pod could not be used (%v)", err)
	}
	return rc, ""
}

// run is a stage of the job: a script run on the pod with its output kept; "" when it succeeded, else why not.
func (s *session) run(ctx context.Context, what string, seconds int, script string) (out string, rc int, why string) {
	return s.runIn(ctx, s.shell(script), what, seconds)
}

// runWork is run as the work user.
func (s *session) runWork(ctx context.Context, what string, seconds int, script string) (out string, rc int, why string) {
	return s.runIn(ctx, s.workShell(script), what, seconds)
}

func (s *session) runIn(ctx context.Context, command, what string, seconds int) (out string, rc int, why string) {
	var buf bytes.Buffer
	rc, lost := s.exec(ctx, command, nil, &buf)
	switch {
	case lost != "":
		return buf.String(), rc, lost
	case rc != 0:
		return buf.String(), rc, s.failed(what, seconds, rc, buf.String())
	}
	return buf.String(), 0, ""
}

// work runs every stage and then fetches the record; what stops it is in s.notRun.
func (s *session) work(ctx context.Context) {
	if s.notRun = s.stages(ctx); s.notRun != "" {
		s.say("review: " + s.notRun)
	}
	if ctx.Err() != nil {
		return // stopped from outside: the pod is not to be used any more
	}
	record, err := s.fetch(ctx)
	if err != nil && s.notRun == "" {
		s.notRun = "the record could not be read (" + err.Error() + ")"
	}
	s.record = record
}

func (s *session) stages(ctx context.Context) string {
	cfg := s.j.Config
	files := map[string]string{s.dir("keys/model_key"): s.j.ModelKey, s.dir("keys/deploy_key"): s.j.DeployKey + "\n", s.out("prompt.md"): s.j.Prompt}
	for _, sec := range s.j.Secrets {
		files[sec.File] = sec.Value + "\n"
	}
	if !s.j.Session {
		files[s.out("triage-prompt.md")] = s.j.TriagePrompt
		files[s.out("writer-input.md")] = s.j.Prompt + writerFooter(s.out(result.FindingsFile), cfg.Entries())
	}
	if why := s.prepare(ctx, files); why != "" {
		return why
	}
	if s.j.Session {
		return s.sessionStages(ctx)
	}
	return s.reviewStages(ctx)
}

// prepare uploads the files, clones and sets up, installs and checks, and hands the secret files to the work user.
func (s *session) prepare(ctx context.Context, files map[string]string) string {
	cfg := s.j.Config
	for p, data := range files {
		if err := s.pod.Upload(ctx, p, []byte(data)); err != nil {
			return fmt.Sprintf("the pod could not be used (%v)", err)
		}
	}
	s.say("review: cloning and setting up")
	clone := fmt.Sprintf(`for t in git ssh; do command -v $t >/dev/null || { echo "Error: $t is not installed on the pod image (it must provide git and an ssh client)"; exit 127; }; done; `+
		`export GIT_SSH_COMMAND=%s; rm -rf %s && git clone -q --branch %s %s %s && cd %s && git fetch -q origin +refs/heads/%s:refs/remotes/origin/%s && `+
		`{ [ "$(git rev-parse HEAD)" = %s ] || { echo "head moved: origin has $(git rev-parse HEAD)"; exit 3; }; } && %s`,
		podssh.Quote("ssh -i "+s.dir("keys/deploy_key")+" -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new"), podssh.Quote(s.repo()),
		podssh.Quote(s.j.Branch), podssh.Quote(cfg.Git.RepoURL), podssh.Quote(s.repo()), podssh.Quote(s.repo()),
		podssh.Quote(cfg.BaseBranch), podssh.Quote(cfg.BaseBranch), podssh.Quote(s.j.Head), cfg.Commands.Setup)
	if _, _, why := s.run(ctx, "clone and setup", cfg.Limits.SetupS, "mkdir -p "+podssh.Quote(s.dir("out"))+"; "+limited(cfg.Limits.SetupS, clone)+" 2>&1 | tee "+podssh.Quote(s.out(setupOut))); why != "" {
		return why
	}
	s.prog.enter(stageInstall)
	s.say("review: installing the harness")
	install := "(" + cfg.Commands.Install + ") && (" + cfg.Commands.Check + ")"
	if _, _, why := s.run(ctx, "harness install", cfg.Limits.InstallS, "cd "+podssh.Quote(s.repo())+"; "+limited(cfg.Limits.InstallS, install)+" 2>&1 | tee "+podssh.Quote(s.out(result.InstallOut))); why != "" {
		return why
	}
	return s.handOverSecrets(ctx)
}

// handOverSecrets gives the work user each secret file; their folders are the project's (setup makes them reachable).
func (s *session) handOverSecrets(ctx context.Context) string {
	if u := s.j.Config.WorkUser; u != "" {
		for _, sec := range s.j.Secrets {
			if _, _, why := s.run(ctx, "hand over a secret file", 60, "chown "+podssh.Quote(u)+" "+podssh.Quote(sec.File)); why != "" {
				return why
			}
		}
	}
	return ""
}

// sessionStages is `review session`: one pass, then the after command, which runs only when the pass ended on its own,
// within the model cap and its time limit (a pod cap, a stop or a lost pod end the job before this point).
func (s *session) sessionStages(ctx context.Context) string {
	cfg := s.j.Config
	s.prog.enter(stageModel)
	s.say("review: the session pass")
	if why := s.pass(ctx, "session", cfg.Limits.HarnessS, s.out("prompt.md"), result.SessionOut, ""); why != "" {
		return why
	}
	s.harnessOut, s.harnessRC = s.last, s.lastRC
	if s.meter.State().Cut == "session" {
		return fmt.Sprintf("the model spend cap ($%.2f) was reached by the session pass; the after command did not run", cfg.ModelCapUSD)
	}
	if s.harnessRC != 0 {
		return s.failed("session pass", cfg.Limits.HarnessS, s.harnessRC, s.harnessOut)
	}
	if ctx.Err() != nil {
		return ""
	}
	s.prog.enter(stageAfter)
	s.say("review: the after command")
	args := ""
	if len(s.j.AfterArgs) > 0 {
		args = "set -- " + quoteAll(s.j.AfterArgs) + "; "
	}
	var buf bytes.Buffer
	script := "cd " + podssh.Quote(s.repo()) + "; " + limited(cfg.Limits.AfterS, args+cfg.Commands.After) + " 2>&1 | tee " + podssh.Quote(s.out(result.AfterOut))
	rc, lost := s.exec(ctx, s.workShell(script), nil, &buf)
	if lost != "" {
		return lost
	}
	s.afterRan, s.afterRC, s.afterOut = true, rc, buf.String()
	return ""
}

func (s *session) reviewStages(ctx context.Context) string {
	cfg := s.j.Config
	s.prog.enter(stageModel)
	s.say("review: the harness reads the branch")
	if why := s.pass(ctx, "writer", cfg.Limits.HarnessS, s.out("writer-input.md"), result.HarnessOut, "mkdir -p "+quoteAll(catchDirs(cfg))); why != "" {
		return why
	}
	s.harnessOut = s.last
	s.harnessRC = s.lastRC
	_, _, _ = s.runWork(ctx, "report", 60, "cd "+podssh.Quote(s.repo())+"; ("+cfg.Commands.Report+") 2>&1 | tee "+podssh.Quote(s.out(result.ReportFile)))
	s.prog.enter(stageTests)
	s.say("review: running the catching tests")
	entries := cfg.Entries()
	for i, e := range entries {
		out, rc, why := s.runWork(ctx, "tests", cfg.Limits.TestS, "cd "+podssh.Quote(s.repo())+"; export REVIEW_CATCH_DIR="+podssh.Quote(e.Dir)+"; "+
			limited(cfg.Limits.TestS, e.Command)+" 2>&1 | tee "+podssh.Quote(s.out(testrun.OutFile(entries, i))))
		s.tests = append(s.tests, testrun.Output{Entry: e, Text: out, RC: rc})
		if strings.HasPrefix(why, "the pod could not be used") {
			return why
		}
		s.timedOut = s.timedOut || rc == 124
	}
	if failing := testrun.Named(testrun.ReadAll(s.tests)); len(failing) > 0 && !s.timedOut {
		if why := s.triage(ctx, failing); why != "" {
			return why
		}
	}
	state, _ := json.Marshal(s.meter.State())
	return s.handOver(ctx, s.out(result.SpendFile), state)
}

// triage is the second pass over the failing tests. It must not edit: when the repository or the catching tests
// differ after it, its verdicts are dropped.
func (s *session) triage(ctx context.Context, failing []string) string {
	cfg := s.j.Config
	s.prog.enter(stageTriage)
	input := triageInput(s.j.TriagePrompt, s.j.Prompt, failing, testrun.ReadAll(s.tests), s.out(result.VerdictsFile))
	if why := s.handOver(ctx, s.out("triage-input.md"), []byte(input)); why != "" {
		return why
	}
	fingerprint := "cd " + podssh.Quote(s.repo()) + "; { git status --porcelain=v1 -uall | sort | sha1sum; find " + quoteAll(catchDirs(cfg)) + " -type f -exec sha1sum {} + 2>/dev/null | sort | sha1sum; }"
	before, _, why := s.runWork(ctx, "fingerprint", 60, fingerprint)
	if why != "" {
		return why
	}
	if !s.meter.Start("triage") {
		s.triageNote = fmt.Sprintf("the triage pass did not run: the writer pass reached the model spend cap ($%.2f)", cfg.ModelCapUSD)
		return ""
	}
	s.say("review: triaging the failing tests")
	if why := s.pass(ctx, "triage", cfg.Limits.TriageS, s.out("triage-input.md"), result.TriageOut, ""); why != "" {
		return why
	}
	if s.lastRC != 0 {
		s.triageNote = fmt.Sprintf("the triage pass failed (exit %d)", s.lastRC)
	}
	after, _, why := s.runWork(ctx, "fingerprint", 60, fingerprint)
	if why != "" {
		return why
	}
	if before != after {
		s.triageNote = "the pass edited the repository, so its verdicts are not used"
		_, _, _ = s.runWork(ctx, "clean-up", 60, "rm -f "+podssh.Quote(s.out(result.VerdictsFile)))
	}
	return ""
}

// pass runs one harness pass with the file as its stdin, under the model cap: a pass that crosses the cap has its
// process group stopped (what it had done stays). It leaves the pass's output in s.last and its exit status in s.lastRC.
func (s *session) pass(ctx context.Context, name string, seconds int, input, outFile, before string) string {
	cfg := s.j.Config
	if (name == "writer" || name == "session") && !s.meter.Start(name) {
		return ""
	}
	pid := s.out(name + ".pid")
	inner := "echo $$ > " + podssh.Quote(pid) + "; exec " + limited(seconds, cfg.Commands.Run)
	script := "cd " + podssh.Quote(s.repo()) + "; " + orTrue(before) + "; $(command -v setsid) bash -c " + podssh.Quote(inner) + " < " + podssh.Quote(input) + " 2>&1 | tee " + podssh.Quote(s.out(outFile))
	var killers sync.WaitGroup
	lines := &harness.Lines{F: func(line string) {
		if s.meter.Line(name, line) {
			s.say(fmt.Sprintf("review: the model spend passed the $%.2f cap; the %s pass is stopped", cfg.ModelCapUSD, name))
			killers.Add(1)
			go func() {
				defer killers.Done()
				kctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
				defer cancel()
				s.exec(kctx, s.workShell(killCommand(pid)), nil, io.Discard)
			}()
		}
	}}
	rc, lost := s.exec(ctx, s.workShell(script), []byte(nil), lines)
	killed := make(chan struct{})
	go func() { killers.Wait(); close(killed) }()
	select {
	case <-killed:
	case <-ctx.Done(): // a stopped job does not wait for a kill command that may never return: the lease is released first
	}
	s.last, s.lastRC = lines.String(), rc
	if s.meter.State().Cut == name {
		s.lastRC = 0 // what the pass had done stays
	}
	if lost != "" {
		return lost
	}
	return ""
}

func killCommand(pidFile string) string {
	return fmt.Sprintf("p=$(cat %s) && { kill -TERM -- -$p || kill -TERM $p; sleep %d; kill -KILL -- -$p || kill -KILL $p; } 2>/dev/null; true", podssh.Quote(pidFile), killGrace)
}

func orTrue(cmd string) string {
	if cmd == "" {
		return "true"
	}
	return cmd
}

// fetch brings the pod's record back as files: the out folder and the catching tests.
func (s *session) fetch(ctx context.Context) (map[string][]byte, error) {
	cfg := s.j.Config
	tests := "rm -rf out/tests && mkdir -p out/tests && " + copyCatchDirs(cfg)
	if s.j.Session {
		tests = "true"
	}
	script := "cd " + podssh.Quote(s.root) + " && " + tests +
		"; rm -f out/*.pid; tar -cf - --exclude=__pycache__ -C out . 2>/dev/null"
	var tarball bytes.Buffer
	rc, lost := s.exec(ctx, s.workShell(script), nil, &tarball)
	if lost != "" || rc != 0 {
		return nil, fmt.Errorf("%s exit %d", orElse(lost, "the pod's record could not be packed:"), rc)
	}
	files := map[string][]byte{}
	r := tar.NewReader(&tarball)
	for {
		h, err := r.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(r, 64<<20))
		if err != nil {
			return nil, err
		}
		files[strings.TrimPrefix(path.Clean(h.Name), "./")] = data
	}
}

// recordNote says when the record has none of the tool's own files, so zeros in the result are not read as findings.
func (s *session) recordNote() string {
	switch {
	case s.notRun != "" || s.record == nil:
		return ""
	case len(s.record) == 0:
		return "the record came back empty"
	case s.record[result.ReportFile] == nil && s.record[result.HarnessOut] == nil && !s.j.Session:
		return "the record holds none of the tool's own files (no harness.txt, no harness.out): its findings and verdicts are unknown"
	}
	return ""
}

func catchDirs(cfg config.Config) []string {
	var dirs []string
	for _, e := range cfg.Entries() {
		dirs = append(dirs, e.Dir)
	}
	return dirs
}

func quoteAll(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = podssh.Quote(w)
	}
	return strings.Join(quoted, " ")
}

// copyCatchDirs copies each entry's folder into the record's tests/: with one entry its files are tests/'s own, with
// several each folder is tests/<dir>/.
func copyCatchDirs(cfg config.Config) string {
	var copies []string
	for _, e := range cfg.Entries() {
		dst := "out/tests"
		if len(cfg.Entries()) > 1 {
			dst += "/" + e.Dir
		}
		copies = append(copies, "mkdir -p "+podssh.Quote(dst)+" && { [ ! -d "+podssh.Quote("repo/"+e.Dir)+" ] || cp -r "+podssh.Quote("repo/"+e.Dir)+"/. "+podssh.Quote(dst)+"/; }")
	}
	return strings.Join(copies, " && ")
}
