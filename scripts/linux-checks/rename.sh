#!/bin/bash
# A person who has the public 2.4.0 gets Hyperclay Desktop, by the app's own update
# or by running the website's install command again. Afterwards one app is left, and
# everything that started the old one starts it: the menu entry and a dock pin (both
# run htmlclay.desktop), a double-click, the login entry and the command htmlclay.
# Then the uninstall command they were given in 2.4.0 removes all of it.
#
# It downloads the public release, so run-all.sh does not run it unless asked:
#   CHECKS=rename HTMLCLAY_BIN=<a build with -X main.updateChannel=stable> bash scripts/linux-checks/run-all.sh
# It needs the tools named below. A test box has no root to install them, so there
# download libgtk-3-bin, xdg-utils and desktop-file-utils, and unpack them onto PATH.
if [ $# -eq 0 ]; then
  for tool in xvfb-run dbus-run-session gtk-launch gio xdg-mime update-desktop-database; do
    command -v "$tool" > /dev/null || { echo "FAIL [rename] $tool is missing" >&2; exit 1; }
  done
  status=0
  for way in update install; do xvfb-run -a dbus-run-session -- bash "$0" "$way" || status=1; done
  exit $status
fi
WAY="$1"
source "$(dirname "$0")/lib.sh"
export XDG_CURRENT_DESKTOP=GNOME

BINS="$HOME/.local/bin"; DOCS="$HOME/docs"
MENU="$XDG_DATA_HOME/applications/htmlclay.desktop"
LOGIN="$XDG_CONFIG_HOME/autostart/htmlclay.desktop"
UNINSTALL="$XDG_DATA_HOME/htmlclay/release/uninstall.sh"

within() { local tries=$(($1 * 5)); shift; while ! "$@"; do [ $((tries -= 1)) -gt 0 ] || return 1; sleep 0.2; done; }
programs() { pgrep -u "$(id -u)" -x 'hyperclay|htmlclay' || true; }
none() { [ -z "$(programs)" ]; }
only() { local pid; pid="$(programs)"; [ "$(wc -w <<<"$pid")" -eq 1 ] && [ "$(readlink "/proc/$pid/exe")" = "$1" ]; }
opened() { grep -q "$1" "$LAB/opened-urls" 2>/dev/null; }
menu_runs() { grep -qxF "Exec=\"$1\" %f" "$MENU"; }
login_runs() { grep -qF "Exec=\"$1\"" "$LOGIN" 2>/dev/null; }
quit() { programs | xargs -r kill -TERM; within 20 none || fail "the app did not quit"; }
person() { rm -f "$LAB/opened-urls"; "$@" > "$LAB/person.log" 2>&1 || fail "$* exited $?: $(cat "$LAB/person.log")"; }
log_and_quit() { keep "$XDG_CONFIG_HOME/htmlclay/htmlclay.log"; programs | xargs -r kill -KILL; [ -z "$FEED" ] || kill "$FEED"; finish; }
FEED=""; trap log_and_quit EXIT

trust_folder "$DOCS" '"startOnLogin":true,'
for name in one two three; do echo '<!doctype html><html><body>x</body></html>' > "$DOCS/$name.htmlclay"; done

bash "$REPO/website/install.sh" > "$LAB/install-old.log" 2>&1 || fail "installing the public release: $(cat "$LAB/install-old.log")"
[ -f "$BINS/htmlclay" ] && [ ! -L "$BINS/htmlclay" ] && [ ! -e "$BINS/hyperclay" ] || fail "the public release already has the new name; this check starts from 2.4.0"
within 30 only "$BINS/htmlclay" || fail "the public release did not start"
person gtk-launch htmlclay "$DOCS/one.htmlclay"
within 30 opened one.htmlclay || fail "the public release did not open a file"
within 10 login_runs "$BINS/htmlclay" || fail "the public release does not start at login"
quit
pass "$WAY: before, the public release is installed, opens files and starts at login"

if [ "$WAY" = update ]; then
  cp "$BIN" "$BINS/.htmlclay.new" && mv -f "$BINS/.htmlclay.new" "$BINS/htmlclay"
else
  case "$(uname -m)" in x86_64) arch=amd64 ;; *) arch=arm64 ;; esac
  name="Hyperclay-Desktop-linux-$arch.tar.gz"
  mkdir -p "$LAB/stage" "$LAB/release"
  cp "$BIN" "$LAB/stage/hyperclay"
  for f in htmlclay.desktop htmlclay-mime.xml htmlclay.png htmlclay.svg application-x-htmlclay.png application-x-htmlclay.svg install-icon.sh install.sh uninstall.sh; do
    cp "$REPO/packaging/linux/$f" "$LAB/stage/"
  done
  tar czf "$LAB/release/$name" -C "$LAB/stage" .
  sum="$(sha256sum "$LAB/release/$name" | cut -d' ' -f1)"
  echo "$sum  $name" > "$LAB/release/SHA256SUMS"
  printf '{"latest":"9.0.2","files":["%s"],"sha256":{"%s":"%s"}}\n' "$name" "$name" "$sum" > "$LAB/release/htmlclay-release-info.json"
  python3 -m http.server 8127 --bind 127.0.0.1 --directory "$LAB/release" > "$LAB/feed.log" 2>&1 & FEED=$!
  within 10 curl -fsS -o /dev/null http://127.0.0.1:8127/SHA256SUMS || fail "the local release is not served"
  HTMLCLAY_RELEASE_BASE=http://127.0.0.1:8127 bash "$REPO/website/install.sh" > "$LAB/install-new.log" 2>&1 || fail "installing over 2.4.0: $(cat "$LAB/install-new.log")"
  within 30 only "$BINS/hyperclay" || fail "the install did not start the new app"
  quit
