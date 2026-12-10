# pod-pool changelog

## 0.6.0

The pool goes on when a provider's list fails. A provider is down after two failed lists in a row, or a failed first list: the pool rents nothing from it, grants none of its idle pods and removes none of its pods, keeps its leased pods and records, and asks it again after 15, 30, 60, then every 120 s. Each list and each removal gets 10 s, and a provider answer cut off at that deadline now counts as a failure (before, a cut-off body read as an empty answer). With no provider answering, `serve` still starts and a request is refused "no pod" naming each. Every list that answers also removes the pool's pods that have no record, and a pod whose removal failed stays marked (kept across a restart), is never granted and is removed at the next answer.

`pods.list` gains the optional `failed_providers` (protocol stays 1), and `pod-pool list` prints each under the table. `pod-pool list --provider` prints every provider that answers, then fails naming those that did not.

## 0.5.2

No behaviour change of its own: it imports the job service package, whose `stop` now also stops a job left running by an earlier run of the service.

## 0.5.1

The reply to a request refused at once because the pool is full (`refuse_if_full`) carries `"full": true` next to `no_pod` (an optional field; protocol version stays 1). The "no pod within N s" answer of a request that waited does not. A consumer needs this tool and `review` released together: `review` with `refuse_if_full` now treats a "no pod" as final at once only when it carries `full`.

## 0.5.0

`broker-config` also writes the logins of the job service (`job-runner`): `jobs.json` for `job-runner serve`, in the account `CI` and allowed only its own bucket `jobs` and the four `jobs.` services; and `jobcaller.json` for the callers, in a new account `JOBCALLER` that imports only those four services. The agents' and the monitor's accounts get no `jobs.` subject, and the pool's, agents' and monitor's rights are unchanged. Every login's password is new on each run, as before: run `broker-config` and restart the broker and every service that uses a login.

`pods.request` takes an optional field `refuse_if_full` (the protocol version stays 1): when no pod is idle or being rented and `max_pods` is reached, the pool answers "no pod" at once, renting nothing and queueing nothing. An idle pod is still granted, and below `max_pods` the pool rents and waits as before. A pool that predates the field ignores it and waits.

## 0.4.1

Pods on Vast.ai are listed again: Vast.ai refuses its old list address (410 since 2026-12-07), so `sweep`, `list --provider`, the wait for a rented pod to start and the pool's own removal of idle pods all failed there. The list is now read from `/api/v1/instances/`, every page of it. No other call changed. Install the new binary and restart the pool.

## 0.4.0

`pods.release` takes an optional `remove`: the pod is removed through its provider instead of going idle, and leaves the pool before any waiting request can be granted it. The protocol version stays at 1 (an older pool ignores the field and idles the pod). `review` uses it when it stops a silent job.

## 0.3.0

`broker-config` also writes the settings for cistore's job broker: an account `CISTORE_JOBS`, a `serve` login (`serve.json`) and a `driver` login (`driver.json`) with their rights, and an auth callout whose issuer key it writes to `cistore-issuer.seed` (a new key each run, like the passwords). Every existing login (`pool`, `agent`, `monitor`) is an auth user of the callout: it keeps its rights and never goes through it. Run it again, restart the broker and give the pool its new `pool.json`; until `cistore serve` answers, a connection with an unknown login is refused after the callout times out.
The broker config gives `serve` the subject `cistore.lookup` and the driver the right to ask it; re-run `broker-config` and restart the broker.

No change in what `pod-pool` does beyond its existing change. It is rebuilt because the suite gained a dependency (tailscale.com, for cistore's client mode).

## 0.2.0

A `[[rental.providers]]` entry for "vast" takes an optional `launch_mode`: "ssh_direc" (the default; the create request is unchanged) or "args", which rents in entrypoint mode (the boot script as the image entrypoint's arguments, port 22 mapped, the pool's own sshd, as on RunPod). The start script now runs apt-get only for what the image lacks (sshd, curl), so an image that holds them boots with no download. An older pod-pool refuses a file with `launch_mode` ("unknown key"), so move the pin before adding it.

## 0.1.0

First release: `pod-pool` leases rented pods one holder at a time over NATS. `serve --config F` connects to a JetStream broker, owns a key-value bucket of pods and leases and answers `pods.request` (waits until a pod is granted or the wait limit passes), `pods.renew`, `pods.mine`, `pods.release` and `pods.list`; `list [--json]` prints the pods; `broker-config --config F --out DIR` writes a nats-server config with three accounts (the pool, agents, a read-only monitor) and their logins. It rents on RunPod (Secure Cloud) and Vast.ai with its own clients: the cheapest allowed card at or under `max_price_per_hour`, named with the config's prefix, and it removes only pods with that prefix. It reaches its pods over SSH in pure Go (a pod's host key is taken on first contact and a changed one is refused) and puts on each a watchdog that removes the pod, with the pod's own credentials, after `idle_minutes` without a lease and at `cap_hours` whatever else happens. `list --provider` reads the providers directly (no broker) and `sweep` removes every pod with the prefix through them. Every limit, name and provider key variable comes from the project's config file (`[rental]`); the file holds no key.
