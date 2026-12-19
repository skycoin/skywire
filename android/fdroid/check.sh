#!/usr/bin/env bash
# Runs android/fdroid/com.skycoin.skywire.yml the way F-Droid will:
#
#   1. fdroid lint          — what fdroiddata's CI checks on the merge request
#   2. fdroid checkupdates  — what F-Droid's update bot runs to find a new
#                             fdroid-v* tag and add its build by itself
#   3. fdroid build         — what F-Droid's build server runs, scanner included,
#                             after fdroid fetchsrclibs has cloned the srclibs
#                             (android/fdroid/srclibs/) it names
#
# for the commit checked out at $SRC — the release's commit with its version
# stamped into android/version.properties. Runs as root inside F-Droid's own
# build server image; .github/workflows/android-fdroid.yml starts it like this
# after each mobile-v* release (on a GitHub runner — the image is several GB):
#
#   docker run --rm -v "$PWD:/src" -v "$PWD/fdroid-out:/out" \
#     -v "$CI_DIR:/ci:ro" -e RECIPE=/ci/android/fdroid/com.skycoin.skywire.yml \
#     registry.gitlab.com/fdroid/fdroidserver:buildserver-trixie \
#     bash /ci/android/fdroid/check.sh
#
# where $CI_DIR holds android/fdroid from the branch the workflow runs from.
#
# The build half follows the "fdroid build" job of fdroiddata's .gitlab-ci.yml.
# The unsigned APK lands in $OUT, for sign.sh to sign as the recipe's Binaries.
set -euo pipefail

APPID=com.skycoin.skywire
SRC=${SRC:-/src}
OUT=${OUT:-/out}
# The recipe to run: the tag's own copy unless the caller passes a newer one
# (a manual re-run of an old tag uses develop's, see android-fdroid.yml).
RECIPE=${RECIPE:-$SRC/android/fdroid/$APPID.yml}
# The srclibs the recipe names (Go, TinyGo), as fdroiddata's srclibs/ holds them.
SRCLIBS=${SRCLIBS:-$(dirname "$RECIPE")/srclibs}

