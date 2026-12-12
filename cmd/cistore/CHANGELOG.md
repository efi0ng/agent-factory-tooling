# cistore changelog

## 0.4.1

The Go module path is now github.com/efi0ng/efiongs-fomo and --version reports the suite as (efiongs-fomo <suite>), after the repository rename.

## 0.4.0

With `CISTORE_POD_RECORDS` (the folder `pod-pool serve` writes records to) and `CISTORE_POD_RECORDS_FOLDER` (a bucket folder), `cistore serve` stores each pod record every 10 seconds at `FOLDER/<YYYY-MM>/<file name>`, with the last report it holds for the pod, once (an existing key is not overwritten), and deletes the file; a bucket that is down keeps the files and they are tried again, and a last pass runs at SIGTERM. A record of a pod whose pool reason is "gone" but whose report says it was removing itself reads "idle". Set both or neither.

## 0.3.4

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a dismissal of a question whose source is out of reach clears it at once).

## 0.3.3

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question line carries an `asked` field).

## 0.3.2

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question is named by a key, not its title; protocol version 2).

## 0.3.1

No change in what it does: it is rebuilt because the needs-you service package it includes changed (an answer whose question went is kept and shown as not delivered).

## 0.3.0

`serve`'s auth callout gives every job token the right to publish `needsyou.pod.<its id>.*` as well: its own list of what waits on the owner, and its own answers, through the CI account's needs-you service. A token can never send an answer, read the merged list or speak for another pod or a computer. Needs the broker config `pod-pool broker-config` now writes; the rest of what a token may do is unchanged.

New `cistore needs-you [--open-file F] -- COMMAND...`, for a dev pod's guard, run as root: it starts COMMAND (the work user's `needs-you sync --bus-stdio`) and answers the requests the command writes through the job's session, which holds the token, so the work user never has it. The session's local socket gains a `needsyou` request, taken only from a caller the kernel says is root (Linux; refused elsewhere) and only for put, collect and confirm, sent under the session's own job whatever the command names. With `--open-file` it keeps the number of questions in the last list the service took. It exits 1 when the service answered none of the command's requests. Needs the broker config `pod-pool broker-config` now writes.

## 0.2.1

No change of behaviour: the token request moved to `internal/jobtoken`, which `dev-pod up` also uses.
`serve` sets its clock before it answers anything, so its tests no longer race.

## 0.2.0

`cistore report FILE` sends a job's report (one JSON object of at most 8 KB: `{"v":1,"kind":...,"every_s":...,"body":...}`) through its session; `serve` keeps the last one of each job for 12 hours and answers `cistore.reports` (the monitor login) with them. New optional `[serve]` keys: `token_key_file` (the token-signing key rests there, mode 0600, made when missing, so a restart keeps live tokens good) and `report_kinds` (kinds whose tokens hold no folder and get no upload link). A job's session keeps reconnecting after a refused login, and a report-only job's session also after a failed first connection. Re-run `pod-pool broker-config` to give the broker the new subjects; a config without the new keys works as before.

## 0.1.0

First release: `cistore`, the one program that talks to a project's S3-compatible CI/CD bucket. `put KEY FILE [--if-absent]`, `put-dir PREFIX FOLDER [--no-overwrite]` (regular files only, never following a link; each object stores its sha256 as `x-amz-meta-sha256` and an unchanged one is skipped), `get KEY [OUT] [--sha256 HEX]` (refuses other content), `list PREFIX`, `sync PREFIX FOLDER [--only GLOBS]`, `presign put|get KEY --ttl D` and `wait KEY --timeout S` (polls at most once every 10 s). Generic: the names of the four keys (endpoint, bucket, key id, secret) come from a config file (`--config`, else `tools/cistore.toml`), the values from the secrets files (`--secrets-file`, repeatable, else `SECRETS_FILES`), read at each use. Exit 0 done, 1 failed, 2 usage or config. See `cmd/cistore/README.md`.
It also has `serve` (the job broker: job tokens, an auth callout, signed put links, the relay of `written` events, single-use Tailscale keys for the pod tag) and `token --kind K --job ID --out FILE` (a driver asks `serve`; the token and the Tailscale key go to a 0600 file only); config tables `[broker]` and `[serve]`, and the broker side comes from `pod-pool broker-config` of the same suite release.
It also has client mode: with `CISTORE_JOB_FILE` naming a job file, `put` and `put-dir` use one session per job (Go tsnet, the token, signed links, a `written` event after each upload; no bucket credential is read), and `cistore end` ends it. `wait KEY` now listens for the `written` event (then checks the bucket, and again after a reconnect) and prints `event SHA256` or `stored SHA256`; it polls only when the broker is unreachable. The job file written by `token` also holds `broker`. `list` and `sync` now send the prefix in the query only (a prefix in the path failed on the real bucket).
`wait` prints `event SHA256` for any hash from an event `serve` relayed (live, or from `serve`'s in-memory record of the key, asked on subscribing and after each reconnect; `cistore.lookup`, a new driver right in `broker-config`) and `stored SHA256` only when no event exists. The put link a job asks for carries the file's sha256 and is signed with `x-amz-meta-sha256`.
Every upload sends `Content-MD5` (a bucket with Object Lock answers 400 without it): `put` and `put-dir` sign it, and the job's link request carries the file's md5 so `serve` signs `content-md5` and `x-amz-meta-sha256` into the link. `presign` takes `--sha256` and `--md5` to sign them.
