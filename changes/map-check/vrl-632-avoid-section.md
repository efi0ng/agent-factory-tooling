MINOR
`docs/map/map.toml` accepts a second optional section, `avoid`: `sections = ["avoid", "quality"]`. Switched on, every card must have `## Avoid` right after `## Gotchas` (before `## Removed`), whatever the order in `map.toml`; `## Quality` stays last. Off, a card with `## Avoid` fails with the usual "has the sections ..." message. Existing maps behave as before.
