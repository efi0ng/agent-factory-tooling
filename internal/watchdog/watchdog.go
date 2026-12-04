// Package watchdog is what the pool puts on a pod: the start script that makes it reachable, the watchdog that removes
// it, and the commands that install the watchdog and write or clear a lease marker. The watchdog is a shell script
// with two separate processes, one for idle time and one for the age cap, so a dead idle loop still ends at the cap.
package watchdog

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Dir is where the watchdog and its marker live on the pod.
const Dir = "/var/lib/pod-pool"

//go:embed watchdog.sh
var script string

// Script is the watchdog with removeSelf (shell commands that remove the pod with what the pod's own environment
// holds, through pod_env) in place.
func Script(removeSelf string) string {
	return strings.Replace(script, "__REMOVE_SELF__", removeSelf, 1)
}

// InstallCommand writes the script from stdin and starts it, detached, with its limits.
func InstallCommand(idle, remaining time.Duration) string {
	env := fmt.Sprintf("IDLE_S=%d CAP_S=%d", int(idle.Seconds()), max(1, int(remaining.Seconds())))
	return fmt.Sprintf("mkdir -p %[1]s && cat > %[1]s/watchdog.sh && (%[2]s setsid nohup sh %[1]s/watchdog.sh >%[1]s/log 2>&1 </dev/null &)", Dir, env)
}

// MarkCommand writes the lease marker: the Unix time the lease ends. It is replaced whole, so the watchdog never reads half.
func MarkCommand(expires time.Time) string {
	return fmt.Sprintf("mkdir -p %[1]s && printf '%%s\n' %[2]s >%[1]s/lease.tmp && mv %[1]s/lease.tmp %[1]s/lease",
		Dir, strconv.FormatInt(expires.Unix(), 10))
}

// UnmarkCommand clears the lease marker: the pod counts as idle from then on.
func UnmarkCommand() string { return fmt.Sprintf("rm -f %s/lease", Dir) }

// KeysVariable is the environment variable that carries the SSH keys (base64, one per line) a pod lets in.
const KeysVariable = "POOL_SSH_KEYS_B64"

// installIfMissing installs curl, and the SSH server when asked, with apt only for what the image lacks: an image that
// holds them boots with no apt-get update, which is a download from a third party.
func installIfMissing(withSSHD bool) string {
	have, pkgs := "command -v curl >/dev/null 2>&1", "curl ca-certificates"
	if withSSHD {
		have, pkgs = "command -v sshd >/dev/null 2>&1 && "+have, "openssh-server "+pkgs
	}
	return "{ " + have + " || { apt-get update -qq && apt-get install -y -qq --no-install-recommends " + pkgs + "; }; }"
}

// Boot is the pod's start script. ownSSH is false for a provider that runs the SSH server and installs the keys itself.
// It leaves curl in place for the watchdog, and when it runs the SSH server it stays up (the container's main process).
// It installs only what the image lacks.
func Boot(ownSSH bool) string {
	if !ownSSH {
		return "export DEBIAN_FRONTEND=noninteractive; " + installIfMissing(false)
	}
	return `export DEBIAN_FRONTEND=noninteractive
` + installIfMissing(true) + ` \
  && mkdir -p /root/.ssh /run/sshd && echo "$` + KeysVariable + `" | base64 -d > /root/.ssh/authorized_keys \
  && chmod 600 /root/.ssh/authorized_keys && ssh-keygen -A \
  && /usr/sbin/sshd -o PasswordAuthentication=no -o PermitRootLogin=prohibit-password
exec sleep infinity`
}

// EncodeKeys is the value of KeysVariable for these public keys.
func EncodeKeys(keys []string) string {
	return base64.StdEncoding.EncodeToString([]byte(strings.Join(keys, "\n") + "\n"))
}
