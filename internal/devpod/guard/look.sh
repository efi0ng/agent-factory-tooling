# Names what a session's repositories hold that exists nowhere else: uncommitted files, stashes, and commits that no
# remote-tracking branch contains (on any local branch, or a detached head), in every worktree of every repository given.
# Prints one line for each (a worktree's uncommitted files are one line that counts them), and exits 1 when there is any or when it could not look (a missing folder, a git failure).
# Only local git runs, as the user who runs this, and nothing is asked. The caller bounds the time: a look that ran out
# of it is not an exit 0.
#
# A repository must be a full clone: in a single-branch one, a branch pushed under another name leaves no remote-tracking
# branch to find.
GIT_TERMINAL_PROMPT=0 GIT_OPTIONAL_LOCKS=0
export GIT_TERMINAL_PROMPT GIT_OPTIONAL_LOCKS
nl='
'
IFS=$nl
set -f
found=0

note() { printf '%s\n' "$1"; found=1; }

# unseen DIR REV: how many commits REV (in DIR's repository) has that no remote-tracking branch contains; fails when git does.
unseen() { git -C "$1" rev-list --count "$2" --not --remotes 2>/dev/null </dev/null; }

# changes TREE: "N uncommitted file(s), +A -D" over TREE's tracked changes against HEAD and its untracked files that git
# does not ignore (a binary file counts as a file with no lines); says the count failed when git could not make it.
changes() {
  failed='uncommitted changes (git could not count them)'
  tracked=$(git -C "$1" diff --numstat HEAD 2>/dev/null </dev/null) || { printf '%s' "$failed"; return; }
  git -C "$1" ls-files --others --exclude-standard >/dev/null 2>&1 </dev/null || { printf '%s' "$failed"; return; }
  untracked=$(cd "$1" 2>/dev/null && git ls-files --others --exclude-standard -z 2>/dev/null </dev/null |
    xargs -0r -I{} git diff --no-index --numstat -- /dev/null {} 2>/dev/null) # xargs reads the names: no </dev/null here
  printf '%s\n%s\n' "$tracked" "$untracked" | awk -F'\t' 'NF >= 3 { n++; if ($1 != "-") a += $1; if ($2 != "-") d += $2 }
    END { printf "%d uncommitted file%s, +%d -%d", n, (n == 1 ? "" : "s"), a, d }'
}

look_tree() { # a worktree: uncommitted files (one line, named by the folder), a detached head's commits
  tree=$1
  status=$(git -C "$tree" status --porcelain 2>/dev/null </dev/null) || { note "$tree: git status failed"; return; }
  [ -z "$status" ] || note "${tree##*/}: $(changes "$tree")"
  git -C "$tree" symbolic-ref -q HEAD >/dev/null 2>&1 </dev/null
  case $? in
    0) ;; # on a branch: look_repo counts its commits
    1) n=$(unseen "$tree" HEAD) || { note "$tree: git could not read the detached head"; return; }
       [ "$n" = 0 ] || note "$tree: detached head with $n commit(s) on no remote branch" ;;
    *) note "$tree: git could not read HEAD" ;;
  esac
}

look_repo() {
  repo=$1
  [ -d "$repo" ] || { note "$repo: the folder is missing"; return; }
  trees=$(git -C "$repo" worktree list --porcelain 2>/dev/null </dev/null) || { note "$repo: git cannot read it"; return; }
  stashes=$(git -C "$repo" stash list 2>/dev/null </dev/null) || { note "$repo: git cannot list its stashes"; return; }
  [ -z "$stashes" ] || note "$repo: $(printf '%s\n' "$stashes" | wc -l | tr -d ' ') stash(es)"
  branches=$(git -C "$repo" for-each-ref --format='%(refname:short)' refs/heads 2>/dev/null </dev/null) || { note "$repo: git cannot list its branches"; return; }
  for branch in $branches; do
    n=$(unseen "$repo" "refs/heads/$branch") || { note "$repo: git could not read branch $branch"; continue; }
    [ "$n" = 0 ] || note "$repo: branch $branch has $n commit(s) on no remote branch"
  done
  tree= head= detached=0 prunable=0 bare=0
  for line in $trees; do
    case $line in
      "worktree "*) look_worktree; tree=${line#worktree } head= detached=0 prunable=0 bare=0 ;;
      "HEAD "*) head=${line#HEAD } ;;
      detached) detached=1 ;;
      bare) bare=1 ;;
      prunable*) prunable=1 ;;
    esac
  done
  look_worktree
}

# look_worktree: the one worktree collected so far (tree, head, detached, prunable, bare). A worktree whose folder is gone
# (git calls it prunable) has no status to read: only its recorded head counts, when it is a detached one (a branch's
# commits are counted with the branches).
look_worktree() {
  [ -n "$tree" ] && [ "$bare" = 0 ] || return 0
  if [ "$prunable" = 0 ]; then look_tree "$tree"; return; fi
  [ "$detached" = 1 ] || return 0
  n=$(unseen "$repo" "$head") || { note "$tree: git could not read the recorded head"; return; }
  [ "$n" = 0 ] || note "$tree: detached head (folder gone) with $n commit(s) on no remote branch"
}

# Every repository the caller names, then every other one under the home of whoever runs this (a session may clone more):
# not inside a hidden folder directly under the home (caches, harness state) or a node_modules.
for repo in "$@"; do look_repo "$repo"; done
if [ -n "$HOME" ] && [ -d "$HOME" ]; then
  for git_dir in $(find "$HOME" \( -path "$HOME/.*" -o -name node_modules \) -prune -o -type d -name .git -print -prune 2>/dev/null); do
    found_repo=${git_dir%/.git}
    listed=0
    for repo in "$@"; do [ "${repo%/}" = "$found_repo" ] && listed=1; done
    [ "$listed" = 1 ] || look_repo "$found_repo"
  done
fi
[ "$found" = 0 ]
