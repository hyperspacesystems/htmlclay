#!/bin/bash
# Checks, in a virtual Mac kept for tests, that a Mac with HTML Clay ends with one
# Hyperclay Desktop, and that everything that opened the old app opens the new one.
#
# Usage: scripts/rename-check-mac.sh <case>
#
#   update           Restart to Update, while three open tabs keep saving
#   quit             a plain quit with the update waiting, then a double-clicked file
#   unsaved          a tab has unsaved edits when the update lands, so the name waits for the next start
#   broken           the new version never serves, so the old one comes back under its old name
#   beside-running   the new download opened with a file, while the public release runs
#   beside-stopped   the same, with the public release closed
#   beside-waiting   the same, while the old app has an update waiting
#   beside-unsaved   the same, while the old app has unsaved edits, so both stay
#   noadmin          the new download in the home of an account that may not change /Applications
#   soon             the update, and nothing after it: for a restart of the Mac within a minute, before the app is
#                    registered at login under its new path
#   login            after one of the cases above and a restart of the Mac: the app started at login
#   candidate        the public release takes the update of a release candidate, with the real update key, from a
#                    copy of download.htmlclay.com that runs in this computer
#
#   HTMLCLAY_REHEARSAL_VM=1     this removes an installed app and its settings, so only there
#   HTMLCLAY_REHEARSAL_BUILT    the folder scripts/build-rehearsal-mac.sh made, with a folder tools
#                               in it: node, updaterehearsal, upgrade-ledger.mjs and HTMLClay-public.dmg
#   HTMLCLAY_REHEARSAL_PASSWORD the password of this account, for sudo
#   HTMLCLAY_REHEARSAL_CANDIDATE for candidate: a folder with its appcast.xml and its .app.zip, or "live" for the
#                               update that download.htmlclay.com offers now
#
# The last line is "RENAME OK <case>" or "RENAME FAILED <case>: <number>". Exit codes: 0, 1, and 2 for setup.
set -uo pipefail

CASE="$1"
BUILT="$HTMLCLAY_REHEARSAL_BUILT"
[ "$HTMLCLAY_REHEARSAL_VM" = 1 ] && [ -d "$BUILT/tools" ] || { echo "set HTMLCLAY_REHEARSAL_VM=1 and HTMLCLAY_REHEARSAL_BUILT"; exit 2; }

ID=com.htmlclay.HTMLClay
OLD=/Applications/HTMLClay.app
NEW="/Applications/Hyperclay Desktop.app"
CONFIG="$HOME/Library/Application Support/htmlclay"
LOG="$CONFIG/htmlclay.log"
DOCS="$HOME/rename-check"
MORE="$HOME/rename-check-2"
OUT="$HOME/rename-check-out/$CASE"
PORT=1212
FAILED=0
FEED_PID=""
LEDGER_PID=""
UNSAVED_PID=""

say() { echo "     $*"; }
check() { local what="$1"; shift; if "$@"; then echo "PASS $what"; else FAILED=$((FAILED + 1)); echo "FAIL $what"; fi; }
within() { local tries=$(($1 * 5)); shift; while ! "$@"; do [ $((tries -= 1)) -gt 0 ] || return 1; sleep 0.2; done; }
root() { echo "$HTMLCLAY_REHEARSAL_PASSWORD" | sudo -S -p '' "$@"; }
key() { plutil -extract "$2" raw -o - "$1" 2>/dev/null; }
version() { key "$1/Contents/Info.plist" CFBundleShortVersionString; }

