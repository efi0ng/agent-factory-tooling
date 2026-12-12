# dev-pod changelog

## 0.6.1

The Go module path is now github.com/efi0ng/efiongs-fomo and --version reports the suite as (efiongs-fomo <suite>), after the repository rename.

## 0.6.0

`dev-pod up` takes `--asked-by` (`session`, `daemon` or `schedule`) and `--asked-for` (an issue or pull request), and sends them with the machine's host name as the pod request's `origin`, for the pod's record.

## 0.5.4

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a dismissal of a question whose source is out of reach clears it at once).

## 0.5.3

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question line carries an `asked` field).

## 0.5.2

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question is named by a key, not its title; protocol version 2).

## 0.5.1

No change in what it does: it is rebuilt because the needs-you service package it includes changed (an answer whose question went is kept and shown as not delivered).

## 0.5.0

New optional `[needs_you]` table (it needs `[report]`): the idle guard runs the pod's `needs-you sync` every `every_seconds`, with its broker calls going through cistore's session (root's), never the work user's. A pod with an unanswered question is kept past `idle_minutes`, up to `keep_hours` (the pool's own limit still applies); once the question is answered the idle clock starts again. A `sync` that fails or hangs (stopped after `timeout_seconds`, at least 90, with everything it started) keeps no pod and holds up no report, idle clock or removal. The guard adds the `needs-you` program to `idle_ignore` and `idle_ignore_children` itself. Absent, nothing runs; a pod needs `needs-you` and `cistore` on it, and a needs-you file with `source = "pod.<id>"` and a `state_dir` the work user can write (no `[broker]` is read). Pods already running keep the guard they were started with.

## 0.4.0

A worktree's uncommitted files are summed up in one line, `<folder>: N uncommitted files, +A -D` (tracked changes against `HEAD` and untracked files git does not ignore), in place of one line per file. This is the text of the guard's `unpushed_detail` and of `drop` when it refuses. What counts as unpushed work, and when a pod is kept or removed, are unchanged. When git cannot count (a branch with no commit yet), the line says so and the work still counts as unpushed.

## 0.3.0

A dev pod reports its state. With `[report]` in the project file (`broker`, `driver_credentials_file`, `kind`; optional `cistore`, `status`), `up` asks the broker for a job token named for the pod and puts it in a root-only folder on the pod; the idle guard then reports every 60 s through `cistore report` (state, idle time, unpushed work, when the pod goes, the status command's JSON line) and keeps reporting after it clears the lease marker. Without a token `up` goes on and says the pod will not report. The pod needs `jq` and `cistore`. The guard looks for unpushed work every minute while idle and every 5 minutes while working; its own look and status command never count as work. `list` and `drop` are unchanged. Add `[report]` to the project file to use it; a file without it works as before.

## 0.2.1

No change of behaviour: rebuilt with the broker config of `internal/brokerconf`, which now also lets the monitor login call `cistore.reports`.

## 0.2.0

An idle dev pod shown in Herdr is removed again: Herdr's core runs `git` every minute, and the guard read that as work, so the pod stayed until its age limit. New optional key `idle_ignore_children` in the project file: those of `idle_ignore` whose own finished commands are no work either (for Herdr: `["herdr-core", "hc"]`). Without it nothing changes.

## 0.1.1

A dev pod idle with everything pushed is no longer kept by being looked at: the look at unpushed work that `dev-pod list` and `drop` run on it does not restart its idle clock. The session's own `git` still does. A pod already up keeps the guard it was given.

## 0.1.0

A dev pod idle for the project file's `idle_minutes` (for example 30) with everything pushed is removed; idle with unpushed work, it is kept; the pool's age limit (for example 12 hours) is the hard limit and removes it whatever it holds. The pool alone does not remove an idle dev pod: the guard this tool starts on the pod does.
New tool: `dev-pod up`, `drop` and `list` bring up, remove and list the pod pool's dev pods (see its README for the project file, the results and the exit codes). `up` asks for a CPU dev pod (`--gpu` for one with a graphics card), logs in as root with the pool's key, puts the caller's own SSH key on root and on the work user, uploads the project's secret files (mode 600, owned by the work user, never on a command line), then runs the project's set-up (and with `--latest` the harness's update) as the work user, so the set-up can use them, starts the idle guard, and last confirms the lease with the one renew a dev lease needs (the whole set-up must fit in the pool's `lease_minutes`; a killed `up` leaves no pod); a failure at any stage, Ctrl-C included, removes the pod and names the stage. `drop` refuses (exit 1) on unpushed work (in the listed repositories and any other under the work user's home), a look that failed or a pod that does not answer, unless `--force`; with the pool silent it clears the pod's lease marker by SSH. Needs the pool from the `pod-pool` release with dev pods, the agents' and the monitor's broker logins, and `sh`, `git`, `timeout`, `setpriv` and `getent` on the pod.
