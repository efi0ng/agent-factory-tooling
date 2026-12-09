//go:build !windows

package jobs

import (
	"errors"
	"os/exec"
	"syscall"
)

// group is a job's process group: the job leads it, and what it starts stays in it.
type group struct{ pgid int }

// startTree starts cmd as the leader of a new process group.
func startTree(cmd *exec.Cmd) (tree, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return group{cmd.Process.Pid}, nil
}

func (g group) interrupt() error { return signalGroup(g.pgid, syscall.SIGINT) }
func (g group) kill() error      { return signalGroup(g.pgid, syscall.SIGKILL) }

// signalGroup signals the whole group; an empty group is not an error.
func signalGroup(pgid int, sig syscall.Signal) error {
	if err := syscall.Kill(-pgid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// alive is whether a process with this id exists.
func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// adopt is the tree of a job an earlier run of the service started, found again by its pid. A job leads its own process
// group (startTree), so a pid that no longer leads one has been reused by another process: it is not adopted, and
// nothing is signalled to it.
func adopt(pid int) (tree, bool) {
	pgid, err := syscall.Getpgid(pid)
	if err != nil || pgid != pid {
		return nil, false
	}
	return group{pid}, true
}
