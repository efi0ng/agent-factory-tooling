# cistore

The one program that talks to a project's CI/CD bucket (any S3-compatible service; path-style addressing, SigV4 signing
in the standard library). Generic: the names of the keys that hold the bucket's settings come from the project's config
file, their values from its secrets files, read afresh at each use.

```
cistore put KEY FILE [--if-absent]
cistore put-dir PREFIX FOLDER [--no-overwrite]
cistore get KEY [OUT] [--sha256 HEX]
cistore list PREFIX
cistore sync PREFIX FOLDER [--only GLOBS]
cistore presign put|get KEY --ttl DURATION [--sha256 HEX] [--md5 BASE64]
cistore wait KEY --timeout SECONDS
cistore serve
cistore token --kind KIND --job ID --out FILE [--ttl DURATION]
cistore report FILE
cistore end
```

Every command also takes `--config FILE` and `--secrets-file FILE` (repeatable).

## Config

`--config FILE`, else `tools/cistore.toml` under the current directory:

```toml
[keys]
endpoint = "NAME_OF_THE_ENDPOINT_KEY"   # a host name or URL; without a scheme it is https
bucket   = "NAME_OF_THE_BUCKET_KEY"
key_id   = "NAME_OF_THE_KEY_ID_KEY"
secret   = "NAME_OF_THE_SECRET_KEY"
```

`serve` and `token` also read these tables (the paths take `%NAME%` and `~` as the secrets files do):

```toml
[broker]
url                = "nats://BROKER_HOST:4222"
serve_credentials  = "PATH/serve.json"     # written by `pod-pool broker-config`; serve's login
driver_credentials = "PATH/driver.json"    # the login `token` uses (drivers: the daemon, landing tools)

[serve]
issuer_seed_file = "PATH/cistore-issuer.seed"  # the auth callout's issuer key, also from broker-config
folder_prefix    = "FOLDER"                    # a job writes under FOLDER/<kind>/<id>/
kinds            = ["KIND_A", "KIND_B"]        # the job kinds served; any other is refused
report_kinds     = ["KIND_C"]                  # optional: kinds that only report; their tokens hold no folder and get no upload link
token_key_file   = "PATH/cistore-token.key"    # optional: where the token-signing key rests (made, mode 0600, when missing)
pod_tag          = "tag:POD_TAG"               # the Tailscale tag of the one key each job gets
tailscale_api    = "https://api.tailscale.com" # optional
client_id        = "NAME_OF_THE_OAUTH_ID_KEY"     # secrets keys of the OAuth client that may mint keys for the pod tag only
client_secret    = "NAME_OF_THE_OAUTH_SECRET_KEY"
```

An unknown key in the file is refused. The region is read from an endpoint host `s3.<region>.<domain>`, else `us-east-1`.

## Secrets files

The key values come from `--secrets-file` files (a later one wins), else from the files named by the `SECRETS_FILES`
environment variable (`;` separated). In both, `%NAME%` (looked up case-insensitively in the environment, left as
written when unset) and a leading `~` are expanded and empty parts dropped. A file that is not there adds no keys. The
process environment is never a source of the four values. Format: `KEY=VALUE` lines, `#` comment lines, a trailing ` #`
comment on a bare value, one pair of matching quotes around a value; no `export`, no interpolation, no multi-line
values; lines end at CR, CRLF or LF only. A line outside the format is refused by its number, never its text.

## Commands

* `put`: uploads one regular file (a link is refused) and sends its Content-MD5 (a bucket with Object Lock refuses a PUT without one; signed into the request) and stores its sha256 as the object's user metadata
  `x-amz-meta-sha256`. `--if-absent` does a HEAD first and, when the key exists, prints `exists KEY` and writes nothing
  (exit 0). The service documents no conditional create, so this is safe with one writer, not against two.
* `put-dir`: uploads the regular files under FOLDER as `PREFIX/<name relative to FOLDER>`. Links (and anything else that
  is not a regular file) are skipped and said so; a link given as FOLDER is refused. An object whose stored sha256
  equals the file's is skipped; with `--no-overwrite` every key that exists is skipped without reading the file.
* `get`: downloads to a temporary file beside OUT (stdout when OUT is omitted), checks the sha256 against `--sha256`,
  else against the hash the object stores, and only then moves it into place. A mismatch writes nothing and exits 1.
* `list`: prints `KEY<TAB>SIZE`, following every page.
* `sync`: downloads the objects under PREFIX that are missing from FOLDER or differ (stored hash; the size when the object
  stores none). `--only` takes comma separated globs matched against the name under PREFIX and its last element.
