#!/bin/bash
# HTML file app windows on Linux, on a test box: the Go suite as CI's Linux job
# runs it, then the tests that need X, a session bus and WebKitGTK, then the
# planted bugs in .planted/ when that folder exists. STEPS picks steps
# ("suite x planted"); SUITE_PKGS and SUITE_RUN narrow the suite for a rerun.
# Writes app-windows-summary.txt to $TESTBOX_OUT and exits non-zero when any
# line in it is FAIL, MISSED or BROKEN.
set -uo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"
OUT="${TESTBOX_OUT:-$REPO/linux-check-artifacts}"
SUMMARY="$OUT/app-windows-summary.txt"
STEPS="${STEPS:-suite x planted}"
export PATH="$HOME/.local/bin:$PATH" CGO_ENABLED=0 TZ=America/New_York
export MANAGED_TRIAL_LOCAL_SOURCE="$HOME/served-golden-local" HTMLCLAY_SYNC_LOCAL="$REPO/service/test/fake"
cd "$REPO"
has() { case " $STEPS " in *" $1 "*) return 0 ;; esac; return 1; }

# One verbose test run inside X; a skip counts as a failure, since this script
# exists to run what the plain suite skips.
xrun() {
  local name="$1"; shift
  if go test -count=1 -v "$@" > "$OUT/$name.log" 2>&1 && ! grep -q -- '--- SKIP' "$OUT/$name.log" && ! grep -q 'procsweep: left ' "$OUT/$name.log"; then
    echo "PASS $name" >> "$SUMMARY"
  else
    echo "FAIL $name" >> "$SUMMARY"
    tail -80 "$OUT/$name.log"
  fi
}

if [ "${1:-}" = "--inside-x" ]; then
  if has x; then
    xrun xkeys ./internal/appwindow/xkeys -run '^TestGrabsConflictsAndPresses$'
    (export HTMLCLAY_TEST_WEBKIT_API=6.0 WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS=1
      xrun e2e-webkit-6.0 -tags e2e -timeout 4m ./cmd/htmlclay -run '^TestLinuxAppWindowEndToEnd$')
    (export HTMLCLAY_TEST_WEBKIT_API=4.1
      xrun e2e-webkit-4.1 -tags e2e -timeout 4m ./cmd/htmlclay -run '^TestLinuxAppWindowEndToEnd$')
  fi
  if has planted && [ -d .planted ]; then
    bash "$HERE/planted.sh" .planted >> "$SUMMARY" 2> "$OUT/planted.err"
    cp .planted/*.log "$OUT/" 2>/dev/null || true
  fi
  exit 0
fi

mkdir -p "$OUT"
: > "$SUMMARY"
if has suite; then
  if go test ${SUITE_PKGS:-./...} -count=1 ${SUITE_RUN:+-run "$SUITE_RUN"} > "$OUT/suite.log" 2>&1; then
    echo "PASS suite" >> "$SUMMARY"
  else
    echo "FAIL suite" >> "$SUMMARY"
    grep -E '^(--- FAIL|FAIL|panic:)' "$OUT/suite.log" | head -80
  fi
fi
if has x || has planted; then
  source "$HERE/webkit-userspace.sh"
  if fetch_webkit > "$OUT/webkit-fetch.log" 2>&1; then
    # Software rendering in Xvfb, as the spikes ran; the 6.0 sandbox switch is
    # set only for that run above, because the box has no /usr/bin/bwrap.
    export NO_AT_BRIDGE=1 LIBGL_ALWAYS_SOFTWARE=1 WEBKIT_DISABLE_DMABUF_RENDERER=1 GSK_RENDERER=cairo
    dbus-run-session -- xvfb-run -a -s "-screen 0 1280x800x24" bash "$0" --inside-x
  else
    echo "FAIL webkit-fetch" >> "$SUMMARY"
    tail -40 "$OUT/webkit-fetch.log"
  fi
fi
echo "=== app-windows summary"
cat "$SUMMARY"
! grep -qE '^(FAIL|MISSED|BROKEN)' "$SUMMARY"
