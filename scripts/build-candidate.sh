#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
BUILD="${HTMLCLAY_CANDIDATE_CACHE:-$HOME/scratch/htmlclay-candidate-cache}"
ID="com.htmlclay.HTMLClayCandidate"
USAGE="usage: scripts/build-candidate.sh (--unsigned | --developer-id) --output <dir> [--version X.Y.Z] [--bundle-id <id>] [--name <app name>] [--home <absolute dir>] [--sync-server <url>]"
IDENTITY="Hyperspace Systems LLC (JC7YGGXYKH)"
UNSIGNED=""
DEVELOPER_ID=""
NAME="Hyperclay Desktop Candidate"
FIXED_HOME=""
SYNC_SERVER=""
OUT=""
VERSION="0.0.1"
while [ $# -gt 0 ]; do
  case "$1" in
    --unsigned) UNSIGNED=1; shift ;;
    --developer-id) DEVELOPER_ID=1; shift ;;
    --name)
      [ $# -ge 2 ] || { echo "$USAGE" >&2; exit 1; }
      NAME="$2"; shift 2 ;;
    --home)
      [ $# -ge 2 ] || { echo "$USAGE" >&2; exit 1; }
      FIXED_HOME="$2"; shift 2 ;;
    --output)
      [ $# -ge 2 ] || { echo "$USAGE" >&2; exit 1; }
      OUT="$2"; shift 2 ;;
    --sync-server)
      [ $# -ge 2 ] || { echo "$USAGE" >&2; exit 1; }
      SYNC_SERVER="$2"; shift 2 ;;
    --version)
      [ $# -ge 2 ] || { echo "$USAGE" >&2; exit 1; }
      VERSION="$2"; shift 2 ;;
    --bundle-id)
      [ $# -ge 2 ] || { echo "$USAGE" >&2; exit 1; }
      ID="$2"; shift 2 ;;
    *) echo "$USAGE" >&2; exit 1 ;;
  esac
