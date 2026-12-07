#!/bin/bash
# What a page may read outside its own folder, in the two lanes the product has.
#
# A trusted folder is served by the folder host at <name>.htmlclay.localhost, which
# resolves every path inside the folder and has no prompt lane: a page there that asks
# for an asset outside its folder is refused, its bytes are never served, and no dialog
# is ever raised. A page opened as a single file is served by the app itself, where the
# prompt lives: the request is parked and the user is asked through zenity (kdialog as
# fallback). Under a virtual X display with the real zenity the dialog must appear and
# its button must answer the parked request. With a stub zenity each answer must map to
# the right grant. With neither tool on PATH the request fails closed and the user is
# told through a banner.
source "$(dirname "$0")/lib.sh"
for t in Xvfb zenity xdotool curl jq; do command -v $t >/dev/null || fail "$t is required"; done

export DISPLAY=:97
Xvfb :97 -screen 0 1280x800x24 -nolisten tcp > "$LAB/xvfb.log" 2>&1 &
XPID=$!; trap 'kill $XPID 2>/dev/null; finish' EXIT
sleep 1

DOCS="$HOME/docs"; OTHER="$HOME/other"; LOOSE="$HOME/loose"; mkdir -p "$DOCS" "$OTHER" "$LOOSE"
echo '<!doctype html><html><body><img src="../other/asset.txt"></body></html>' > "$DOCS/page.htmlclay"
echo 'secret-asset' > "$OTHER/asset.txt"
CONFIG="$XDG_CONFIG_HOME/htmlclay/config.json"
trusted() { jq -e --arg p "$1" '[.workspaceFolders[]? | select(.path == $p)] | length > 0' "$CONFIG" >/dev/null 2>&1; }

# The prompt cases' window detection, inverted: no zenity window may appear within the
# wait. The real zenity is on PATH here, so a dialog the app raised would show up.
no_dialog() {
  local end=$((SECONDS + ${1:-5})) wid
  while [ "$SECONDS" -lt "$end" ]; do
    wid="$(xdotool search --class zenity 2>/dev/null | head -1 || true)"
    if [ -n "$wid" ]; then return 1; fi
    sleep 0.5
  done
  return 0
}

# Serve the page from a trusted folder and return the folder address the app announced.
# The trusted folder is the only entry in the config, so a folder trusted by an earlier
# prompt answer is gone, and the read grants kept across a quit are dropped.
open_folder() {
  trust_folder "$DOCS"
  rm -f "$XDG_CONFIG_HOME/htmlclay/save-tokens.json"
  start_app --no-tray "$DOCS/page.htmlclay"; PID=$APP_PID
  wait_for_file "$LAB/opened-urls" 30 || fail "[$1] the app never served the page"
  URL="$(head -1 "$LAB/opened-urls")"
  ORIGIN="$(sed -E 's#^(https?://[^/]+).*#\1#' <<<"$URL")"; URLPATH="${URL#"$ORIGIN"}"
  [[ "$ORIGIN" =~ ^http://docs\.htmlclay\.localhost:[0-9]+$ ]] || fail "[$1] the page is not served at the docs folder address: $URL"
  [ "$URLPATH" = "/page.htmlclay" ] || fail "[$1] the page address is '$URLPATH', expected '/page.htmlclay'"
}

# One request for the outside file at a path on the folder address: it must be refused,
# none of the outside file's bytes may come back, and no dialog may appear while the
# request is in flight, which is what a prompt lane would hold it open for.
probe_outside() {
  curl -s --path-as-is --max-time 30 -o "$LAB/asset.body" -w '%{http_code}' "$ORIGIN$1" > "$LAB/asset.code" 2>/dev/null &
  local curlpid=$!
  if ! no_dialog 5; then kill $curlpid 2>/dev/null || true; fail "[folder] a zenity dialog appeared for $1"; fi
  wait $curlpid || true
  local code; code="$(cat "$LAB/asset.code")"
  case "$code" in
    400|403|404) ;;
    *) fail "[folder] $1 answered '$code', expected a refusal" ;;
  esac
  if grep -q secret-asset "$LAB/asset.body" 2>/dev/null; then fail "[folder] $1 served the outside file"; fi
}

# Serve the page as the app's own single-file site and return the origin it announced.
# The page counts as the person's own, so a read outside its folder raises the read
# question rather than the warning about a page nobody vouches for. The trusted folder
# is again the only config entry, so no case inherits a folder an earlier answer trusted.
open_loose() {
  trust_folder "$DOCS"
  rm -f "$XDG_CONFIG_HOME/htmlclay/save-tokens.json"
  start_app --no-tray "$LOOSE/page.htmlclay"; PID=$APP_PID
  wait_for_file "$LAB/opened-urls" 30 || fail "[$1] the app never served the page"
  URL="$(head -1 "$LAB/opened-urls")"
  ORIGIN="$(sed -E 's#^(https?://[^/]+).*#\1#' <<<"$URL")"; URLPATH="${URL#"$ORIGIN"}"
  [ "$URLPATH" = "/loose/page.htmlclay" ] || fail "[$1] the page address is '$URLPATH', expected the single-file address '/loose/page.htmlclay'"
}

# Ask for the out-of-scope asset; the request is held open until the prompt is answered.
ask_asset() {
  curl -s --max-time 60 -o "$LAB/asset.body" -w '%{http_code}' "$ORIGIN/other/asset.txt" > "$LAB/asset.code" 2>/dev/null
}

