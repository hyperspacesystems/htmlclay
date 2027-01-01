#!/bin/bash
# Builds everything the Mac rename test runs in a VM: a release (--old-tag) and
# this checkout, both signed with the Developer ID, both trusting one throwaway
# feed key, and the feeds that update the first to the second. The app renames
# itself and removes older copies only when its own Apple team signed them, so an
# ad hoc build proves nothing here. macOS may ask for the login password before it
# lets codesign use the key. Nothing is notarized or uploaded.
#
# Usage: scripts/build-rehearsal-mac.sh <folder ending .noindex> [--old-tag v2.4.0] [--check]
#
# --check builds the same folder with a test id and ad hoc signing, to try this
# script without the signing key.
#
# The folder then holds:
#   old/HTMLClay.app              the release, as version $OLD_VERSION
#   new/Hyperclay Desktop.app     this checkout, as version $NEW_VERSION
#   feed/                         the update from old to new
#   feed-broken/                  an update whose host is not the version it claims,
#                                 so it never counts as serving and is rolled back
#
# Copy it into the VM (scp or vmpal cp set no quarantine mark), then there:
#   cd <folder>/feed && ruby -run -e httpd . -b 127.0.0.1 -p 8123
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT=""
OLD_TAG="v2.4.0"
OLD_VERSION="9.0.1"
NEW_VERSION="9.0.2"
BROKEN_VERSION="9.0.3"
FEED="http://127.0.0.1:8123"
IDENTITY="Hyperspace Systems LLC (JC7YGGXYKH)"
CHECK=""

usage() { echo "usage: build-rehearsal-mac.sh <folder ending .noindex> [--old-tag <tag>] [--check]" >&2; exit 2; }
while [ $# -gt 0 ]; do
  case "$1" in
    --old-tag) [ $# -ge 2 ] || usage; OLD_TAG="$2"; shift 2 ;;
    --check) CHECK=yes; shift ;;
    -*) usage ;;
    *) [ -z "$OUT" ] || usage; OUT="$1"; shift ;;
  esac
done
case "$OUT" in *.noindex) ;; *) usage ;; esac
[ "$(uname -s)" = Darwin ] || { echo "this builds on a Mac only" >&2; exit 2; }
[ ! -e "$OUT" ] || { echo "$OUT exists already" >&2; exit 2; }
mkdir -p "$OUT/old" "$OUT/new"
OUT="$(cd "$OUT" && pwd -P)"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

SPARKLE_ED_PRIVATE_KEY="$(head -c 32 /dev/urandom | base64)"
export SPARKLE_ED_PRIVATE_KEY
SPARKLE_PUBLIC_ED_KEY="$(swift "$ROOT/packaging/macos/sparkle-pubkey.swift")"
export SPARKLE_PUBLIC_ED_KEY

if [ -n "$CHECK" ]; then
  export BUNDLE_ID="com.htmlclay.RenameCheck"
  MODE=(--adhoc-hardened)
  SIGN=(codesign -f -s - --options runtime --entitlements packaging/macos/entitlements-adhoc.plist)
else
  export BUNDLE_ID="com.htmlclay.HTMLClay" HTMLCLAY_RELEASE_BUILD=1
  MODE=()
  SIGN=(codesign -f -s "$IDENTITY" --options runtime --timestamp --entitlements packaging/macos/entitlements.plist)
fi

# build REF VERSION DIR builds one side from an export, so no .env with the real
# feed key is read.
build() {
  local ref="$1" version="$2" dir="$3" source="$WORK/$2"
  mkdir -p "$source"
  git -C "$ROOT" archive "$ref" | tar -x -C "$source"
  [ ! -d "$ROOT/service/.cache" ] || cp -R "$ROOT/service/.cache" "$source/service/.cache"
  ln -s "$ROOT/node_modules" "$source/node_modules"
  # The feed is plain http on this computer, which macOS refuses without this.
  plutil -insert NSAppTransportSecurity -json '{"NSAllowsLocalNetworking":true}' "$source/packaging/macos/Info.plist"
  VERSION="$version" UPDATE_CHANNEL=stable SPARKLE_FEED_URL="$FEED/appcast.xml" OUT_DIR="$WORK/$version.noindex" \
    HTMLCLAY_SWIFT_CACHE="$WORK/swift-$version" \
    bash "$source/packaging/macos/build.sh" ${MODE[@]+"${MODE[@]}"} --no-dmg
  mv "$WORK/$version.noindex/"*.app "$dir/"
}

# feed VERSION APP DIR writes the signed feed that offers APP.
feed() {
  local version="$1" app="$2" dir="$3" zip="$WORK/Hyperclay-Desktop-$1.app.zip"
  ditto -c -k --sequesterRsrc --keepParent "$app" "$zip"
  SPARKLE_BASE_URL="$FEED" bash "$ROOT/packaging/macos/sparkle-appcast.sh" "$version" "$zip" "$dir"
  mkdir -p "$dir/$version"
  mv "$dir/$(basename "$zip")" "$dir/$version/"
}

build "$OLD_TAG" "$OLD_VERSION" "$OUT/old"
build HEAD "$NEW_VERSION" "$OUT/new"
NEW="$OUT/new/Hyperclay Desktop.app"
feed "$NEW_VERSION" "$NEW" "$OUT/feed"

BROKEN="$WORK/broken/Hyperclay Desktop.app"
mkdir -p "$WORK/broken"
ditto "$NEW" "$BROKEN"
for key in CFBundleVersion CFBundleShortVersionString; do
  plutil -replace "$key" -string "$BROKEN_VERSION" "$BROKEN/Contents/Info.plist"
done
(cd "$ROOT" && "${SIGN[@]}" "$BROKEN")
feed "$BROKEN_VERSION" "$BROKEN" "$OUT/feed-broken"

for app in "$OUT/old/HTMLClay.app" "$NEW" "$BROKEN"; do codesign --verify --deep --strict "$app"; done
echo "READY $OUT"
