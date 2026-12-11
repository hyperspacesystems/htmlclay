#!/bin/bash
# Refuses while a draft string still carries its "COPY: " marker. Draft wording
# is written as "COPY: <text>" until the copy pass replaces it, so a marker left
# in a shipped string would show "COPY:" to every person who sees that screen.
#
# Only string literals count: the marker right after a quote, a backtick, an
# Objective-C @", an HTML tag's >, or a \n line break inside the string. A code
# comment that mentions COPY: is not shipped text. Tests are skipped, and so is testdata. The bundled dashboard and
# ClayJS builds under internal/*/assets are checked too, because they ship.
#
# Usage: scripts/check-copy-markers.sh
# Exit codes: 0 no markers, 1 markers left (each one is listed).
set -uo pipefail

cd "$(dirname "$0")/.." || exit 1

pattern="([\"'\`>]|@\"|\\\\n)COPY: "
found="$(git grep --untracked -nE "$pattern" -- cmd internal macos/Sources packaging/windows/README.txt README.md ':!*_test.go' ':!*/testdata/*' ':!macos/Tests')"

if [ -n "$found" ]; then
  count="$(printf '%s\n' "$found" | wc -l | tr -d ' ')"
  echo "$count draft strings still start with \"COPY: \", so they would ship as placeholders:" >&2
  printf '%s\n' "$found" | cut -c1-200 >&2
  echo "" >&2
  echo "Apply the final copy to each one, then release again." >&2
  exit 1
fi
echo "No COPY: markers in shipped strings."
