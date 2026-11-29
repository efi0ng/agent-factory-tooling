# map-check changelog

## 1.1.0

A card's `verified:` commit must now be an ancestor of HEAD (HEAD itself counts). A commit that exists but was amended or rebased away is refused with "<card>: verified <hash> is not on this branch (not an ancestor of HEAD)"; an unknown hash still gives "is not a commit".

## 1.0.0

First release from agent-factory-tooling: map-check v1.0.0, moved here from the shared skills repository. Commands, output and exit codes are unchanged; `--version` now prints `map-check v1.0.0 (agent-factory-tooling <suite version>)`.
