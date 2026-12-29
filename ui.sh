# How setup.sh and sandbox.sh look, which both read this in. It does nothing by itself.
#
# How it looks matches the copyroom command: marks and colour for people, plain text for programs.
bold= dim= blue= red= off= ok= bad= ask=
if [ -t 1 ] && [ "${TERM:-dumb}" != dumb ]; then
	ok='✓ ' bad='✗ ' ask='? '
	if [ -z "${NO_COLOR:-}" ]; then
		e=$(printf '\033[')
		bold=${e}1m dim=${e}2m blue="${e}38;5;69m" red="${e}38;5;167m" off=${e}0m
	fi
fi
say() { printf '  %s\n' "$*"; }
quiet() { say "$dim$*$off"; }
copy() { say "$blue$*$off"; }
did() { printf '%s\n' "$blue$ok$off$*"; }
failed() { printf '%s\n' "$red$bad$off$*" >&2; }

spin() {
	while :; do
		for f in ⠋ ⠙ ⠹ ⠸ ⠼ ⠴ ⠦ ⠧ ⠇ ⠏; do
			printf '\r%s %s' "$blue$f$off" "$1"
			sleep 0.1
		done
	done
}

# Runs something that has a lot to say, and shows that only if it fails.
work() {
	what=$1
	shift
	log=$(mktemp)
	spinner=
	if [ -n "$ok" ]; then
		spin "$what" &
		spinner=$!
	else
		echo "$what..."
	fi
	settle() {
		[ -n "$spinner" ] || return 0
		kill "$spinner" 2>/dev/null || true
		wait "$spinner" 2>/dev/null || true
		printf '\r\033[K'
	}
	trap 'settle; rm -f "$log"; exit 130' INT TERM
	if "$@" >"$log" 2>&1; then
		settle
		trap - INT TERM
		rm -f "$log"
		return
	fi
	settle
	trap - INT TERM
	failed "${what%%. *} didn't work:"
	echo >&2
	cat "$log" >&2
	rm -f "$log"
	exit 1
}
