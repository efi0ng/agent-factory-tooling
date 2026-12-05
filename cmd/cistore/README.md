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

Time limits: an upload and any other single call 120 s, a download 15 minutes.

Exit 0: done. Exit 1: the operation failed (refused request, hash mismatch, timeout). Exit 2: usage, config or a key
missing from the secrets files. Errors are one line and name what failed: never a key value, a response body or a
request's query string.
