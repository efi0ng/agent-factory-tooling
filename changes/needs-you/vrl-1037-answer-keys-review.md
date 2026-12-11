MINOR
An answer is typed into its session with its key in front (`VRL-989-rules: Drop them`), so an agent with several open questions knows which one it answers; the tool clears that question itself, as before. A question from a session that shares its folder with another (it only goes to its tab) can now be dismissed: the list carries a new `asked` field on an agent's own questions (a pull request, a blocked terminal and a question box are not). Install the new `needs-you` on the service as well as the computers, or that field is dropped on the way.

* OpenCode 2.x sessions are read whole once, then by their newest 200 messages only (one call a tick instead of up to ten); the 2000-message limit is gone. A restart of `watch` reads a session whole again once.
