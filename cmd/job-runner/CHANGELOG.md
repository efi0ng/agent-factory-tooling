# job-runner changelog

## 0.1.13

The Go module path is now github.com/efi0ng/efiongs-fomo and --version reports the suite as (efiongs-fomo <suite>), after the repository rename.

## 0.1.12

Rebuilt: it shares the pool protocol package, which gained optional `origin` and `ran` fields. No change in behaviour.

## 0.1.11

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a dismissal of a question whose source is out of reach clears it at once).

## 0.1.10

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question line carries an `asked` field).

## 0.1.9

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question is named by a key, not its title; protocol version 2).

## 0.1.8

No change in what it does: it is rebuilt because the needs-you service package it includes changed (an answer whose question went is kept and shown as not delivered).

## 0.1.7

Nothing changes for this tool: it shares the broker config package, which now also makes the needs-you service's login and the owner's computers' login.

## 0.1.6

No change of behaviour: rebuilt with the broker config of `internal/brokerconf`, which now also lets the monitor login call `cistore.reports`.

## 0.1.5

Nothing changes for this tool: it shares the pool client package, which gained a `List` call.

## 0.1.4

No change in behaviour: the pool package it shares with `pod-pool` gained dev pods and CPU pods.

## 0.1.3

Nothing changes for this tool: it shares the pod pool package, which changed for pod-pool.

## 0.1.2

A job still running after a restart of the service is now stopped like any other: `stop ID` and `stop` with no id interrupt its whole process group, kill it after `grace_seconds`, and its record ends `stopped` (before, `stop ID` was refused as started by an earlier run and `stop` with no id skipped it). A record whose process id now belongs to a process that does not lead its own process group (the id was reused) is closed as `unknown` at the start and never signalled. On Windows a job cannot outlive the service, so a process under a recorded id there is always closed as `unknown`. A job adopted this way has no time limit applied and no exit code; if it ends by itself it is `unknown`. `stop` with no id replies with the jobs still running after the interrupt; one that ends at once is not in the reply.

## 0.1.1

No behaviour change of its own: it imports the pool protocol, whose reply gained the optional `full` field (set when `refuse_if_full` refuses at once because the pool is full).

## 0.1.0

New tool `job-runner`: the job service. `job-runner serve --config F` runs a project's long jobs as child processes, from a fixed list of kinds in the config (command, working folder, time limit in seconds, and the only arguments a start may add), and keeps each job's state (`running`, `ended` with its exit code, `killed` at its time limit, `stopped`, `unknown`) in the JetStream bucket `jobs` of the pod pool's broker. It answers `jobs.start`, `jobs.get`, `jobs.list` and `jobs.stop`; `start ID KIND [ARG...]`, `get ID`, `list` and `stop [ID]` call them (`--json` prints the reply as received, `--timeout S` is 1 to 30 seconds; exit 3 means the service has no record of the id, exit 1 a refusal or no answer). A start of a known id starts nothing. `stop` and the time limit interrupt a job (SIGINT to its process group; on Windows Ctrl-Break, which only reaches a job sharing the service's console), wait `grace_seconds`, then kill it and everything it started (a process group on Linux and macOS, a job object on Windows). A record left running whose process is gone when the service starts is closed as `unknown`. Needs the logins `pod-pool broker-config` now writes: `jobs.json` for `serve`, `jobcaller.json` for the callers.
