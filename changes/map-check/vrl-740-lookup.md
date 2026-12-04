MINOR
Adds `map-check lookup [--root DIR] PATH...`: for each path, prints the cards whose `paths:` cover it (a directory also matches cards whose paths lie inside it), `no card`, or `excluded (map file|synced copy)` for paths coupling never asks a card for. Reads the cards fresh on every call; prints no card text. A path outside --root exits 2.
