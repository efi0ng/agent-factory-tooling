# job-runner changelog

## 0.1.1

No behaviour change of its own: it imports the pool protocol, whose reply gained the optional `full` field (set when `refuse_if_full` refuses at once because the pool is full).

## 0.1.0

New tool `job-runner`: the job service. `job-runner serve --config F` runs a project's long jobs as child processes, from a fixed list of kinds in the config (command, working folder, time limit in seconds, and the only arguments a start may add), and keeps each job's state (`running`, `ended` with its exit code, `killed` at its time limit, `stopped`, `unknown`) in the JetStream bucket `jobs` of the pod pool's broker. It answers `jobs.start`, `jobs.get`, `jobs.list` and `jobs.stop`; `start ID KIND [ARG...]`, `get ID`, `list` and `stop [ID]` call them (`--json` prints the reply as received, `--timeout S` is 1 to 30 seconds; exit 3 means the service has no record of the id, exit 1 a refusal or no answer). A start of a known id starts nothing. `stop` and the time limit interrupt a job (SIGINT to its process group; on Windows Ctrl-Break, which only reaches a job sharing the service's console), wait `grace_seconds`, then kill it and everything it started (a process group on Linux and macOS, a job object on Windows). A record left running whose process is gone when the service starts is closed as `unknown`. Needs the logins `pod-pool broker-config` now writes: `jobs.json` for `serve`, `jobcaller.json` for the callers.
