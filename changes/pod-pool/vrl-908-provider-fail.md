MINOR

The pool goes on when a provider's list fails. A provider is down after two failed lists in a row, or a failed first list: the pool rents nothing from it, grants none of its idle pods and removes none of its pods, keeps its leased pods and records, and asks it again after 15, 30, 60, then every 120 s. Each list and each removal gets 10 s, and a provider answer cut off at that deadline now counts as a failure (before, a cut-off body read as an empty answer). With no provider answering, `serve` still starts and a request is refused "no pod" naming each. Every list that answers also removes the pool's pods that have no record, and a pod whose removal failed stays marked (kept across a restart), is never granted and is removed at the next answer.

`pods.list` gains the optional `failed_providers` (protocol stays 1), and `pod-pool list` prints each under the table. `pod-pool list --provider` prints every provider that answers, then fails naming those that did not.
