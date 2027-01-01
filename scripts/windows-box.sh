#!/bin/bash
# A throwaway Windows computer in Google Cloud, with a person signed in on a real
# desktop, for the checks that need a tray, Explorer or the registry
# (update-rehearsal-windows.ps1, rename-check-windows.ps1). It keeps that load off
# the Mac this runs on. Windows Server 2025 is Windows 11 24H2 with a server's
# defaults, on amd64.
#
#   scripts/windows-box.sh up [--minutes 60]    start it, and wait for the desktop
#   scripts/windows-box.sh put <file>...        copy files to C:\hc
#   scripts/windows-box.sh run <file.ps1>       run it as administrator on the desktop, and print what it prints
#   scripts/windows-box.sh ask '<powershell>'   one command over SSH, with no desktop
#   scripts/windows-box.sh down                 delete it
#
# Google deletes it after --minutes, whatever happens here. The minutes count in
# testbox's ledger, under the same daily limit. About $0.40 an hour.
set -euo pipefail

STATE="${WINDOWS_BOX_STATE:-$HOME/.cache/htmlclay-windows-box}"
G=(gcloud --configuration=testbox --project="${GCPBOX_PROJECT:-hyperclay-testbox}")
USER_NAME=hcadmin
die() { echo "windows-box: $*" >&2; exit 1; }
say() { echo "windows-box: $*" >&2; }
load() { [ -f "$STATE/box" ] || die "no box is running; start one with: up"; source "$STATE/box"; }
SSH_OPTS=(-i "$STATE/key" -o StrictHostKeyChecking=accept-new -o UserKnownHostsFile="$STATE/hosts" -o PasswordAuthentication=no -o ConnectTimeout=10 -o ServerAliveInterval=15 -o LogLevel=ERROR)
ask() { ssh "${SSH_OPTS[@]}" "$USER_NAME@$IP" powershell -NoProfile -EncodedCommand "$(printf '$ProgressPreference="SilentlyContinue"; %s' "$1" | iconv -t UTF-16LE | base64 | tr -d '\n')"; }
put() { scp -q "${SSH_OPTS[@]}" "$@" "$USER_NAME@$IP:C:/hc/"; }

up() {
  local minutes=60
  [ "${1:-}" != --minutes ] || { minutes="$2"; shift 2; }
  [ ! -f "$STATE/box" ] || die "a box is running already ($(head -1 "$STATE/box")); delete it first with: down"
  rm -rf "$STATE"; mkdir -p "$STATE"; chmod 700 "$STATE"
  ssh-keygen -q -t ed25519 -N '' -C "$USER_NAME" -f "$STATE/key"
  cat >"$STATE/desktop.ps1" <<'PS1'
# Runs as SYSTEM at each start. The first start makes the person's account, signs
# it in by itself from then on, and restarts.
$ErrorActionPreference = 'Stop'
New-Item -ItemType Directory -Force C:\hc | Out-Null
if (Get-LocalUser tester -ErrorAction SilentlyContinue) { exit }
$password = 'Hc1!' + [guid]::NewGuid().ToString('N')
New-LocalUser tester -Password (ConvertTo-SecureString $password -AsPlainText -Force) -PasswordNeverExpires | Out-Null
Add-LocalGroupMember Administrators tester
$logon = 'HKLM:\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon'
Set-ItemProperty $logon AutoAdminLogon '1'
Set-ItemProperty $logon DefaultUserName tester
Set-ItemProperty $logon DefaultPassword $password
Set-ItemProperty $logon DefaultDomainName $env:COMPUTERNAME
foreach ($quiet in @(
    @('HKLM:\SOFTWARE\Policies\Microsoft\Windows\OOBE', 'DisablePrivacyExperience', 1),
    @('HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System', 'EnableFirstLogonAnimation', 0),
    @('HKLM:\SOFTWARE\Microsoft\ServerManager', 'DoNotOpenServerManagerAtLogon', 1))) {
  New-Item -Force $quiet[0] -ErrorAction SilentlyContinue | Out-Null
  New-ItemProperty -Path $quiet[0] -Name $quiet[1] -Value $quiet[2] -PropertyType DWord -Force | Out-Null
}
Restart-Computer -Force
PS1
  echo 'googet -noconfirm=true install google-compute-engine-ssh' >"$STATE/ssh.cmd"
  local name started zone made=""
  name="hcwin-$(date -u +%Y%m%d-%H%M%S)"
  started="$(testbox ledger-begin --run "$name" --repo htmlclay-windows --pid $$ --lifetime "$minutes")" || exit 4
  for zone in us-east1-b us-east1-c us-east1-d us-east4-a us-east4-b; do
    if "${G[@]}" compute instances create "$name" --zone "$zone" --machine-type "${WINDOWS_BOX_TYPE:-n2-standard-4}" \
      --image-family windows-2025 --image-project windows-cloud --boot-disk-size 50GB --boot-disk-type pd-ssd --boot-disk-auto-delete \
      --no-service-account --no-scopes --max-run-duration "${minutes}m" --instance-termination-action DELETE --no-restart-on-failure \
      --labels purpose=htmlclay-windows \
      --metadata "enable-windows-ssh=TRUE,block-project-ssh-keys=true,ssh-keys=$USER_NAME:$(cat "$STATE/key.pub")" \
      --metadata-from-file "windows-startup-script-ps1=$STATE/desktop.ps1,sysprep-specialize-script-cmd=$STATE/ssh.cmd" \
      --format 'value(networkInterfaces[0].accessConfigs[0].natIP)' >"$STATE/ip" 2>"$STATE/create.log"; then
      made=yes; break
    fi
    grep -qiE 'exhausted|resource|quota|unavailable' "$STATE/create.log" || break
  done
  if [ -z "$made" ]; then
    testbox ledger-end --run "$name" --result 1 --started-at "$started" || true
    cat "$STATE/create.log" >&2; die "Google did not start it"
  fi
  printf 'NAME=%s\nZONE=%s\nIP=%s\nSTARTED=%s\n' "$name" "$zone" "$(cat "$STATE/ip")" "$started" >"$STATE/box"
  load
  say "$NAME started in $ZONE at $IP; Google deletes it after $minutes minutes"
  # Explorer runs once the person is signed in, after the restart.
  local deadline=$((SECONDS + 900))
  until [ "$(ask '(Get-Process explorer -IncludeUserName -ErrorAction SilentlyContinue).UserName -replace ".*\\"' 2>/dev/null | tr -d '\r' | tail -1)" = tester ]; do
    [ $SECONDS -lt $deadline ] || die "no desktop after 15 minutes; see: ask, or down"
    sleep 10
  done
  say "the desktop is ready"
}

