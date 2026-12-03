MINOR
`review` takes an optional `work_user`: the pod user that runs both harness passes, `report`, `test`, the triage fingerprint (`git status` in the clone) and the packing of the record; `setup`, `install` and `check` stay root. A review file without it behaves as before. An older `review` refuses a file that has it ("unknown key"), so move the pin before adding it.
