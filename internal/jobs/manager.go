package jobs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/nats-io/nats.go/jetstream"
)

// Options are what a Manager needs.
type Options struct {
	Config Config
	JS     jetstream.JetStream
	Log    *slog.Logger // nil: discarded
}

// Manager runs the jobs and keeps their records. It is the only writer of the bucket.
type Manager struct {
	cfg Config
	st  *store
	log *slog.Logger
	ctx context.Context // the service's: when it ends, every job is interrupted and then killed
	wg  sync.WaitGroup

	mu   sync.Mutex // held over a start, so one id never starts twice
	live map[string]*liveJob
}

// liveJob is a job this run of the service watches: one it started, or one an earlier run left running (adopted).
type liveJob struct {
	tree tree
	stop chan struct{}
	once sync.Once
}

func (l *liveJob) requestStop() { l.once.Do(func() { close(l.stop) }) }

// Open makes the bucket, closes the records of jobs whose process is gone and keeps watching any that is still there.
// ctx ends the manager's jobs; Wait returns once they have.
func Open(ctx context.Context, o Options) (*Manager, error) {
	st, err := openStore(ctx, o.JS)
	if err != nil {
		return nil, err
	}
	log := o.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	m := &Manager{cfg: o.Config, st: st, log: log, ctx: ctx, live: map[string]*liveJob{}}
	return m, m.reconcile(ctx)
}

// Wait returns when every job has ended and been recorded.
func (m *Manager) Wait() { m.wg.Wait() }

// reconcile closes each record that says running although its process is gone, or although its pid now belongs to
// another process. A job still there was left by an earlier run of the service (it died without stopping its jobs): it
// is adopted, watched and stopped like one this run started.
func (m *Manager) reconcile(ctx context.Context) error {
	jobs, err := m.st.all(ctx)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.State != StateRunning {
			continue
		}
		if j.Pid > 0 && alive(j.Pid) {
			if t, mine := adopt(j.Pid); mine {
				lj := &liveJob{tree: t, stop: make(chan struct{})}
				m.live[j.ID] = lj
				m.wg.Add(1)
				go m.superviseAdopted(j, lj)
				continue
			}
			if err := m.close(ctx, j, StateUnknown, nil, "its process id belongs to another process now"); err != nil {
				return err
			}
			continue
		}
		if err := m.close(ctx, j, StateUnknown, nil, "its process was gone when the service started"); err != nil {
			return err
		}
	}
	return nil
}

// superviseAdopted is supervise for a job of an earlier run. It has no exit code to read and no time limit to apply
// (the limit ran in the service that started it), so it ends unknown when the process goes by itself, and stopped when
// asked. When the service ends, the job is left running for the next run to adopt.
func (m *Manager) superviseAdopted(job Job, lj *liveJob) {
	defer m.wg.Done()
	done := make(chan error, 1)
	quit := make(chan struct{}) // not the service's context: a stop in progress still waits for the process to go
	defer close(quit)
	go func() {
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for alive(job.Pid) {
			select {
			case <-tick.C:
			case <-quit:
				return
			}
		}
		done <- nil
	}()
	select {
	case <-done:
		_ = lj.tree.kill() // what it left behind goes with it, as for a job this run started
		m.forget(job.ID)
		m.record(job, StateUnknown, nil, "its process ended after the service that started it had gone")
	case <-lj.stop:
		m.terminate(lj, done)
		_ = lj.tree.kill()
		m.forget(job.ID)
		m.record(job, StateStopped, nil, "stopped")
	case <-m.ctx.Done():
	}
}

func (m *Manager) forget(id string) {
	m.mu.Lock()
	delete(m.live, id)
	m.mu.Unlock()
}

func (m *Manager) close(ctx context.Context, j Job, state string, code *int, why string) error {
	j.State, j.ExitCode, j.Ended, j.Error = state, code, time.Now().UTC(), why
	return m.st.put(ctx, j)
}

// record writes a job's end; it does not depend on the service's own context, which may be what ended the job.
func (m *Manager) record(j Job, state string, code *int, why string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.close(ctx, j, state, code, why); err != nil {
		m.log.Error("could not record a job's end", "job", j.ID, "state", state, "err", err)
	}
}

