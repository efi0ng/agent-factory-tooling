MINOR

`review run` and `review session` take `--asked-by` (`session`, `daemon` or `schedule`) and `--asked-for` (an issue or pull request), and send them with the machine's host name as the pod request's `origin`. When they release their lease, also after a failed or stopped run, they send `ran` (result, harness, model, model cost) and the `--trial` mark for the pod's record. Needs a `pod-pool` that keeps pod records (the fields are optional on the protocol).
