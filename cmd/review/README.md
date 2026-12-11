# review

A code review of a branch on a leased pod, one pass over everything the branch changes. A headless harness (a coding
agent run by the project's own commands) reads the branch's diff against its base, with the full source checked out for
context, and writes `findings.json`: whether each claim of the plan's evidence plan is shown, correctness findings
each with a catching test, and push-back points. The tests run, a second pass judges each failure (code bug or wrong
test), and a correctness finding is confirmed only when its test failed and was judged a code bug. The record is kept in a local folder (`record_dir`; nothing is pushed), or on
a branch of the project's repository with `git.record_ref`; a result file says what was found and what it cost.

The pod comes from [`pod-pool`](../pod-pool): `review` requests a lease, renews it every `renew_minutes`, runs the job
over SSH with the host key the grant gives, and releases it on every path. Nothing is rented before a request is
granted and nothing is written when none is.

The request goes in rounds: each asks the pool to wait 60 s and has its own 90 s deadline (the broker refuses a reply
later than its export's 2-minute window), and after a "no pod" reply the tool asks again until `wait_minutes` is used up.
The pool keeps renting a pod it started and grants it to a later round, so no second pod is rented. Only the pool's own
"no pod" after the whole wait is exit 3 (with `refuse_if_full = true` in the config, the pool refuses a request at once when no pod is idle or being rented and `max_pods` is reached, and that "no pod", marked `full` in the reply, is final: exit 3 with no wait; any other "no pod", such as a round that timed out while the pool rents a pod, is asked again until `wait_minutes`). A request that ends any other way (a round's deadline, an interrupt, a signal, a
lost broker connection) exits 1 and writes no result: the pool may already have granted a pod, so the caller must not
read it as "nothing was paid".

```
review run --config F --plan P --branch B --head SHA --prompt FILE --triage-prompt FILE --result FILE [--heartbeat FILE] [--trial] [--asked-by BY] [--asked-for WHAT]
review session --config F --plan P --branch B --head SHA --prompt FILE --result FILE [--heartbeat FILE] [--trial] [--asked-by BY] [--asked-for WHAT] [--after-arg ARG]...
review needed --base REF --exclude GLOBS --min-lines N [--repo DIR]
review rate --records DIR
```

## run

Refuses (exit 3, nothing leased, no result) when `--result` exists (one paid run per head: the caller names the file
after the head), a key variable is empty, or no pod is granted. Otherwise, on the pod, in a folder of its own for this
run under `work_dir`:

1. uploads the model key and the repository's deploy key as files (mode 600; never on a command line) and the prompts;
2. clones `branch`, fetches `origin/<base_branch>`, checks the head is `--head`, runs `commands.setup`;
3. runs `commands.install` then `commands.check` (fails here, before the model is called, when the harness is not the one
   wanted), then `commands.run` with the prompt on stdin; the catching tests go in the folders of the test entries (see below);
4. runs `commands.report` (first line: the harness version) and each test entry's command, in order;
5. when tests failed, runs `commands.run` again on the triage prompt, the failures and their output; the pass must not
   edit: if the clone or the catch folder differ after it, its verdicts are dropped;
6. brings the record back, scrubs both keys from every file (whole, and line by line for a multi-line key), writes it to
   `<record_dir>/<run id>/`, or, with `git.record_ref`, pushes it there under `git.record_folder/<run id>/` (the same layout); a record that cannot be scrubbed is not pushed, only its outcome.

The pod's image must provide `git` and an ssh client (the run needs them before any setup; nothing is bootstrapped): a pod
without them fails the run with "git is not installed on the pod image". Locally, `git` and `ssh` must be on the PATH for
the push of the record; on Windows the key file's path is given to ssh with forward slashes.

With `work_user` (optional, a user name that exists on the pod once `setup` has run) every command after `install`
and `check` runs as that user (`setpriv`, its own groups and home): both passes, `report`, `test`, the triage's git
fingerprint of the clone and the packing of the record. `setup`, `install` and `check` stay root, and so does the clone;
`setup` creates the user and hands it the clone, the out folder and the model key file; a file the review uploads later is
handed over by the review. Without it every command runs as the pod user, as before.

Every limit in the file is required; an unknown key is an error. The commands run with bash in the clone and read these
variables (paths and names, never a key's text): `REVIEW_ROOT`, `REVIEW_REPO`, `REVIEW_OUT`, `REVIEW_MODEL`,
`REVIEW_MODEL_KEY_FILE`, `REVIEW_DEPLOY_KEY_FILE`, `REVIEW_CATCH_DIR`, `REVIEW_BASE`, `REVIEW_BRANCH`, `REVIEW_HEAD`.

Test entries: the tests are a list of `[[tests]]` entries, each `{dir, command, format}`: `dir` is the folder of the clone
where the writer puts that entry's catching tests (a plain relative path, used once), `command` runs them (with
`REVIEW_CATCH_DIR` set to `dir`; each command has `test_seconds`) and `format` says how its output is read:

* `pytest`: pytest's output with `-rfE` (a short summary naming `FAILED path::name` and a counts line); a test's id is `path::name`.
* `gotest`: `go test -json`'s event stream (the go command's own non-JSON lines are ignored); a test's id is `<package import
  path>::<TestName>` (a subtest `TestName/sub`), a package that failed with no failed test of its own (a compile error) is
  its import path, and a failing exit with no test result at all is one failure, `go test (exit N)`. A test with subtests
  counts only when it fails by itself; skipped tests are not counted.

The writer's prompt names every folder and each one's format; both kinds of failure go to the triage with the same verdicts
schema. The record keeps each entry's output (`pytest.out`, `gotest.out`; a second entry of one format `gotest-2.out`) and
its folder's files (under `tests/`; with several entries under `tests/<dir>/`). A file with `catch_dir` and `commands.test`
and no `[[tests]]` is one `pytest` entry, as before; giving both forms is an error. An older `review` refuses `[[tests]]`
("unknown key"), so move the pin before adding it.

The harness's output is read as a JSON event stream in which `message_end` events of the assistant carry
`usage.{input,output,cacheRead,cacheWrite,cost.total}`; that is how the model's spend is counted.

Pod record: `--asked-by` (`session`, `daemon` or `schedule`) and `--asked-for` (an issue or pull request, free text) go to the pool with this machine's host name as the request's `origin`, for the pod's record; without them the pool reads "unknown". When it releases its lease, also after a failed or stopped run, the tool sends `ran` (`result` "ran" or "not run", the harness's first report line, the model and its cost in dollars) and the `--trial` mark, which the pool keeps in the pod's record. A review killed before the release sends neither.

Heartbeat: with `--heartbeat FILE` the tool replaces that JSON file (a temporary name in its folder, renamed, a few tries
on Windows) once a minute and at each stage change, from the first request to the end: `time`, `run`, `plan`, `head`,
`stage` (`waiting`, `setup`, `install`, `model`, `tests`, `triage`, `releasing`, `ended`), `stage_since`, `last_activity`
(the last output of the stage's pod command, or the stage's start), `pod` (`name`, `price_per_hour`), `pod_usd_so_far`
(price times the time held), `model_usd_so_far` (the meter) and, once it ends, `outcome` (`ran`, `not_run`, `refused`).
It never holds the lease id, a pod address or a key. A write that fails is said once and never stops the run. Without
the flag no file is written.

Stops: with `inactive_minutes` (optional; without it there is no inactivity stop) set, a pod that has printed no byte of
output for that long, with no stage change, stops the job with "no activity for N minutes in <stage>", and its pod is
released with removal (the pool removes it instead of keeping it idle). The window must be longer than every limit, so a
silent stage ends by its own limit first. After any stop (inactivity, pod cap, interrupt) the lease is released within a
minute whether or not the stuck command returns, and then the result is written with its cost. SIGTERM (a closed console
on Windows) and SIGHUP (a closed terminal on Linux and Mac) are handled like an interrupt, the release going out before the
record is published; SIGPIPE is ignored, so a line said after the caller died does not end the run. A pass that takes the model's spend past `model_cap_usd` (both passes together) has its process group stopped and
what it had done stays; the job is stopped when the lease's own pod cost reaches `pod_cap_usd` at the pod's real price,
or when a renewal is refused. The result says so.

Exit status: 0 the review ran (findings and red tests included), 1 a pod was leased and it did not run (the result file
says why), or a request ended without the pool's answer (no result: a pod may have been granted), 2 usage, 3 refused (the
pool said there is no pod, nothing leased).

```toml
model = "model-id"                 # told to the commands as $REVIEW_MODEL
ssh_key_file = "/home/me/.ssh/pod"   # its public key is in the pool's rental.public_keys
model_key_env = "MODEL_API_KEY"
deploy_key_env = "REPO_DEPLOY_KEY"   # holds the key's text
wait_minutes = 20
# refuse_if_full = true            # optional: a full pool says "no pod" at once, final (exit 3); a pool with room is still waited for, up to wait_minutes
renew_minutes = 5
inactive_minutes = 20              # optional: no output for this long stops the job; longer than every limit below
model_cap_usd = 2.00
pod_cap_usd = 0.50
work_dir = "/work/review"
base_branch = "main"
work_user = "worker"               # optional
record_dir = "/home/me/records"    # with no git.record_ref: where each run's record goes, as <record_dir>/<run id>/

[pool]
url = "nats://100.64.0.1:4222"
credentials_file = "/path/agent.json"

[git]
repo_url = "git@example.com:org/repo.git"   # cloned on the pod with the deploy key
# record_ref = "records"             # optional: push the record to this branch instead (needs record_folder, and no record_dir)
# record_folder = "review"
author_name = "reviewer"
author_email = "reviewer@example.com"

[[tests]]
dir = "test/catch"
command = "python -m pytest $REVIEW_CATCH_DIR -rfE"
format = "pytest"

[[tests]]
dir = "go/catch"
command = "cd go && go test -json -count=1 ./catch/..."
format = "gotest"

[commands]
setup = "pip install -r requirements.txt"
install = "npm install -g some-harness"
check = "some-harness --version"
run = 'some-harness --model "$REVIEW_MODEL" --key-file "$REVIEW_MODEL_KEY_FILE"'
report = "some-harness --version"

[limits]
setup_seconds = 600
install_seconds = 300
harness_seconds = 900
test_seconds = 120
triage_seconds = 300
```

### The result

JSON at `--result`, scrubbed of both keys: `plan`, `branch`, `head`, `run_id`, `model`, `trial`, `ran`, `not_run`,
`record` (the folder on the records branch), `record_note` (set when the record came back empty or without the tool's own
files, so zeros are not read as findings), `findings_note`, `published`, `publish_note`, `release_error` (the lease could
not be released; the pod's cost is then its own time at its price, without the idle bound), `harness_version`;
`counts` (`evidence_shown`, `evidence_gaps`, `correctness`, `confirmed`, `unconfirmed`, `push_back`); `confirmed` and
`unconfirmed` (each finding, with the triage's evidence or why it is not confirmed); `tests` (`written`, `passed`,
`failed`, `code_bugs`, `wrong`, `untriaged`, `wrong_rate`: wrong over written less untriaged, null when none judged);
`triage`; `failed_tests`; `cost` (`pod_usd`, `idle_usd`, `lease_total_usd` as the pool reported them at release; `idle_bound_usd`, the most the
pod's idle after the release can cost, `idle_minutes` at its price; `charged_usd` = `pod_usd` + `idle_usd` + `idle_bound_usd`,
the number to count for the lease, an overcount of at most `idle_minutes` of pod time when the pod is reused sooner and
never an undercount; and `model_usd`, the harness's own estimate); `model_spend` (`cap_usd`, `spent_usd`, `cut`, `unpriced`, tokens); `pod_cap`
(`cap_usd`, `stopped`).

### findings.json

```json
{"evidence": [{"claim": "the branch rejects an empty name", "shown": true, "how": "go test ./name -run TestEmpty: pass"},
              {"claim": "a retry keeps the order", "shown": false, "how": "no test runs two retries"}],
 "correctness": [{"id": "c1", "title": "Save drops the last row when the list has one item", "test": "<test id as the runner names it>",
                  "evidence": "store.go:88 loops to len-1
go test ./store -run TestSaveOne: fails"}],
 "push_back": [{"point": "Lock held across the whole request
A lock covers the whole request.
Cost if left: slow requests queue behind it.
Change: lock only the write.",
                "evidence": "server.go:41 Lock before parse"}]}
```

Every claim has a `how`: for a shown claim what shows it (test id or command and its result, or path and line; one line, no reasoning), for one not shown what is missing. `findings.json` is the audit record, stored with the run's record; a report for people shows the counts and the claims not shown, not the `how` of a shown one. A file without `how` still parses and counts alike. `title` is one claim; a `point` is four lines: a summary (a label of a few words that names the claim, stands alone and does not soften it), the claim, `Cost if left:` and `Change:`. A report for people may show only a point's summary line and the answer to it; an agent reads the whole point. `evidence` is references with their result (path and line, command and
result), never a retelling of how the reviewer worked. A parser may rely on the keys and on a line a prompt asks to
lead `title` or `point`; the keys do not change.

The tool appends to the prompt where to write it. Prompt templates to start from are in [prompts.md](prompts.md).

## session

One headless pass that may edit the clone, then the project's own command on what it left. It is `run` without the
writer, the tests and the triage: the same lease, caps, limits, scrub, heartbeat, result file and exit statuses (0 the
session ran, 1 a pod was leased and it did not, 2 usage, 3 refused), the same upload of the keys as files, the same clone,
`setup`, `install` and `check`. Then, in order:

1. `commands.run` once with `--prompt` on stdin, as the work user (`limits.harness_seconds`, `model_cap_usd`);
2. only when the pass ended on its own with exit 0, `commands.after` as the work user in the clone the pass left
   (`limits.after_seconds`), once, with `--after-arg` values as its `$1`, `$2` ...; its output and exit status are kept;
3. the record is brought back, scrubbed and kept as for `run`, and the lease released.

A pass that took the model's spend past `model_cap_usd`, ran past `harness_seconds`, failed, or was stopped by the pod
cap, the inactivity window, a refused renewal or an interrupt runs no after command; `not_run` says which. The after
command's own failure is not a failure of the session: the session ran, and `session.after_exit` has its status. The
file needs `commands.after` and `limits.after_seconds` and does not need `commands.report`, `[[tests]]` (or
`catch_dir`, `commands.test`) or the test and triage limits; `inactive_minutes` must also be longer than
`after_seconds`. A file for `run` may carry the same keys; `run` ignores them.

Further keys: each `[[secret_files]]` entry names a variable on the caller (`env`) and an absolute path on the pod
(`file`). The tool uploads the variable's text there as it does the model key (mode 600, never on a command line, scrubbed
from the record, the result and what it says), and, with a `work_user`, hands the file to that user once `install` has
run. Its folder must be one the work user can enter: put it under a folder `setup` makes reachable (`$REVIEW_ROOT/keys/`
is the model key's own). A variable that is empty refuses the session (exit 3). An `--after-arg` is on the pod's command
line and in no key's place: never give a key in one.

The record has `session.out` (the pass's output), `after.out` (the after command's), the install output and the prompt.
The result has `ran`, `not_run`, `record`, `cost` (as for `run`), `model_spend`, `pod_cap` and
`session` = `{pass_exit, after_ran, after_exit, after_output (the last 20000 bytes; the record has all), after_note}`;
`counts`, `tests` and the findings fields are empty. `review rate` leaves sessions out. Heartbeat stages are `waiting`,
`setup`, `install`, `model` (the pass), `after`, `releasing`, `ended`. The run id is `<time>-session-<plan>-<head>`.

Keys a session's file adds to the one `run` uses (each `[[secret_files]]` table goes with the other tables, after the
top-level keys):

```toml
[[secret_files]]
env = "APP_KEY"                       # the caller's variable holding the key's text
file = "/work/review/keys/app.pem"    # on the pod

[commands]
after = 'bash scripts/publish.sh "$@"'   # runs in the clone as work_user; $@ are the --after-arg values

[limits]
after_seconds = 300
```

## needed

`review needed --base origin/main --exclude 'docs/,*.md,test/' --min-lines 30` prints `yes N` or `no N`: N is the added
lines of `git diff --numstat <base>...HEAD` in files no pattern excludes (a pattern ending in `/` is a folder from the
root, one with no `/` matches a file's name, others the whole path). Only added lines count: deleting code never needs a
review.

## rate

`review rate --records DIR` reads `DIR/<run>/result.json` (a checkout of the records folder) and prints, per plan and
overall, the findings by kind, confirmed code bugs, wrong tests and the wrong-test rate. Trials, runs that did not run
and untriaged tests are left out of the rate.
