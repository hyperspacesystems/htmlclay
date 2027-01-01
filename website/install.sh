#!/usr/bin/env bash
# Installs Hyperclay Desktop on macOS or Linux for the person running it, with no sudo.
#
#   curl -fsSL https://htmlclay.com/install.sh | bash
#   curl -fsSL https://htmlclay.com/install.sh | bash -s -- --dry-run
#
# Versions and checksums are read from the release info file each time it runs, so this script
# never changes between releases. A file is installed only when its SHA-256 matches both the
# release info and SHA256SUMS. --dry-run stops after that check and says what it would install.
set -euo pipefail

# The last line is one braced command, so bash runs main only once it has read all of the script:
# a download cut short anywhere, even inside that line, runs nothing.
TEAM_ID="JC7YGGXYKH"

say() { printf '%s\n' "$*"; }
fail() { printf '%s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "This needs $1, which is not installed. Nothing was installed."; }

# One value from the release info: latest, files, or sha256:<file name>. jq when it is there; on
# macOS the built-in JavaScript, because /usr/bin/python3 there may be a stub that asks to install
# developer tools; on Linux python3.
release_value() {
  local file="$1" query="$2"
  if command -v jq >/dev/null 2>&1; then
    case "$query" in
      latest) jq -r '.latest // empty' "$file" 2>/dev/null ;;
      files) jq -r '.files[]? // empty' "$file" 2>/dev/null ;;
      sha256:*) jq -r --arg name "${query#sha256:}" '(.sha256 // {})[$name] // empty' "$file" 2>/dev/null ;;
    esac
  elif [ "$(uname -s)" = Darwin ]; then
    osascript -l JavaScript - "$file" "$query" 2>/dev/null <<'JS'
function run(argv) {
  const text = $.NSString.stringWithContentsOfFileEncodingError(argv[0], $.NSUTF8StringEncoding, null).js;
  const data = JSON.parse(text);
  const query = argv[1];
  if (query === 'latest') return String(data.latest || '');
  if (query === 'files') return (data.files || []).join('\n');
  if (query.startsWith('sha256:')) return String((data.sha256 || {})[query.slice(7)] || '');
  return '';
}
JS
  elif command -v python3 >/dev/null 2>&1; then
    python3 -I -c '
import json, sys
data = json.load(open(sys.argv[1]))
query = sys.argv[2]
if query == "latest": print(data.get("latest") or "")
elif query == "files": print("\n".join(data.get("files") or []))
elif query.startswith("sha256:"): print((data.get("sha256") or {}).get(query[7:]) or "")
' "$file" "$query" 2>/dev/null
  else
    fail "Reading the release info needs jq or python3. Nothing was installed."
  fi
}

sha256_of() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'
  else shasum -a 256 "$1" | awk '{print $1}'
  fi
}

fetch() {
  curl -q -fsSL --proto-redir '=https' --retry 2 --connect-timeout 20 --max-time 120 -o "$2" "$1" || fail "Could not download $1. Nothing was installed."
}

# The app itself is 100 to 200 MB, so on a slow connection it shows progress and gives up only
# when the transfer stalls for a minute, not after a fixed time.
fetch_large() {
  curl -q -fL --progress-bar --proto-redir '=https' --retry 2 --connect-timeout 20 --speed-limit 1024 --speed-time 60 -o "$2" "$1" \
    || fail "Could not download $1 (the connection stalled or dropped). Nothing was installed."
}

# Whether this person's own Hyperclay Desktop is running, so the install can stop before downloading.
running() {
  case "$1" in
    Darwin) pgrep -u "$(id -u)" -f "(Hyperclay Desktop|HTMLClay).app/Contents/MacOS/" >/dev/null 2>&1 ;;
    *) pgrep -u "$(id -u)" -x "hyperclay|htmlclay" >/dev/null 2>&1 ;;
  esac
}