# A. folder host: no prompt lane at all. The page in the trusted folder asks for an asset
# outside it, and the request is refused outright with no dialog, whether the path climbs
# out of the folder or names a missing file beside the page.
open_folder folder
code="$(curl -s -o /dev/null -w '%{http_code}' "$ORIGIN/page.htmlclay")"
[ "$code" = "200" ] || fail "[folder] the page itself answered $code, expected 200"
pass "page served from the folder at $ORIGIN/page.htmlclay"
probe_outside "/other/asset.txt"
probe_outside "/../other/asset.txt"
probe_outside "/%2e%2e/other/asset.txt"
probe_outside "/..%2Fother%2Fasset.txt"
pass "outside the folder: refused with no dialog, and the outside file was never served"
stop_app "$PID"
cp "$LAB/htmlclay.log" "$LAB/htmlclay-folder.log"; keep "$LAB/htmlclay-folder.log"

# The prompt lanes run on a single-file page: it is the app's own server that parks an
# out-of-scope request and asks. A page outside every trusted folder, in a folder of its
# own, cannot reach the asset's folder without asking.
echo '<!doctype html><html><body><img src="../other/asset.txt"></body></html>' > "$LOOSE/page.htmlclay"
"$BIN" trust "$LOOSE/page.htmlclay" > "$LAB/trust-page.log" 2>&1 || fail "could not mark the page as the person's own: $(cat "$LAB/trust-page.log")"
keep "$LAB/trust-page.log"

# B. real zenity: the dialog shows; Return takes its default button.
open_loose zenity
ask_asset &
CURL=$!
wid="$(timeout 30 xdotool search --sync --class zenity 2>/dev/null | head -1 || true)"
[ -n "$wid" ] || { kill $CURL 2>/dev/null || true; fail "[zenity] no dialog window appeared within 30s"; }
xdotool windowactivate --sync "$wid" 2>/dev/null || true
sleep 2
import -window root "$LAB/zenity-prompt.png" 2>/dev/null || true; keep "$LAB/zenity-prompt.png"
xdotool windowactivate --sync "$wid" 2>/dev/null || true
xdotool key --clearmodifiers Return
wait $CURL || true
code="$(cat "$LAB/asset.code")"
case "$code" in
  200) grep -q secret-asset "$LAB/asset.body" || fail "[zenity] 200 but wrong body"
       trusted "$OTHER" && fail "[zenity] Allow Once must not trust the folder"
       pass "real zenity dialog appeared; Return = Allow Once, the held request completed with 200" ;;
  403) pass "real zenity dialog appeared; Return = Deny on this zenity, the held request got the fixed 403 (default button is Deny, worth knowing)" ;;
  *)   fail "[zenity] held request ended with '$code'" ;;
esac
stop_app "$PID"
cp "$LAB/htmlclay.log" "$LAB/htmlclay-zenity.log"; keep "$LAB/htmlclay-zenity.log"

# C. stub zenity clicking the extra button (the app's own "Trust This Folder" label, echoed
# back the way real zenity reports it): served, and the folder is now trusted.
printf '#!/bin/sh\nwhile [ $# -gt 0 ]; do [ "$1" = --extra-button ] && { echo "$2"; exit 1; }; shift; done\nexit 1\n' > "$STUBS/zenity"; chmod +x "$STUBS/zenity"
open_loose trust
ask_asset
[ "$(cat "$LAB/asset.code")" = "200" ] || fail "[trust] held request got $(cat "$LAB/asset.code"), expected 200"
grep -q secret-asset "$LAB/asset.body" || fail "[trust] 200 but wrong body"
sleep 1
trusted "$OTHER" || fail "[trust] folder not recorded in config: $(cat "$CONFIG" 2>/dev/null)"
stop_app "$PID"
pass "Trust This Folder: request served and the folder recorded in config"

# D. stub zenity answering Deny: the fixed 403, and no second prompt for the same tree.
printf '#!/bin/sh\nexit 1\n' > "$STUBS/zenity"
open_loose deny
ask_asset
[ "$(cat "$LAB/asset.code")" = "403" ] || fail "[deny] held request got $(cat "$LAB/asset.code"), expected 403"
: > "$LAB/zenity-calls"; printf '#!/bin/sh\necho called >> "%s"\nexit 1\n' "$LAB/zenity-calls" > "$STUBS/zenity"
ask_asset
[ "$(cat "$LAB/asset.code")" = "403" ] || fail "[deny] second request got $(cat "$LAB/asset.code"), expected 403"
[ ! -s "$LAB/zenity-calls" ] || fail "[deny] a denied tree prompted again"
stop_app "$PID"
pass "Deny: fixed 403, and the denied tree is not asked about twice"

# E. neither tool: fail closed, log it, and tell the user via notify-send. Only the
# app gets the PATH without a dialog tool; the check itself keeps its own tools.
rm -f "$STUBS/zenity"
export APP_PATH="$STUBS:/nonexistent"
open_loose nodialog
unset APP_PATH
ask_asset
[ "$(cat "$LAB/asset.code")" = "403" ] || fail "[no dialog tool] got $(cat "$LAB/asset.code"), expected 403"
grep -qi "zenity or kdialog" "$LAB/htmlclay.log" || fail "[no dialog tool] log does not name the missing dialog tool"
grep -qi "zenity" "$LAB/notifications" 2>/dev/null || fail "[no dialog tool] no notification banner was attempted"
stop_app "$PID"
cp "$LAB/htmlclay.log" "$LAB/htmlclay-nodialog.log"; keep "$LAB/htmlclay-nodialog.log"
pass "no zenity/kdialog: refused with 403, logged, and a banner was attempted"