# The app's own program, not its host or its service. After a restart it is named by the path it runs from.
apps() { ps -axo comm= | grep -E '/Contents/MacOS/htmlclay$'; }
none() { [ -z "$(apps)" ] && ! pgrep -x htmlclay-host >/dev/null; }
only() { [ "$(apps)" = "$1/Contents/MacOS/htmlclay" ]; }
answers() { curl -s -o /dev/null -m 3 "http://127.0.0.1:$PORT/"; }
served() { grep -qF "Serving $1 at http" "$LOG" 2>/dev/null; }
settled() { [ -f "$CONFIG/updates/state.json" ] && [ "$(key "$CONFIG/updates/state.json" phase)" != applying ]; }
is_app() { [ -d "$1" ] && [ ! -L "$1" ]; }
gone() { [ ! -e "$1" ] && [ ! -L "$1" ]; }
hidden_link() { [ "$(readlink "$OLD")" != "" ] && [ "$(cd "$OLD" && pwd -P)" = "$NEW" ] && ls -ldO "$OLD" | grep -q hidden; }
one_app() {
  local found
  found="$(find /Applications "$HOME/Applications" -maxdepth 1 -name '*.app' ! -type l 2>/dev/null | while read -r app; do
    [ "$(key "$app/Contents/Info.plist" CFBundleIdentifier)" = $ID ] && echo "$app"; done)"
  [ "$found" = "$1" ] || { say "the apps are: $found"; return 1; }
}
login_item() { root sfltool dumpbtm 2>/dev/null | awk -v RS='\n #' '/Identifier: .*com.htmlclay.HTMLClay/ && /Type: app/' ; }
dock_icon() {
  local icons; icons="$(defaults read com.apple.dock persistent-apps | grep _CFURLString\")"
  [ "$(grep -c . <<<"$icons")" = 1 ] && grep -qF "file://$(sed 's/ /%20/g' <<<"$1")/" <<<"$icons" || { say "the Dock has: $icons"; return 1; }
}
login_on() { login_item | grep 'Disposition' | grep -q '\[enabled, allowed'; }
# One answer of macOS for both questions: 60 seconds after its first start under the new name the app signs off and on again.
login_at() {
  local item; item="$(login_item)"
  grep -q '\[enabled, allowed' <<<"$item" && grep URL <<<"$item" | grep -qF "file://$(sed 's/ /%20/g' <<<"$1")/"
}
login_says() { say "$(login_item | grep -E 'URL|Disposition' | tr -s ' ' | tr '\n' ' ')"; }

# The ordinary Quit, which needs no permission to control other apps.
quit_app() {
  osascript -l JavaScript -e 'ObjC.import("AppKit"); const all = $.NSRunningApplication.runningApplicationsWithBundleIdentifier("'$ID'"); for (let i = 0; i < all.count; i++) all.objectAtIndex(i).terminate;' >/dev/null
}
quit() { quit_app; within 40 none || { echo "FAIL the app did not quit: $(apps)"; FAILED=$((FAILED + 1)); }; }

