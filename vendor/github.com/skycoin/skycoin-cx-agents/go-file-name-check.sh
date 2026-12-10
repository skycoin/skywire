#!/bin/sh
# Checks that every Go file is named in lower-case words joined by hyphens,
# at least two words, after what it declares (skycoin-cx-agents #12). Go's
# _test, GOOS and GOARCH suffixes and the _unix and _other build-tag
# suffixes stay after the name. The CX agent folders (t0-*) and the
# codingbench task inputs (codingbench-cx*) are left out. A file listed in
# go-file-name-allowlist.txt is let through, and the list only shrinks.
set -eu
cd "$(dirname "$0")"
find . -name '*.go' -not -path './.git/*' -not -path './build/*' \
	-not -path './t0-*' -not -path './codingbench-cx*' | sed 's|^\./||' | sort |
awk -v allowlist=go-file-name-allowlist.txt '
BEGIN {
	suffix = "^(aix|android|darwin|dragonfly|freebsd|hurd|illumos|ios|js|linux|netbsd|openbsd|plan9|solaris|wasip1|windows|zos|386|amd64|arm|arm64|loong64|mips|mips64|mips64le|mipsle|ppc64|ppc64le|riscv64|s390x|wasm|unix|other)$"
	while ((getline line < allowlist) > 0) {
		if (line ~ /^#/ || line ~ /^[ \t]*$/) continue
		allowed[line] = 1
	}
}
{
	present[$0] = 1
	name = $0
	sub(/.*\//, "", name)
	sub(/\.go$/, "", name)
	sub(/_test$/, "", name)
	for (i = 0; i < 2; i++) {
		cut = match(name, /_[a-z0-9]+$/)
		if (!cut || substr(name, RSTART + 1) !~ suffix) break
		name = substr(name, 1, RSTART - 1)
	}
	good = name ~ /^[a-z0-9]+(-[a-z0-9]+)+$/
	if (good && ($0 in allowed)) {
		print $0 ": now named well, remove it from " allowlist
		failed = 1
	} else if (!good && !($0 in allowed)) {
		print $0 ": name a Go file in two or more lower-case words joined by hyphens, after what it declares"
		failed = 1
	}
}
END {
	for (path in allowed) if (!(path in present)) {
		print path ": not found, remove it from " allowlist
		failed = 1
	}
	exit failed
}'
