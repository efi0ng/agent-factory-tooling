# review changelog

## 0.8.1

The Go module path is now github.com/efi0ng/efiongs-fomo and --version reports the suite as (efiongs-fomo <suite>), after the repository rename.

## 0.8.0

`review run` and `review session` take `--asked-by` (`session`, `daemon` or `schedule`) and `--asked-for` (an issue or pull request), and send them with the machine's host name as the pod request's `origin`. When they release their lease, also after a failed or stopped run, they send `ran` (result, harness, model, model cost) and the `--trial` mark for the pod's record. Needs a `pod-pool` that keeps pod records (the fields are optional on the protocol).

## 0.7.11

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a dismissal of a question whose source is out of reach clears it at once).

## 0.7.10

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question line carries an `asked` field).

## 0.7.9

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question is named by a key, not its title; protocol version 2).

## 0.7.8

No change in what it does: it is rebuilt because the needs-you service package it includes changed (an answer whose question went is kept and shown as not delivered).

## 0.7.7

Nothing changes for this tool: it shares the broker config package, which now also makes the needs-you service's login and the owner's computers' login.

## 0.7.6

No change of behaviour: rebuilt with the broker config of `internal/brokerconf`, which now also lets the monitor login call `cistore.reports`.

## 0.7.5

Nothing changes for this tool: the pool request rounds, the SSH pod wrapper, the work-user switch and the interrupt handling now live in packages that `dev-pod` shares.

## 0.7.4

No change in behaviour: the pool package it shares with `pod-pool` gained dev pods and CPU pods.

## 0.7.3

Nothing changes for this tool: it shares the pod pool package, which changed for pod-pool.

## 0.7.2

No behaviour change of its own: it imports the job service package, whose `stop` now also stops a job left running by an earlier run of the service.

## 0.7.1

Fix: with `refuse_if_full = true` every "no pod" was final, including the timed-out round of a pool that has room and is still renting a pod, so a caller got exit 3 from an empty pool while the pool went on renting a pod nobody took. Now only a "no pod" the pool marks `full` is final at once; any other is asked again in 60 s rounds until `wait_minutes`, as without the setting. Needs a `pod-pool` that sets `full` (the release with this one): against an older pool the setting changes nothing, and the rounds run to `wait_minutes`.

## 0.7.0

New optional config key `refuse_if_full` (default false): the request carries `refuse_if_full`, and a "no pod" answer is final at once (exit 3, "no pod" said, nothing leased) instead of the 60 s rounds until `wait_minutes`. Without the key nothing changes. It needs a `pod-pool` that knows the field; an older pool ignores it and the request waits its 60 s round.

## 0.6.0

New `review session --config F --plan P --branch B --head SHA --prompt FILE --result FILE [--heartbeat FILE] [--trial] [--after-arg ARG]...`: leases a pod, clones the branch, runs `setup`, `install` and `check`, runs one headless pass (`commands.run`, the prompt on stdin) as `work_user`, and then, only if the pass ended on its own within `model_cap_usd` and `limits.harness_seconds`, the project's `commands.after` as `work_user` in the clone the pass left (`limits.after_seconds`). No writer, tests or triage. The result has a `session` object (`pass_exit`, `after_ran`, `after_exit`, `after_output`) and the usual cost; the record has `session.out` and `after.out`. A pass stopped by a cap or a limit runs no `after`, and `not_run` says which.

New toml keys, read by `review session` and ignored by `review run`: `commands.after`, `limits.after_seconds` and `[[secret_files]]` tables (`env`: a variable on the caller, `file`: an absolute path on the pod). Each secret file is uploaded like the model key, handed to `work_user` and scrubbed from the record, the result and the output. A session file needs no `commands.report`, `[[tests]]` or test and triage limits. `review rate` leaves sessions out of its totals. See the README, "session".

## 0.5.0

