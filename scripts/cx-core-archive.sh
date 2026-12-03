#!/bin/sh
# Writes the cx build core archive that skywire cx embeds with the
# cxcoresembedded tag, for GOOS GOARCH (and GOARM from the environment).
# The cores are built from the skycoin-cx module of vendor/modules.txt, as
# make release-archives in skycoin-cx builds them (decision D233 there).
# The archive is gitignored, so a release build stays clean.
set -eu

goos=${1:?usage: cx-core-archive.sh GOOS GOARCH}
goarch=${2:?usage: cx-core-archive.sh GOOS GOARCH}
root=$(cd "$(dirname "$0")/.." && pwd)
module=github.com/skycoin/skycoin-cx
version=$(awk -v m="$module" '$1 == "#" && $2 == m { print $3 }' "$root/vendor/modules.txt")
test -n "$version" || { echo "no $module in vendor/modules.txt" >&2; exit 1; }
archive=$root/vendor/$module/t11-cx-command-cx/build_cores/build_cores.tar.zst

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
# go mod download outside any module, so skywire's go.mod and go.sum stay untouched.
moddir=$(cd "$work" && GOFLAGS= go mod download "$module@$version" && GOFLAGS= go list -m -f '{{.Dir}}' "$module@$version")
test -d "$moddir" || { echo "go mod download $module@$version gave no directory" >&2; exit 1; }

writer=$work/corearchivewrite$(GOOS= go env GOEXE)
(cd "$moddir" && GOOS= GOARCH= GOARM= GOFLAGS= go build -o "$writer" ./t2-cx-tools-corearchivewrite)

exe=
test "$goos" = windows && exe=.exe
mkdir "$work/cores"
sets=$(awk '/^CORE_LIBRARY_SETS :=/ { on = 1; sub(/^CORE_LIBRARY_SETS :=/, "") }
	on { line = $0; more = sub(/\\$/, "", line); printf "%s ", line; if (!more) exit }' "$moddir/Makefile")
test -n "$sets" || { echo "no CORE_LIBRARY_SETS in $moddir/Makefile" >&2; exit 1; }
for set in $sets; do
	suffix=$(echo "-$set" | sed 's/^-none$//; s/,/-/g')
	tags=$(echo "$set" | sed 's/^none$//; s/[a-z][a-z]*/cxcorelibrary&/g; s/,/ /g')
	(cd "$moddir" && GOOS=$goos GOARCH=$goarch CGO_ENABLED=0 GOFLAGS= \
		go build -trimpath -buildvcs=false -mod=readonly -ldflags=-s \
		-tags="netgo osusergo cxcore $tags" -o "$work/cores/cx-core$suffix$exe" ./t6-cx-command-core)
done
"$writer" -goos "$goos" -goarch "$goarch" -o "$archive" "$work/cores"
ls -l "$archive"
