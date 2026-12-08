// Package jobs is the job service: it runs a project's long jobs as child processes, one kind at a time from a fixed
// list, and keeps each job's state in its own JetStream key-value bucket. It is the only writer of that bucket; callers
// reach it by subject.
package jobs

import "time"

// ProtocolVersion is the version every request carries and every reply names. A request of another version is refused.
const ProtocolVersion = 1

// The services, one subject each.
const (
	SubjectStart = "jobs.start"
	SubjectGet   = "jobs.get"
	SubjectList  = "jobs.list"
	SubjectStop  = "jobs.stop"
)

// Services are all the subjects the service answers.
var Services = []string{SubjectStart, SubjectGet, SubjectList, SubjectStop}

// Bucket is the key-value bucket the service owns.
const Bucket = "jobs"

// A job's states.
const (
	StateRunning = "running"
	StateEnded   = "ended"   // the process ended on its own; ExitCode says how
	StateKilled  = "killed"  // ended by the kind's time limit
	StateStopped = "stopped" // ended by jobs.stop, or because the service was stopped
	StateUnknown = "unknown" // the service found it recorded as running with its process gone: how it ended is not known
)

// StartIn is `jobs.start`: an id the caller makes, a kind from the service's config and the arguments that kind allows.
// Nothing else travels: the command is the kind's.
type StartIn struct {
	V    int      `json:"v"`
	ID   string   `json:"id"`
	Kind string   `json:"kind"`
	Args []string `json:"args,omitempty"`
}

// GetIn is `jobs.get`.
type GetIn struct {
	V  int    `json:"v"`
	ID string `json:"id"`
}

// ListIn is `jobs.list`.
type ListIn struct {
	V int `json:"v"`
}

// StopIn is `jobs.stop`: one job, or every running job when ID is empty.
type StopIn struct {
	V  int    `json:"v"`
	ID string `json:"id,omitempty"`
}

// Job is one job's record.
type Job struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Args     []string  `json:"args,omitempty"`
	State    string    `json:"state"`
	ExitCode *int      `json:"exit_code,omitempty"` // only for StateEnded; -1 when a signal ended it
	Pid      int       `json:"pid,omitempty"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitzero"`
	Log      string    `json:"log,omitempty"` // the file the job's output goes to
	Error    string    `json:"error,omitempty"`
}

// Reply answers every call. Unknown is set when the call named a job the service has no record of: a caller tells that
// from no answer at all. Start returns Job; get Job; list Jobs; stop the job (one id) or the running jobs (no id), still
// running: stop does not wait for the grace time, so a caller reads the end with get.
type Reply struct {
	V       int    `json:"v"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Unknown bool   `json:"unknown,omitempty"`
	Job     *Job   `json:"job,omitempty"`
	Jobs    []Job  `json:"jobs,omitempty"`
}
