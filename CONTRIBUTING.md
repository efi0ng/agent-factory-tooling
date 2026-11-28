# Contributing

Turn the commit hooks on in every checkout before the first commit (see the README, "Commit checks"):

```
git config core.hooksPath .githooks
git config aft.denylist /path/to/denylist.txt
```

Do not bypass them with `--no-verify`.

Changes go in through a pull request. It needs the check workflow green and one approval from the repository owner; it is then merged with a merge commit. Change files for releases come later.
