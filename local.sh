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

has_domain() { copyroom domain list | grep -q "^${1:-[^ ]*\.[^ ]*} "; }

# Asks for a domain until there's one that can be added.
ask_domain() {
	echo
	echo "Which domain should your agents send from? You need to own it."
	echo "Already get mail there? Use a subdomain, such as agents.acme.com."
	last=
	while :; do
		printf '\nDomain: '
		read -r domain || exit 1
		[ -n "$domain" ] || continue
		if [ "$domain" = "$last" ]; then
			copyroom domain add "$domain" --anyway >/dev/null && return
		elif copyroom domain add "$domain" >/dev/null; then
			return
		fi
		last=$domain
		echo "Enter another, or the same again to use it anyway."
	done
}

case "${1:-start}" in
start)
	# They use the same ports.
	"$other" down >/dev/null 2>&1 || true
	dc up -d --build --wait
	if [ "$mode" = real ]; then
		if [ -n "${COPYROOM_LOCAL_DOMAIN:-}" ]; then
			has_domain "$COPYROOM_LOCAL_DOMAIN" || copyroom domain add "$COPYROOM_LOCAL_DOMAIN" >/dev/null
		elif ! has_domain; then
			[ -t 0 ] || { echo 'Set COPYROOM_LOCAL_DOMAIN to a domain you own, such as agents.acme.com.' >&2; exit 2; }
			ask_domain
		fi
		link=$(copyroom dashboard | head -n 1)
		cat <<END

CopyRoom is running. Open its dashboard with this link, which works once:

  $link

It takes you through the rest: how to send, the DNS records, which CopyRoom can add for you at Cloudflare, Vercel,
DigitalOcean and Porkbun, and your first agent.

Agents here can send to anyone. To get mail from the internet too, run CopyRoom on a server: see the README.
END
		exit
	fi
	if ! has_domain "$COPYROOM_LOCAL_DOMAIN"; then
		copyroom domain add "$COPYROOM_LOCAL_DOMAIN" --anyway >/dev/null
	fi
	copyroom domain check "$COPYROOM_LOCAL_DOMAIN" --skip-dns >/dev/null
	link=$(copyroom dashboard | head -n 1)
	token=$(copyroom token create "$COPYROOM_LOCAL_DOMAIN" --label local --expires 24h | head -n 1)
	cat <<END

The CopyRoom sandbox is running. No real mail comes in or goes out. Open its dashboard with this link, which works once:

  $link

Then tell an agent on this machine:

  Read http://localhost:8080/llms.txt and sign up for an email address with join token $token

Or, for one that uses MCP, such as Claude Code:

  claude mcp add --transport http copyroom http://localhost:8080/mcp

  Get yourself an email address with join token $token

Email it, using the address it got:

  ./local.sh sandbox mail <name>@$COPYROOM_LOCAL_DOMAIN "Hello" "What can you do?"

What it sends shows up at http://localhost:8025. Nothing leaves this machine.
END
	;;
mail)
	[ "$mode" = sandbox ] && [ $# -eq 4 ] || { echo 'usage: ./local.sh sandbox mail <to> <subject> <text>' >&2; exit 2; }
	printf 'From: You <you@example.org>\r\nTo: %s\r\nSubject: %s\r\nMessage-ID: <%s.%s@example.org>\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n' "$2" "$3" "$(date +%s)" "$$" "$4" |
		curl -sS --noproxy '*' smtp://127.0.0.1:1025 --mail-from you@example.org --mail-rcpt "$2" -T -
	echo "Sent."
	;;
admin)
	shift
	# With the terminal, if there is one, for commands that ask for a password.
	if [ -t 0 ]; then dc exec copyroom copyroom "$@"; else dc exec -T copyroom copyroom "$@"; fi
	;;
stop)
	dc down
	;;
reset)
	# Deletes the local agents and mail too.
	dc down -v
	;;
*)
	cat >&2 <<END
usage: ./local.sh [start | admin <copyroom command> | stop | reset]
       ./local.sh sandbox [start | mail <to> <subject> <text> | admin <copyroom command> | stop | reset]
END
	exit 2
	;;
esac
