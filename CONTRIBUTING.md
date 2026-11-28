# Contributing

Turn the commit hooks on in every checkout before the first commit (see the README, "Commit checks"):

```
git config core.hooksPath .githooks
git config aft.denylist /path/to/denylist.txt
```

Do not bypass them with `--no-verify`.

Changes go in through a pull request. It needs the check workflow green and one approval from the repository owner; it is then merged with a merge commit.

## Change files

Each tool lives in `cmd/<tool>/`. A pull request that changes a tool's source, or the source of a package it imports, adds a file `changes/<tool>/<name>.md`: the first line is `MAJOR`, `MINOR` or `PATCH`, then the notes for whoever installs it. The check workflow hashes each tool's source (`internal/sourcehash`) at the pull request's merge-base and at its head, and names every tool whose hash differs, or that is new, and has no file added by the pull request. A change to a package several tools import names all of them. Do not edit `cmd/<tool>/version.go` or `cmd/<tool>/CHANGELOG.md`: the release does (neither counts as a source change). A new tool starts with `const Version = "0.0.0"` and a `CHANGELOG.md` holding only its title.

## Releases

A merge to `main` that brings change files makes a release (`.github/workflows/release.yml`, logic in `internal/release`). It raises each tool by the largest bump among its change files, writes `version.go`, moves the notes into the tool's `CHANGELOG.md` under the new version, deletes the change files, and commits and tags `v0.YYYYMMDD.N` (UTC date; N counts that day's releases from 0). The commit and tag are scanned for secrets and denylist terms, then pushed to `main` together by the release App. From the tag it builds every tool for each platform (`CGO_ENABLED=0`, `-trimpath`) and publishes a GitHub Release with the binaries and `manifest.json`. An existing tag or version is never released again. If the build or publish fails after the tag is pushed, `gh workflow run release.yml -f tag=<tag>` publishes that tag; it refuses a tag that already has a Release.
