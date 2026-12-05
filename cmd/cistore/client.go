package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

// sessionConn connects to the job's session, starting it first when none is running.
func (a *app) sessionConn(jobPath string) (net.Conn, error) {
	sock := sessionSocket(jobPath)
	if c, err := net.Dial("unix", sock); err == nil {
		return c, nil
	}
	start := a.startSession
	if start == nil {
		start = spawnSession
	}
	if err := start(jobPath); err != nil {
		return nil, errors.New("the session could not be started")
	}
	deadline := time.Now().Add(spawnLimit)
	for {
		if c, err := net.Dial("unix", sock); err == nil {
			return c, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("the session did not come up")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// spawnSession runs `cistore session` detached, with no input and no output.
func spawnSession(jobPath string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "session", "--job-file", jobPath)
	cmd.SysProcAttr = detached()
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// callSession sends one request and waits for the answer: connecting and the call itself are within the limits of
// Decision 19 (60 s to join and connect, 120 s a call).
func (a *app) callSession(jobPath string, req sessionRequest) error {
	conn, err := a.sessionConn(jobPath)
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(connectLimit + callLimit + 5*time.Second))
	data, _ := json.Marshal(req)
	if _, err := conn.Write(append(data, '\n')); err != nil {
		return errors.New("the session did not take the request")
	}
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	var rep sessionReply
	if err != nil || json.Unmarshal(line, &rep) != nil {
		return errors.New("the session did not answer")
	}
	if !rep.OK {
		return errors.New(rep.Error)
	}
	return nil
}

// putViaSession is `put` in client mode.
func (a *app) putViaSession(jobPath, key, file string) error {
	abs, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	return a.callSession(jobPath, sessionRequest{Op: "put", Key: key, File: abs})
}

func (a *app) session(args []string) error {
	fs, _ := newFlags("session")
	jobPath := fs.String("job-file", "", "")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	if *jobPath == "" {
		return usageErr("session: --job-file is needed")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return a.runSession(ctx, *jobPath)
}

// end is the job's last call: it ends the session, which removes its socket, its state and the job file. With no
// session running it removes the file and the folder itself.
func (a *app) end(args []string) error {
	fs, _ := newFlags("end")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	jobPath := a.jobFileOf()
	if jobPath == "" {
		return nil
	}
	conn, err := net.Dial("unix", sessionSocket(jobPath))
	if err != nil {
		os.RemoveAll(sessionDir(jobPath))
		return os.Remove(jobPath)
	}
	conn.Close()
	if err := a.callSession(jobPath, sessionRequest{Op: "end"}); err != nil {
		return err
	}
	for deadline := time.Now().Add(spawnLimit); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(sessionDir(jobPath)); err != nil { // the session has cleaned up
			return nil
		}
	}
	return errors.New("the session did not finish ending")
}