`review run` gains `--heartbeat FILE`: a JSON file replaced once a minute and at each stage change (stage, last activity, the pod's name and price, the pod's and the model's spend so far, the outcome; never the lease id, an address or a key). New optional config key `inactive_minutes`: a pod whose stage command prints nothing for that long, with no stage change, stops the job ("no activity for N minutes in <stage>") and is released for removal; it must be longer than every `[limits]` value, and an older file without it loads as before. After any stop (inactivity, pod cap, interrupt) the lease is released within a minute even when a command on the pod never returns, before the record is published. The pool request goes in rounds of 60 s (90 s deadline each) until `wait_minutes` is used up; only the pool's own "no pod" reply exits 3 (nothing leased): a request that ends any other way (deadline, interrupt, signal, lost connection) now exits 1 and writes no result, because the pool may already have granted a pod. SIGTERM and SIGHUP end the run like an interrupt; SIGPIPE is ignored (where it exists). Needs a `pod-pool` that knows `remove` for the removal; an older pool ignores it and idles the pod.

## 0.4.2

The shape `review` appends to the prompt asks for a `how` on every evidence claim again. For a claim that is shown, `how` is a reference to what shows it (a test id or a command and its result, or a path and line), one line and no reasoning; for a claim not shown it is one sentence on what is missing. The README says `findings.json` is the audit record, and that reports for people show the counts and the claims not shown. The keys and the form of a title and a point do not change; a file without `how` still parses and counts alike.
The reviewer's push-back `point` now starts with a summary line (a few words naming the claim, standing alone, not softening it), then the claim, `Cost if left:` and `Change:`; reports for people copy that summary. The keys and parsing do not change.

## 0.4.1

The shape `review` appends to the prompt asks for `how` only on an evidence claim that is not shown (a shown claim is `{claim, shown: true}`), and gives the form of a correctness `title` and a push-back `point`: one claim, evidence as references with their result, nothing about how the reviewer worked. The keys do not change; `findings.json` with or without `how` parses and counts alike, so an older prompt still works.

## 0.4.0

No change in what `review` does. It is rebuilt because the broker-config package it uses for the pool login now also writes the logins and callout key of cistore's job broker.

With no `git.record_ref`, `review` writes a run's record to a local folder (`record_dir`, as `<record_dir>/<run id>/`, the layout a push puts under `<record_folder>/<run id>/`) and pushes nothing. `record_ref` with `record_folder` still pushes as before; giving both forms is an error. `record_dir` is a new key: an older `review` refuses it ("unknown key"), so move the pin before adding it.

## 0.3.0

`review` takes its tests as a list: `[[tests]]` entries `{dir, command, format}`, format `pytest` (as before) or `gotest` (reads `go test -json`: failures by package and test name with their output, a build error as its package). The writer is told every folder and its format; the triage is fed failures of both kinds with the same verdicts schema. A file with `catch_dir` and `commands.test` still works as one pytest entry; giving both forms is refused. An older `review` refuses `[[tests]]` ("unknown key"), so move the pin before adding it.

## 0.2.1

The pod start script it shares with pod-pool runs apt-get only for what the image lacks (sshd, curl). No change to a review file.

## 0.2.0

`review` takes an optional `work_user`: the pod user that runs both harness passes, `report`, `test`, the triage fingerprint (`git status` in the clone) and the packing of the record; `setup`, `install` and `check` stay root. A review file without it behaves as before. An older `review` refuses a file that has it ("unknown key"), so move the pin before adding it.

## 0.1.0

First release: `review` runs a code review of a branch on a pod leased from `pod-pool`. `review run --config F --plan P --branch B --head SHA --prompt FILE --triage-prompt FILE --result FILE` requests a lease, renews it while it runs, clones the branch head into a folder of its own, runs the project's setup and a headless harness that reads the diff against the base and writes findings (evidence against the plan, correctness findings each with a catching test, push-back), runs the tests, has a second pass judge each failure (code bug or wrong test), scrubs the keys from the record, pushes it to a branch of the project's repository and releases the lease on every path. A correctness finding is confirmed only when its test failed and was judged a code bug. The model's spend is capped (the pass is stopped past the cap) and so is the lease's pod cost; the result JSON carries the counts by kind and verdict and both costs. A head whose result file exists is refused before a lease is requested. `review needed` says whether a branch adds enough code lines to be reviewed; `review rate` totals the records per plan. The model key and the repository's deploy key reach the pod only as uploaded files. Every command, limit and name comes from the project's config file (the README lists it); the file holds no key.
