MINOR
`pods.release` takes an optional `remove`: the pod is removed through its provider instead of going idle, and leaves the pool before any waiting request can be granted it. The protocol version stays at 1 (an older pool ignores the field and idles the pod). `review` uses it when it stops a silent job.
