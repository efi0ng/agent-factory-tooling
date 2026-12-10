MINOR
An idle dev pod shown in Herdr is removed again: Herdr's core runs `git` every minute, and the guard read that as work, so the pod stayed until its age limit. New optional key `idle_ignore_children` in the project file: those of `idle_ignore` whose own finished commands are no work either (for Herdr: `["herdr-core", "hc"]`). Without it nothing changes.
