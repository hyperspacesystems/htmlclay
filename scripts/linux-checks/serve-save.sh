#!/bin/bash
# Headless mode (--no-tray) on a file in a trusted folder: the app must hand the
# browser the folder's own .localhost address on its one port, the wire must agree
# on the origin, the Host gate must refuse a foreign Host, and the HTML File App
# conformance page must pass a real save round trip in a real browser
# from that origin.
source "$(dirname "$0")/lib.sh"
command -v node >/dev/null || fail "node is required (the conformance runner is a Playwright script)"

DOCS="$HOME/docs"; trust_folder "$DOCS"
PAGE="_mhf-host-test.htmlclay"
PACKAGE_DIR="$(cd "$REPO" && node -p "require('node:path').dirname(require.resolve('@panphora/host-conformance/package.json'))")" \
  || fail "the installed conformance package has no page to serve"
[ -f "$PACKAGE_DIR/page/host-test.html" ] || fail "the installed conformance package has no page to serve"
cp "$PACKAGE_DIR/page/host-test.html" "$DOCS/$PAGE"

start_app --no-tray "$DOCS/$PAGE"; PID=$APP_PID
wait_for_file "$LAB/opened-urls" 30 || fail "the app never asked the browser to open a URL"
URL="$(head -1 "$LAB/opened-urls")"
ORIGIN="$(sed -E 's#^(https?://[^/]+).*#\1#' <<<"$URL")"; URLPATH="${URL#"$ORIGIN"}"
[[ "$ORIGIN" =~ ^http://([a-z0-9-]+)\.htmlclay\.localhost:[0-9]+$ ]] || fail "unexpected URL $URL"
# The folder owns the host, so the host label names it and the path is the file's
# path inside it.
[ "${BASH_REMATCH[1]}" = "docs" ] || fail "URL host is not the docs folder: $URL"
[ "$URLPATH" = "/$PAGE" ] || fail "URL path is '$URLPATH', expected '/$PAGE'"
pass "opened $URL"

where="$("$BIN" wire where "$DOCS/$PAGE")"
grep -qF "\"origin\":\"$ORIGIN\"" <<<"$where" || fail "wire where disagrees: $where"
pass "wire where reports the same origin"

port="${ORIGIN##*:}"
code="$(curl -s -o /dev/null -w '%{http_code}' -H "Host: attacker.example:$port" "$ORIGIN$URLPATH")"
[ "$code" = "403" ] || fail "foreign Host header got $code, expected 403"
code="$(curl -s -o /dev/null -w '%{http_code}' "$ORIGIN$URLPATH")"
[ "$code" = "200" ] || fail "own origin got $code, expected 200"
pass "Host gate: 403 foreign, 200 own"

# Wait for the bundled live-room service to attach before conformance sends its
# first save; otherwise the initial POST /_/save races extraction and gets 503.
ready=0
for ((i=0; i<300; i++)); do
  if grep -qF "The live-room service started" "$LAB/htmlclay.log" 2>/dev/null; then
    ready=1; break
  fi
  sleep 0.1
done
[ "$ready" = "1" ] || fail "the live-room service never started within 30s"

# The packaged app serves only documents it has registered, so its frozen rows run in the
# standalone conformance-linux job instead; this check runs the page and http engines.
if [ -f "$REPO/platform-candidate.json" ] && [ -f "$REPO/candidate.json" ]; then
  ( cd "$REPO" && node scripts/conformance-candidate.mjs --platform "${CONFORMANCE_PLATFORM:-}" \
      --engine page,http --url "$ORIGIN" --root "$DOCS" --page "${URLPATH#/}" --doc "$URLPATH" --target "$URLPATH" --folder-host ) \
    > "$LAB/conformance.log" 2>&1 \
    || { keep "$LAB/conformance.log"; fail "candidate conformance failed: $(tail -20 "$LAB/conformance.log")"; }
  keep "$LAB/conformance.log"
  pass "conformance evidence recorded from the app's own origin"
else
  ( cd "$REPO" && node scripts/conformance.mjs --engine page,http --url "$ORIGIN" --root "$DOCS" --page "${URLPATH#/}" --doc "$URLPATH" --target "$URLPATH" --folder-host ) > "$LAB/conformance.log" 2>&1 \
    || { keep "$LAB/conformance.log"; fail "conformance run failed: $(tail -20 "$LAB/conformance.log")"; }
  keep "$LAB/conformance.log"
  pass "conformance page passed from the app's own origin"
fi

stop_app "$PID"; rc=$APP_RC
[ "$rc" = "0" ] || fail "exit code $rc on SIGTERM"
grep -q "panic" "$LAB/htmlclay.log" && fail "panic in log"
pass "clean exit on SIGTERM"
