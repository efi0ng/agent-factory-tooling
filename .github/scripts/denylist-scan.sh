#!/bin/sh
# denylist-scan.sh [--required] FILE...
# Fails when a FILE holds a term of the DENYLIST secret (one per line, case-insensitive plain text, # comments).
# The terms are secret, so a match names the file only, never the term or the line. Without the secret (a pull
# request from a fork) the scan is skipped with a warning, unless --required.
set -eu
required=false
if [ "${1:-}" = --required ]; then
  required=true
  shift
fi
terms="${RUNNER_TEMP:-/tmp}/denylist-terms.$$"
trap 'rm -f "$terms"' EXIT
printf '%s\n' "${DENYLIST:-}" | tr -d '\r' | grep -v '^[[:space:]]*#' | grep -v '^[[:space:]]*$' >"$terms" || true
if [ ! -s "$terms" ]; then
  if $required; then
    echo "::error::DENYLIST secret not available or empty: refusing"
    exit 1
  fi
  echo "::warning::DENYLIST secret not available: denylist scan skipped"
  exit 0
fi
status=0
hits=$(grep -ailF -f "$terms" "$@") || status=$?
case $status in
  0)
    for hit in $hits; do
      echo "::error::a denylist term is in $(basename "$hit")"
    done
    exit 1 ;;
  1) echo "denylist: no term in $# file(s)" ;;
  *) echo "::error::the denylist scan could not read its files"; exit 1 ;;
esac
