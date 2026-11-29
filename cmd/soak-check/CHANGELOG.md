# soak-check changelog

## 0.1.0

First release: `soak-check` refuses a branch whose counted files changed since its merge base with the base ref unless a matching record, kept on a git ref, was made at a commit whose counted files are identical to the head's. Generic: the counted paths, the records' ref and glob, the fields a record must hold and the field naming its commit are all arguments. Exit 0: nothing counted changed, or a record covers the change. Exit 1: refused. Exit 2: usage or git error (a missing records ref is said in words).
