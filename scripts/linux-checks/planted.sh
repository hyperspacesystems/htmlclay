#!/bin/bash
# Each planted bug must make its own test fail. <dir>/list.txt has one bug per
# line: "patch|package|TestName|go test flags|VAR=value ...". The script applies
# the patch, runs that one test, and reverts. CAUGHT: the named test failed.
# MISSED: it passed with the bug in. BROKEN: the run failed some other way (the
# patch does not compile or apply), which proves nothing.
set -uo pipefail
dir="$1"
while IFS='|' read -r patch pkg name flags envs; do
  case "$patch" in ''|'#'*) continue ;; esac
  if ! git apply "$dir/$patch"; then
    echo "BROKEN $patch (does not apply)"
    continue
  fi
  log="$dir/$patch.log"
  if env $envs go test -count=1 -v $flags "$pkg" -run "^$name\$" > "$log" 2>&1; then
    echo "MISSED $patch ($name passed with the bug in)"
  elif grep -q -- "--- FAIL: $name" "$log"; then
    echo "CAUGHT $patch"
  else
    echo "BROKEN $patch (no '--- FAIL: $name' in its log)"
  fi
  git apply -R "$dir/$patch" || { echo "BROKEN $patch (does not revert; later results are void)"; exit 1; }
done < "$dir/list.txt"
