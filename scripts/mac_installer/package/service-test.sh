#!/bin/sh
# Tests `skywire service` on a throwaway Mac: service-test.sh <skywire.pkg>. Used by the CI only.
set -eu
[ "${CI:-}" = true ] || { echo "this changes the system, run it in the CI"; exit 1; }
user_log="$HOME/Library/Application Support/Skywire/visor.log"
trap 'tail -n 40 "$user_log" || true' EXIT
step() { printf '\n== %s\n' "$1"; }
# wants <text> <exit code> <command...>
wants() {
	text=$1 code=$2 got=0
	shift 2
	out=$("$@" 2>&1) || got=$?
	echo "> $* ($got): $out"
	[ "$got" = "$code" ] && printf '%s' "$out" | grep -q "$text" || { echo "FAILED: wanted $code and $text"; exit 1; }
}
page() {
	for _ in $(seq 60); do curl -fsS -o /dev/null http://127.0.0.1:8000 2>/dev/null && { echo "ok: the page answers"; return; }; sleep 2; done
	echo "FAILED: no page"; exit 1
}
visors() { [ "$(pgrep -f 'skywire visor' | wc -l | tr -d ' ')" = "$1" ] || { pgrep -fl skywire; echo "FAILED: wanted $1 visors"; exit 1; }; }

sudo installer -pkg "$1" -target /
[ "$(command -v skywire)" = /usr/local/bin/skywire ]
# test.sh leaves the service on.
sudo launchctl disable system/com.skycoin.skywire
sudo launchctl bootout system/com.skycoin.skywire 2>/dev/null || true
sleep 10

step "the service of the computer"
wants "stopped, does not start at boot" 3 skywire service status
for verb in start stop restart enable disable; do wants "sudo skywire service $verb" 1 skywire service "$verb"; done
wants started 0 sudo skywire service start
page
wants "running, does not start at boot" 0 skywire service status
wants "starts at boot" 0 sudo skywire service enable
wants "running, starts at boot" 0 skywire service status
visors 1
wants restarted 0 sudo skywire service restart
page
visors 1
wants "does not start at boot" 0 sudo skywire service disable
wants "running, does not start at boot" 0 skywire service status
wants stopped 0 sudo skywire service stop
visors 0
wants "stopped, does not start at boot" 3 skywire service status

step "the service of the user"
wants "stopped, does not start at boot" 3 skywire service status --user
wants started 0 skywire service start --user
page
visors 1
[ -d "$HOME/local" ]
[ "$(ps -o user= -p "$(pgrep -f 'skywire visor')")" = "$(id -un)" ]
wants "running, does not start at boot" 0 skywire service status --user
wants "starts at boot" 0 skywire service enable --user
wants "running, starts at boot" 0 skywire service status --user
ls -l "$HOME/skywire-config.json" "$HOME/Library/Application Support/Skywire/skywire.conf" "$HOME/Library/LaunchAgents/com.skycoin.skywire.plist"
wants restarted 0 skywire service restart --user
page
pkill -9 -f 'skywire visor'
sleep 30
page
visors 1
wants "does not start at boot" 0 skywire service disable --user
wants stopped 0 skywire service stop --user
visors 0
wants "stopped, does not start at boot" 3 skywire service status --user
echo "skywire service works"
