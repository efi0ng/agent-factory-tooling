# dev-pod

Brings up, lists and drops a **dev pod**: a machine the pod pool rents for one agent session and keeps until it is dropped, goes idle with everything pushed, or reaches the pool's cap on its age. It runs on Windows, Mac and Linux with no OpenSSH client: SSH is built in.

A dev pod idle for the project file's `idle_minutes` (for example 30) with everything pushed is removed; idle with unpushed work, it is kept; the pool's age limit (for example 12 hours) is the hard limit and removes it whatever it holds. The pool alone does not remove an idle dev pod: the guard this tool starts on the pod does (see "The idle guard").

```
dev-pod up   --config F --plan P --harness claude|pi|opencode [--gpu] [--latest] [--asked-by BY] [--asked-for WHAT] [--json]
dev-pod drop --config F NAME [--force]
dev-pod list --config F [--json]
```

* `up` asks the pool for a CPU dev pod (`--gpu`: one with a graphics card), confirms its lease, logs in as root with the pool's key, puts the caller's own key on root and on the work user, uploads the secret files, runs `commands.setup` as the work user (with `--latest`, `commands.update.<harness>` too; so the set-up can use a secret file), asks for the pod's job token when the file has `[report]` (see "Reports"), and starts the idle guard. It prints the pod's name, price and an `ssh` line (`--json`: `name`, `price_per_hour`, `address`, `port`, `user` (the work user), `host_key`, `reports`, `report_note`, `key_file`, `ssh`). A pod that will not report (no `[report]`, a token that was refused or could not be put on the pod) is brought up all the same, and `up` says so: `the pod will not report (<why>)` (`--json`: `reports` false and `report_note`). The lease is confirmed (the one renew) as the last stage, once the guard runs: the pool ends a lease nobody confirmed after its first `lease_minutes`, so an `up` that is killed leaves no pod, and the whole set-up must fit in that time. A failure at any stage after the grant, Ctrl-C included, removes the pod; the reason names the stage. A failed set-up's output is in the reason, with every secret removed.
* `up --asked-by` (`session`, `daemon` or `schedule`) and `--asked-for` (an issue or pull request, free text) are sent to the pool with this machine's host name as the request's `origin`, for the pod's record; without them the pool reads "unknown".
* `drop` looks on the pod, as the work user, for unpushed work: uncommitted files, stashes, and commits no remote-tracking branch contains (any local branch, any detached head), in every worktree of each repository in `repos` and of every other repository under the work user's home (hidden folders directly under the home and `node_modules` are skipped; a worktree whose folder was deleted counts by its recorded head). It names each in one line (a worktree's uncommitted files are one line: its folder's name, the number of files, and the lines added and removed, untracked files included) and stops with exit 1 on any, on a look that failed or timed out (those count as unpushed) and on a pod that does not answer. `--force` skips the look. Either way it then releases the pod by name with removal. When the pool does not answer, it clears the pod's lease marker over SSH (root, the caller's key) and the pod removes itself within minutes; with neither answering, it says the pod is still running and that the pool removes it at its cap. The pod's address then comes from a record `up` keeps in the user's config folder (`dev-pod/pods`; address and host key, no secret).
* `list` prints each dev pod: name, plan, age, price, cost, whether the session is working or idle, and whether anything is unpushed (`can't tell` for a pod that does not answer). `--json` prints an array.

The look needs each repository to be a full clone: in a single-branch clone, a branch pushed under another name leaves no remote-tracking branch, and its commits count as unpushed.

## Exit codes and output

`0` done. `1` `drop` refused for unpushed work, a failed look or a pod that does not answer. `2` wrong command line. `3` anything else (no pod, a failed stage, a pool that gave no answer). Results go to stdout; stderr holds only `dev-pod: <reason>`. Nothing prints while `up` works.

## The idle guard

It runs on the pod as root. The session is idle while no program the work user started runs, apart from the names in `idle_ignore`; a zombie is not running. Any program restarts the clock, the session's own `git` included; the look at unpushed work that `list` and `drop` run does not. Idle for `idle_minutes` with nothing unpushed, it clears the pod's lease marker and the pool's watchdog removes the pod; unpushed work, or a look that fails, leaves the pod. A command an ignored program ran and waited for between two looks counts as work: the CPU time of that program's finished children has risen. A program also in `idle_ignore_children` is let off that too: a terminal server runs commands of its own (Herdr's core asks `git` every minute) and would keep every pod. It reads `/proc`, so it needs no systemd and no `ps`. The pod needs `sh`, `git`, `timeout`, `setpriv`, `getent`, `bash` and an SSH server, and for reports `jq` and `cistore`.

It looks for unpushed work every minute while the session is idle and every 5 minutes while it works, and the removal waits for a look, taken in the step that reaches the idle time, that found nothing (a look that failed or ran out of time reports `unpushed` null, "can't tell", never "pushed", and never clears the marker). Its own look and status command run in turn with the idle check, never beside it, each within a time limit and killed with everything it started, so neither ever counts as work or restarts the clock. A hung look delays the removal by at most its limit (60 s, plus a 2 s kill); a hung status command or report delays none (the removal is decided before the status command runs, and a report is sent in the background, one at a time, within 45 s).

After it clears the marker the guard keeps running and keeps reporting, with `removing` true, so a removal that fails does not go silent. If the session works again after that, the guard does not write the marker back (the watchdog removes the pod) and the report says `working` with `removing` true.

## What waits on the owner

With `[needs_you]` in the project file (it needs `[report]`: the broker is reached through cistore's session), the guard runs the pod's `needs-you sync` every `every_seconds` (at least 30), in the background and one at a time, as `cistore needs-you -- needs-you sync --bus-stdio --config <file>`. `cistore` runs as root and the `sync` as the work user: the work user reads the harness records and types the owner's answers, and sends each broker request as a line to `cistore`, which passes it to its session, the only holder of the job token and the broker connection. The work user can reach neither: the session's socket is in root's folder and takes the request from root only, and the request is sent under the session's own job, so a list can never land under another name. The `sync` file is the project's (it is not made by `up`): `source = "pod.<id>"` (only a label here: the service names the source by the job), a `state_dir` the work user can write, and no `[broker]`. `hc` and the harness records must be readable by the work user; a session in tmux (not `hc`) is not seen.

* The run is stopped after `timeout_seconds` (at least 90: `sync` may wait up to 60 s on the owner's unfinished draft to type) and killed with everything it started. It is never waited for, so a hung or failing `sync` holds up no report, idle clock or removal. The guard takes `needs-you` and what it runs (`hc`, the harnesses) for no work: it adds the binary's name to `idle_ignore` and `idle_ignore_children`.
* A pod whose last good run (at most three runs old) says a question is open is kept for `keep_hours` of idle time instead of `idle_minutes` (12 hours: the pool's own limit; the owner may shorten it later), and the report's `goes_in_s` counts to that. When a good run sees the list empty again the idle clock starts again from that run. A run that fails (a non-zero exit, a service that answered nothing, a run that ran out of time) is a good run for nothing: after three minutes without one the idle rule alone applies, so a failing `sync` keeps no pod. The question count is what the last accepted list held, so the work user can only keep its own pod, as long as the pool allows.
* Needs `needs-you`, `cistore`, `setpriv`, `getent` and `timeout` on the pod. The guard keeps the last run's error output in `/var/lib/pod-pool/dev-report/needs.err` (root's).

## Reports

A pod that asked for a token reports its state every 60 s, through `cistore report`, to whoever watches the pods (the monitor reads them with `cistore.reports`). The message is the envelope every kind of pod uses, `{"v":1,"kind":"dev","every_s":60,"body":{...}}`; the body is:

| field | |
|---|---|
| `state` | `"working"` or `"idle"` |
| `idle_s` | seconds since the session last worked (0 while working) |
| `unpushed` | `true`, `false`, or `null` when the look could not tell |
| `unpushed_detail` | at most 10 lines naming what is unpushed (empty unless `unpushed` is true) |
| `goes_in_s` | seconds until the guard removes the pod: a number only when the session is idle and everything is pushed, else `null` |
| `removing` | true once the guard has cleared the lease marker |
| `status` | the one JSON value the project's status command printed, or `null` |

```json
{"v":1,"kind":"dev","every_s":60,"body":{"state":"idle","idle_s":600,"unpushed":false,"unpushed_detail":[],"goes_in_s":1200,"removing":false,"status":{"branch":"main"}}}
```

The report is built with `jq`, so a name with any bytes cannot break the JSON; it is at most 8 KB (over that, the detail and status are left out). The status command runs as the work user, in its home, like the look and in turn with the idle check, at most 20 s, once for each report; its first line (4 KB at most) goes in as `status` only when it exited 0 and is exactly one JSON value.

`up` asks the broker for the token with the driver login, under the pod's own name (so it may publish only that pod's report), and puts it in `/var/lib/pod-pool/dev-report/`, a folder of mode 700 made before the token is written: only root can read it, and the session's user cannot. The token is in no command line, output or log. The guard goes on without reporting when `cistore` or the token is missing. `cistore` joins the tailnet with the token's one-use key on the first report and keeps the connection for 12 hours, the token's life.

## The project file

TOML; every key is needed except `idle_ignore_children`, `[commands.update]`, `[[secret_files]]`, `[report]` (in which `cistore` and `status` are optional) and `[needs_you]` (in which `binary` is optional); unknown keys are refused. A secret is never in the file: a secret file names the environment variable that holds its text.

```toml
ssh_key_file      = "~/.ssh/dev-pod"   # the caller's own key; made (ed25519) when missing
pool_ssh_key_file = "~/.ssh/pool"      # the pool's key, for `up` only
work_user         = "worker"           # the session's user on the pod; never root
wait_minutes      = 10                 # how long `up` waits for a pod
idle_minutes      = 30
repos             = ["/home/worker/project"]      # the look reads each and all its worktrees
idle_ignore       = ["bash", "sshd", "my-harness"] # programs of the work user that are no work
idle_ignore_children = []                # those of idle_ignore whose own commands are no work either
setup_seconds     = 900
update_seconds    = 300

[commands]
setup = "git clone https://example.com/team/project.git project"   # as the work user, bash, in its home

[commands.update]                      # for --latest: one command for each harness it can bring up
claude = "my-harness update"

[[secret_files]]
env  = "PROJECT_TOKEN"                 # the caller's variable holding the text
file = "/home/worker/.secrets/token"   # mode 600, owned by the work user

[pool]
url                      = "nats://broker.example:4222"
credentials_file         = "~/.config/pool/agent.json"     # request and release
monitor_credentials_file = "~/.config/pool/monitor.json"   # list

[report]                               # optional: without it the pod does not report
broker                  = "nats://100.64.0.1:4222"         # cistore's broker, as the pod reaches it (its tailnet address) and as this machine does
driver_credentials_file = "~/.config/cistore/driver.json"  # the login that may ask for tokens
kind                    = "dev-pod"                        # a kind of `cistore serve` that only reports (report_kinds)
cistore                 = "/usr/local/bin/cistore"         # optional: cistore on the pod (this is the default)
status                  = "git -C project log -1 --format='{\"head\":\"%h\"}'"   # optional: prints one JSON line; as the work user, 20 s at most

[needs_you]                            # optional, needs [report]: the pod's questions for the owner (see "What waits on the owner")
file            = "/home/worker/.config/needs-you/pod.toml"   # the pod's needs-you file
binary          = "/usr/local/bin/needs-you"                  # optional: this is the default
every_seconds   = 60                                           # at least 30
timeout_seconds = 120                                          # at least 90
keep_hours      = 12                                           # a pod with an unanswered question is kept this long idle; not below idle_minutes
```
