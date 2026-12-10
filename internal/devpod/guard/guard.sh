# Runs on a dev pod as root. The session is idle while no program the work user started runs, apart from the names in
# IGNORE (the harness, its servers, shells); any other program restarts the clock. Idle for IDLE_S with nothing unpushed
# (the look), it clears the lease marker, and the pod's watchdog removes the pod. Unpushed work, or a look that fails or
# runs out of time, leaves the pod. Settings come from the environment: IDLE_S, WORK_USER, REPOS and IGNORE (words), and
# for tests DIR, TICK, PROC_DIR, WORK_UID and LOOK_S.
DIR=${DIR:-/var/lib/pod-pool}
TICK=${TICK:-30}
PROC_DIR=${PROC_DIR:-/proc}
LOOK_S=${LOOK_S:-60}
LOOK=${LOOK:-$DIR/look.sh}
WORK_UID=${WORK_UID:-$(id -u "$WORK_USER" 2>/dev/null)}
MARKER=$DIR/lease

now() { date +%s; }
nap() { sleep "$1"; }

# as_work COMMAND...: the command as the work user, with that user's home.
as_work() { __AS_WORK__; }

# work_active: a program of the work user runs. The process list is /proc, which every container has; a zombie is not
# running; the names are the kernel's (at most 15 characters).
work_active() {
  for status in "$PROC_DIR"/[0-9]*/status; do
    [ -r "$status" ] || continue
    name= state= uid=
    while read -r key value _; do
      case $key in Name:) name=$value ;; State:) state=$value ;; Uid:) uid=$value ;; esac
    done <"$status"
    [ "$uid" = "$WORK_UID" ] || continue
    case $state in Z*) continue ;; esac
    case " $IGNORE " in *" $name "*) continue ;; esac
    return 0
  done
  return 1
}

# look: exit 0 only when nothing is unpushed. Any other: unpushed work, or a look that failed or ran out of time.
look() { as_work timeout "$LOOK_S" sh -c "$(cat "$LOOK")" look $REPOS >/dev/null 2>&1; }

# guard_step looks once: the clock restarts at any work, and a full idle time with nothing unpushed clears the marker.
guard_step() {
  t=$(now)
  if work_active; then last_busy=$t; fi
  if [ $((t - last_busy)) -ge "$IDLE_S" ] && look; then cleared=1; rm -f "$MARKER"; fi
}

main() {
  last_busy=$(now)
  cleared=
  while [ -z "$cleared" ]; do
    guard_step
    [ -n "$cleared" ] || nap "$TICK"
  done
}

[ -n "$GUARD_SOURCED" ] || main
