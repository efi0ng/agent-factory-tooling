#!/bin/bash
# The agent image's test: `docker run --rm <image> bash /opt/agent-image/smoke.sh`, as root. Every check runs as the work user in an
# empty environment with the default PATH and /etc/environment, which is what a login by ssh gets (a Dockerfile ENV is not there).
# Any FAIL line makes the exit status 1.
. /opt/agent-image/versions.env
home=$(getent passwd "$WORK_USER" | cut -d: -f6)
failed=0
login() {  # login "shell command": as the work user, as a login by ssh would see it
  setpriv --reuid="$WORK_USER" --regid="$WORK_USER" --init-groups \
    env -i HOME="$home" USER="$WORK_USER" PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    $(grep -E '^[A-Za-z_][A-Za-z0-9_]*=' /etc/environment) bash -c "$1"
}
check() {  # check "what" "shell command run as the work user"
  if login "$2" >/dev/null 2>&1; then echo "ok   $1"; else echo "FAIL $1: $2"; failed=1; fi
}
# First: npm makes its cache folder again as soon as a later check runs it.
check "no npm cache is kept" "[ ! -e ~/.npm ]"
check "claude is $CLAUDE_CODE_VERSION" "[ \"\$(claude --version | awk '{print \$1}')\" = $CLAUDE_CODE_VERSION ]"
check "pi is $PI_VERSION" "pi --version 2>&1 | grep -qF $PI_VERSION"
check "opencode is $OPENCODE_VERSION" "[ \"\$(opencode --version)\" = \"opencode v$OPENCODE_VERSION\" ]"
check "pi loads pi-subagents $PI_SUBAGENTS_VERSION" "grep -qF pi-subagents ~/.pi/agent/settings.json && [ \"\$(jq -r .version \$(find ~/.pi -path '*/node_modules/pi-subagents/package.json' | head -1))\" = $PI_SUBAGENTS_VERSION ]"
check "go is $GO_VERSION" "[ \"\$(go env GOVERSION)\" = go$GO_VERSION ]"
check "python, jq and tmux" "python --version && jq --version && tmux -V"
check "the work user can update each agent: npm's prefix is its own folder, and each name on the PATH leads into it" \
  "[ \"\$(npm prefix -g)\" = $TOOLS_DIR ] && [ -w $TOOLS_DIR/lib/node_modules ] && [ -O \"\$(readlink -f \$(command -v claude))\" ] && [ -O \"\$(readlink -f \$(command -v opencode))\" ] && [ -O \"\$(readlink -f $TOOLS_DIR/bin/pi)\" ] && [ \"\$(command -v pi)\" = /usr/local/bin/pi ]"
check "Claude Code's updater is off for a login (managed settings)" "jq -e '.env.DISABLE_AUTOUPDATER == \"1\"' /etc/claude-code/managed-settings.json"
check "PI's version notice is off for a login (/etc/environment)" "[ \"\$PI_SKIP_VERSION_CHECK\" = 1 ]"
check "sshd gives a login /etc/environment (PAM)" "grep -q '^session.*pam_env.so' /etc/pam.d/sshd"
check "OpenCode's updater is off (its config in the home)" "jq -e '.autoupdate == false' ~/.config/opencode/opencode.json"
check "nothing in the home is root's" "[ -z \"\$(find ~ ! -user $WORK_USER | head -1)\" ]"
check "no ssh host keys in the image" "! ls /etc/ssh/ssh_host_*"
exit $failed
