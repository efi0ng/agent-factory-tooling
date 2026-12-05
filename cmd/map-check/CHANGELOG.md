# map-check changelog

## 1.5.1

No change in what `map-check` does. It is rebuilt because the suite gained a dependency (tailscale.com, for cistore's client mode), which changes every tool's source hash.

## 1.5.0

Adds `map-check lookup [--root DIR] PATH...`: for each path, prints the cards whose `paths:` cover it (a directory also matches cards whose paths lie inside it), `no card`, or `excluded (map file|synced copy)` for paths coupling never asks a card for. Reads the cards fresh on every call; prints no card text. A path outside --root exits 2.

## 1.4.0

A card no longer needs `## Standing decisions`. One that has it still passes when it sits right before `## Gotchas`; anywhere else it fails with the usual "has the sections ..." message. Maps whose cards all have the section behave as before. Version floor for cards without it: 1.4.0.

## 1.3.0

`docs/map/map.toml` accepts a second optional section, `avoid`: `sections = ["avoid", "quality"]`. Switched on, every card must have `## Avoid` right after `## Gotchas` (before `## Removed`), whatever the order in `map.toml`; `## Quality` stays last. Off, a card with `## Avoid` fails with the usual "has the sections ..." message. Existing maps behave as before.

## 1.2.1

The source hash now covers go.mod and go.sum, so a dependency bump makes a release; adding the modules pod-pool needs changes it. This tool's behaviour is unchanged.

## 1.2.0

map-check: optional card sections, switched on per repository, and a check for empty sections.

- `docs/map/map.toml` is new and optional. Its one key is `sections = ["quality"]` (double-quoted names; `#` comments, blank lines and CRLF are allowed). No file, an empty file or `sections = []` means no optional sections, so existing maps behave as before.
- The first optional section is `Quality`. Switched on, every card must have the seven sections and then `## Quality`, after `## Removed`, whatever the order in `map.toml`. Off, a card with `## Quality` fails with the usual "has the sections ..." message.
- A bad `map.toml` is a `check` problem (exit 1): `map.toml: unknown section "<name>"`, `map.toml: section "<name>" appears twice`, `map.toml: unknown key "<key>"` or `map.toml: line <n> is not sections = [...]`. `cards --json` and `coupling` ignore the file.
- No section may be empty on any card, whatever the switch: blank lines and HTML comments count as empty, any other line (a `###` sub-heading included) is content. Message: `<card>: section <name> is empty`. A map with an empty section now fails `check`; fill it or take it out of the card.
- Other messages, exit codes, the `map: N problem(s)` line and the `cards --json` fields are unchanged.

## 1.1.0

A card's `verified:` commit must now be an ancestor of HEAD (HEAD itself counts). A commit that exists but was amended or rebased away is refused with "<card>: verified <hash> is not on this branch (not an ancestor of HEAD)"; an unknown hash still gives "is not a commit".

## 1.0.0

First release from agent-factory-tooling: map-check v1.0.0, moved here from the shared skills repository. Commands, output and exit codes are unchanged; `--version` now prints `map-check v1.0.0 (agent-factory-tooling <suite version>)`.