fi

person gtk-launch htmlclay "$DOCS/one.htmlclay"
within 30 opened one.htmlclay || fail "a dock pin or the menu entry does not open a file"
within 10 only "$BINS/hyperclay" || fail "not one program at $BINS/hyperclay: $(for p in $(programs); do readlink "/proc/$p/exe"; done)"
[ "$(readlink "$BINS/htmlclay")" = hyperclay ] || fail "the old name is not a link to the program"
[ -z "$(find "$BINS" -name '.htmlclay*')" ] || fail "left in $BINS: $(ls -A "$BINS")"
pass "$WAY: a dock pin and the menu entry start one app, $BINS/hyperclay"

within 10 menu_runs "$BINS/hyperclay" || fail "the menu entry runs $(grep '^Exec=' "$MENU")"
grep -qx 'Name=Hyperclay Desktop' "$MENU" || fail "the menu entry says $(grep '^Name=' "$MENU")"
[ "$(find "$XDG_DATA_HOME/applications" -name '*.desktop' | wc -l)" -eq 1 ] || fail "the menu holds $(ls "$XDG_DATA_HOME/applications")"
pass "$WAY: the menu has one entry, named Hyperclay Desktop"

person gio open "$DOCS/two.htmlclay"
within 30 opened two.htmlclay || fail "a double-clicked file does not open"
mv "$DOCS/three.htmlclay" "$DOCS/three.hyperclay"
person gio open "$DOCS/three.hyperclay"
within 30 opened three.hyperclay || fail "a double-clicked .hyperclay file does not open"
only "$BINS/hyperclay" || fail "a double-click started a second program"
pass "$WAY: a double-clicked file opens, with either ending"

for word in htmlclay hyperclay; do "$BINS/$word" wire help > /dev/null 2>&1 || fail "the command $word does not run"; done
pass "$WAY: the commands htmlclay and hyperclay run"

within 10 login_runs "$BINS/hyperclay" || fail "the login entry runs $(grep '^Exec=' "$LOGIN")"
quit
person gio launch "$LOGIN"
within 30 only "$BINS/hyperclay" || fail "the login entry does not start it"
pass "$WAY: it starts at login"

quit
bash "$UNINSTALL" > "$LAB/uninstall.log" 2>&1 || fail "uninstall.sh exited $?: $(cat "$LAB/uninstall.log")"
for left in "$BINS/hyperclay" "$BINS/htmlclay" "$MENU" "$LOGIN"; do
  [ ! -e "$left" ] && [ ! -L "$left" ] || fail "uninstall.sh left $left"
done
[ -s "$XDG_CONFIG_HOME/htmlclay/config.json" ] || fail "uninstall.sh removed the settings"
pass "$WAY: the uninstall command from 2.4.0 removes the app and keeps the settings"
