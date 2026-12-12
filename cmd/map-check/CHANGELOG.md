# map-check changelog

## 1.7.2

The Go module path is now github.com/efi0ng/efiongs-fomo and --version reports the suite as (efiongs-fomo <suite>), after the repository rename.

## 1.7.1

No change of behaviour: built with Go 1.27.5 and golang.org/x/net 0.64.0, which fix published vulnerabilities.

## 1.7.0

New `map-check message --rules FILE [--root DIR] (--file MSG | --commits REV... --branch BRANCH)`: judges commit messages against a project's rules, for a `commit-msg` hook (`--file`: the message about to be committed, with the staged changes, the checked-out branch, the author git would record and whether a merge is under way) and a `pre-push` hook (`--commits`: each listed commit from its own message, parents, author and diff; `REV...` is a `git log` revision list, for example `<sha> --not --remotes`, up to the next flag). Exit 0 clean, 1 refused, 2 could not run (a missing, unreadable or incomplete rules file, a missing map, a git failure). Each refusal prints `message: <rule>: <the line or file>` and, on the next line, `  fix: <a few words>`.

The rules file is TOML and holds the project's values; every key is required and an unknown key is an error: `issue_line` (regexp the last line of an agent's message must match), `issue_key` (regexp for one issue key), `closing_words`, `completes_words` (the closing words allowed for a key other than the plan's; may be empty), `plan_branch` (regexp on the branch, group 1 the plan's key), `card_checked_paths` (path prefixes a `Card-checked:` commit may change), `audit_branch_prefix`, `agent_author` (regexp on the author's email: who the issue-line rules bind) and `exempt_subject` (regexp on the first line: messages the tools write in a fixed form, exempt from the issue-line rule).

The rules: (a) `Card-checked:` and `Card-reviewed:` lines name exactly one existing card, as `docs/map/<card>.md` (a line of several words is refused here; `coupling`, `queue` and `cards` still read it as prose); (b) a commit with a `Card-checked:` line changes only `card_checked_paths`; (c) the last line matches `issue_line` (git's comment lines, trailing blank lines, CRLF and a `(cherry picked from commit ...)` line are skipped; not on an audit branch or for an exempt subject); (d) no closing word followed by an issue key, except a `completes_words` word naming a key other than the plan's; (e) no `Co-Authored-By` line; (f) `Card-reviewed:` only on a branch starting with `audit_branch_prefix`. A merge commit gets (a) and (f); an author not matching `agent_author` gets (a), (b) and (f). A merge is recognised from `git rev-parse --git-path MERGE_HEAD`, so a linked worktree works.

`check`, `coupling`, `cards` and `queue` are unchanged. The `message` command reads the map's card names with the same loader as the other commands.

## 1.6.1

`coupling`: a `Card-checked:` line names a card only when its value is one word. A line whose value has several words is prose (a message that wrapped so a line begins with the words) and is ignored: no error, and it covers no card. A one-word value that is no card is still an error. `Card-reviewed:` lines are read the same way.

## 1.6.0

`map-check` no longer reads a card's `verified:` line. `check` drops the rules that it must exist, appear once and name an ancestor commit; a card that still carries one passes, and `cards --json` no longer has the `verified` field.

`coupling`: a card under changed paths now also passes when a commit message in `<base>..HEAD` has a line `Card-checked: docs/map/<card>.md`, one card a line. The line counts only for an existing card whose `paths` the branch touches; a line naming a file that is no card is reported as an error (exit 1). A line in a commit already on the base does not count. The refusal text names the line instead of `verified:`.

A full review of a card is recorded in a commit message: a line `Card-reviewed: docs/map/<card>.md` says every claim of the card was checked against the code at that commit. `map-check` only reads these lines.

New `map-check queue [--root DIR] [--count N] [--json]`: the audit order. Cards with no `Card-reviewed:` line in HEAD's history come first, by the date the card was added (`git log --diff-filter=A`), oldest first, the name as tie-break; then the reviewed cards by the commit date of each card's newest `Card-reviewed:` line, oldest first. An edit of a card or a `Card-checked:` line never moves it; a line naming a card that no longer exists is ignored. `cards --json` gains `reviewed` (`{"commit", "date"}` or null).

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
