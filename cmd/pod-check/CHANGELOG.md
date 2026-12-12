# pod-check changelog

## 0.1.4

The Go module path is now github.com/efi0ng/efiongs-fomo and --version reports the suite as (efiongs-fomo <suite>), after the repository rename.

## 0.1.3

No change of behaviour: built with Go 1.27.5 and golang.org/x/net 0.64.0, which fix published vulnerabilities.

## 0.1.2

No change in what `pod-check` does. It is rebuilt because the suite gained a dependency (tailscale.com, for cistore's client mode), which changes every tool's source hash.

## 0.1.1

The source hash now covers go.mod and go.sum, so a dependency bump makes a release; adding the modules pod-pool needs changes it. This tool's behaviour is unchanged.

## 0.1.0

First release: `pod-check reading [--max-workers N]` measures how busy the host of a rented machine is and prints one JSON line: `host_cpus`, `load`, `free`, `workers`, `single_s`, `parallel_s`, `slowdown`. It only measures; the caller decides what is too busy. A static binary that needs nothing installed on the machine. Linux only (it reads `/proc` and the cgroup); elsewhere it exits 1 saying it cannot read the machine.
