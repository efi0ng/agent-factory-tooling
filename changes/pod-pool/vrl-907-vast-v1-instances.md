PATCH

Pods on Vast.ai are listed again: Vast.ai refuses its old list address (410 since 2026-12-07), so `sweep`, `list --provider`, the wait for a rented pod to start and the pool's own removal of idle pods all failed there. The list is now read from `/api/v1/instances/`, every page of it. No other call changed. Install the new binary and restart the pool.
