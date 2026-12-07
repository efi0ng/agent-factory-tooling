MINOR
`map-check` no longer reads a card's `verified:` line. `check` drops the rules that it must exist, appear once and name an ancestor commit; a card that still carries one passes, and `cards --json` no longer has the `verified` field.

`coupling`: a card under changed paths now also passes when a commit message in `<base>..HEAD` has a line `Card-checked: docs/map/<card>.md`, one card a line. The line counts only for an existing card whose `paths` the branch touches; a line naming a file that is no card is reported as an error (exit 1). A line in a commit already on the base does not count. The refusal text names the line instead of `verified:`.

A full review of a card is recorded in a commit message: a line `Card-reviewed: docs/map/<card>.md` says every claim of the card was checked against the code at that commit. `map-check` only reads these lines.

New `map-check queue [--root DIR] [--count N] [--json]`: the audit order. Cards with no `Card-reviewed:` line in HEAD's history come first, by the date the card was added (`git log --diff-filter=A`), oldest first, the name as tie-break; then the reviewed cards by the commit date of each card's newest `Card-reviewed:` line, oldest first. An edit of a card or a `Card-checked:` line never moves it; a line naming a card that no longer exists is ignored. `cards --json` gains `reviewed` (`{"commit", "date"}` or null).
