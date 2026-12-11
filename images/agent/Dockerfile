# An agent image: a base image plus three coding agents (Claude Code, PI with pi-subagents, OpenCode) at pinned versions, the Go
# toolchain, jq and a `python` name. Every input is a build argument and none has a default; build command: README.md.
ARG BASE_IMAGE
FROM ${BASE_IMAGE}

ARG WORK_USER
ARG PI_NODE_DIR
ARG CLAUDE_CODE_VERSION
ARG PI_VERSION
ARG PI_SUBAGENTS_VERSION
ARG OPENCODE_VERSION
ARG GO_VERSION
ARG GO_SHA256
ENV DEBIAN_FRONTEND=noninteractive

# Where the agents live: a folder the work user owns, so it can update them without root (`npm install -g <package>@<version>`).
# Its ~/.npmrc points npm there. Links in /usr/local/bin put them on the default PATH, which a login by ssh gets and a Dockerfile
# ENV does not.
ARG TOOLS_DIR=/opt/agent-tools

# jq, tmux (it keeps a session alive when its ssh login ends), and Go from go.dev, checked against its SHA-256. apt's lists stay as the base left them; only its downloaded packages go.
RUN set -eux; \
    apt-get update -qq; \
    apt-get install -y -qq --no-install-recommends jq tmux; \
    apt-get clean; \
    ln -sf "$(command -v python3)" /usr/local/bin/python; \
    curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz" -o /tmp/go.tar.gz; \
    echo "${GO_SHA256}  /tmp/go.tar.gz" | sha256sum -c -; \
    tar -xzf /tmp/go.tar.gz -C /usr/local; \
    rm /tmp/go.tar.gz; \
    ln -sf /usr/local/go/bin/go /usr/local/go/bin/gofmt /usr/local/bin/; \
    mkdir -p "${TOOLS_DIR}"; chown "${WORK_USER}:" "${TOOLS_DIR}"

# The agents, installed as the work user so that nothing in its home or in the tools folder is root's. PI needs the newer Node
# (its folder is PI_NODE_DIR); it is on the PATH of this step only, and `pi` below runs with it without putting it on anyone's PATH.
# Each agent's own updating is switched off in the next step; `pi install` takes the pinned pi-subagents the way PI loads it.
USER ${WORK_USER}
RUN set -eux; \
    export HOME="$(getent passwd "${WORK_USER}" | cut -d: -f6)"; \
    export PATH="${PI_NODE_DIR}/bin:${TOOLS_DIR}/bin:${PATH}"; \
    mkdir -p "$HOME/.config/opencode"; \
    echo "prefix=${TOOLS_DIR}" > "$HOME/.npmrc"; \
    echo '{"$schema": "https://opencode.ai/config.json", "autoupdate": false}' > "$HOME/.config/opencode/opencode.json"; \
    npm install -g --no-fund --no-audit \
      "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
      "@earendil-works/pi-coding-agent@${PI_VERSION}" \
      "@opencode/cli@${OPENCODE_VERSION}"; \
    pi install "npm:pi-subagents@${PI_SUBAGENTS_VERSION}"; \
    npm cache clean --force; \
    rm -rf "$HOME/.npm" /tmp/*
USER root

# Claude Code: a managed settings file (read by every session on the machine, which the user cannot override) turns its updater
# off. PI only tells of a newer version at start, and never updates by itself; the notice is switched off by an environment
# variable in /etc/environment, which PAM gives a login by ssh. OpenCode: `autoupdate` is false in the config written above.
RUN set -eux; \
    mkdir -p /etc/claude-code; \
    printf '{"env": {"DISABLE_AUTOUPDATER": "1"}}\n' > /etc/claude-code/managed-settings.json; \
    echo 'PI_SKIP_VERSION_CHECK=1' >> /etc/environment; \
    ln -sf "${TOOLS_DIR}/bin/claude" "${TOOLS_DIR}/bin/opencode" /usr/local/bin/; \
    printf '#!/bin/sh\nexec "%s/bin/node" "$(readlink -f "%s/bin/pi")" "$@"\n' "${PI_NODE_DIR}" "${TOOLS_DIR}" > /usr/local/bin/pi; \
    chmod 755 /usr/local/bin/pi

COPY smoke.sh /opt/agent-image/smoke.sh
RUN printf 'WORK_USER=%s\nTOOLS_DIR=%s\nCLAUDE_CODE_VERSION=%s\nPI_VERSION=%s\nPI_SUBAGENTS_VERSION=%s\nOPENCODE_VERSION=%s\nGO_VERSION=%s\n' \
      "${WORK_USER}" "${TOOLS_DIR}" "${CLAUDE_CODE_VERSION}" "${PI_VERSION}" "${PI_SUBAGENTS_VERSION}" "${OPENCODE_VERSION}" "${GO_VERSION}" \
      > /opt/agent-image/versions.env
