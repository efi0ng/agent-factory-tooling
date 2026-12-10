PATCH
A dev pod idle with everything pushed is no longer kept by being looked at: the look at unpushed work that `dev-pod list` and `drop` run on it does not restart its idle clock. The session's own `git` still does. A pod already up keeps the guard it was given.
