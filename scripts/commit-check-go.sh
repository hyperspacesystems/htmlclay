#!/usr/bin/env bash
# Fast commit-time cross-compile check for touched Go packages on windows/amd64 and linux/amd64.
# Uses `go test -exec=/usr/bin/true` rather than `-c -o dir/` because htmlclay has multiple
# packages sharing a basename (assets.test, service.test), and filters packages per target
# via `go list -e` so Linux-only packages (e.g. internal/dbustest) do not fail Windows.
set -euo pipefail

if [ "$#" -eq 0 ]; then
  exit 0
fi

all_pkgs=0
declare -a raw_pkgs=()

for f in "$@"; do
  case "$f" in
    go.mod|go.sum)
      all_pkgs=1
      ;;
    *.go)
      dir=$(dirname "$f")
      if [ -d "$dir" ] && ls "$dir"/*.go >/dev/null 2>&1; then
        pkg="./${dir#./}"
        [ "$dir" = "." ] && pkg="."
        raw_pkgs+=("$pkg")
      fi
      ;;
  esac
done

if [ "$all_pkgs" -eq 1 ]; then
  pkgs=("./...")
else
  if [ "${#raw_pkgs[@]}" -eq 0 ]; then
    exit 0
  fi
  pkgs=()
  while IFS= read -r p; do
    [ -n "$p" ] && pkgs+=("$p")
  done < <(printf '%s\n' "${raw_pkgs[@]}" | sort -u)
fi

if ! command -v go >/dev/null 2>&1; then
  echo "go is not on PATH" >&2
  exit 75
fi

tmp_dir=$(mktemp -d)
trap 'rm -rf "$tmp_dir"' EXIT

check_target() {
  local os="$1"
  local err_file="$tmp_dir/list-err-$os"
  local list_out line
  if ! list_out=$(CGO_ENABLED=0 GOFLAGS=-mod=readonly GOOS="$os" GOARCH=amd64 go list -e \
    -f '{{if or .GoFiles .TestGoFiles .XTestGoFiles}}KEEP:{{.ImportPath}}{{else if .Error}}ERR:{{.Error.Err}}{{end}}' \
    "${pkgs[@]}" 2>"$err_file"); then
    sed "s/^/[$os] /" "$err_file" >&2
    return 1
  fi

  local -a kept=()
  local failed=0
  while IFS= read -r line; do
    case "$line" in
      KEEP:*)
        kept+=("${line#KEEP:}")
        ;;
      ERR:*'build constraints exclude all Go files'*)
        ;;
      ERR:*)
        printf '[%s] %s\n' "$os" "${line#ERR:}" >&2
        failed=1
        ;;
    esac
  done <<< "$list_out"

  if [ "$failed" -ne 0 ]; then
    return 1
  fi
  if [ "${#kept[@]}" -eq 0 ]; then
    return 0
  fi

  local test_out
  if ! test_out=$(CGO_ENABLED=0 GOFLAGS=-mod=readonly GOOS="$os" GOARCH=amd64 go test -exec=/usr/bin/true -run='^$' -count=1 "${kept[@]}" 2>&1); then
    printf '%s\n' "$test_out" | sed "s/^/[$os] /" >&2
    return 1
  fi
}

check_target windows &
p_win=$!
check_target linux &
p_lin=$!

rc=0
wait "$p_win" || rc=1
wait "$p_lin" || rc=1
exit "$rc"
