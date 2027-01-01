#!/bin/bash
# Builds everything scripts/update-rehearsal-windows.ps1 runs, on a Mac or Linux
# computer, so the Windows VM needs Node and no Go, Git or package downloads.
# It makes the pair of the next cases: the old side is a release (--old-tag) and
# the new side is this checkout, both with this checkout's service inside and
# both trusting one throwaway feed key.
#
# Usage: scripts/build-rehearsal-windows.sh <folder> [--arch arm64|amd64] [--old-tag v2.4.0]
#
# Copy <folder> and the repo's scripts folder into the VM, then there:
#   $env:HTMLCLAY_REHEARSAL_VM = '1'; $env:HTMLCLAY_REHEARSAL_BUILT = '<folder>'
#   powershell -ExecutionPolicy Bypass -File scripts\update-rehearsal-windows.ps1 next
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT=""
ARCH="arm64"
OLD_TAG="v2.4.0"
# The versions update-rehearsal-windows.ps1 uses for its next cases.
OLD_VERSION="9.0.1"
NEW_VERSION="9.0.2"
WINRES="github.com/tc-hib/go-winres@v0.3.1"

usage() { echo "usage: build-rehearsal-windows.sh <folder> [--arch arm64|amd64] [--old-tag <tag>]" >&2; exit 2; }
while [ $# -gt 0 ]; do
  case "$1" in
    --arch) [ $# -ge 2 ] || usage; ARCH="$2"; shift 2 ;;
    --old-tag) [ $# -ge 2 ] || usage; OLD_TAG="$2"; shift 2 ;;
    -*) usage ;;
    *) [ -z "$OUT" ] || usage; OUT="$1"; shift ;;
  esac
done
[ -n "$OUT" ] || usage
[ ! -e "$OUT" ] || { echo "$OUT exists already" >&2; exit 2; }
mkdir -p "$OUT/bin" "$OUT/keys" "$OUT/old" "$OUT/new"
OUT="$(cd "$OUT" && pwd)"

WORK="$(mktemp -d)"
# go build links the version resource only from the package's own folder.
RESOURCE="cmd/htmlclay/resource_windows_$ARCH.syso"
trap 'rm -rf "$WORK"; rm -f "$ROOT/$RESOURCE"' EXIT

go build -C "$ROOT" -o "$WORK/keys-tool" ./cmd/updaterehearsal
"$WORK/keys-tool" keys -seed "$OUT/keys/seed" -go "$OUT/keys/keys.go"
for name in updaterehearsal mkfeed signfeed; do
  GOOS=windows GOARCH="$ARCH" CGO_ENABLED=0 go build -C "$ROOT" -o "$OUT/bin/$name.exe" "./cmd/$name"
done

BLOB="internal/service/blobs/windows-$ARCH"
[ -s "$ROOT/$BLOB.tar.gz" ] || (cd "$ROOT" && node service/build.mjs --goos windows --goarch "$ARCH")
# The old side's service is the same files packed at another level, so the two
# versions unpack into two folders, as two real releases do.
gzip -dc "$ROOT/$BLOB.tar.gz" | gzip -1 -n >"$WORK/old-service.tar.gz"
if cmp -s "$ROOT/$BLOB.tar.gz" "$WORK/old-service.tar.gz"; then
  gzip -dc "$ROOT/$BLOB.tar.gz" | gzip -9 -n >"$WORK/old-service.tar.gz"
fi
printf '%s %s\n' "$(shasum -a 256 "$WORK/old-service.tar.gz" | cut -d' ' -f1)" "$(wc -c <"$WORK/old-service.tar.gz" | tr -d ' ')" >"$WORK/old-service.sha256"

git -C "$ROOT" archive --prefix=old/ "$OLD_TAG" | tar -x -C "$WORK"
touch "$OUT/old-release"
printf '%s\n' "$ARCH" >"$OUT/arch"

# build SOURCE VERSION FILE OVERLAY builds one side with the version resource a
# release carries, which the rename reads to know its own older programs.
build() {
  local source="$1" version="$2" file="$3" overlay="$4"
  (cd "$source" && go run "$WINRES" make --in packaging/windows/winres.json --out cmd/htmlclay/resource --arch "$ARCH" \
    --file-version "$version" --product-version "$version")
  printf '{"Replace": {"%s/internal/update/keys.go": "%s"%s}}\n' "$source" "$OUT/keys/keys.go" "$overlay" >"$WORK/overlay.json"
  GOOS=windows GOARCH="$ARCH" CGO_ENABLED=0 go build -C "$source" -overlay "$WORK/overlay.json" -tags service_bundle \
    -ldflags "-X main.version=$version -X main.updateChannel=stable" -o "$file" ./cmd/htmlclay
}
OLD_SOURCE="$(cd "$WORK/old" && pwd -P)"
build "$OLD_SOURCE" "$OLD_VERSION" "$OUT/old/htmlclay.exe" \
  ", \"$OLD_SOURCE/$BLOB.tar.gz\": \"$WORK/old-service.tar.gz\", \"$OLD_SOURCE/$BLOB.sha256\": \"$WORK/old-service.sha256\""
build "$ROOT" "$NEW_VERSION" "$OUT/new/htmlclay.exe" ""
cp "$OUT/new/htmlclay.exe" "$OUT/new/artifact.exe"
ls -la "$OUT/bin" "$OUT/old" "$OUT/new"
