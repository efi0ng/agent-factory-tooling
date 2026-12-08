MINOR
New optional config key `refuse_if_full` (default false): the request carries `refuse_if_full`, and a "no pod" answer is final at once (exit 3, "no pod" said, nothing leased) instead of the 60 s rounds until `wait_minutes`. Without the key nothing changes. It needs a `pod-pool` that knows the field; an older pool ignores it and the request waits its 60 s round.
