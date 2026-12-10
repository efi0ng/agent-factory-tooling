MINOR
`broker-config`: the monitor login may call `cistore.reports` beside `pods.list`, and `serve` may answer it and the jobs' `cistore.job.*.report` subjects. Regenerate the broker config and restart the broker; move the pin (the version the box runs) before a settings file that names the new `cistore` keys.
