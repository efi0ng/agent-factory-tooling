# pod-pool changelog

## 0.10.1

The Go module path is now github.com/efi0ng/efiongs-fomo and --version reports the suite as (efiongs-fomo <suite>), after the repository rename.

## 0.10.0

Every pod the pool rents leaves one record. With `POD_POOL_RECORDS` set to a folder, `pod-pool serve` writes a JSON file `<YYYYMMDD-HHMMSS ended UTC>-<pod>.json` there for each pod that ends (released, dropped, idle, at its cap, unclaimed, lease lapsed, not prepared, rental failed or gone), with its leases, costs, failed tries and the reason; the file is written by rename, off the request path, and holds no address, key or lease id. `pods.request` takes an optional `origin` (`by`, `machine`, `for`); `pods.release` takes optional `ran` (`result`, `harness`, `model`, `model_usd`) and `trial`. The protocol version stays 1, and a caller that sends none of these reads "unknown".

## 0.9.4

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a dismissal of a question whose source is out of reach clears it at once).

## 0.9.3

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question line carries an `asked` field).

## 0.9.2

No change in what it does: it is rebuilt because the needs-you service package it includes changed (a question is named by a key, not its title; protocol version 2).

## 0.9.1

No change in what it does: it is rebuilt because the needs-you service package it includes changed (an answer whose question went is kept and shown as not delivered).

## 0.9.0

`broker-config` also writes the logins of the needs-you service (`needsyou.json`, for `needs-you serve`) and of the owner's computers (`owner.json`, one shared login: send a computer's list, read the merged list, answer, collect). Both are `auth_users` of the callout. The CI account exports the needs-you subjects: the owner's account gets the owner's and each computer's, the job account the pods'. Every other login keeps its rights. New passwords each run, as before.

## 0.8.0

`broker-config`: the monitor login may call `cistore.reports` beside `pods.list`, and `serve` may answer it and the jobs' `cistore.job.*.report` subjects. Regenerate the broker config and restart the broker; move the pin (the version the box runs) before a settings file that names the new `cistore` keys.

## 0.7.1

Nothing changes for this tool: it shares the pool client and SSH packages, which gained a `List` call and a pod wrapper.

## 0.7.0

The pool rents CPU pods and dev pods, on RunPod only. Two optional tables in the pool file: `[cpu]` (`max_price_per_hour`, `disk_gb`, `flavours`, `vcpus`, `ram_gb`) and `[dev]` (`name_prefix`, `keep_free`, `cap_hours`, `image`, `registry_id`). With neither table nothing changes. `name_prefix` and `prefix` must not begin one another, and `keep_free` must be above 0 and below `max_pods`. An older pool refuses a file with these tables (unknown key), so install this binary before adding them. No new key line starts with `prefix`, `max_pods`, `lease_minutes`, `idle_minutes` or `backstop_minutes`.

`pods.request` takes the optional `cpu` (a CPU pod, rented as `cpu: {id, vcpuCount}` in place of a card, with no CUDA condition, at or under the CPU ceiling) and `kind` `dev`. An idle pod goes only to a request for its sort. A dev request is answered "no pod" with `full` at once when dev pods are at `max_pods` less `keep_free`, or the pool is at `max_pods`; a caller asking again in rounds finds the pod it started. A dev pod uses `dev.image` with `dev.registry_id` as the request's `registry`. A dev lease first runs `lease_minutes`, like any lease; the holder's first `pods.renew` confirms it and extends it, and the pod's marker, to the cap (the rental start plus `cap_hours`), and any later renew answers the same expiry and changes nothing (a renew whose marker write fails is an error and leaves the lease unconfirmed). A lease nobody confirms ends at the first expiry and its pod is removed, also after a restart: a caller that has gone leaves no pod running to the cap. A client must send that one renew after the grant. A dev pod is removed by the service at the cap (and by its own watchdog one minute after its lease marker goes), is never granted to a second request, is skipped by the idle backstop, and is removed when released. A dev rental that fails, or is under way when the service stops, keeps a record marked for removal (saved, so a restart finds it), so a pod the provider made is removed and never recorded as a dev pod found running. Removing a pod by name removes every pod of that name. A pool that predates the request fields grants a pod with a card to a dev or CPU request: a grant now carries `kind` and `cpu`, so a caller can check it got what it asked for.

`pods.release` takes `pod` (a dev pod's name) in place of `lease`: the pod is removed; any other name is refused. A reply to a failed removal says the pool tries again at the provider's next list. No new subject: the broker logins are unchanged.

`pods.list` gains `kind`, `address`, `port`, `user` and `host_key` on a dev pod (protocol stays 1). At every list of a provider that answers, a dev pod it lists with no record is recorded (address and price from the provider, its rental time from the provider), left running and listed, never granted; it is removed at the cap. `pod-pool sweep` never removes a dev pod; `list --provider` shows them with a third column `dev`.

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