// Start starts a job of a listed kind. An id already known returns its record and starts nothing.
func (m *Manager) Start(ctx context.Context, in StartIn) Reply {
	if !idRe.MatchString(in.ID) {
		return refuse("the id is letters, digits, _ and -, at most 64, starting with a letter or digit")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if known, found, err := m.st.get(ctx, in.ID); err != nil {
		return fail(err)
	} else if found {
		return Reply{V: ProtocolVersion, OK: true, Job: &known}
	}
	kind, listed := m.cfg.Kinds[in.Kind]
	if !listed {
		return refuse(fmt.Sprintf("no job kind %q", in.Kind))
	}
	if arg, ok := kind.allows(in.Args); !ok {
		return refuse(fmt.Sprintf("the kind %q does not allow the argument %q", in.Kind, arg))
	}
	job, lj, cmd, err := m.spawn(in, kind)
	if err != nil {
		return fail(err)
	}
	if err := m.st.put(ctx, job); err != nil {
		_ = lj.tree.kill()
		_ = cmd.Wait()
		return fail(err)
	}
	m.live[job.ID] = lj
	m.wg.Add(1)
	go m.supervise(job, kind, lj, cmd)
	return Reply{V: ProtocolVersion, OK: true, Job: &job}
}

// spawn starts the kind's command with its output in the job's log file.
func (m *Manager) spawn(in StartIn, kind Kind) (Job, *liveJob, *exec.Cmd, error) {
	if err := os.MkdirAll(m.cfg.LogDir, 0o750); err != nil {
		return Job{}, nil, nil, err
	}
	logPath := filepath.Join(m.cfg.LogDir, in.ID+".log")
	logFile, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o640)
	if err != nil {
		return Job{}, nil, nil, err
	}
	defer logFile.Close()
	cmd := exec.Command(kind.Command[0], append(append([]string(nil), kind.Command[1:]...), in.Args...)...)
	cmd.Dir = kind.Dir
	cmd.Stdout, cmd.Stderr = logFile, logFile
	t, err := startTree(cmd)
	if err != nil {
		return Job{}, nil, nil, fmt.Errorf("could not start %q: %w", in.Kind, err)
	}
	job := Job{ID: in.ID, Kind: in.Kind, Args: in.Args, State: StateRunning, Pid: cmd.Process.Pid,
		Started: time.Now().UTC(), Log: logPath}
	return job, &liveJob{tree: t, stop: make(chan struct{})}, cmd, nil
}

// supervise waits for the job, ends it at its time limit or when asked, and records how it ended.
func (m *Manager) supervise(job Job, kind Kind, lj *liveJob, cmd *exec.Cmd) {
	defer m.wg.Done()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	timer := time.NewTimer(kind.limit())
	defer timer.Stop()

	var err error
	state := StateEnded
	select {
	case err = <-done:
	case <-timer.C:
		state, err = StateKilled, m.terminate(lj, done)
	case <-lj.stop:
		state, err = StateStopped, m.terminate(lj, done)
	case <-m.ctx.Done():
		state, err = StateStopped, m.terminate(lj, done)
	}
	// Whatever the job left running goes with it: an orphan could keep a paid pod.
	_ = lj.tree.kill()
	m.forget(job.ID)

	var code *int
	if state == StateEnded {
		c := exitCode(err)
		code = &c
	}
	why := ""
	switch state {
	case StateKilled:
		why = fmt.Sprintf("at its time limit of %ds", kind.TimeLimitSeconds)
	case StateStopped:
		why = "stopped"
	}
	m.record(job, state, code, why)
}

// terminate interrupts the job, gives it the grace time to end, then kills it and everything it started; it returns
// how the job's process ended.
func (m *Manager) terminate(lj *liveJob, done <-chan error) error {
	if err := lj.tree.interrupt(); err != nil {
		m.log.Warn("could not interrupt a job; it is killed after the grace time", "err", err)
	}
	grace := time.NewTimer(m.cfg.grace())
	defer grace.Stop()
	select {
	case err := <-done:
		return err
	case <-grace.C:
	}
	_ = lj.tree.kill()
	return <-done
}

func exitCode(err error) int {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &exit):
		return exit.ExitCode()
	}
	return -1
}

// Get is the record of one job.
func (m *Manager) Get(ctx context.Context, id string) Reply {
	j, found, err := m.st.get(ctx, id)
	if err != nil {
		return fail(err)
	}
	if !found {
		return unknown(id)
	}
	return Reply{V: ProtocolVersion, OK: true, Job: &j}
}

// List is every job's record, as the bucket holds them.
func (m *Manager) List(ctx context.Context) Reply {
	jobs, err := m.st.all(ctx)
	if err != nil {
		return fail(err)
	}
	return Reply{V: ProtocolVersion, OK: true, Jobs: jobs}
}

// Stop interrupts one job, or every running one when id is empty, and returns at once: each is killed after the grace
// time if it has not ended, and its record then says stopped. A job already ended is returned as it is. A job left
// running by an earlier run of the service is stopped the same way. With no id the reply lists the jobs still running
// when the interrupt has been sent, so a job that ends at once is not in it; a caller that needs the list lists first.
func (m *Manager) Stop(ctx context.Context, id string) Reply {
	if id == "" {
		m.mu.Lock()
		for _, lj := range m.live {
			lj.requestStop()
		}
		m.mu.Unlock()
		reply := m.List(ctx)
		running := reply.Jobs[:0]
		for _, j := range reply.Jobs {
			if j.State == StateRunning {
				running = append(running, j)
			}
		}
		reply.Jobs = running
		return reply
	}
	j, found, err := m.st.get(ctx, id)
	if err != nil {
		return fail(err)
	}
	if !found {
		return unknown(id)
	}
	if j.State != StateRunning {
		return Reply{V: ProtocolVersion, OK: true, Job: &j}
	}
	m.mu.Lock()
	lj := m.live[id]
	m.mu.Unlock()
	if lj != nil { // nil: it has just ended, and its record is being written
		lj.requestStop()
	}
	return Reply{V: ProtocolVersion, OK: true, Job: &j}
}

func refuse(why string) Reply { return Reply{V: ProtocolVersion, Error: why} }
func fail(err error) Reply    { return Reply{V: ProtocolVersion, Error: err.Error()} }
func unknown(id string) Reply {
	return Reply{V: ProtocolVersion, Unknown: true, Error: fmt.Sprintf("no job %q", id)}
}
