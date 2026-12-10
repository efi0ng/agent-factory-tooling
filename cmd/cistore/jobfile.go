package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// jobFileEnv names the job file. When it names a file that exists, put and put-dir run in client mode.
const jobFileEnv = "CISTORE_JOB_FILE"

// jobFile is what `cistore token` writes: the job's token, its single-use Tailscale key and the broker's address
// (as the tailnet knows it). Nothing in it is ever printed or logged.
type jobFile struct {
	Token     string `json:"token"`
	TSAuthKey string `json:"ts_auth_key"`
	Broker    string `json:"broker"`
}

func readJobFile(path string) (jobFile, error) {
	var jf jobFile
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &jf) != nil || jf.Token == "" || jf.TSAuthKey == "" || jf.Broker == "" {
		return jf, errors.New("the job file cannot be used")
	}
	return jf, nil
}

// jobFileOf is the job file the environment names, or "" when none exists: the mode switch.
func (a *app) jobFileOf() string {
	for _, kv := range a.environ {
		if name, path, ok := strings.Cut(kv, "="); ok && name == jobFileEnv {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return path
			}
		}
	}
	return ""
}

// sessionDir is the job's private folder, beside its file: the socket and the tailnet state. It is made 0700, so
// only the user that owns the job file (root on a pod) can reach the socket.
func sessionDir(jobPath string) string { return jobPath + ".d" }

func sessionSocket(jobPath string) string { return filepath.Join(sessionDir(jobPath), "s") }

// jobOf reads the job id, expiry and whether the job only reports (no folder) from a token without checking its signature: the broker does that, and a forged
// token gets no connection.
func jobOf(token string) (job string, exp time.Time, reportOnly bool, err error) {
	head, _, _ := strings.Cut(token, ".")
	raw, derr := b64.DecodeString(head)
	var c claims
	if derr != nil || json.Unmarshal(raw, &c) != nil || !validID(c.Job) {
		return "", exp, false, errors.New("the job file's token cannot be read")
	}
	return c.Job, time.Unix(c.Exp, 0), c.Folder == "", nil
}
