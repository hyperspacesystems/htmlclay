#!/bin/bash
# Before a release: in a virtual Mac, the public app takes the release candidate as its update, with the real update
# key, while nobody else can get it. download.htmlclay.com is a copy that runs inside the virtual Mac.
#
# Usage: scripts/rehearse-candidate-mac.sh <the public release, a .dmg> [live | <folder with appcast.xml and its .app.zip>]
#
# Without a folder it fetches the newest candidate that "hypersave --test --candidate --checks" kept. "live", for right
# after a release, takes the update that download.htmlclay.com offers everybody. The virtual Mac is
# "macOS 15 VM" in VMPal, whose snapshot clean-setup is signed in; it goes back to that snapshot before and after.
# The last line is "RENAME OK candidate", or the run failed. About eight minutes, and with "live" the time of a real
# download on top: about twelve minutes on 2027-01-01.
set -euo pipefail

VM="macOS 15 VM" SNAPSHOT=clean-setup PASSWORD=tester
HERE="$(cd "$(dirname "$0")" && pwd)"
DMG="${1:?usage: rehearse-candidate-mac.sh <public .dmg> [live | <candidate folder>]}"
CANDIDATE="${2:-}"
WORK="$(mktemp -d)"
STARTED=""
finish() {
  rm -rf "$WORK"
  [ -z "$STARTED" ] || { vmpal stop "$VM" --force >/dev/null 2>&1 || true; vmpal revert "$VM" "$SNAPSHOT" >/dev/null; echo "the virtual Mac is off, at $SNAPSHOT"; }
}
trap finish EXIT
guest() { vmpal exec "$VM" -- /bin/bash -lc "$1"; }

# Another session may be using the virtual Mac, and going back to the snapshot would take its work away.
state="$(vmpal list | grep -F "$VM")"
[[ $state != *running* ]] || { echo "$VM is running. Ask who uses it, or stop it with: vmpal stop \"$VM\" --force"; exit 1; }

if [ -z "$CANDIDATE" ]; then
  CANDIDATE="$WORK/candidate"; mkdir -p "$CANDIDATE"
  (
    set -a; . "$HOME/.config/hypersave/r2-candidates.env"; set +a
    r2() { aws --endpoint-url "https://$R2_ACCOUNT_ID.r2.cloudflarestorage.com" --region auto "$@"; }
    key="$(r2 s3api list-objects-v2 --bucket hyperclay-candidates --prefix candidates/htmlclay/ --output json |
      jq -r '[.Contents[] | select(.Key | endswith("/sparkle-out.tar.gz"))] | sort_by(.LastModified) | last | .Key')"
    echo "the newest candidate: $key"
    r2 s3 cp --only-show-errors "s3://hyperclay-candidates/$key" "$WORK/sparkle-out.tar.gz"
  )
  tar -xzf "$WORK/sparkle-out.tar.gz" -C "$CANDIDATE"
fi
[ "$CANDIDATE" = live ] || echo "the update: $(grep -oE '<sparkle:version>[^<]+' "$CANDIDATE/appcast.xml" | head -1 | cut -d'>' -f2), from $(ls "$CANDIDATE" | grep '\.app\.zip$')"

mkdir -p "$WORK/hc/tools"
cp "$DMG" "$WORK/hc/tools/HTMLClay-public.dmg"
cp "$(node -p process.execPath)" "$WORK/hc/tools/node"
feed=live
[ "$CANDIDATE" = live ] || { feed='$HOME/hc/candidate-feed'; cp -R "$CANDIDATE" "$WORK/hc/candidate-feed"; }
cp "$HERE/rename-check-mac.sh" "$WORK/hc/"

STARTED=1
vmpal revert "$VM" "$SNAPSHOT" >/dev/null
vmpal start "$VM" --background --wait
guest true; sleep 75
vmpal ui "$VM" click --text Deny >/dev/null 2>&1 || true
# The snapshot's clock is old, and macOS trusts no new certificate then.
guest "echo $PASSWORD | sudo -S -p '' date -u $(date -u +%m%d%H%M%Y.%S) >/dev/null"
# The virtual Mac asks this Mac for addresses, which does not always answer, and "live" needs the real site.
[ "$CANDIDATE" != live ] || guest "echo $PASSWORD | sudo -S -p '' networksetup -setdnsservers Ethernet 1.1.1.1 8.8.8.8"
vmpal cp "$WORK/hc" "$VM:hc" >/dev/null
# In a session of its own, because what "vmpal exec" starts ends with it.
guest 'cd ~/hc; export HTMLCLAY_REHEARSAL_VM=1 HTMLCLAY_REHEARSAL_PASSWORD='$PASSWORD' HTMLCLAY_REHEARSAL_BUILT=$HOME/hc HTMLCLAY_REHEARSAL_CANDIDATE='"$feed"'
  perl -MPOSIX -e "fork and exit; POSIX::setsid(); open STDIN, q(<), q(/dev/null); open STDOUT, q(>), shift; open STDERR, q(>&STDOUT); exec @ARGV" ~/hc/run.log /bin/bash ~/hc/rename-check-mac.sh candidate'
for _ in $(seq 360); do
  sleep 5
  log="$(guest 'cat ~/hc/run.log' || true)"
  ! grep -qE '^(RENAME|FAIL the)' <<<"$log" || break
  # macOS asks for the password before it trusts the copy's certificate.
  if guest 'pgrep -f "[s]ecurity add-trusted-cert"' >/dev/null; then
    vmpal ui "$VM" click 640 327 >/dev/null; vmpal ui "$VM" type "$PASSWORD" >/dev/null; vmpal ui "$VM" key Return >/dev/null
  fi
done
echo "$log"
grep -q '^RENAME OK candidate$' <<<"$log"
