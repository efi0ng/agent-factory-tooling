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
cistore presign put|get KEY --ttl DURATION
cistore wait KEY --timeout SECONDS
cistore serve
cistore token --kind KIND --job ID --out FILE [--ttl DURATION]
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

* `put`: uploads one regular file (a link is refused) and stores its sha256 as the object's user metadata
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
* `presign`: prints a URL for one GET or PUT, valid for `--ttl` (`15m`, at most `168h`). The URL is the output; errors
  never print one.
* `wait`: exits 0 with `found KEY` when the key exists, 1 when `--timeout` seconds pass. It polls with HEAD at most once
  every 10 s inside the process.

* `serve`: the job broker, run beside the nats-server `pod-pool broker-config` configures, as the bucket's only holder of
  the key on that side. It makes an Ed25519 key at start (state is in memory only; a restart ends every token) and
  answers on the broker:
  * `cistore.token.request` (drivers only), `{"kind","job","ttl_s"}`: replies `{"ok":true,"token","ts_auth_key"}`. The
    token holds the job id, the kind, the write folder and an expiry of at most 12 h (the default). The key is a
    single-use, ephemeral, pre-approved Tailscale auth key for `pod_tag`, expiring with the token. Refused: an id outside
    `[a-z0-9-]` (1 to 64), a kind not in `kinds`, a folder that already holds objects, a second token for an id within
    12 h.
  * the broker's auth callout: a connection whose token is signed by this `serve` and not expired becomes a user that
    may publish `cistore.job.<id>.>` and subscribe `_INBOX_<id>.>` (so a client sets `nats.CustomInboxPrefix("_INBOX_<id>")`)
    until the token expires. Everything else is refused.
  * `cistore.job.<id>.link`, `{"key"}`: replies `{"ok":true,"url"}`, a put link for that one object, valid 15 minutes,
    only for a key under the job's folder made of `A-Za-z0-9 ._-+=,@~` and `/` (no empty, `.` or `..` part, no `%`).
  * `cistore.job.<id>.written`, `{"key","sha256","size"}`: re-published, for a key inside that job's own folder only, as
    `cistore.written.<key>` with the same body. In the subject `/` becomes `.` and every other byte but `A-Za-z0-9_-`
    becomes `%XX`, so a name can never add a token or a wildcard: `ci/runs/j1/result.json` is
    `cistore.written.ci.runs.j1.result%2Ejson`. Subscribe to a folder with `cistore.written.ci.runs.j1.>`; decode a token
    with a percent-decode.
  Replies carry a one-line reason when refused. `serve` logs the reasons, never a token, a key or a link.
* `token`: connects with the driver login, asks `serve` (10 s in all) and writes `{"token","ts_auth_key"}` to `--out`
  with mode 0600. The values go nowhere else: not stdout, not stderr. `--ttl` defaults to the 12 h maximum.

Time limits: an upload and any other single call 120 s, a download 15 minutes.

Exit 0: done. Exit 1: the operation failed (refused request, hash mismatch, timeout). Exit 2: usage, config or a key
missing from the secrets files. Errors are one line and name what failed: never a key value, a response body or a
request's query string.
