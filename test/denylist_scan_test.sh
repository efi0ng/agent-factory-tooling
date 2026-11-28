#!/bin/sh
# The denylist scan (.github/scripts/denylist-scan.sh) with a made-up term: a clean file passes, a hit fails naming the
# file, an unreadable file fails, a missing secret is skipped unless --required.
set -u
root=$(cd "$(dirname "$0")/.." && pwd)
base=${TEMP:-${TMPDIR:-/tmp}}/opencode
mkdir -p "$base"
work=$(mktemp -d "$base/aft-denylist-test.XXXXXX") || exit 1
trap 'rm -rf "$work"' EXIT
printf 'nothing here\n' >"$work/clean"
printf 'one ZorBlax\n' >"$work/dirty"
terms=$(printf '# made-up\r\nzorblax\n')
fails=0

expect() { # expect WANT_STATUS WANT_TEXT DENYLIST ARGS...
  want=$1 text=$2 list=$3
  shift 3
  out=$(DENYLIST=$list RUNNER_TEMP=$work sh "$root/.github/scripts/denylist-scan.sh" "$@" 2>&1)
  got=$?
  case $out in *"$text"*) found=yes ;; *) found=no ;; esac
  if [ "$got" -ne "$want" ] || [ $found = no ]; then
    echo "FAIL: $* -> $got: $out"
    fails=$((fails + 1))
  fi
}

expect 0 "no term in 1 file" "$terms" --required "$work/clean"
expect 1 "a denylist term is in dirty" "$terms" "$work/clean" "$work/dirty"
expect 1 "could not read" "$terms" "$work/missing"
expect 0 "scan skipped" "" "$work/dirty"
expect 1 "refusing" "" --required "$work/dirty"
if [ -n "$(ls "$work" | grep -v -e '^clean$' -e '^dirty$')" ]; then
  echo "FAIL: the scan left files behind"
  fails=$((fails + 1))
fi
[ $fails -eq 0 ] && echo "denylist scan tests: all passed"
exit $fails
