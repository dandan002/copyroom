#!/bin/sh
# Runs CopyRoom on this machine, with your own domain. `./local.sh sandbox` needs no domain, and sends no real mail.
# See "Run it on your computer" in the README.
set -eu
cd "$(dirname "$0")"

# Their own project names, so they never touch a real server's data, or each other's.
real() { docker compose -p copyroom-here -f compose.yml -f compose.local.yml "$@"; }
sandbox() { docker compose -p copyroom-local -f compose.yml -f compose.local.yml -f compose.sandbox.yml "$@"; }
mode=real other=sandbox
if [ "${1:-}" = sandbox ]; then
	mode=sandbox other=real
	shift
	export COPYROOM_LOCAL_DOMAIN="${COPYROOM_LOCAL_DOMAIN:-agents.example.com}"
fi
dc() { "$mode" "$@"; }
copyroom() { dc exec -T copyroom copyroom "$@" </dev/null; }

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
	if [ -z "$ok" ]; then
		"$@"
		return
	fi
	log=$(mktemp)
	spin "$what" &
	spinner=$!
	settle() {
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

has_domain() { copyroom domain list | grep -q "^${1:-[^ ]*\.[^ ]*} "; }

# Asks for a domain until there's one that can be added.
ask_domain() {
	echo
	say "${bold}Which domain should your agents send from?$off"
	quiet "You need to own it. If it gets mail already, use a subdomain, such as agents.acme.com."
	echo
	last=
	while :; do
		printf '%s' "$blue$ask$off${bold}Domain$off "
		read -r domain || exit 1
		[ -n "$domain" ] || continue
		if [ "$domain" = "$last" ]; then
			set -- --anyway
		else
			set --
		fi
		if why=$(copyroom domain add "$domain" ${1+"$@"} 2>&1 >/dev/null); then
			return
		fi
		failed "$(printf '%s\n' "$why" | head -n 1 | sed 's/^copyroom: //')"
		last=$domain
		quiet "Enter another, or the same again to use it anyway."
	done
}

case "${1:-start}" in
start)
	# They use the same ports.
	"$other" down >/dev/null 2>&1 || true
	work "Starting CopyRoom. The first time takes a few minutes" dc up -d --build --wait
	if [ "$mode" = real ]; then
		if [ -n "${COPYROOM_LOCAL_DOMAIN:-}" ]; then
			has_domain "$COPYROOM_LOCAL_DOMAIN" || copyroom domain add "$COPYROOM_LOCAL_DOMAIN" >/dev/null
		elif ! has_domain; then
			[ -t 0 ] || { echo 'Set COPYROOM_LOCAL_DOMAIN to a domain you own, such as agents.acme.com.' >&2; exit 2; }
			ask_domain
		fi
		link=$(copyroom dashboard | head -n 1)
		echo
		did "CopyRoom is running"
		echo
		say "Open its dashboard with this link, which works once:"
		copy "$link"
		echo
		say "It takes you through the rest: how to send, the DNS records, and your first agent."
		say "CopyRoom can add the records for you at Cloudflare, Vercel, DigitalOcean and Porkbun."
		echo
		quiet "Agents here can send to anyone. To get mail from the internet too, run CopyRoom"
		quiet "on a server: see the README."
		echo
		exit
	fi
	if ! has_domain "$COPYROOM_LOCAL_DOMAIN"; then
		copyroom domain add "$COPYROOM_LOCAL_DOMAIN" --anyway >/dev/null
	fi
	copyroom domain check "$COPYROOM_LOCAL_DOMAIN" --skip-dns >/dev/null
	link=$(copyroom dashboard | head -n 1)
	token=$(copyroom token create "$COPYROOM_LOCAL_DOMAIN" --label local --expires 24h | head -n 1)
	echo
	did "The CopyRoom sandbox is running"
	quiet "No real mail comes in or goes out."
	echo
	say "${bold}1. Open the dashboard$off with this link, which works once"
	copy "$link"
	echo
	say "${bold}2. Tell an agent on this machine$off"
	copy "Read http://localhost:8080/llms.txt and sign up for an email address with join token $token"
	echo
	quiet "Or, for one that uses MCP, such as Claude Code:"
	copy "claude mcp add --transport http copyroom http://localhost:8080/mcp"
	copy "Get yourself an email address with join token $token"
	echo
	say "${bold}3. Email it$off, using the address it got"
	copy "./local.sh sandbox mail <name>@$COPYROOM_LOCAL_DOMAIN \"Hello\" \"What can you do?\""
	echo
	quiet "What it sends shows up at http://localhost:8025. Nothing leaves this machine."
	echo
	;;
mail)
	[ "$mode" = sandbox ] && [ $# -eq 4 ] || { echo 'usage: ./local.sh sandbox mail <to> <subject> <text>' >&2; exit 2; }
	printf 'From: You <you@example.org>\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s.%s@example.org>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n' "$2" "$3" "$(date +%s)" "$$" "$4" |
		curl -sS --noproxy '*' smtp://127.0.0.1:1025 --mail-from you@example.org --mail-rcpt "$2" -T -
	did "Sent to $2"
	;;
admin)
	shift
	# With the terminal, if there is one, for commands that ask for a password.
	if [ -t 0 ]; then dc exec copyroom copyroom "$@"; else dc exec -T copyroom copyroom "$@"; fi
	;;
stop)
	work "Stopping CopyRoom" dc down
	did "Stopped. Its data is kept"
	;;
reset)
	# Deletes the local agents and mail too.
	work "Deleting CopyRoom's data" dc down -v
	did "Stopped, and deleted its agents and mail"
	;;
*)
	cat >&2 <<END
usage: ./local.sh [start | admin <copyroom command> | stop | reset]
       ./local.sh sandbox [start | mail <to> <subject> <text> | admin <copyroom command> | stop | reset]
END
	exit 2
	;;
esac
