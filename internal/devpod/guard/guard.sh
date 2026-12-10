# Runs on a dev pod as root. The session is idle while no program the work user started runs, apart from the names in
# IGNORE (the harness, its servers, shells) and the look that `list` and `drop` run; any other program restarts the clock.
# Idle for IDLE_S with nothing unpushed (the look), it clears the lease marker, and the pod's watchdog removes the pod.
# Unpushed work, or a look that fails or runs out of time, leaves the pod. Settings come from the environment: IDLE_S,
# WORK_USER, REPOS, IGNORE and IGNORE_CHILDREN (words), and for tests DIR, TICK, PROC_DIR, WORK_UID and LOOK_S.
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

# children_cpu STAT-FILE: the CPU ticks the process's finished children used (cutime + cstime). The name field of
# /proc/PID/stat can hold spaces and brackets, so everything up to its last ")" is dropped first; the fields left start at
# the state.
children_cpu() {
  line=$(cat "$1" 2>/dev/null) || return 1
  set -- ${line##*) }
  [ -n "${15}" ] || return 1
  echo $((${14} + ${15}))
}

# in_look PID: the process is part of the look that `list` or `drop` runs over ssh, which is dev-pod's own and no work. Each
# ssh command is a login session of its own (the stat file's fourth field after the name), and the look's starts with its
# own name on the command line; a session's own git has the session's. Unsure is work.
in_look() {
  line=$(cat "$PROC_DIR/$1/stat" 2>/dev/null) || return 1
  set -- ${line##*) }
  [ -n "$4" ] && grep -q "__LOOK_NAME__" "$PROC_DIR/$4/cmdline" 2>/dev/null
}

# work_active: a program of the work user runs. The process list is /proc, which every container has; a zombie is not
# running; the names are the kernel's (at most 15 characters). A program on the ignore list is no work by itself, but a
# command it ran and waited for since the last look is: the CPU its finished children used has risen. A process that is
# new or gone is not a rise; nor is one of IGNORE_CHILDREN, a server that runs commands of its own with nobody working.
work_active() {
  busy=1 cpu_now=
  for status in "$PROC_DIR"/[0-9]*/status; do
    [ -r "$status" ] || continue
    name= state= uid=
    while read -r key value _; do
      case $key in Name:) name=$value ;; State:) state=$value ;; Uid:) uid=$value ;; esac
    done <"$status"
    [ "$uid" = "$WORK_UID" ] || continue
    case $state in Z*) continue ;; esac
    pid=${status%/status}; pid=${pid##*/}
    case " $IGNORE " in
      *" $name "*)
        case " $IGNORE_CHILDREN " in *" $name "*) continue ;; esac
        ticks=$(children_cpu "${status%status}stat") || continue
        cpu_now="$cpu_now$pid $ticks
"
        before=$(printf '%s' "$cpu_before" | sed -n "s/^$pid //p")
        if [ -n "$before" ] && [ "$ticks" -gt "$before" ]; then busy=0; fi
        ;;
      *) in_look "$pid" || busy=0 ;;
    esac
  done
  cpu_before=$cpu_now
  return $busy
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
  cpu_before=
  cleared=
  while [ -z "$cleared" ]; do
    guard_step
    [ -n "$cleared" ] || nap "$TICK"
  done
}

[ -n "$GUARD_SOURCED" ] || main
