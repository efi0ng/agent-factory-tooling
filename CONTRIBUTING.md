# Contributing

Turn the commit hooks on in every checkout before the first commit (see the README, "Commit checks"):

```
git config core.hooksPath .githooks
git config aft.denylist /path/to/denylist.txt
```

Do not bypass them with `--no-verify`.

Changes go in through a pull request. It needs the check workflow green and one approval from the repository owner; it is then merged with a merge commit.

## Change files

Each tool lives in `cmd/<tool>/`. A pull request that changes a tool's source, or the source of a package it imports, adds a file `changes/<tool>/<name>.md`: the first line is `MAJOR`, `MINOR` or `PATCH`, then the notes for whoever installs it. The check workflow hashes each tool's source (`internal/sourcehash`) at the pull request's merge-base and at its head, and names every tool whose hash differs, or that is new, and has no file added by the pull request. A change to a package several tools import names all of them. Raise `Version` in `cmd/<tool>/version.go` and add a line to `cmd/<tool>/CHANGELOG.md` in the same pull request; neither counts as a source change.
