PATCH
The reply to a request refused at once because the pool is full (`refuse_if_full`) carries `"full": true` next to `no_pod` (an optional field; protocol version stays 1). The "no pod within N s" answer of a request that waited does not. A consumer needs this tool and `review` released together: `review` with `refuse_if_full` now treats a "no pod" as final at once only when it carries `full`.
