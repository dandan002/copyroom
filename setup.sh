#!/bin/sh
# Sets CopyRoom up on this computer, be it a server or a laptop, under its own domain name. Run it again to upgrade
# after `git pull`, or to carry on after fixing something. See "Set it up" in the README.
set -eu
cd "$(dirname "$0")"
. ./ui.sh

usage() {
	echo 'usage: ./setup.sh [<name>] [--anyway]' >&2
	echo '       <name> is what this computer is called, such as mail.acme.com' >&2
	echo '       --anyway goes on even if the internet cannot reach it yet' >&2
	exit 2
}
name= anyway=
for arg; do
	case $arg in
	--anyway) anyway=1 ;;
	-*) usage ;;
	*) [ -z "$name" ] || usage; name=$arg ;;
	esac
done

# stop says what's wrong and what to do about it.
stop() {
	failed "$1"
	shift
	for line; do say "$line" >&2; done
	exit 1
}
# Docker often needs sudo, and then so do the commands to run later.
as=
[ -z "${SUDO_USER:-}" ] || as='sudo '

if [ "$(uname -s)" != Linux ]; then
	command -v docker >/dev/null || stop "Docker isn't installed" "Get Docker Desktop: https://docs.docker.com/get-started/get-docker"
	docker info >/dev/null 2>&1 || stop "Docker isn't running" "Open Docker Desktop, then run this again."
fi
command -v docker >/dev/null || stop "Docker isn't installed" \
	"On Ubuntu: sudo apt-get install -y docker.io docker-buildx docker-compose-v2" "Elsewhere: https://docs.docker.com/engine/install"
if ! why=$(docker info 2>&1 >/dev/null); then
	case $why in
	*"permission denied"*) stop "You're not allowed to use Docker" "Run it with sudo: sudo ./setup.sh" ;;
	*) stop "Docker isn't running" "Start it: sudo systemctl enable --now docker" ;;
	esac
fi
docker compose version >/dev/null 2>&1 || stop "Docker Compose isn't installed" "On Ubuntu: sudo apt-get install -y docker-compose-v2"
case $(docker compose version --short 2>/dev/null | tr -d v) in
1.* | 2.[0-9].* | 2.1[0-9].* | 2.2[0-3].*) stop "Docker Compose is too old" "CopyRoom needs 2.24 or newer. Update Docker, then run this again." ;;
esac

setting() { [ ! -f .env ] || sed -n "s/^[[:space:]]*$1=//p" .env | tail -n 1 | tr -d "\"'\r"; }
set_env() {
	[ ! -s .env ] || [ -z "$(tail -c 1 .env)" ] || echo >>.env
	printf '%s=%s\n' "$1" "$2" >>.env
}

# People paste addresses from the browser.
tidy() { printf '%s' "$1" | tr 'A-Z' 'a-z' | sed -e 's|^[[:space:]]*||' -e 's|^https*://||' -e 's|/.*$||' -e 's|[[:space:].]*$||'; }
# The server itself is stricter. This is so that a slip of the fingers can be put right at once.
is_name() {
	case $1 in
	*[!a-z0-9.-]* | .* | *..* | localhost | *.localhost | *.local | *.example.com) return 1 ;;
	*.*[a-z]*) return 0 ;;
	*) return 1 ;;
	esac
}

name=$(tidy "$name")
had=$(setting COPYROOM_HOSTNAME)
[ -n "$had" ] || had=$(setting MAILSEND_HOSTNAME)
[ "$had" != mail.example.com ] || had= # from .env.example
if [ -n "$had" ]; then
	[ -z "$name" ] || [ "$name" = "$had" ] || stop "This server is already called $had" \
		"Its domains' MX records point to that name. To change it, edit COPYROOM_HOSTNAME in .env, then your DNS."
	name=$had
elif [ -z "$name" ]; then
	[ -t 0 ] || { echo 'Say what this computer is called: ./setup.sh mail.acme.com' >&2; exit 2; }
	echo
	say "${bold}What should this computer be called?$off"
	quiet "A name on a domain you own, such as mail.acme.com. Mail is sent to it, and the dashboard is there."
	quiet "Your agents' addresses can be on another name. That comes later."
	echo
	while :; do
		printf '%s' "$blue$ask$off${bold}Server name$off "
		read -r name || exit 1
		name=$(tidy "$name")
		[ -n "$name" ] || continue
		! is_name "$name" || break
		failed "That isn't a name the internet can find. It should be like mail.acme.com"
	done
	echo
fi
is_name "$name" || stop "$name isn't a name the internet can find" "It should be on a domain you own, such as mail.acme.com."

dc() { docker compose "$@"; }
# The name isn't in .env until it's known to be good.
export COPYROOM_HOSTNAME="$name"
running() { [ -n "$(dc --profile https ps -q --status running "$1" 2>/dev/null)" ]; }
# From Linux's own list of connections, where 0A is one that's listening. ss isn't on every server. A Mac has netstat.
taken() {
	if [ ! -r /proc/net/tcp ]; then
		netstat -an -p tcp 2>/dev/null | awk -v end="[.:]$1\$" '$NF == "LISTEN" && $4 ~ end { found = 1 } END { exit !found }'
		return
	fi
	cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | awk -v end=":$(printf %04X "$1")" '$4 == "0A" && substr($2, length($2) - 4) == end { found = 1 } END { exit !found }'
}

