#!/bin/sh
# Tries five commits in a throwaway repo with the hooks on: four refused, one clean.
# It uses its own made-up denylist, so it holds no real terms. The fake secret is built at run
# time so that this file itself passes the secret scan.
set -u
unset GIT_AUTHOR_NAME GIT_AUTHOR_EMAIL GIT_COMMITTER_NAME GIT_COMMITTER_EMAIL
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/aft-hooks-test.XXXXXX") || exit 1
trap 'rm -rf "$work"' EXIT

printf '# made-up terms\r\nzorblax\n\nquuxnard\n' >"$work/denylist.txt"
repo=$work/repo
git init -q "$repo"
mkdir "$repo/.githooks"
cp "$root"/.githooks/* "$repo/.githooks/"
cd "$repo" || exit 1
git config core.hooksPath .githooks
git config aft.denylist "$work/denylist.txt"
git config user.name tester
git config user.email 1234+tester@users.noreply.github.com

fails=0
# expect <refused|passed> <label> <commit args...>: staged change is already made.
expect() {
	want=$1 label=$2
	shift 2
	if out=$("$@" 2>&1); then got=passed; else got=refused; fi
	if [ "$got" = "$want" ]; then verdict=ok; else verdict=FAIL; fails=$((fails + 1)); fi
	echo "[$verdict] $label: $got"
	printf '%s\n' "$out" | grep 'aft hook' | sed 's/^/        /'
}

tok=$(printf 'gh%s' "p_$(printf 'aB3dE5gH7jK9mN1pQ3sT5vW7yZ9bD1fH3jL5')")
echo "token = \"$tok\"" >secret.txt
git add secret.txt
expect refused "planted fake secret" git commit -qm "add config"
git rm -q --cached secret.txt; rm secret.txt

echo "this mentions ZorBlax in a file" >notes.txt
git add notes.txt
expect refused "denylist word in a file" git commit -qm "add notes"
git rm -q --cached notes.txt; rm notes.txt

echo "harmless" >clean.txt
git add clean.txt
expect refused "denylist word in the message" git commit -qm "mention quuxnard here"

expect refused "non-noreply author email" env GIT_AUTHOR_EMAIL=someone@example.com git commit -qm "add clean"

expect passed "clean commit" git commit -qm "add clean"

[ "$fails" -eq 0 ] && echo "all five behave as stated" || echo "$fails check(s) failed"
[ "$fails" -eq 0 ]