done
[ -n "$UNSIGNED$DEVELOPER_ID" ] || { echo "$USAGE" >&2; exit 1; }
[ -z "$UNSIGNED" ] || [ -z "$DEVELOPER_ID" ] || { echo "BUILD FAILED: pass --unsigned or --developer-id, not both" >&2; exit 1; }
[[ "$NAME" =~ ^[A-Za-z0-9\ ]+$ ]] || { echo "BUILD FAILED: --name takes letters, digits and spaces ($NAME)" >&2; exit 1; }
[ -z "$FIXED_HOME" ] || [[ "$FIXED_HOME" = /* ]] || { echo "BUILD FAILED: --home must be an absolute path ($FIXED_HOME)" >&2; exit 1; }
[ -n "$OUT" ] || { echo "$USAGE" >&2; exit 1; }
# --sync-server points sync at a local Hyperclay (such as http://127.0.0.1:9999 for localhyperclay.com): the host is built with the synctest tag, the only build that reads HTMLCLAY_SYNC_SERVER (cmd/htmlclay/sync_server_synctest.go). The service takes https, or plain http only on loopback.
[ -z "$SYNC_SERVER" ] || [[ "$SYNC_SERVER" =~ ^(https://[A-Za-z0-9.-]+|http://(127\.0\.0\.1|localhost))(:[0-9]+)?$ ]] || { echo "BUILD FAILED: --sync-server takes https://<host>[:port] or http://127.0.0.1:<port> ($SYNC_SERVER)" >&2; exit 1; }
TAGS="tailwind_bundle service_bundle"
[ -z "$SYNC_SERVER" ] || TAGS="$TAGS synctest"
[[ "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "BUILD FAILED: --version must be X.Y.Z ($VERSION)" >&2; exit 1; }
[ "$ID" != "com.htmlclay.HTMLClay" ] || { echo "BUILD FAILED: a candidate never uses the installed app's id (com.htmlclay.HTMLClay)" >&2; exit 1; }
case "$OUT" in
  /Applications|/Applications/*)
    echo "BUILD FAILED: the candidate must not be built into /Applications ($OUT)" >&2
    exit 1 ;;
esac
mkdir -p "$OUT"
OUT="$(cd "$OUT" && pwd -P)"
case "$OUT" in
  /Applications|/Applications/*)
    echo "BUILD FAILED: the candidate must not be built into /Applications ($OUT)" >&2
    exit 1 ;;
esac
INSTALLED="/Applications/Hyperclay Desktop.app"
if [ "$OUT" = "$INSTALLED" ] || [ "$OUT" = "$(dirname "$INSTALLED")" ]; then
  echo "BUILD FAILED: the candidate must not replace the installed Hyperclay Desktop ($OUT)" >&2
  exit 1
fi

GOARCH_HOST="$(go env GOARCH)"
SWIFTARCH="$GOARCH_HOST"
[ "$SWIFTARCH" = amd64 ] && SWIFTARCH=x86_64
xcrun swift build -c release --package-path "$ROOT/macos" --scratch-path "$BUILD" --triple "$SWIFTARCH-apple-macosx14.0" --product HTMLClay
xcrun swift build -c release --package-path "$ROOT/macos" --scratch-path "$BUILD" --triple "$SWIFTARCH-apple-macosx14.0" --product HTMLFileAppLoader
xcrun swift build -c release --package-path "$ROOT/macos" --scratch-path "$BUILD" --triple "$SWIFTARCH-apple-macosx14.0" --product HTMLFileAppHost
BIN="$(xcrun swift build -c release --package-path "$ROOT/macos" --scratch-path "$BUILD" --triple "$SWIFTARCH-apple-macosx14.0" --show-bin-path)/HTMLClay"

STAGE="$(mktemp -d)/$NAME.app"
mkdir -p "$STAGE/Contents/MacOS" "$STAGE/Contents/Resources" "$STAGE/Contents/Helpers" "$STAGE/Contents/Frameworks"
cp "$BIN" "$STAGE/Contents/MacOS/htmlclay"
cp "$(dirname "$BIN")/HTMLFileAppLoader" "$STAGE/Contents/Helpers/HTMLFileApp"
cp "$(dirname "$BIN")/libHTMLFileAppHost.dylib" "$STAGE/Contents/Frameworks/libHTMLFileAppHost.dylib"
# The release's bundles and 14.0 deployment target (packaging/macos/build.sh): without the service the dashboard has no folders, and without -mmacosx-version-min=14.0 a build on macOS 26 stamps minos 26.0 onto htmlclay-host and refuses to run on macOS 14 and 15.
(cd "$ROOT" && node service/build.mjs --goos darwin --goarch "$GOARCH_HOST")
(cd "$ROOT" && GOOS= GOARCH= go run ./cmd/fetchtailwind -goos darwin -goarch "$GOARCH_HOST")
(cd "$ROOT" && MACOSX_DEPLOYMENT_TARGET=14.0 CGO_CFLAGS="-O2 -g -mmacosx-version-min=14.0" CGO_LDFLAGS="-mmacosx-version-min=14.0" CGO_ENABLED=1 GOOS=darwin GOARCH="$GOARCH_HOST" go build -tags "$TAGS" -trimpath -ldflags "-X main.version=$VERSION" -o "$STAGE/Contents/MacOS/htmlclay-host" ./cmd/htmlclay)
go version -m "$STAGE/Contents/MacOS/htmlclay-host" | grep -q -- "-tags=${TAGS// /,}" || { echo "BUILD FAILED: the host was built without the Tailwind and service bundles" >&2; exit 1; }
for bin in "$STAGE/Contents/MacOS/htmlclay" "$STAGE/Contents/MacOS/htmlclay-host" "$STAGE/Contents/Helpers/HTMLFileApp" "$STAGE/Contents/Frameworks/libHTMLFileAppHost.dylib"; do
  otool -l "$bin" | grep -A4 LC_BUILD_VERSION | grep -q 'minos 14.0' || { echo "BUILD FAILED: $bin does not target macOS 14.0" >&2; exit 1; }
done
cp "$ROOT/macos/Resources/Candidate/Info.plist" "$STAGE/Contents/Info.plist"
plutil -replace CFBundleIdentifier -string "$ID" "$STAGE/Contents/Info.plist"
plutil -replace CFBundleVersion -string "$VERSION" "$STAGE/Contents/Info.plist"
plutil -replace CFBundleShortVersionString -string "$VERSION" "$STAGE/Contents/Info.plist"
plutil -replace CFBundleName -string "$NAME" "$STAGE/Contents/Info.plist"
plutil -replace CFBundleDisplayName -string "$NAME" "$STAGE/Contents/Info.plist"
# A fixed home keeps the candidate's settings across launches (CandidateHome.swift) while HOME stays the real one, so installed apps land where a release puts them. HTMLCLAY_CANDIDATE_FRESH lets the host seed its playground once (playground.go guards a second time), since the settings below exist before the first launch.
ENV_JSON=""
[ -z "$FIXED_HOME" ] || ENV_JSON="\"HTMLCLAY_CANDIDATE_HOME\":\"$FIXED_HOME\",\"HTMLCLAY_CANDIDATE_REAL_HOME\":\"1\",\"HTMLCLAY_CANDIDATE_FRESH\":\"1\""
[ -z "$SYNC_SERVER" ] || ENV_JSON="${ENV_JSON:+$ENV_JSON,}\"HTMLCLAY_SYNC_SERVER\":\"$SYNC_SERVER\""
[ -z "$ENV_JSON" ] || plutil -insert LSEnvironment -json "{$ENV_JSON}" "$STAGE/Contents/Info.plist"
find "$ROOT/macos/Resources" -type f ! -name Info.plist ! -name 'dashboard-preview*' ! -path '*/Candidate/*' ! -path '*/Product/*' -exec cp {} "$STAGE/Contents/Resources/" \;
plutil -lint "$STAGE/Contents/Info.plist" >/dev/null
for key in CFBundleDocumentTypes CFBundleURLTypes UTExportedTypeDeclarations; do
  if /usr/libexec/PlistBuddy -c "Print :$key" "$STAGE/Contents/Info.plist" >/dev/null 2>&1; then
    echo "BUILD FAILED: the candidate must not claim file types or URL schemes ($key)" >&2
    exit 1
  fi
done
[ "$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$STAGE/Contents/Info.plist")" = "$ID" ] || { echo "BUILD FAILED: wrong bundle id" >&2; exit 1; }

if [ -n "$DEVELOPER_ID" ]; then
  # The release's signing (packaging/macos/build.sh), without notarizing: a local build for checks on this Mac only.
  SIGN=(codesign --force --sign "$IDENTITY" --options runtime --timestamp)
  "${SIGN[@]}" "$STAGE/Contents/Helpers/HTMLFileApp"
  "${SIGN[@]}" --identifier com.htmlclay.framework.app-host "$STAGE/Contents/Frameworks/libHTMLFileAppHost.dylib"
  "${SIGN[@]}" --entitlements "$ROOT/packaging/macos/entitlements.plist" "$STAGE/Contents/MacOS/htmlclay-host"
  "${SIGN[@]}" --entitlements "$ROOT/packaging/macos/entitlements.plist" "$STAGE"
else
  codesign --force --sign - "$STAGE/Contents/Helpers/HTMLFileApp"
  codesign --force --sign - --identifier com.htmlclay.framework.app-host "$STAGE/Contents/Frameworks/libHTMLFileAppHost.dylib"
  codesign --force --sign - "$STAGE"
fi
codesign --verify --strict "$STAGE"

APP="$OUT/$NAME.app"
if [ -d "$APP" ] && [ "$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$APP/Contents/Info.plist" 2>/dev/null)" != "$ID" ]; then
  echo "BUILD FAILED: $APP is not the candidate" >&2
  exit 1
fi
if [ -d "$APP" ]; then
  mkdir -p "$HOME/scratch/htmlclay-candidate-old"
  mv "$APP" "$HOME/scratch/htmlclay-candidate-old/$(date +%Y%m%d-%H%M%S).app"
fi
mv "$STAGE" "$APP"
HOST_INFO="$("$APP/Contents/MacOS/htmlclay-host" update-info | python3 -c 'import json,sys; i = json.load(sys.stdin); print(i["version"], i["service"] and i["tailwind"])')"
[ "$HOST_INFO" = "$VERSION True" ] || { echo "BUILD FAILED: the host reports $HOST_INFO (version, carries both bundles), the bundle says $VERSION" >&2; exit 1; }
if [ -n "$FIXED_HOME" ] && [ ! -e "$FIXED_HOME/c/htmlclay/config.json" ]; then
  # Seeded before the first launch so the candidate never registers itself to open at login.
  mkdir -p "$FIXED_HOME/c/htmlclay"
  PORT="$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')"
  printf '{"startOnLogin": false, "port": %s, "updates": "off"}\n' "$PORT" > "$FIXED_HOME/c/htmlclay/config.json"
fi
echo "CANDIDATE OK $APP"
