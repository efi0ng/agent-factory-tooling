MINOR
`pods.request` takes an optional field `refuse_if_full` (the protocol version stays 1): when no pod is idle or being rented and `max_pods` is reached, the pool answers "no pod" at once, renting nothing and queueing nothing. An idle pod is still granted, and below `max_pods` the pool rents and waits as before. A pool that predates the field ignores it and waits.
