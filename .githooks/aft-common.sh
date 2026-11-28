# Shared by pre-commit and commit-msg. POSIX sh; sourced, never run.
# Refusals name the file and the matching term, never the matching line.

die() {
	echo "aft hook: refused: $*" >&2
	exit 1
}

# Writes a cleaned copy of the denylist (no comments, blanks or CR) to $1.
# The path comes from the local git config aft.denylist or $AFT_DENYLIST, never from a committed default.
load_denylist() {
	src=${AFT_DENYLIST:-$(git config --get aft.denylist)}
	[ -n "$src" ] || die "no denylist: set 'git config aft.denylist <path>' (or AFT_DENYLIST) in this checkout"
	[ -r "$src" ] || die "denylist file is missing or unreadable"
	tr -d '\r' <"$src" | grep -v '^[[:space:]]*#' | grep -v '^[[:space:]]*$' >"$1"
	[ -s "$1" ] || die "denylist has no terms"
}

# check_text <label> <file>: refuse when the file contains a term.
check_text() {
	while IFS= read -r term; do
		if grep -aiqF -e "$term" "$2"; then
			die "$1 contains denylist term '$term'"
		fi
	done <"$AFT_TERMS"
}

# check_ident <label> <GIT_*_IDENT value>: noreply address, no denylist term.
check_ident() {
	email=$(printf '%s' "$2" | sed -n 's/.*<\(.*\)>.*/\1/p')
	case $email in
	*@users.noreply.github.com) ;;
	*) die "$1 email is not a users.noreply.github.com address" ;;
	esac
	printf '%s\n' "$2" >"$AFT_TMP/ident"
	check_text "$1 identity" "$AFT_TMP/ident"
}

AFT_TMP=$(mktemp -d) || exit 1
AFT_TERMS=$AFT_TMP/terms
trap 'rm -rf "$AFT_TMP"' EXIT
load_denylist "$AFT_TERMS"