# Each run has its own files and task: a program that an earlier run left open still
# holds that run's log, and must not stand in for this one.
run() {
  load
  local file="$1" seen=0 now code="" job
  job="job-$(date +%H%M%S)"
  cp "$file" "$STATE/$job.ps1"
  printf '@echo off\r\npowershell -NoProfile -ExecutionPolicy Bypass -File C:\\hc\\%s.ps1 > C:\\hc\\%s.log 2>&1\r\necho %%errorlevel%% > C:\\hc\\%s.exit\r\n' "$job" "$job" "$job" >"$STATE/$job.cmd"
  put "$STATE/$job.ps1" "$STATE/$job.cmd"
  ask '$who = New-ScheduledTaskPrincipal -UserId tester -LogonType Interactive -RunLevel Highest
$set = New-ScheduledTaskSettingsSet -ExecutionTimeLimit (New-TimeSpan -Hours 2) -AllowStartIfOnBatteries
Register-ScheduledTask '"$job"' -Action (New-ScheduledTaskAction -Execute cmd.exe -Argument "/c C:\hc\'"$job"'.cmd") -Principal $who -Settings $set | Out-Null
Start-ScheduledTask '"$job"
  while [ -z "$code" ]; do
    sleep 5
    code="$(ask 'if (Test-Path C:\hc\'"$job"'.exit) { (Get-Content C:\hc\'"$job"'.exit).Trim() }' 2>/dev/null | tr -d '\r\n ')" || code=""
    scp -q "${SSH_OPTS[@]}" "$USER_NAME@$IP:C:/hc/$job.log" "$STATE/$job.log" 2>/dev/null || { code=""; continue; }
    now="$(wc -c <"$STATE/$job.log")"
    [ "$now" -le "$seen" ] || tail -c "+$((seen + 1))" "$STATE/$job.log" | tr -d '\r'
    seen="$now"
  done
  [ "$code" = 0 ] || die "$(basename "$file") ended with $code"
}

down() {
  load
  "${G[@]}" compute instances delete "$NAME" --zone "$ZONE" --quiet >/dev/null 2>"$STATE/delete.log" || grep -q 'not found' "$STATE/delete.log" || { cat "$STATE/delete.log" >&2; die "could not delete $NAME"; }
  testbox ledger-end --run "$NAME" --result 0 --started-at "$STARTED" || true
  rm -rf "$STATE"
  say "$NAME is deleted"
}

case "${1:-}" in
  up) shift; up "$@" ;;
  put) shift; load; put "$@" ;;
  run) [ $# -eq 2 ] || die "run <file.ps1>"; run "$2" ;;
  ask) [ $# -eq 2 ] || die "ask '<powershell>'"; load; ask "$2" ;;
  down) down ;;
  *) sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
