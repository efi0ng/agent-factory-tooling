# soak-check changelog

## 0.1.4

The Go module path is now github.com/efi0ng/efiongs-fomo and --version reports the suite as (efiongs-fomo <suite>), after the repository rename.

## 0.1.3

No change of behaviour: built with Go 1.27.5 and golang.org/x/net 0.64.0, which fix published vulnerabilities.

## 0.1.2

No change in what `soak-check` does. It is rebuilt because the suite gained a dependency (tailscale.com, for cistore's client mode), which changes every tool's source hash.

## 0.1.1

The source hash now covers go.mod and go.sum, so a dependency bump makes a release; adding the modules pod-pool needs changes it. This tool's behaviour is unchanged.

## 0.1.0

First release: `soak-check` refuses a branch whose counted files changed since its merge base with the base ref unless a matching record, kept on a git ref, was made at a commit whose counted files are identical to the head's. Generic: the counted paths, the records' ref and glob, the fields a record must hold and the field naming its commit are all arguments. Exit 0: nothing counted changed, or a record covers the change. Exit 1: refused. Exit 2: usage or git error (a missing records ref is said in words).
