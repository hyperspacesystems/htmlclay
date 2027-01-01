#!/bin/bash
# Takes the newest update offer back: installed apps are offered VERSION again, the release before it. This only slows a
# bad release down. The repair is a higher version, for everybody.
#   - An app that has not seen the newer offer stays as it is.
#   - An app that already downloaded the newer version still installs it: on Windows and Linux at its next start, on a
#     Mac when it quits.
#   - On Windows and Linux, an app that saw the newer offer reports a failed check until a higher version is out.
#   - An app that has the newer version keeps it, because none installs an older version over a newer one.
#   - The downloads on htmlclay.com do not change.
#
# Usage: scripts/take-back-update.sh <version> [--now]
#   Without --now it only checks that the offers of VERSION are there and whole. --now puts them in place.
#   Apps ask about once a day, and the offer is cached for a minute.
set -euo pipefail

VERSION="${1:-}"
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] && { [ $# -eq 1 ] || [ "${2:-}" = --now ]; } || { echo "usage: take-back-update.sh <version> [--now]" >&2; exit 2; }
SITE=https://download.htmlclay.com
BUCKET=htmlclay
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

fetch() { curl -fsS --max-time 30 -o "$WORK/$2" "$SITE/$1?at=$(date +%s)"; }
offered() {
  fetch update/macos/appcast.xml now.xml; fetch update/stable.json now.json
  echo "offered on a Mac: $(grep -oE '<sparkle:version>[^<]+' "$WORK/now.xml" | head -1 | cut -d'>' -f2)"
  echo "offered on Windows and Linux: $(jq -r '.payload | @base64d | fromjson | .version' "$WORK/now.json")"
}

fetch "update/$VERSION/appcast.xml" appcast.xml
fetch "update/$VERSION/stable.json" stable.json
grep -q "<sparkle:version>$VERSION</sparkle:version>" "$WORK/appcast.xml" || { echo "the Mac offer is not for $VERSION" >&2; exit 1; }
[ "$(jq -r '.payload | @base64d | fromjson | .version' "$WORK/stable.json")" = "$VERSION" ] || { echo "the Windows and Linux offer is not for $VERSION" >&2; exit 1; }
offered
[ "${2:-}" = --now ] || { echo "the offers of $VERSION are there and whole; add --now to put them in place"; exit 0; }

put() { npx --yes wrangler r2 object put "$BUCKET/$2" --remote --file "$WORK/$1" --content-type "$3" --cache-control "public, max-age=60"; }
put appcast.xml update/macos/appcast.xml application/xml
put stable.json update/stable.json application/json
echo "waiting for the cache"; sleep 75
offered
cmp "$WORK/now.xml" "$WORK/appcast.xml" && cmp "$WORK/now.json" "$WORK/stable.json" && echo "$VERSION is offered again. Computers that already downloaded the newer version still install it, so release the repair as a higher version."
