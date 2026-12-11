# Agent image

A Dockerfile that adds three coding agents to a base image: Claude Code, PI (with the `pi-subagents` package) and OpenCode, each at a version you give. It also adds the Go toolchain, `jq`, `tmux` and a `python` name. The agents are installed so that the work user can update them without root, and each one's own updating is turned off.

## What the base must hold

* Linux on amd64, with `curl`, `ca-certificates`, `git`, `python3` and `sha256sum`.
* A Node and npm on the default PATH, and a second, newer Node that PI needs, in a folder of its own (`PI_NODE_DIR`; PI is started with it, and it is not put on anyone's PATH).
* A non-root work user with a home folder (`WORK_USER`), and an ssh server for the sessions. A login by ssh must read `/etc/environment` (the usual `pam_env`).
* No ssh host keys in any layer: the base makes them at boot.

## Build

Every argument is required. There are no defaults.

```
docker build \
  --build-arg BASE_IMAGE=<base image> \
  --build-arg WORK_USER=<user> \
  --build-arg PI_NODE_DIR=<folder holding bin/node of the newer Node> \
  --build-arg CLAUDE_CODE_VERSION=<npm version of @anthropic-ai/claude-code> \
  --build-arg PI_VERSION=<npm version of @earendil-works/pi-coding-agent> \
  --build-arg PI_SUBAGENTS_VERSION=<npm version of pi-subagents> \
  --build-arg OPENCODE_VERSION=<npm version of @opencode/cli (OpenCode 2)> \
  --build-arg GO_VERSION=<for example 1.27.4> \
  --build-arg GO_SHA256=<SHA-256 of go<version>.linux-amd64.tar.gz, from go.dev/dl> \
  -t <name> images/agent
```

Test it: `docker run --rm <name> bash /opt/agent-image/smoke.sh`. It runs as the work user with the default PATH and `/etc/environment` only, as a login by ssh sees them, and fails unless each agent prints its pinned version.

## What it holds

* The agents are npm packages in `/opt/agent-tools`, a folder the work user owns, with links in `/usr/local/bin`. `~/.npmrc` points npm there, so `npm install -g <package>@<version>` as the work user updates an agent in place, and the updated one is the one on the PATH. `pi` is a small script that runs PI with the newer Node.
* Updating is off by a file or a setting a login by ssh reads, because a Dockerfile `ENV` reaches neither a login nor a command run over ssh:
  * Claude Code: `DISABLE_AUTOUPDATER` in `/etc/claude-code/managed-settings.json`, which every session on the machine reads and a user cannot override.
  * PI: it never updates by itself, only tells of a newer version at start; `PI_SKIP_VERSION_CHECK=1` in `/etc/environment` (PAM gives it to a login) silences that.
  * OpenCode: `"autoupdate": false` in `~/.config/opencode/opencode.json`.
* `pi-subagents` is installed with `pi install` as the work user, the way PI loads it.
* The work user's home and the tools folder hold nothing that root owns, and no npm cache is kept.

## Do not publish the built image

Claude Code's licence gives no right to redistribute it, so a built image is for its builder's own use: keep the package private. This repository has no workflow that builds or pushes the image, so that no copy can come out public.
