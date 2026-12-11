# Builds the pod's report for `cistore report` from what the guard knows, as the one JSON line
#   {"v":1,"kind":"dev","every_s":N,"body":{state, idle_s, unpushed, unpushed_detail, goes_in_s, removing, status}}
# and writes it to $OUT. jq makes every string, so the bytes of a file or branch name (or of the status line) can never break
# the JSON. Exits 1, writing nothing, when it cannot build one: no jq, or a report that stays over 8 KB without its detail and
# status.
# In the environment: OUT, STATE (working|idle), IDLE_FOR (seconds), UNPUSHED (true|false|null), DETAIL_FILE (one line each), GOES_IN
# (a number or null), REMOVING (true|false), EVERY_S; STATUS_FILE (optional: the status command's output, its first line).
MAX=8000
command -v jq >/dev/null 2>&1 || exit 1

# The status line goes in only as one JSON value of at most 4 KB.
status=null
if [ -s "${STATUS_FILE:-}" ]; then
  line=$(head -c 4096 "$STATUS_FILE" | head -n 1 | jq -sc 'if length == 1 then .[0] else empty end' 2>/dev/null)
  [ -z "$line" ] || status=$line
fi

# build SLIM: with SLIM 1 the detail and the status are left out.
build() {
  jq -nc --argjson slim "$1" --argjson idle_s "$IDLE_FOR" --argjson unpushed "$UNPUSHED" --argjson goes_in "$GOES_IN" \
    --argjson removing "$REMOVING" --argjson every "$EVERY_S" --argjson status "$status" --arg state "$STATE" --rawfile detail "$DETAIL_FILE" '
    {v: 1, kind: "dev", every_s: $every, body: {
      state: $state, idle_s: $idle_s, unpushed: $unpushed,
      unpushed_detail: (if $slim == 1 then [] else $detail | split("\n") | map(select(length > 0) | .[:200]) | .[:10] end),
      goes_in_s: $goes_in, removing: $removing,
      status: (if $slim == 1 then null else $status end)}}' >"$OUT.new" 2>/dev/null
}

fits() { [ -s "$OUT.new" ] && [ "$(wc -c <"$OUT.new")" -le "$MAX" ]; }
if build 0 && fits; then :; elif build 1 && fits; then :; else rm -f "$OUT.new"; exit 1; fi
mv "$OUT.new" "$OUT"
