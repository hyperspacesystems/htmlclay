#!/bin/bash
set -euo pipefail

VERSION="${VERSION:-$(grep 'var version' cmd/htmlclay/main.go | sed 's/.*"\(.*\)"/\1/')}"

target_goarch="$(go env GOARCH)"
GOOS= GOARCH= go run ./cmd/fetchtailwind -goos linux -goarch "$target_goarch"
node service/build.mjs --goos linux --goarch "$target_goarch"
CGO_ENABLED=0 go build -tags "tailwind_bundle service_bundle" -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o hyperclay ./cmd/htmlclay
go version -m hyperclay | grep -q -- '-tags=tailwind_bundle,service_bundle' || { echo "error: hyperclay was built without the Tailwind and service bundles" >&2; exit 1; }
./hyperclay update-info | grep -q '"service":true' || { echo "error: hyperclay does not carry the service" >&2; exit 1; }

echo "Built hyperclay v${VERSION}"
echo ""
echo "To install (into ~/.local/bin, no sudo):"
echo "  bash packaging/linux/install.sh"
echo ""
echo "To remove it again:"
echo "  bash packaging/linux/uninstall.sh"