* `presign`: prints a URL for one GET or PUT, valid for `--ttl` (`15m`, at most `168h`); `--sha256` and `--md5` sign `x-amz-meta-sha256` and `Content-MD5` into it (a PUT on an Object Lock bucket needs the MD5). The URL is the output; errors
  never print one.
* `wait`: subscribes to `cistore.written.<key>` first (driver login, `[broker] url` and `driver_credentials`), then asks
  serve for its record of the key (`cistore.lookup`), then looks at the bucket once with HEAD, then waits for the event
  until `--timeout` seconds pass (exit 1). After every reconnect it asks and looks again, and while the connection is down
  it looks at the bucket every 10 s (the broker keeps no history, so serve's record is what an early or lost event leaves).
  It prints one line: `event SHA256` whenever the hash is of an event serve relayed for the job's token (live, or from
  serve's record), and `stored SHA256` only when the object exists but serve has no event for it (or serve is not
  reachable and the wait polls); `-` when the object stores no hash. Only `event` has provenance: the daemon accepts a
  lost-connection result on `event` alone and then runs `get --sha256 <that hash>`; `stored` is a header that anyone
  holding the bucket key can rewrite, and also appears for an upload whose event is still on its way. With no `[broker]
  url` in the config, or when the broker cannot be reached at all, it polls with HEAD at most once every 10 s and
  prints `stored SHA256`.

