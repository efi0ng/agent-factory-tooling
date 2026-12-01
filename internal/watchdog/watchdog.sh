# Runs on a pod and ends it, with the pod's own credentials, when it has gone too long without a lease or has lived too
# long. Settings come from the environment: IDLE_S and CAP_S (seconds), and for tests DIR, TICK and PROC_ENV.
DIR=${DIR:-/var/lib/pod-pool}
TICK=${TICK:-15}
PROC_ENV=${PROC_ENV:-/proc/1/environ}
MARKER=$DIR/lease

now() { date +%s; }
nap() { sleep "$1"; }

# pod_env NAME: a variable of the container's first process. The provider puts the pod's own key and id there; an SSH
# login does not see them.
pod_env() { tr '\0' '\n' <"$PROC_ENV" | sed -n "s/^$1=//p"; }

# remove_self removes this pod and fails when the provider did not take the call, so the loops try again.
remove_self() {
__REMOVE_SELF__
}

# A lease marker holds the Unix time its lease ends. A missing, unreadable or expired one means no lease.
leased() {
  expires=
  read -r expires 2>/dev/null <"$MARKER"
  case $expires in '' | *[!0-9]*) return 1 ;; esac
  [ "$expires" -gt "$(now)" ]
}

# idle_step looks once: a lease keeps the pod busy, and idle time past IDLE_S removes it.
idle_step() {
  t=$(now)
  if leased; then last_busy=$t; fi
  if [ $((t - last_busy)) -ge "$IDLE_S" ] && remove_self; then removed=1; fi
}

# cap_step looks once: the pod's age past CAP_S removes it, whatever the idle loop does.
cap_step() {
  if [ $(($(now) - started)) -ge "$CAP_S" ] && remove_self; then removed=1; fi
}

loop() { # loop STEP: the step until it removes the pod
  removed=
  while [ -z "$removed" ]; do
    "$1"
    [ -n "$removed" ] || nap "$TICK"
  done
}

main() {
  started=$(now)
  last_busy=$started
  mkdir -p "$DIR"
  (loop idle_step) &
  idle=$!
  (loop cap_step) &
  echo "watchdog: idle loop $idle, cap loop $!"
  wait
}

[ -n "$WATCHDOG_SOURCED" ] || main
