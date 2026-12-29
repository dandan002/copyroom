#!/bin/sh
# Runs CopyRoom on this machine to look around: no domain needed, and no real mail comes in or goes out.
# For real mail, run ./setup.sh on a server.
set -eu
cd "$(dirname "$0")"

# Its own project name, so it never touches a real server's data.
domain=${COPYROOM_LOCAL_DOMAIN:-agents.example.com}
export COPYROOM_LOCAL_DOMAIN="$domain" COPYROOM_HOSTNAME=localhost COMPOSE_PROFILES=
dc() { docker compose -p copyroom-local -f compose.yml -f compose.sandbox.yml "$@"; }
copyroom() { dc exec -T copyroom copyroom "$@" </dev/null; }

. ./ui.sh

case "${1:-start}" in
start)
	work "Starting the sandbox. The first time takes a few minutes" dc up -d --build --wait --remove-orphans
	if ! copyroom domain list | grep -qF "$domain "; then
		copyroom domain add "$domain" --anyway >/dev/null
	fi
	copyroom domain check "$domain" --skip-dns >/dev/null
	link=$(copyroom dashboard | head -n 1)
	token=$(copyroom token create "$domain" --label local --expires 24h | head -n 1)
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
	copy "./sandbox.sh mail <name>@$domain \"Hello\" \"What can you do?\""
	echo
	quiet "What it sends shows up at http://localhost:8025. Nothing leaves this machine."
	quiet "For real mail on your own domain, run ./setup.sh on a server."
	echo
	;;
mail)
	[ $# -eq 4 ] || { echo 'usage: ./sandbox.sh mail <to> <subject> <text>' >&2; exit 2; }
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
	# Deletes its agents and mail too.
	work "Deleting CopyRoom's data" dc down -v
	did "Stopped, and deleted its agents and mail"
	;;
*)
	cat >&2 <<END
usage: ./sandbox.sh [start | mail <to> <subject> <text> | admin <copyroom command> | stop | reset]
END
	exit 2
	;;
esac
