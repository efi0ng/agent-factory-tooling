#!/bin/sh
# Tries commits in a throwaway repo with the hooks on. Each refusal must give its own message, so a
# refusal for the wrong reason fails. Uses a made-up denylist: no real terms. The fake secret is
# built at run time so that this file itself passes the secret scan. Not covered: the missing-gitleaks
# branch (it needs PATH tricks).
set -u
unset GIT_AUTHOR_NAME GIT_AUTHOR_EMAIL GIT_COMMITTER_NAME GIT_COMMITTER_EMAIL AFT_DENYLIST
root=$(cd "$(dirname "$0")/.." && pwd)
base=${TEMP:-${TMPDIR:-/tmp}}/opencode
mkdir -p "$base"
work=$(mktemp -d "$base/aft-hooks-test.XXXXXX") || exit 1
trap 'rm -rf "$work"' EXIT

printf '# made-up terms\r\nzorblax\n\nquuxnard\n' >"$work/denylist.txt"
printf '# only a comment\n\n' >"$work/comments.txt"
repo=$work/repo
git init -q "$repo"
mkdir "$repo/.githooks"
cp "$root"/.githooks/* "$repo/.githooks/"
cd "$repo" || exit 1
git config core.hooksPath .githooks
git config user.name tester
git config user.email 1234+tester@users.noreply.github.com
good=1234+tester@users.noreply.github.com

use_denylist() { git config aft.denylist "$work/denylist.txt"; }
use_denylist

fails=0
forbid=
# expect <refused|passed> <label> <expected text in output> <command...>
expect() {
	want=$1 label=$2 text=$3
	shift 3
	if out=$("$@" 2>&1); then got=passed; else got=refused; fi
	verdict=ok
	[ "$got" = "$want" ] || verdict=FAIL
	if [ -n "$text" ] && ! printf '%s\n' "$out" | grep -qF -- "$text"; then verdict=FAIL; fi
	if [ -n "$forbid" ] && printf '%s\n' "$out" | grep -qF -- "$forbid"; then verdict=FAIL; label="$label (OUTPUT LEAKED THE SECRET)"; fi
	[ "$verdict" = ok ] || fails=$((fails + 1))
	echo "[$verdict] $label: $got"
	printf '%s\n' "$out" | grep 'aft hook' | sed 's/^/        /'
}

# stage <file> <content>: unstage everything else, then stage this file.
stage() {
	git reset -q
	git clean -fdq -e .githooks
	printf '%s\n' "$2" >"$1"
	git add "$1"
}

tok=$(printf 'gh%s' "p_$(printf 'aB3dE5gH7jK9mN1pQ3sT5vW7yZ9bD1fH3jL5')")
stage secret.txt "token = \"$tok\""
forbid=$tok
expect refused "planted fake secret" "gitleaks found a secret" git commit -qm "add config"
forbid=

stage notes.txt "this mentions ZorBlax in a file"
expect refused "denylist word in a file" "staged file 'notes.txt' contains denylist term 'zorblax'" git commit -qm "add notes"

stage zorblax.txt "harmless"
expect refused "denylist word only in a file name" "file name 'zorblax.txt' contains denylist term 'zorblax'" git commit -qm "add file"

stage clean.txt "harmless"
expect refused "denylist word in the message" "commit message contains denylist term 'quuxnard'" git commit -qm "mention quuxnard here"
expect refused "non-noreply author email" "author email is not a users.noreply.github.com address" env GIT_AUTHOR_EMAIL=someone@example.com git commit -qm "add clean"
expect refused "non-noreply committer email" "committer email is not a users.noreply.github.com address" env GIT_COMMITTER_EMAIL=someone@example.com git commit -qm "add clean"
expect refused "denylist word in the author address" "author identity contains denylist term 'zorblax'" env GIT_AUTHOR_EMAIL=1+zorblax@users.noreply.github.com git commit -qm "add clean"
expect refused "denylist word in the committer address" "committer identity contains denylist term 'zorblax'" env GIT_COMMITTER_EMAIL=1+zorblax@users.noreply.github.com git commit -qm "add clean"

git config --unset aft.denylist
expect refused "denylist path unset" "no denylist: set" git commit -qm "add clean"
git config aft.denylist "$work/nonexistent.txt"
expect refused "denylist path missing" "denylist file is missing or unreadable" git commit -qm "add clean"
git config aft.denylist "$work/comments.txt"
expect refused "comment-only denylist" "denylist has no terms" git commit -qm "add clean"

git config --unset aft.denylist
stage notes.txt "this mentions zorblax in a file"
expect refused "AFT_DENYLIST env, term in a file" "staged file 'notes.txt' contains denylist term 'zorblax'" env AFT_DENYLIST="$work/denylist.txt" git commit -qm "add notes"
expect refused "AFT_DENYLIST env, missing file" "denylist file is missing or unreadable" env AFT_DENYLIST="$work/nonexistent.txt" git commit -qm "add notes"
use_denylist

stage clean.txt "harmless"
printf 'add clean\n\n# zorblax only in a comment line\n' >"$work/msg.txt"
expect passed "denylist word only in a message comment" "" git commit -q -F "$work/msg.txt"

stage clean2.txt "harmless"
expect passed "clean commit" "" git commit -qm "add clean two"

[ "$fails" -eq 0 ] && echo "all trials behave as stated" || echo "$fails check(s) failed"
[ "$fails" -eq 0 ]
