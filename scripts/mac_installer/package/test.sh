#!/bin/sh
# Installs a package on a throwaway Mac, starts the service and updates it:
# test.sh <skywire.pkg>. Used by the CI only.
set -eu
[ "${CI:-}" = true ] || { echo "this changes the system, run it in the CI"; exit 1; }
config="/Library/Application Support/Skywire/skywire-config.json"
log=/Library/Logs/Skywire/install.log
trap 'sudo cat "$log"; sudo tail -n 40 /Library/Logs/Skywire/visor.log || true' EXIT
pid() { sudo launchctl print system/com.skycoin.skywire | awk '$1=="pid"{print $3; exit}'; }
key() { sudo jq -r .pk "$config"; }

sudo installer -pkg "$1" -target /
sudo test -f /etc/skywire.conf
[ "$(sudo stat -f %Lp "$config")" = 640 ]
key1=$(key)
if sudo launchctl print system/com.skycoin.skywire >/dev/null 2>&1; then
	echo "an install must not start the service"
	exit 1
fi

sudo launchctl enable system/com.skycoin.skywire
sudo launchctl bootstrap system /Library/LaunchDaemons/com.skycoin.skywire.plist
sleep 45
pid1=$(pid)
skywire cli visor pk | grep "$key1"

echo '# kept by the user' | sudo tee -a /etc/skywire.conf >/dev/null
sudo installer -pkg "$1" -target /
sleep 45
pid2=$(pid)
[ -n "$pid1" ] && [ -n "$pid2" ] && [ "$pid1" != "$pid2" ]
[ "$(key)" = "$key1" ]
sudo grep -q 'kept by the user' /etc/skywire.conf
skywire cli visor pk | grep "$key1"
echo "install, start and update work"
