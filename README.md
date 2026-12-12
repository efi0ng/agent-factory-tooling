# efiongs-fomo

Efiong's (Agentic Software) Factory Operation Model. MIT licensed.
An opinionated operating model for agentic software engineering.

## Releases

Each [release](https://github.com/efi0ng/agent-factory-tooling/releases) is tagged `v0.YYYYMMDD.N` and carries, for every tool, `<tool>-windows-amd64.exe`, `<tool>-linux-amd64` and `<tool>-darwin-arm64`, plus `manifest.json`: the suite version, each tool's own version, the hash of its source (`internal/sourcehash`) and each binary's file name and sha256. `<tool> --version` prints both versions, e.g. `map-check v1.0.0 (agent-factory-tooling v0.20261128.0)`. How a release is made: CONTRIBUTING.md.

## Commit checks

Every commit here is checked by two Git hooks in `.githooks/`, written in POSIX `sh` (Git for Windows and Linux both run them). A commit is refused when:

* [gitleaks](https://github.com/gitleaks/gitleaks) (8.30.1) finds a secret in the staged changes;
* a staged file's name or content, the commit message, or the author or committer identity contains a term from a denylist;
* the author or committer email is not a `users.noreply.github.com` address;
* the denylist file is missing or empty.

The denylist is a plain text file kept outside this repository: one term per line, matched case-insensitively as plain text, `#` starts a comment. Its path is never committed. Turn the hooks on in each checkout, before the first commit:

```
git config core.hooksPath .githooks
git config aft.denylist /path/to/denylist.txt
```

(`AFT_DENYLIST` in the environment works instead of `aft.denylist`.) `gitleaks` must be on `PATH`.

Do not bypass the hooks with `--no-verify`.

## Tests

`sh test/hooks_test.sh` makes a throwaway repository, turns the hooks on with a made-up denylist, and tries five commits: four that must be refused and one clean one that must pass. `sh test/denylist_scan_test.sh` checks the workflows' denylist scan (`.github/scripts/denylist-scan.sh`) with a made-up term.
