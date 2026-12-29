#!/bin/sh
# Sets CopyRoom up on this computer, under its own domain name. Run it again to upgrade after `git pull`, or to carry on
# after fixing something. See "Set up a server" and "Run it at home" in the README.
set -eu
cd "$(dirname "$0")"
. ./ui.sh

usage() {
	echo 'usage: ./setup.sh [<name>] [--home] [--tunnel] [--anyway]' >&2
	echo '       <name> is what this server is called, such as mail.acme.com' >&2
	echo '       --home is for a computer the internet cannot reach, such as a Mac or a desktop at home' >&2
	echo '       --tunnel asks for the Cloudflare tunnel again, for one at home' >&2
	echo '       --anyway goes on even if the internet cannot reach it yet' >&2
	exit 2
}
name= anyway= home= ask_tunnel=
for arg; do
	case $arg in
	--anyway) anyway=1 ;;
	--home) home=1 ;;
	--tunnel) home=1 ask_tunnel=1 ;;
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

mac=
[ "$(uname -s)" = Linux ] || mac=1
if [ -n "$mac" ]; then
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

setting() { [ ! -f .env ] || sed -n "s/^[[:space:]]*$1=//p" .env | tail -n 1 | tr -d "\"'\r"; }
unset_env() {
	[ -f .env ] || return 0
	sed "/^[[:space:]]*$1=/d" .env >.env.new && cat .env.new >.env && rm .env.new
}
set_env() {
	unset_env "$1"
	# It can hold passwords.
	[ -f .env ] || (umask 077 && : >.env)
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
	quiet "A name on a domain you own, such as mail.acme.com. The dashboard and your agents' connection are there."
	quiet "Your agents' addresses can be on another name. That comes later."
	echo
	while :; do
		printf '%s' "$blue$ask$off${bold}Name$off "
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

# --- A computer at home, or anywhere else the internet can't reach. Mail goes out and comes in through Resend, and a
# Cloudflare tunnel can serve the dashboard and API. This computer makes every connection, so it needs no open ports or
# fixed address.

[ "$(setting COPYROOM_RECEIVE)" != resend ] || home=1
# A Mac or Windows computer is rarely anything else.
[ -z "$mac" ] || home=1
if [ -n "$home" ]; then
	token=$(setting COPYROOM_TUNNEL_TOKEN)
	[ -n "$token" ] || token=${COPYROOM_TUNNEL_TOKEN:-}
	chosen=$(setting COPYROOM_BASE_URL)
	if [ -t 0 ] && { [ -n "$ask_tunnel" ] || { [ -z "$token" ] && [ -z "$chosen" ]; }; }; then
		echo
		say "${bold}Serve it at https://$name with a Cloudflare tunnel?$off"
		quiet "It's free, and needs your domain's DNS to be at Cloudflare. Without it, only agents on this computer"
		quiet "can connect. Email works either way."
		echo
		say "1. Open https://one.dash.cloudflare.com, then Networks, and create a Cloudflared tunnel."
		say "2. Give it the public hostname $name, for the service http://copyroom:8080"
		say "3. Paste its token here. It's the long text at the end of the command it shows."
		echo
		printf '%s' "$blue$ask$off${bold}Tunnel token$off ${dim}(Enter to go without)$off "
		trap 'stty echo; echo; exit 130' INT TERM
		stty -echo
		read -r token || token=
		stty echo
		trap - INT TERM
		echo
	fi
	# People paste the whole command.
	token=$(printf '%s' "$token" | sed -e 's/[[:space:]]*$//' -e 's/^.*[[:space:]]//')
	case $token in
	"" | eyJ*) ;;
	*) stop "That isn't a tunnel's token" "It starts with eyJ. Copy it from the command Cloudflare shows for the tunnel." ;;
	esac

	set_env COPYROOM_HOSTNAME "$name"
	set_env COPYROOM_RECEIVE resend
	# Nothing outside has a use for the mail server here.
	set_env COPYROOM_SMTP_PORT 127.0.0.1:2525
	unset COPYROOM_TUNNEL_TOKEN
	if [ -n "$token" ]; then
		set_env COPYROOM_TUNNEL_TOKEN "$token"
		set_env COPYROOM_PROXY tunnel
		set_env COMPOSE_PROFILES tunnel
		case $chosen in http://localhost*) unset_env COPYROOM_BASE_URL ;; esac
		address=https://$name
	else
		unset_env COPYROOM_TUNNEL_TOKEN
		[ "$(setting COPYROOM_PROXY)" != tunnel ] || unset_env COPYROOM_PROXY
		case $chosen in
		"" | http://localhost*)
			port=$(setting COPYROOM_HTTP_PORT)
			address=http://localhost:${port:-8080}
			set_env COPYROOM_BASE_URL "$address" ;;
		*) address=$chosen ;; # another way in that they set up
		esac
		set_env COMPOSE_PROFILES ""
	fi
	work "Building CopyRoom. The first time takes a few minutes" dc build
	# Compose leaves these running when they're no longer wanted, and the tunnel would go on serving this computer.
	dc --profile https stop https >/dev/null 2>&1 || true
	[ -n "$token" ] || dc --profile tunnel stop tunnel >/dev/null 2>&1 || true
	work "Starting CopyRoom" dc up -d --wait --remove-orphans
	if ! dc exec -T copyroom copyroom check --wait 1m </dev/null && [ -z "$anyway" ]; then
		say "Once that's fixed, run this again: $blue$as./setup.sh$off" >&2
		exit 1
	fi
	link=$(dc exec -T copyroom copyroom dashboard </dev/null | head -n 1)
	echo
	did "CopyRoom is running at $address"
	echo
	say "Open its dashboard with this link, which works once:"
	copy "$link"
	echo
	say "It takes you through the rest: your agents' domain, Resend, the DNS records, and your first agent."
	say "Resend sends and receives the mail. Give CopyRoom an API key there with Full access."
	echo
	quiet "While this computer sleeps, agents can't connect and nothing is sent. Mail to them waits at Resend for up"
	quiet "to 30 days. To keep going, stop it from sleeping, and have Docker start when you sign in."
	quiet "For a new link later: ${as}docker compose exec copyroom copyroom dashboard"
	echo
	exit
