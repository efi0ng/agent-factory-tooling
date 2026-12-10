# Runs on a dev pod as root. The session is idle while no program the work user started runs, apart from the names in
# IGNORE (the harness, its servers, shells) and the look that `list` and `drop` run; any other program restarts the clock.
# Idle for IDLE_S with nothing unpushed (the look), it clears the lease marker, and the pod's watchdog removes the pod.
# Unpushed work, or a look that fails or runs out of time, leaves the pod.
#
# Its own look and status command run in turn with the idle check, never beside it, and both end within a time limit, with
# everything they started (timeout -k): so they never count as work. Each step decides the removal before it runs the status
# command or sends a report; the report is sent in the background, one at a time, through `cistore report` (CISTORE is its
# path; no CISTORE, or no job file, no report). The guard goes on after it clears the marker, and keeps reporting.
# Settings come from the environment: IDLE_S, WORK_USER, REPOS, IGNORE, IGNORE_CHILDREN (words), CISTORE and STATUS, and for
# tests DIR, TICK, PROC_DIR, WORK_UID, LOOK_S, STATUS_S, REPORT_S, KILL_S and the cadences.
DIR=${DIR:-/var/lib/pod-pool}
TICK=${TICK:-30}
PROC_DIR=${PROC_DIR:-/proc}
LOOK_S=${LOOK_S:-60}
LOOK=${LOOK:-$DIR/look.sh}
STATUS_S=${STATUS_S:-20}
REPORT_S=${REPORT_S:-45} # a report that takes longer is given up; the next one goes at the next minute
KILL_S=${KILL_S:-2}      # after its time, a command is killed this much later, with its children
REPORT_EVERY=${REPORT_EVERY:-60}
LOOK_IDLE_EVERY=${LOOK_IDLE_EVERY:-60}
LOOK_WORK_EVERY=${LOOK_WORK_EVERY:-300}
RDIR=${RDIR:-$DIR/dev-report} # root's: the job token, and what the guard keeps for its reports
REPORT_SH=${REPORT_SH:-$DIR/report.sh}
JOB_FILE=$RDIR/job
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
  busy=1 cpu_now= seen=0
  for status in "$PROC_DIR"/[0-9]*/status; do
    [ -r "$status" ] || continue
    name= state= uid=
    while read -r key value _; do
      case $key in Name:) name=$value ;; State:) state=$value ;; Uid:) uid=$value ;; esac
    done <"$status"
    seen=1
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
  [ "$seen" = 1 ] || return 0 # no process can be read at all: not "idle"
  return $busy
}

# look: runs the look at unpushed work as the work user; the exit status is the look's, what it printed is in $RDIR/look.out.
# 0: nothing is unpushed; 1: unpushed work (or a git failure the look names); anything else: it ran out of time or failed.
look() { as_work timeout -k "$KILL_S" "$LOOK_S" sh -c "$(cat "$LOOK")" look $REPOS >"$RDIR/look.out" 2>/dev/null </dev/null; }

# look_now: look and keep what it found: unpushed is true, false or null (it could not tell: never "pushed").
look_now() {
  look
  case $? in
    0) unpushed=false ;;
    1) unpushed=true ;;
    *) unpushed=null ;;
  esac
  last_look=$t
  if [ "$unpushed" = true ]; then head -c 4096 "$RDIR/look.out" | head -n 10 >"$RDIR/detail"; else : >"$RDIR/detail"; fi
  if [ -z "$working" ]; then idle_looked=1; fi
}

# run_status: the project's status command as the work user, within STATUS_S; its first line is kept when it succeeded.
run_status() {
  : >"$RDIR/status.out"
  [ -n "$STATUS" ] || return 0
  if as_work timeout -k "$KILL_S" "$STATUS_S" bash -c 'cd "$HOME" || exit 1; eval "$1"' status "$STATUS" >"$RDIR/status.raw" 2>/dev/null </dev/null; then
    head -c 4096 "$RDIR/status.raw" | head -n 1 >"$RDIR/status.out"
  fi
}