step() { printf '\n\033[1m==> %s\033[0m\n' "$*"; }
fail() { printf '\033[31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }

# home_vagrant, fdroidserver, ANDROID_HOME — the build server's environment.
set +u
# shellcheck disable=SC1091
source /etc/profile.d/bsenv.sh
set -u
# shellcheck disable=SC2154
: "${home_vagrant:?not the F-Droid build server image}" "${fdroidserver:?}" "${ANDROID_HOME:?}"

# fdroidserver and gradlew-fdroid at pinned commits: both run in the build
# path (security review of mobile 0.0.16, finding 7). Commits, not the 2.4.6
# release: that one carries its own old gradlew-fdroid, which refuses a gradle
# newer than its list. sign.sh pins the same fdroidserver; move both together.
FDROIDSERVER_COMMIT=08c94c9e0062da004b841727164a55301127d07b
GRADLEW_COMMIT=ac23ffb5285c0c0961a677e310dd58ef90531057
step "fdroidserver $FDROIDSERVER_COMMIT, pinned"
apt-get -qq update
apt-get -qqy install sudo git curl openjdk-21-jdk-headless >/dev/null
update-alternatives --set java /usr/lib/jvm/java-21-openjdk-amd64/bin/java
rm -rf "$fdroidserver"
mkdir -p "$fdroidserver"
git -C "$fdroidserver" init -q
git -C "$fdroidserver" fetch -q --depth=1 https://gitlab.com/fdroid/fdroidserver.git "$FDROIDSERVER_COMMIT"
git -C "$fdroidserver" checkout -q --detach FETCH_HEAD
[ "$(git -C "$fdroidserver" rev-parse HEAD)" = "$FDROIDSERVER_COMMIT" ] || exit 1
git config --system --add safe.directory "$home_vagrant/gradlew-fdroid"
git -C "$home_vagrant/gradlew-fdroid" fetch -q https://gitlab.com/fdroid/gradlew-fdroid.git "$GRADLEW_COMMIT"
git -C "$home_vagrant/gradlew-fdroid" checkout -q --detach "$GRADLEW_COMMIT"
# The source repo belongs to whoever ran docker; the builds run as vagrant.
git config --system --add safe.directory '*'
fdroid() {
  sudo --preserve-env --user vagrant \
    env PATH="$fdroidserver:$PATH" \
    PYTHONPATH="$fdroidserver:$fdroidserver/examples" \
    PYTHONUNBUFFERED=true HOME="$home_vagrant" \
    "$fdroidserver/fdroid" "$@"
}

name=$(sed -n 's/^versionName=//p' "$SRC/android/version.properties")
code=$(sed -n 's/^versionCode=//p' "$SRC/android/version.properties")
head_sha=$(git -C "$SRC" rev-parse HEAD)
[ -n "$name" ] && [ -n "$code" ] || fail "android/version.properties has no versionName/versionCode"
echo "checking $APPID $name ($code) at $head_sha"

# The store listing F-Droid shows. fdroidserver reads it from the tag's
# fastlane/metadata/android/<locale>/ at the repo root: it scans only the
# root, the build's subdir (android/app) and src/<flavor>/, and anywhere else
# is skipped as an "unknown subdir". Without it the app is listed with no
# summary or description, which the fdroiddata reviewers send back.
listing="$SRC/fastlane/metadata/android/en-US"
[ -f "$listing/short_description.txt" ] && [ -f "$listing/full_description.txt" ] \
  || fail "no store listing at fastlane/metadata/android/en-US/ (short_description.txt, full_description.txt)"
short_len=$(tr -d '\n' < "$listing/short_description.txt" | wc -m | tr -d ' ')
full_len=$(wc -m < "$listing/full_description.txt" | tr -d ' ')
[ "$short_len" -le 80 ] || fail "short_description.txt is $short_len chars; F-Droid allows 80"
[ "$full_len" -le 4000 ] || fail "full_description.txt is $full_len chars; F-Droid allows 4000"
echo "store listing: $short_len/80 summary chars, $full_len/4000 description chars"
# The changelog is in the tag's source too, so a re-run of this lane could not
# add one; missing, it only costs the "what's new" text, not the release.
[ -f "$listing/changelogs/$code.txt" ] \
  || echo "::warning::no fastlane/metadata/android/en-US/changelogs/$code.txt; F-Droid shows no what's new for $name"

cd "$home_vagrant"
mkdir -p metadata logs tmp unsigned srclibs
cp "$RECIPE" "metadata/$APPID.yml"
cp "$SRCLIBS"/*.yml srclibs/
# lint checks Categories against fdroiddata's own list, which lives in its
# config/, not in fdroidserver. The icon lines point at files in fdroiddata.
mkdir -p config
curl -fsSL https://gitlab.com/fdroid/fdroiddata/-/raw/master/config/categories.yml \
  | sed '/^ *icon:/d' > config/categories.yml
chown -R vagrant "$home_vagrant"

step "fdroid lint (the recipe exactly as it is submitted)"
fdroid lint "$APPID"

# From here the recipe clones a local copy of this checkout instead of
# GitHub, so it builds this commit. The fdroid-v tag the bot looks for is only
# pushed once this script has passed, so it is made here, in a bare copy that
# shares objects with $SRC and never touches it.
repo=/tmp/skywire.git
rm -rf "$repo"
git clone -q --bare --shared "$SRC" "$repo"
git -C "$repo" branch -f fdroid-check "$head_sha"
# $SRC is on a detached HEAD, so the copy's HEAD names no branch; point it at
# this commit so a clone of the copy checks something out.
git -C "$repo" symbolic-ref HEAD refs/heads/fdroid-check
git -C "$repo" tag -f "fdroid-v$name" "$head_sha"
sed -i "s|^Repo: .*|Repo: $repo|" "metadata/$APPID.yml"
chown -R vagrant "$home_vagrant"

step "fdroid checkupdates (the update bot: finds fdroid-v$name, reads its version)"
# --allow-dirty: checkupdates otherwise insists on running inside the
# fdroiddata git repo and checks it has no uncommitted changes.
fdroid checkupdates --allow-dirty --auto --verbose "$APPID"
grep -q "^CurrentVersionCode: $code\$" "metadata/$APPID.yml" \
  || fail "the update bot did not pick up $name ($code) from android/version.properties at fdroid-v$name"
grep -q "^    versionCode: $code\$" "metadata/$APPID.yml" \
  || fail "no build entry for versionCode $code after checkupdates"
echo "update bot sees $name ($code)"

# Build this commit even if an fdroid-v$name from an earlier run already
# points at another one.
python3 - "metadata/$APPID.yml" "$code" "$head_sha" <<'EOF'
import sys
path, code, sha = sys.argv[1], sys.argv[2], sys.argv[3]
lines = open(path).read().split("\n")
in_entry = False
for i, line in enumerate(lines):
    if line.startswith("  - "):
        in_entry = False
    if line == f"    versionCode: {code}":
        in_entry = True
    if in_entry and line.startswith("    commit: "):
        lines[i] = f"    commit: {sha}"
        break
else:
    sys.exit(f"no commit line for versionCode {code}")
open(path, "w").write("\n".join(lines))
EOF

step "fdroid fetchsrclibs $APPID:$code (clones the srclibs the build names)"
# fdroiddata's CI clones them before `fdroid build --on-server`, which does
# not, and with the production build server's git config: every fetched
# object is fsck'd, against fdroiddata's skip lists (~/fdroiddata/config).
# A repo whose history fails that fails there, so it fails here too.
# The skip lists here are empty: they only exempt known-bad objects in other
# apps' repos, so this is stricter than production, never looser. (gitlab.com's
# raw endpoint also 404s config/fsck.skipList, which is there.)
mkdir -p fdroiddata/config
for list in fetch fsck receive transfer; do
  : > "fdroiddata/config/$list.fsck.skipList"
done
curl -fsSL --retry 5 --retry-all-errors \
  https://gitlab.com/fdroid/fdroid-bootstrap-buildserver/-/raw/master/roles/production_hardening/files/gitconfig \
  > .gitconfig
chown -R vagrant "$home_vagrant"
fdroid fetchsrclibs "$APPID:$code" --verbose
rm -rf fdroiddata .gitconfig

# With Binaries, `fdroid build` downloads the release's signed F-Droid APK and
# checks its own build against it. This build is what that APK gets signed
# from, so on a new release there is nothing there yet: sign.sh runs the same
# check (fdroidserver's verify_apks) once it has signed this build.
# checkupdates has rewritten the file by now, and fdroid's writer puts the long
# URL on an indented line of its own, which would otherwise join Repo.
sed -i '/^Binaries:/,/^[^ ]/{/^Binaries:/d;/^ /d}' "metadata/$APPID.yml"
grep -qx "Repo: $repo" "metadata/$APPID.yml" \
  || fail "removing Binaries changed Repo: $(grep '^Repo:' "metadata/$APPID.yml")"

step "fdroid build $APPID:$code (the build server, scanner included)"
# fdroiddata's CI unsets CI for the build too.
(unset CI; fdroid build --verbose --test --refresh-scanner --on-server --no-tarball "$APPID:$code")

apk="tmp/${APPID}_${code}.apk"
[ -f "$apk" ] || fail "fdroid build produced no $apk"

step "the F-Droid APK carries no self-updater"
aapt2=$(find "$ANDROID_HOME/build-tools" -name aapt2 -type f | sort -V | tail -n1)
[ -n "$aapt2" ] || fail "aapt2 not found under $ANDROID_HOME/build-tools"
if "$aapt2" dump permissions "$apk" | grep -q REQUEST_INSTALL_PACKAGES; then
  fail "$apk still asks for REQUEST_INSTALL_PACKAGES — skywireFdroid did not apply"
fi
"$aapt2" dump badging "$apk" | grep -E "^package:"

mkdir -p "$OUT"
cp "$apk" "$OUT/"
echo "OK: $OUT/$(basename "$apk")"