fi

# --- A server the internet can reach.

running() { [ -n "$(dc --profile https ps -q --status running "$1" 2>/dev/null)" ]; }
# From Linux's own list of connections, where 0A is one that's listening. ss isn't on every server.
taken() { cat /proc/net/tcp /proc/net/tcp6 2>/dev/null | awk -v end=":$(printf %04X "$1")" '$4 == "0A" && substr($2, length($2) - 4) == end { found = 1 } END { exit !found }'; }

port=$(setting COPYROOM_SMTP_PORT)
[ -n "$port" ] || port=$(setting MAILSEND_SMTP_PORT)
if ! running copyroom && taken "${port:-25}"; then
	stop "Another mail server is using port ${port:-25}" "To see which: sudo ss -ltnp 'sport = :${port:-25}'" \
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
	exit 1
}
# A certificate can only be made once the name points here.
wait=0s
[ ! -t 0 ] || wait=1h
if [ -n "$anyway" ]; then
	check --name || true
else
	check --name --wait "$wait" || {
		[ $? -ne 130 ] || exit 130
		[ -n "$had" ] || say "Is this a computer at home or in an office? Then run: $blue$as./setup.sh $name --home$off" >&2
		again
	}
fi

if [ -z "$had" ]; then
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
if [ -n "$https_ran" ] && ! check >/dev/null 2>&1; then
	work "Starting https again" dc restart https
fi
if [ -n "$anyway" ]; then
	check || true
else
	check --wait 2m || { [ $? -ne 130 ] || exit 130; again; }
fi

link=$(dc exec -T copyroom copyroom dashboard </dev/null | head -n 1)
did "CopyRoom is running at https://$name"
echo
say "Open its dashboard with this link, which works once:"
copy "$link"
echo
say "It takes you through the rest: your agents' domain, how to send, the DNS records, and your first agent."
say "CopyRoom can add the records for you at Cloudflare, Vercel, DigitalOcean and Porkbun."
echo
quiet "For a new link later: ${as}docker compose exec copyroom copyroom dashboard"
echo