# report_running: the last report is still being sent (its deadline has not come).
report_running() { [ -f "$RDIR/busy" ] && [ "$(cat "$RDIR/busy" 2>/dev/null)" -gt "$t" ] 2>/dev/null; }

# report_step: every REPORT_EVERY seconds, build the report and send it in the background, never two at once and never
# waited for.
report_step() {
  if [ -z "$CISTORE" ] || [ ! -x "$CISTORE" ] || [ ! -f "$JOB_FILE" ]; then
    [ -n "$noted" ] || { echo "not reporting: no cistore or no job file"; noted=1; }
    return 0
  fi
  if [ -n "$last_report" ] && [ $((t - last_report)) -lt "$REPORT_EVERY" ]; then return 0; fi
  report_running && return 0
  last_report=$t
  run_status
  if [ -n "$working" ]; then state=working idle_for=0; else state=idle idle_for=$((t - last_busy)); fi
  goes_in=null
  if [ -z "$working" ] && [ "$unpushed" = false ]; then
    goes_in=$((IDLE_S - idle_for)); [ "$goes_in" -ge 0 ] || goes_in=0
  fi
  removing=false; [ -z "$cleared" ] || removing=true
  if ! OUT=$RDIR/report.json STATE=$state IDLE_FOR=$idle_for UNPUSHED=$unpushed GOES_IN=$goes_in REMOVING=$removing EVERY_S=$REPORT_EVERY \
    DETAIL_FILE=$RDIR/detail STATUS_FILE=$RDIR/status.out timeout -k "$KILL_S" 10 sh "$REPORT_SH" >/dev/null 2>&1 </dev/null; then
    [ -n "$noted_build" ] || { echo "not reporting: the report could not be built (jq missing?)"; noted_build=1; }
    return 0
  fi
  echo $((t + REPORT_S + 10)) >"$RDIR/busy"
  (CISTORE_JOB_FILE=$JOB_FILE timeout -k "$KILL_S" "$REPORT_S" "$CISTORE" report "$RDIR/report.json"; rm -f "$RDIR/busy") >/dev/null 2>&1 </dev/null &
}

# guard_step: one look at the session. The clock restarts at any work; the marker is cleared (once) after the whole idle
# time with a look, taken in that very step, that found nothing unpushed. The look runs every LOOK_IDLE_EVERY seconds while idle
# (at once when the session has just gone idle), every LOOK_WORK_EVERY while working.
guard_step() {
  t=$(now)
  [ -d "$RDIR" ] || (umask 077; mkdir -p "$RDIR")
  unpushed=${unpushed:-null}
  if work_active; then last_busy=$t working=1 idle_looked=; else working=; fi
  every=$LOOK_IDLE_EVERY; [ -z "$working" ] || every=$LOOK_WORK_EVERY
  due=
  if [ -z "$last_look" ] || [ $((t - last_look)) -ge "$every" ] || { [ -z "$working" ] && [ -z "$idle_looked" ]; }; then due=1; fi
  # The removal never rests on an older look: a harness saves files inside a program that is on the ignore list.
  if [ -z "$cleared" ] && [ -z "$working" ] && [ $((t - last_busy)) -ge "$IDLE_S" ]; then due=1; fi
  [ -z "$due" ] || look_now
  if [ -z "$cleared" ] && [ -z "$working" ] && [ $((t - last_busy)) -ge "$IDLE_S" ] && [ "$last_look" = "$t" ] && [ "$unpushed" = false ]; then
    rm -f "$MARKER"
    cleared=1
  fi
  report_step
}

main() {
  last_busy=$(now)
  cpu_before=
  cleared=
  while :; do
    guard_step
    nap "$TICK"
  done
}

[ -n "$GUARD_SOURCED" ] || main