* `serve`: the job broker, run beside the nats-server `pod-pool broker-config` configures, as the bucket's only holder of
  the key on that side. Its Ed25519 token-signing key rests in `token_key_file` (made with mode 0600 when missing), so a restart keeps every live
  token good; with no `token_key_file` it is new at each start and a restart ends every token. The other state (issued
  ids, the last written events, the reports) is in memory only. It answers on the broker:
  * `cistore.token.request` (drivers only), `{"kind","job","ttl_s"}`: replies `{"ok":true,"token","ts_auth_key"}`. The
    token holds the job id, the kind, the write folder and an expiry of at most 12 h (the default). The key is a
    single-use, ephemeral, pre-approved Tailscale auth key for `pod_tag`, expiring with the token. Refused: an id outside
    `[a-z0-9-]` (1 to 64), a kind not in `kinds`, a folder that already holds objects, a second token for an id within
    12 h.
  * the broker's auth callout: a connection whose token is signed by this `serve` and not expired becomes a user that
    may publish `cistore.job.<id>.>` and subscribe `_INBOX_<id>.>` (so a client sets `nats.CustomInboxPrefix("_INBOX_<id>")`)
    until the token expires. Everything else is refused.
  * `cistore.job.<id>.link`, `{"key","sha256","md5"}` (the file's hash, 64 lower-case hex, and its base64 MD5; both needed): replies `{"ok":true,"url"}`, a put
    link for that one object with the headers `x-amz-meta-sha256: <sha256>` and `Content-MD5: <md5>` signed into it (whoever uses it
    must send those headers with those values, so the object is what the job declared), valid 15 minutes,
    only for a key under the job's folder made of `A-Za-z0-9 ._-+=,@~` and `/` (no empty, `.` or `..` part, no `%`).
  * `cistore.job.<id>.written`, `{"key","sha256","size"}`: re-published, for a key inside that job's own folder only, as
    `cistore.written.<key>` with the same body. In the subject `/` becomes `.` and every other byte but `A-Za-z0-9_-`
    becomes `%XX`, so a name can never add a token or a wildcard: `ci/runs/j1/result.json` is
    `cistore.written.ci.runs.j1.result%2Ejson`. Subscribe to a folder with `cistore.written.ci.runs.j1.>`; decode a token
    with a percent-decode.
  * `cistore.lookup` (drivers only), `{"key"}`: replies the last event relayed for that key, `{"ok":true,"sha256","size"}`, or
    `{"ok":false,"error":"none"}`. Serve keeps them in memory for 12 h; a restart loses them (its tokens die too).
  * `cistore.job.<id>.report`, a report (below): kept as the job's last report. The job is the id in the subject, never a
    field of the body. Every job token may publish it (it is within `cistore.job.<id>.>`); a token of a `report_kinds` kind
    (its claims hold no folder) is granted exactly `cistore.job.<id>.report` to publish, so the broker refuses its `link` and
    `written` requests, and `serve` would refuse them too. Replies `{"ok":true}`, or a refusal when the report is not an object with `"v":1` and a `kind`, or is over 8 KB; a
    refused report leaves the last good one in place. This rests on the broker's grant, not on serve's list of issued
    tokens, which a restart empties.
  * `cistore.reports` (the monitor login only), `{"v":1}`: replies `{"ok":true,"reports":[{"job","kind","received_s","report"}]}`,
    the last report of each job received in the past 12 h, `received_s` seconds ago, `report` the object as sent.
  Replies carry a one-line reason when refused. `serve` logs the reasons, never a token, a key or a link.
* `token`: connects with the driver login, asks `serve` (10 s in all) and writes `{"token","ts_auth_key","broker"}` to
  `--out` with mode 0600 (`broker` is `[broker] url`, which the job must reach over the tailnet). The values go nowhere else: not stdout, not stderr. `--ttl` defaults to the 12 h maximum.

## Pod records

With `CISTORE_POD_RECORDS` (a folder, the one `pod-pool serve` writes its records to with `POD_POOL_RECORDS`) and `CISTORE_POD_RECORDS_FOLDER` (the bucket folder to keep them in, such as `ci-logs/pods`) in `serve`'s environment, `serve` looks at the folder every 10 seconds and, for each `<YYYYMMDD-HHMMSS>-<pod>.json` record file, adds the last report it holds for the job of the pod's name (as sent, 8 KB at most) and stores it at `FOLDER/<YYYY-MM>/<file name>`, then deletes the file. The two settings are set together or not at all. A record whose key already holds an object is not written again (a bucket with Object Lock keeps a version for each overwrite). A pod whose pool reason is "gone" but whose report says it was removing itself reads "idle". While the bucket does not answer the files stay and are tried again; one last pass runs at SIGTERM, within 5 seconds. A `.json` file that is not a record is logged once and left; `.record-*.tmp` files (a write in progress) are ignored. Stores run apart from the broker's subjects, so a bucket that hangs does not slow what `serve` answers. A record not yet stored when the machine is destroyed is lost.

## Client mode (a job's pod)

When `CISTORE_JOB_FILE` names a file that exists, `put` and `put-dir` run in client mode: no config or secrets file is read
and no bucket credential is used. The first call starts one session process (detached; `cistore session --job-file F` is
how, and is not called by hand). It joins the tailnet with Go `tsnet` (ephemeral node, the job file's one-use key, state in
`FILE.d/ts`), connects to the broker with the token and `_INBOX_<id>` inbox prefix, and serves later calls over a unix socket
`FILE.d/s`. Each file is uploaded through a link `serve` signs (`cistore.job.<id>.link`), then announced
(`cistore.job.<id>.written`, with the sha256 the session computed). `put --if-absent`, `put-dir --no-overwrite` and the
skipping of unchanged files need the bucket key and are refused or not done in this mode.

The socket's folder `FILE.d` is made 0700 beside the job file: only the user that owns the job file (root on a pod) can reach
the session, so tests that run as another user cannot use it. The folder holding the job file must not be writable by others.

`cistore end` is the job's last call: it ends the session, which removes the socket, the tailnet state and the job file. The
token's expiry is the hard stop (the session ends itself). A session that could not come up leaves the job file, so the next
call tries again. Limits: joining the tailnet and connecting 60 s, an upload 120 s; a failure is one line and exit 1.

`cistore report FILE` sends FILE through the same session as one report. FILE is one JSON object of at most 8 KB; anything
else is refused before a session starts. Send it about every `every_s` seconds. The envelope, the same for every sender:

```json
{"v":1,"kind":"dev","every_s":60,"body":{}}
```

`v` is the version (1), `kind` says what `body` holds, `every_s` is how often the sender reports (a reader treats a report
older than a few times that as lost). `cistore` reads `v` and `kind` only and passes the whole object on unread. Every job session keeps reconnecting after a refused login (a broker restart takes `serve`, which approves logins, down for
some seconds). A session of a report-only job also keeps retrying when its first connection fails: its Tailscale key is
spent by the first join, so a session that ended then could not start again. A session ends on `cistore end` or at its
token's expiry, never for being idle.

`cistore needs-you [--open-file F] -- COMMAND...` is for a dev pod's guard, run as root. It starts COMMAND, which is the work
user's `needs-you sync --bus-stdio` (the `dev-pod` guard runs it as that user), and answers the requests the command writes on
its output, one JSON line each (`{"subject","data"}`), through the job's session; each reply is a line on the command's input.
The session takes a `needsyou` request on its socket only from a caller the kernel says is root (`SO_PEERCRED`; on a system
that cannot say, it refuses), only as put, collect or confirm, and always under its own job: `needsyou.pod.<job>.<op>`. So the
work user, which has no job token and cannot open the session's folder, never has the broker. With `--open-file` the number
of questions in the last list the service took is kept in F. Exit 1 when the command fails or the service answered none of
its requests (`sync` itself exits 0 with the service out of reach).

Time limits: an upload and any other single call 120 s, a download 15 minutes.

Exit 0: done. Exit 1: the operation failed (refused request, hash mismatch, timeout). Exit 2: usage, config or a key
missing from the secrets files. Errors are one line and name what failed: never a key value, a response body or a
request's query string.