page_token() {
  local host="$1" path="$2"
  curl -s -m 3 -H "Host: $host" -H 'Sec-Fetch-Dest: document' -H 'Sec-Fetch-Site: none' "http://127.0.0.1:$PORT$path" | sed -n 's/.*savetoken="\([^"]*\)".*/\1/p' | head -1
}
# report FILE true|false says what an open tab says about its unsaved edits.
report() {
  local url host path token
  url="$(grep -F "Serving $1 at http" "$LOG" | tail -1 | sed 's/.* at http/http/')"
  host="$(echo "$url" | cut -d/ -f3)"; path="/$(echo "$url" | cut -d/ -f4-)"
  token="$(page_token "$host" "$path")"
  [ -n "$token" ] || return 1
  curl -s -f -o /dev/null -m 3 -X POST -H "Host: $host" -H "Origin: http://$host" -H 'Sec-Fetch-Site: same-origin' -H 'Content-Type: application/json' \
    --data "{\"tab\":\"rename-check\",\"seq\":$(ruby -e 'puts (Time.now.to_f * 1000).to_i'),\"unsaved\":$2}" "http://127.0.0.1:$PORT/_/unsaved/$token"
}
# update_ready VERSION: the pages offer Update to it, so it installs at the next quit.
update_ready() {
  local jar="$OUT/cookies" token
  curl -s -L -m 5 --resolve "htmlclay.localhost:$PORT:127.0.0.1" -b "$jar" -c "$jar" -o "$OUT/page.html" "http://htmlclay.localhost:$PORT/"
  token="$(sed -n 's/.*<meta name="workspace-token" content="\([^"]*\)".*/\1/p' "$OUT/page.html" | head -1)"
  curl -s -m 5 --resolve "htmlclay.localhost:$PORT:127.0.0.1" -b "$jar" -H "X-Workspace-Token: $token" -o "$OUT/snapshot.json" "http://htmlclay.localhost:$PORT/api/app/snapshot"
  ruby -rjson -e 'exit((JSON.parse(File.read(ARGV[0]))["update"] || {})["ready"] == ARGV[1])' "$OUT/snapshot.json" "$1" 2>/dev/null
}

clean() {
  pkill -x htmlclay; pkill -x htmlclay-host; pkill -f "httpd . -b 127.0.0.1 -p 8123"; within 10 none
  root rm -rf "$OLD" "$NEW"
  rm -rf "$CONFIG" "$DOCS" "$MORE" "$HOME/Library/Caches/$ID" "$OUT"
  root rm -rf /Users/plain/Applications
  defaults delete $ID >/dev/null 2>&1
  defaults delete com.apple.dock persistent-apps >/dev/null 2>&1
  mkdir -p "$CONFIG" "$DOCS" "$MORE" "$HOME/loose" "$OUT"
}
serve_feed() {
  (cd "$1" && exec ruby -run -e httpd . -b 127.0.0.1 -p 8123 >"$OUT/feed.log" 2>&1) & FEED_PID=$!
  within 10 grep -q "WEBrick::HTTPServer#start" "$OUT/feed.log" || { echo "FAIL the update is not on offer: $(grep -m1 Errno "$OUT/feed.log")"; exit 2; }
  within 20 curl -s -f -o /dev/null http://127.0.0.1:8123/appcast.xml || { echo "FAIL the update list is not served"; exit 2; }
}
# serve_site FOLDER: download.htmlclay.com is this computer now, with a certificate only this computer trusts.
serve_site() {
  local host=download.htmlclay.com
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=$host" -addext "subjectAltName=DNS:$host" \
    -addext "extendedKeyUsage=serverAuth" -keyout "$OUT/site.key" -out "$OUT/site.crt" 2>/dev/null
  root security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain "$OUT/site.crt"
  root sh -c "grep -q ' $host' /etc/hosts || echo '127.0.0.1 $host' >>/etc/hosts; dscacheutil -flushcache; killall -HUP mDNSResponder"
  cat >"$OUT/site.js" <<'JS'
const fs = require('fs'), https = require('https'), path = require('path');
const [folder, out] = process.argv.slice(2);
https.createServer({ key: fs.readFileSync(out + '/site.key'), cert: fs.readFileSync(out + '/site.crt') }, (req, res) => {
  const file = path.join(folder, path.basename(new URL(req.url, 'https://x').pathname));
  const found = fs.existsSync(file);
  console.log(found ? 200 : 404, req.url);
  res.writeHead(found ? 200 : 404, { 'content-type': file.endsWith('.xml') ? 'application/xml' : 'application/zip', ...(found && { 'content-length': fs.statSync(file).size }) });
  found ? fs.createReadStream(file).pipe(res) : res.end();
}).listen(443);
JS
  root "$BUILT/tools/node" "$OUT/site.js" "$1" "$OUT" >"$OUT/site.log" 2>&1 &
  within 20 curl -s -f -o /dev/null "https://$host/update/macos/appcast.xml" || { echo "FAIL the copy of $host is not served: $(tail -3 "$OUT/site.log")"; exit 2; }
}
pin() {
  defaults write com.apple.dock persistent-apps -array "<dict><key>tile-data</key><dict><key>file-data</key><dict><key>_CFURLString</key><string>file://$OLD/</string><key>_CFURLStringType</key><integer>15</integer></dict></dict><key>tile-type</key><string>file-tile</string></dict>"
  killall Dock; sleep 4
}
# A connected folder, with hyperclay.com out of reach: a new name must not cost a person the connection. The key is
# kept the way the app keeps it, and its value opens nothing.
connect_folder() {
  quit
  root sh -c 'grep -q " hyperclay.com" /etc/hosts || echo "127.0.0.1 hyperclay.com" >>/etc/hosts'
  security add-generic-password -U -s com.htmlclay.sync.default -a sync-key -w "hcsk_$(printf 'ab%.0s' $(seq 32))"
  "$BUILT/tools/node" - "$CONFIG" "$MORE" <<'JS'
const fs = require('fs');
const [dir, folder] = process.argv.slice(2);
const root = JSON.parse(fs.readFileSync(dir + '/config.json', 'utf8')).workspaceFolders.find((row) => row.path === folder);
const who = { username: 'maya', displayName: 'Maya', role: 'owner' };
fs.writeFileSync(dir + '/sync.json', JSON.stringify({
  v: 1, deviceId: 'rename-check', paused: false, keyRefused: null, notified: [],
  account: { actorId: 5, username: 'maya', fullName: 'Maya', keySuffix: 'abab', keyStore: 'system', connectedAt: '2026-12-31T00:00:00Z' },
  accounts: [{ accountId: 5, kind: 'personal', ...who, folderId: root.id, sync: { enabled: true, reason: null }, webUrl: null }],
  syncSessions: [{ id: 'rename-check-1', rootId: root.id, accountId: 5, kind: 'personal', cached: who, paused: null, legacyMetaDir: null, enabled: true }],
}));
JS
  # The first start already asked for an update, and the app asks once a day.
  defaults delete $ID SULastCheckTime >/dev/null 2>&1
  [ -z "$1" ] || serve_feed "$1"
  open "$OLD"
  within 60 answers || { echo "FAIL the old app did not start with a connected folder"; exit 2; }
}
folder_syncs() {
  local said; said="$("$1/Contents/MacOS/htmlclay" sync status 2>&1)"
  grep -q "maya (personal, owner): syncing" <<<"$said" && grep -q "key ending abab" <<<"$said" && ! grep -q "sync key could not be read" "$LOG" || { say "$said"; return 1; }
}
# before APP [FEED]: a person's Mac with this copy of the old app, in use, and the update in FEED on offer.
before() {
  ditto "$1" "$OLD"
  printf '{"startOnLogin": true, "workspaceFolders": [{"path": "%s"}, {"path": "%s"}]}\n' "$DOCS" "$MORE" >"$CONFIG/config.json"
  for file in "$DOCS/a" "$MORE/b" "$HOME/loose/c" "$DOCS/later" "$DOCS/again"; do
    printf '<!DOCTYPE html><html><body><p>%s</p></body></html>\n' "$(basename "$file")" >"$file.htmlclay"
  done
  defaults write $ID welcomeDone -bool true
  open "$OLD"
  within 60 answers || { echo "FAIL the old app never answered"; exit 2; }
  for file in "$DOCS/a" "$MORE/b" "$HOME/loose/c"; do open -a "$OLD" "$file.htmlclay"; within 20 served "$(basename "$file").htmlclay" || { echo "FAIL the old app did not open $file"; exit 2; }; done
  connect_folder "${2:-}"
  check "before: a folder syncs with hyperclay.com" folder_syncs "$OLD"
  # The app registers itself a minute after its first start.
  within 90 login_on
  check "before: $(version "$OLD") starts at login" login_on
  pin
  check "before: one app, $OLD" one_app "$OLD"
}
start_ledger() {
  "$BUILT/tools/node" "$BUILT/tools/upgrade-ledger.mjs" --port $PORT --config "$CONFIG" --out "$OUT" --mode "$1" --stop-file "$OUT/ledger.stop" --times "$OUT" \
    --versions-tool "$BUILT/tools/updaterehearsal" "$DOCS/a.htmlclay" "$MORE/b.htmlclay" "$HOME/loose/c.htmlclay" >"$OUT/ledger.out" 2>"$OUT/ledger.err" & LEDGER_PID=$!
  within 30 test -f "$OUT/ledger-ready" || { echo "FAIL the tabs never saved: $(tail -3 "$OUT/ledger.out" "$OUT/ledger.err")"; exit 2; }
  ( while [ "$(version "$OLD")" != 9.0.2 ]; do sleep 0.05; done; ruby -e 'puts (Time.now.to_f * 1000).to_i' >"$OUT/version-changed.ms"
    while ! is_app "$NEW"; do sleep 0.05; done; ruby -e 'puts (Time.now.to_f * 1000).to_i' >"$OUT/renamed.ms" ) &
}
stop_ledger() {
  touch "$OUT/ledger.stop"; within 40 eval '! kill -0 $LEDGER_PID 2>/dev/null'
  say "$(tail -1 "$OUT/ledger.out")"
  check "no save was lost" grep -q '^LEDGER OK' "$OUT/ledger.out"
}
update_now() {
  local answer="" try
  for try in $(seq 1 12); do
    answer="$("$OLD/Contents/MacOS/htmlclay" update-now --version "$1" 2>&1 | tail -1)"
    [ "$answer" != accepted ] || break
    sleep 2
  done
  say "Restart to Update: $answer"
}
new_download() { ditto "$BUILT/new/Hyperclay Desktop.app" "$NEW"; }

# after: what must be true at the end of every case that ends with the new name.
after() {
  check "one program runs, from $NEW" within 60 only "$NEW"
  check "it answers" within 60 answers
  check "it is $(version "$NEW"), and the only app" one_app "$NEW"
  [ "$OLD" = "$NEW" ] || check "the old path is a hidden link to it" hidden_link
  check "its signature is valid" codesign --verify --deep --strict "$NEW"
  open "$DOCS/later.htmlclay"
  check "a double-clicked file opens" within 30 served later.htmlclay
  printf '<!DOCTYPE html><html><body><p>new</p></body></html>\n' >"$DOCS/new.hyperclay"
  open "$DOCS/new.hyperclay"
  check "and one with the new ending" within 30 served new.hyperclay
  check "still one program runs" only "$NEW"
  for path in "$OLD" "$NEW"; do check "the command in $path runs" eval '"$path/Contents/MacOS/htmlclay" wire help >/dev/null 2>&1'; done
  check "the folder still syncs" folder_syncs "$NEW"
  check "the icon in the Dock opens it" within 20 dock_icon "$NEW"
  check "it starts at login, from its new path" within 90 login_at "$NEW"
  login_says
  sleep 75
  check "75 seconds later it still does" login_at "$NEW"
  login_says
  quit
  open "$OLD"
  check "the old path starts it again" within 60 only "$NEW"
  within 60 answers
  open "$DOCS/again.htmlclay"
  check "and a file opens again" within 30 served again.htmlclay
  check "nothing of the old app came back" one_app "$NEW"
  say "in the Trash: $(ls "$HOME/.Trash" 2>&1 | tr '\n' ' ')"
}
finish() {
  [ -z "$UNSAVED_PID" ] || kill "$UNSAVED_PID" 2>/dev/null
  [ -z "$FEED_PID" ] || kill "$FEED_PID" 2>/dev/null
  [ -z "$LEDGER_PID" ] || kill "$LEDGER_PID" 2>/dev/null
  cp "$LOG" "$OUT/htmlclay.log" 2>/dev/null
  if [ $FAILED -gt 0 ]; then tail -40 "$LOG" 2>/dev/null | sed 's/^/LOG /'; echo "RENAME FAILED $CASE: $FAILED"; exit 1; fi
  echo "RENAME OK $CASE"
}
public_release() {
  local mounted="$OUT/dmg"
  mkdir -p "$mounted"
  hdiutil attach -quiet -nobrowse -readonly -mountpoint "$mounted" "$BUILT/tools/HTMLClay-public.dmg" || { echo "FAIL the public release does not open"; exit 2; }
  # Since 2.5.0 the public release has the new name already, so the update stays at one path.
  [ -d "$mounted/HTMLClay.app" ] || OLD="$NEW"
  ditto "$mounted/$(basename "$OLD")" "$OUT/public/HTMLClay.app"
  hdiutil detach -quiet "$mounted"
  say "the old side is the public $(version "$OUT/public/HTMLClay.app")"
}
name_waits() { is_app "$OLD" && gone "$NEW" && only "$OLD"; }

case "$CASE" in
  update)
    clean; before "$BUILT/old/HTMLClay.app" "$BUILT/feed"
    start_ledger next
    update_now 9.0.2
    check "the app takes the new name after the update" within 150 only "$NEW"
    within 60 answers; sleep 5
    say "renamed $(($(cat "$OUT/renamed.ms") - $(cat "$OUT/version-changed.ms"))) ms after the new version was in place"
    stop_ledger
    after ;;
  quit)
    clean; before "$BUILT/old/HTMLClay.app" "$BUILT/feed"
    check "the update is ready" within 150 update_ready 9.0.2
    quit_app
    check "the quit installs it" within 90 eval '[ "$(version "$OLD")" = 9.0.2 ]'
    check "and nothing runs once it is judged" within 120 eval 'settled && none'
    check "the name has not changed yet" eval 'is_app "$OLD" && gone "$NEW"'
    open "$DOCS/a.htmlclay"
    check "a double-clicked file starts it under the new name" within 60 only "$NEW"
    check "and the file opens" within 30 eval '[ "$(grep -cF "Serving a.htmlclay at http" "$LOG")" -ge 2 ]'
    after ;;
  unsaved)
    clean; before "$BUILT/old/HTMLClay.app" "$BUILT/feed"
    ( while :; do [ "$(version "$OLD")" != 9.0.2 ] || report a.htmlclay true; sleep 0.2; done ) >/dev/null 2>&1 & UNSAVED_PID=$!
    update_now 9.0.2
    check "the update lands" within 120 eval '[ "$(version "$OLD")" = 9.0.2 ] && only "$OLD" && answers && settled'
    sleep 60
    check "a minute later the app still runs, under the old name" name_waits
    kill $UNSAVED_PID; UNSAVED_PID=""; sleep 1
    check "the edit is saved" report a.htmlclay false
    quit
    open "$OLD"
    check "the next start takes the new name" within 60 only "$NEW"
    after ;;
  broken)
    clean; before "$BUILT/old/HTMLClay.app" "$BUILT/feed-broken"
    update_now 9.0.3
    check "the update is taken back" within 240 eval '[ "$(key "$CONFIG/updates/state.json" failed.version)" = 9.0.3 ]'
    check "9.0.1 runs again under its old name" within 60 eval '[ "$(version "$OLD")" = 9.0.1 ] && name_waits && answers'
    check "it is the only app" one_app "$OLD"
    open "$DOCS/later.htmlclay"
    check "a double-clicked file opens" within 30 served later.htmlclay ;;
  beside-running|beside-stopped)
    clean; public_release; before "$OUT/public/HTMLClay.app"
    [ "$CASE" = beside-running ] || quit
    new_download
    open -a "$NEW" "$DOCS/a.htmlclay"
    check "the new app replaces it" within 120 only "$NEW"
    check "and the file opens" within 30 eval '[ "$(grep -cF "Serving a.htmlclay at http" "$LOG")" -ge 2 ]'
    after ;;
  beside-waiting)
    clean; before "$BUILT/old/HTMLClay.app" "$BUILT/feed"
    check "the update is ready" within 150 update_ready 9.0.2
    new_download
    open -a "$NEW" "$DOCS/a.htmlclay"
    check "the new app replaces it" within 180 only "$NEW"
    check "and the file opens" within 30 eval '[ "$(grep -cF "Serving a.htmlclay at http" "$LOG")" -ge 2 ]'
    after ;;
  beside-unsaved)
    clean; public_release; before "$OUT/public/HTMLClay.app"
    check "a tab has unsaved edits" report a.htmlclay true
    new_download
    open -a "$NEW" "$DOCS/later.htmlclay"
    sleep 75
    check "the old app still runs" eval 'apps | grep -qxF "$OLD/Contents/MacOS/htmlclay"'
    check "both apps are still there" eval 'is_app "$OLD" && is_app "$NEW"'
    say "running: $(apps | tr '\n' ' ')" ;;
  candidate)
    clean; public_release
    offer="$HTMLCLAY_REHEARSAL_CANDIDATE/appcast.xml"
    if [ "$HTMLCLAY_REHEARSAL_CANDIDATE" = live ]; then
      offer="$OUT/appcast.xml"; curl -fsS -o "$offer" https://download.htmlclay.com/update/macos/appcast.xml || { echo "FAIL the site does not answer"; exit 2; }
    else
      serve_site "$HTMLCLAY_REHEARSAL_CANDIDATE"
    fi
    offered="$(grep -oE '<sparkle:version>[^<]+' "$offer" | head -1 | cut -d'>' -f2)"
    before "$OUT/public/HTMLClay.app"
    update_now "$offered"
    # The app forgets the question after 60 seconds, and a real download takes longer than that.
    ( while sleep 30 && [ "$(version "$OLD")" != "$offered" ]; do "$OLD/Contents/MacOS/htmlclay" update-now --version "$offered"; done ) >/dev/null 2>&1 &
    if [ "$OLD" = "$NEW" ]; then
      check "the public release takes $offered" within 1200 eval '[ "$(version "$NEW")" = "$offered" ] && settled && only "$NEW" && answers'
    else
      check "the public release takes $offered under the new name" within 1200 only "$NEW"
    fi
    after
    [ ! -f "$OUT/site.js" ] || root pkill -f "$OUT/site.js" ;;
  noadmin)
    clean; ditto "$BUILT/old/HTMLClay.app" "$OLD"
    id plain >/dev/null 2>&1 || root sysadminctl -addUser plain -password plain 2>/dev/null
    root chown -R root:admin "$OLD"
    root mkdir -p /Users/plain/Applications
    root ditto "$BUILT/new/Hyperclay Desktop.app" "/Users/plain/Applications/Hyperclay Desktop.app"
    root chown -R plain /Users/plain/Applications
    said="$(cd / && echo "$HTMLCLAY_REHEARSAL_PASSWORD" | sudo -S -p '' -H -u plain "/Users/plain/Applications/Hyperclay Desktop.app/Contents/MacOS/htmlclay-host" take-new-name 2>"$OUT/noadmin.err")"
    say "the new app says: $said $(cat "$OUT/noadmin.err")"
    check "the new app changes nothing" [ "$said" = stay ]
    check "both apps are still there, unharmed" eval 'is_app "$OLD" && codesign --verify --deep --strict "$OLD" && root codesign --verify --deep --strict "/Users/plain/Applications/Hyperclay Desktop.app"' ;;
  soon)
    clean; before "$BUILT/old/HTMLClay.app" "$BUILT/feed"
    update_now 9.0.2
    check "the app takes the new name after the update" within 120 only "$NEW"
    within 60 answers
    say "$(login_item | grep URL | tr -s ' ')" ;;
  login)
    check "one program runs after the restart, from $NEW" within 120 only "$NEW"
    check "it answers" within 60 answers
    check "it is the only app" one_app "$NEW"
    check "it took nothing for a file it may not open" eval '! tail -40 "$LOG" | grep "Refusing file"'
    check "it starts at login, from its new path" within 90 login_at "$NEW" ;;
  *) sed -n '5,26p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
finish
