package jobs

// tree is a started job's processes: the job and everything it started. Starting one is platform code
// (proc_unix.go, proc_windows.go).
type tree interface {
	// interrupt asks the processes to end, so a job can release what it holds (a paid pod, a lock).
	interrupt() error
	// kill ends every process of the tree at once.
	kill() error
}