port=$(setting COPYROOM_SMTP_PORT)
[ -n "$port" ] || port=$(setting MAILSEND_SMTP_PORT)
port=${port##*:} # it can say which address to use too
see="sudo ss -ltnp 'sport = :${port:-25}'"
[ "$(uname -s)" = Linux ] || see="sudo lsof -nP -iTCP:${port:-25} -sTCP:LISTEN"
if ! running copyroom && taken "${port:-25}"; then
	stop "Another mail server is using port ${port:-25}" "To see which: $see" \
		"If you don't need it, stop it and turn it off, then run this again."
fi
own_web= https_ran=
if running https; then
	https_ran=1
elif taken 80 || taken 443; then
	own_web=1
fi
profiles=$(setting COMPOSE_PROFILES)

work "Building CopyRoom. The first time takes a few minutes" dc build
# With the terminal if there is one, so that it can show how it's going.
check() {
	if [ -t 0 ] && [ -t 1 ]; then set -- run --rm --no-deps copyroom check "$@"; else set -- run --rm --no-deps -T copyroom check "$@"; fi
	dc --progress quiet "$@"
}
again() {
	say "Once that's fixed, run this again: $blue$as./setup.sh$off" >&2
	quiet "If you've checked from outside your network that it's reachable: $as./setup.sh --anyway" >&2
	exit 1
}
# A certificate can only be made once the name points here.
wait=0s
[ ! -t 0 ] || wait=1h
if [ -n "$anyway" ]; then
	check --name || true
else
	check --name --wait "$wait" || { [ $? -ne 130 ] || exit 130; again; }
fi

# It may only be there by its old name, MAILSEND_HOSTNAME.
if [ "$(setting COPYROOM_HOSTNAME)" != "$name" ]; then
	if [ -f .env ]; then
		sed '/^[[:space:]]*COPYROOM_HOSTNAME=/d' .env >.env.new && cat .env.new >.env && rm .env.new
	fi
	set_env COPYROOM_HOSTNAME "$name"
fi
if [ -z "$profiles" ] && [ -z "$own_web" ]; then
	set_env COMPOSE_PROFILES https
fi
work "Starting CopyRoom" dc up -d --wait --remove-orphans
if [ -n "$own_web" ]; then
	echo
	say "Another web server has port 80 or 443, so it has to pass on what comes for CopyRoom:"
	quiet "from https://$name to http://127.0.0.1:$(p=$(setting COPYROOM_HTTP_PORT); echo "${p:-8080}"), allowing requests that take 60 seconds"
fi
# After a while of failing, it only tries for a certificate now and then.
if [ -n "$https_ran" ] && check --json 2>/dev/null | grep -q '"id":"https","title":"[^"]*","done":false'; then
	work "Starting https again" dc restart https
fi
if [ -n "$anyway" ]; then
	check || true
else
	check --wait 2m || { [ $? -ne 130 ] || exit 130; again; }
fi

# It's running either way. This can take the network's owner a while, or not matter with a sending service.
if ! out=$(dc exec -T copyroom copyroom sending check </dev/null 2>/dev/null); then
	say "${bold}Before all your mail can go out:$off"
	printf '%s\n' "$out" | sed -n 's/^    /  /p'
	quiet "To check again: ${as}docker compose exec copyroom copyroom sending check"
	echo
fi

link=$(dc exec -T copyroom copyroom dashboard </dev/null | head -n 1)
# Most home routers don't pass on connections to their own address from inside, so this computer may not reach its own
# name, though the internet can. It can always reach CopyRoom itself.
web=$(setting COPYROOM_HTTP_PORT)
web=${web:-8080}
here=
if command -v curl >/dev/null && ! curl -fsS -m 10 -o /dev/null "https://$name/healthz" 2>/dev/null &&
	curl -fsS -m 5 -o /dev/null "http://127.0.0.1:$web/healthz" 2>/dev/null; then
	here="http://localhost:$web"
fi
did "CopyRoom is running at https://$name"
echo
say "Open its dashboard with this link, which works once:"
copy "$link"
if [ -n "$here" ]; then
	echo
	say "This computer can't open https://$name itself: most home routers don't pass on"
	say "connections to their own address from inside the network. Here, open the same link this way:"
	copy "$here/${link#*://*/}"
	echo
	quiet "Agents on this computer can use $here in place of https://$name."
fi
echo
say "It takes you through the rest: your agents' domain, its DNS records, and your first agent."
say "CopyRoom can add the records for you at Cloudflare, Vercel, DigitalOcean and Porkbun."
echo
quiet "For a new link later: ${as}docker compose exec copyroom copyroom dashboard"
echo
