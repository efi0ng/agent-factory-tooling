MINOR
With no `git.record_ref`, `review` writes a run's record to a local folder (`record_dir`, as `<record_dir>/<run id>/`, the layout a push puts under `<record_folder>/<run id>/`) and pushes nothing. `record_ref` with `record_folder` still pushes as before; giving both forms is an error. `record_dir` is a new key: an older `review` refuses it ("unknown key"), so move the pin before adding it.
