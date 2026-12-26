#!/bin/sh
# Builds the macOS package: build.sh <skywire binary> <version> <output.pkg>
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(mktemp -d)
scripts=$(mktemp -d)
mkdir -p "$root/usr/local/bin" "$root/Library/LaunchDaemons"
install -m 0755 "$1" "$root/usr/local/bin/skywire"
install -m 0644 "$here"/com.skycoin.skywire*.plist "$root/Library/LaunchDaemons/"
install -m 0755 "$here/postinstall" "$scripts/postinstall"
plutil -lint "$root"/Library/LaunchDaemons/*.plist
pkgbuild --root "$root" --scripts "$scripts" --ownership recommended \
	--identifier com.skycoin.skywire --version "$2" --install-location / "$3"