main() {
  local base="${HTMLCLAY_RELEASE_BASE:-https://download.htmlclay.com}"
  base="${base%/}"
  local dry_run=0 arg
  for arg in "$@"; do
    case "$arg" in
      --dry-run) dry_run=1 ;;
      -h|--help) say "usage: install.sh [--dry-run]"; return 0 ;;
      *) fail "Unknown option: $arg (try --help)" ;;
    esac
  done

  # sudo would install for root and miss the person's own running copy.
  [ -z "${SUDO_USER:-}" ] || fail "Run this without sudo: Hyperclay Desktop installs for your own account. Nothing was installed."
  need curl
  local os arch file="" dest name
  os="$(uname -s)"
  arch="$(uname -m)"

  tmp="$(mktemp -d "${TMPDIR:-/tmp}/htmlclay-install.XXXXXX")"
  mount=""
  trap cleanup EXIT

  say "Reading the latest Hyperclay Desktop release..."
  fetch "$base/htmlclay-release-info.json" "$tmp/release-info.json"
  fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS"
  local version
  version="$(release_value "$tmp/release-info.json" latest)" \
    || fail "The release info could not be read (a Wi-Fi sign-in page can cause this). Nothing was installed."
  [ -n "$version" ] || fail "The release info names no version. Nothing was installed."

  case "$os" in
    Darwin)
      file="$(release_value "$tmp/release-info.json" files | grep -E '^(Hyperclay-Desktop|HTMLClay)-.+-universal\.dmg$' | head -n 1 || true)"
      if [ -w /Applications ]; then dest="/Applications"; else dest="$HOME/Applications"; fi
      ;;
    Linux)
      case "$arch" in
        x86_64|amd64) name="linux-amd64.tar.gz" ;;
        aarch64|arm64) name="linux-arm64.tar.gz" ;;
        *) fail "Hyperclay Desktop has no Linux build for $arch. Nothing was installed." ;;
      esac
      # Older releases were named htmlclay-linux-<arch>.
      file="$(release_value "$tmp/release-info.json" files | grep -xE "(Hyperclay-Desktop|htmlclay)-$name" | head -n 1 || true)"
      dest="${BIN_DIR:-$HOME/.local/bin}"
      case "$dest" in /*) ;; *) dest="$PWD/$dest" ;; esac
      ;;
    *) fail "This script installs Hyperclay Desktop on macOS and Linux. On Windows, use https://htmlclay.com/install.ps1." ;;
  esac
  [ -n "$file" ] || fail "The release has no Hyperclay Desktop file for this computer. Nothing was installed."

  local listed summed actual
  listed="$(release_value "$tmp/release-info.json" "sha256:$file")"
  summed="$(awk -v name="$file" '$2 == name || $2 == "*" name { print $1; exit }' "$tmp/SHA256SUMS")"
  [[ "$listed" =~ ^[0-9a-f]{64}$ && "$summed" =~ ^[0-9a-f]{64}$ ]] \
    || fail "The release does not list a checksum for $file. Nothing was installed."
  [ "$listed" = "$summed" ] || fail "The two checksum lists disagree. Nothing was installed."

  if [ "$dry_run" != 1 ] && running "$os"; then
    fail "Hyperclay Desktop is open. Quit it from the menu bar or tray icon, then run this again. Nothing was installed."
  fi

  say "Downloading Hyperclay Desktop $version ($file)..."
  fetch_large "$base/$file" "$tmp/$file"
  actual="$(sha256_of "$tmp/$file")"
  [ "$actual" = "$listed" ] || fail "The checksum does not match. Nothing was installed."
  say "Checksum matches."

  if [ "$dry_run" = 1 ]; then
    say "Dry run: would install Hyperclay Desktop $version to $dest."
    return 0
  fi

  if [ "$os" = Darwin ]; then install_macos "$tmp/$file" "$dest"; else install_linux "$tmp/$file" "$dest"; fi
}

cleanup() {
  if [ -n "${mount:-}" ]; then
    hdiutil detach -quiet "$mount" >/dev/null 2>&1 || hdiutil detach -quiet -force "$mount" >/dev/null 2>&1 || true
  fi
  if [ -n "${tmp:-}" ]; then rm -rf "$tmp"; fi
}

install_macos() {
  local dmg="$1" dest="$2" app name
  mount="$tmp/mount"
  mkdir -p "$mount"
  hdiutil attach -nobrowse -readonly -noautoopen -mountpoint "$mount" "$dmg" >/dev/null \
    || { mount=""; fail "Could not open the downloaded disk image. Nothing was installed."; }
  # Older releases held HTMLClay.app.
  for name in "Hyperclay Desktop.app" HTMLClay.app; do
    app="$mount/$name"
    [ ! -d "$app" ] || break
  done
  [ -d "$app" ] || fail "The disk image holds no Hyperclay Desktop. Nothing was installed."
  # Signed by Hyperclay Desktop's own Apple team, not just by someone Apple knows.
  /usr/bin/codesign --verify --deep --strict -R="anchor apple generic and certificate leaf[subject.OU] = \"$TEAM_ID\"" "$app" 2>/dev/null \
    || fail "Hyperclay Desktop's signature does not check out. Nothing was installed."
  /usr/sbin/spctl --assess --type execute "$app" 2>/dev/null \
    || fail "macOS does not accept this copy of Hyperclay Desktop. Nothing was installed."
  if running Darwin; then
    fail "Hyperclay Desktop is open. Quit it from the menu bar, then run this again. Nothing was installed."
  fi
  mkdir -p "$dest"
  local left
  for left in "$dest/$name.installing" "$dest/$name.previous"; do
    rm -rf "$left" 2>/dev/null || fail "Could not remove $left, left by an earlier install. Delete it in Finder, then run this again. Nothing was installed."
  done
  ditto "$app" "$dest/$name.installing" \
    || { rm -rf "$dest/$name.installing" 2>/dev/null; fail "Could not copy Hyperclay Desktop into $dest. Nothing was installed."; }
  # The installed copy moves aside in one step and comes back if the new one cannot take its
  # place, so a refused or interrupted update never leaves the person without Hyperclay Desktop.
  if [ -e "$dest/$name" ] && ! mv "$dest/$name" "$dest/$name.previous"; then
    rm -rf "$dest/$name.installing"
    fail "Could not replace $dest/$name. Your installed copy is unchanged."
  fi
  if ! mv "$dest/$name.installing" "$dest/$name"; then
    if [ -e "$dest/$name.previous" ]; then mv "$dest/$name.previous" "$dest/$name"; fi
    fail "Could not install to $dest/$name. Your installed copy is unchanged."
  fi
  rm -rf "$dest/$name.previous" 2>/dev/null || true
  say "Installed to $dest/$name."
  # Its first start replaces an older HTMLClay.app beside it (cmd/htmlclay/ownfile_darwin.go).
  /usr/bin/open "$dest/$name"
  say "Hyperclay Desktop is starting."
}

install_linux() {
  local tarball="$1" dest="$2" keep program
  if running Linux; then
    fail "Hyperclay Desktop is open. Quit it from the tray icon, then run this again. Nothing was installed."
  fi
  # The tarball's own installer prints an uninstall command inside the folder it ran from, so it
  # runs from a folder that stays.
  keep="${XDG_DATA_HOME:-$HOME/.local/share}/htmlclay/release"
  rm -rf "$keep"
  mkdir -p "$keep"
  tar -xzf "$tarball" -C "$keep"
  BIN_DIR="$dest" bash "$keep/install.sh"
  program="$dest/hyperclay"
  [ -x "$program" ] || program="$dest/htmlclay"
  if [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
    ("$program" >/dev/null 2>&1 &)
    say "Hyperclay Desktop is starting."
  else
    say "Start Hyperclay Desktop from your applications menu, or run: $program"
  fi
}

{ main "$@"; }
