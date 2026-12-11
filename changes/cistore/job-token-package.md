PATCH
No change of behaviour: the token request moved to `internal/jobtoken`, which `dev-pod up` also uses.
`serve` sets its clock before it answers anything, so its tests no longer race.
