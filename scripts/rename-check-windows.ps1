<#
Checks, on a Windows computer kept for tests (scripts/windows-box.sh starts one in
Google Cloud), that an installed release from before the new name (2.4.0) ends as
one app when a person puts a new download on it.

Usage: rename-check-windows.ps1 over|beside|zip|downloads

  over       the new program saved over the old one, and started from the old shortcut
  beside     the new program in a folder of its own, started while the old one runs, and again after
  zip        the new program opened inside its zip, which Windows runs from the temp folder
  downloads  the new program started from the Downloads folder

Every case starts from the public release: installed with the command on htmlclay.com,
set to start at login, with a desktop shortcut, a taskbar pin and a PATH entry of the
person's own. It must end with one running program, and everything above naming it.

  HTMLCLAY_REHEARSAL_VM=1     this removes an installed app and its settings, so only there
  HTMLCLAY_REHEARSAL_BUILT    the folder scripts/build-rehearsal-windows.sh made

The last line is "RENAME OK <case>" or "RENAME FAILED <case>: <number>". Exit codes: 0, 1, and 2 for setup.
#>
param([Parameter(Mandatory = $true)][ValidateSet('over', 'beside', 'zip', 'downloads')][string]$Case)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
if ($env:HTMLCLAY_REHEARSAL_VM -ne '1' -or -not $env:HTMLCLAY_REHEARSAL_BUILT) { Write-Output 'set HTMLCLAY_REHEARSAL_VM=1 and HTMLCLAY_REHEARSAL_BUILT'; exit 2 }

$Built = $env:HTMLCLAY_REHEARSAL_BUILT
$Programs = "$env:LOCALAPPDATA\Programs"
$OldExe = "$Programs\HTMLClay\htmlclay.exe"
$Config = "$env:APPDATA\htmlclay"
$Log = "$Config\htmlclay.log"
$Classes = 'HKCU:\Software\Classes'
$RunKey = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run'
$Links = @{
  'desktop shortcut' = "$([Environment]::GetFolderPath('Desktop'))\My editor.lnk"
  'taskbar pin' = "$env:APPDATA\Microsoft\Internet Explorer\Quick Launch\User Pinned\TaskBar\HTML Clay.lnk"
}
$Document = "$env:USERPROFILE\Documents\rename-check.htmlclay"
$NewDocument = [IO.Path]::ChangeExtension($Document, 'hyperclay')
$New = switch ($Case) {
  'over' { $OldExe }
  'beside' { "$env:USERPROFILE\Tools\hyperclay.exe" }
  'zip' { "$env:TEMP\Temp1_Hyperclay-Desktop-windows-arm64.zip\hyperclay.exe" }
  'downloads' { "$env:USERPROFILE\Downloads\Hyperclay-Desktop-windows-arm64\hyperclay.exe" }
}
$Want = if ($Case -eq 'beside') { $New } else { "$Programs\Hyperclay Desktop\hyperclay.exe" }
$Shell = New-Object -ComObject WScript.Shell
$script:Failed = 0

function Check([bool]$Good, [string]$What) {
  if ($Good) { Write-Output "PASS $What" } else { $script:Failed++; Write-Output "FAIL $What" }
}
function Running { @(Get-CimInstance Win32_Process | Where-Object { $_.Name -in 'htmlclay.exe', 'hyperclay.exe' }) }
function Wait-For([scriptblock]$Test, [int]$Seconds = 60) {
  for ($i = 0; $i -lt $Seconds * 2; $i++) { if (& $Test) { return $true }; Start-Sleep -Milliseconds 500 }
  return [bool](& $Test)
}
function Answers {
  $client = New-Object Net.Sockets.TcpClient
  try { $client.Connect('127.0.0.1', 1212); $true } catch { $false } finally { $client.Close() }
}
function Quit-App {
  foreach ($p in Running) { & "$Built\bin\updaterehearsal.exe" close -pid $p.ProcessId -wait 30 | Out-Null }
  if (-not (Wait-For { @(Running).Count -eq 0 } 40)) { throw 'the app did not quit' }
}
function User-Path { (Get-Item 'HKCU:\Environment').GetValue('Path', '', 'DoNotExpandEnvironmentNames') }
function Set-UserPath([string]$Value) { New-ItemProperty -Path 'HKCU:\Environment' -Name Path -PropertyType ExpandString -Value $Value -Force | Out-Null }
function Remove-All {
  Running | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
  Wait-For { @(Running).Count -eq 0 } 15 | Out-Null
  $gone = @("$Programs\HTMLClay", "$Programs\Hyperclay Desktop", $Config, "$env:USERPROFILE\Tools", $Document, $NewDocument) + $Links.Values
  if ($Case -in 'zip', 'downloads') { $gone += Split-Path -Parent $New }
  foreach ($path in $gone) { if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path -Recurse -Force } }
  foreach ($key in "$Classes\HTMLClay.Document", "$Classes\.htmlclay", "$Classes\.hyperclay") { if (Test-Path $key) { Remove-Item $key -Recurse -Force } }
  Remove-ItemProperty -Path $RunKey -Name HTMLClay -ErrorAction SilentlyContinue
  Set-UserPath (@((User-Path) -split ';' | Where-Object { $_ -and $_ -notmatch 'Programs\\(HTMLClay|Hyperclay Desktop)' }) -join ';')
}

try {
  Remove-All

  # The public release, as a person has it.
  $kept = 'C:\t\release'
  if (-not (Test-Path "$kept\htmlclay.exe")) {
    [scriptblock]::Create((Invoke-RestMethod https://htmlclay.com/install.ps1)).Invoke() | Out-Null
    New-Item -ItemType Directory -Force $kept | Out-Null
    Wait-For { Test-Path -LiteralPath $OldExe } 30 | Out-Null
    Copy-Item "$Programs\HTMLClay\*" $kept
  } else {
    New-Item -ItemType Directory -Force (Split-Path -Parent $OldExe) | Out-Null
    Copy-Item "$kept\*" (Split-Path -Parent $OldExe)
  }
  Running | ForEach-Object { Stop-Process -Id $_.ProcessId -Force }
  Wait-For { @(Running).Count -eq 0 } 15 | Out-Null
  $OldVersion = (Get-Item $OldExe).VersionInfo.ProductVersion
  Write-Output "the old side is the public $OldVersion, $((Get-AuthenticodeSignature $OldExe).Status) signature"
  New-Item -ItemType Directory -Force $Config, (Split-Path -Parent $Links['taskbar pin']) | Out-Null
  Set-Content -LiteralPath "$Config\config.json" -Value '{"startOnLogin": true}'
  Set-Content -LiteralPath $Document -Value '<!doctype html><html htmlclay><body><p>rename check</p></body></html>'
  foreach ($link in $Links.Values) { $s = $Shell.CreateShortcut($link); $s.TargetPath = $OldExe; $s.WorkingDirectory = Split-Path -Parent $OldExe; $s.Save() }
  Set-UserPath ('%LOCALAPPDATA%\Programs\HTMLClay;' + (User-Path))
  Start-Process $OldExe
  if (-not (Wait-For { Answers } 90)) { throw 'the old release never answered' }
  Wait-For { (Get-ItemProperty $RunKey).HTMLClay -like "*$OldExe*" } 20 | Out-Null
  Check ((Get-ItemProperty $RunKey).HTMLClay -like "*$OldExe*") 'before: the old release starts at login'
  Check ((Get-ItemProperty "$Classes\HTMLClay.Document\shell\open\command").'(default)' -like "*$OldExe*") 'before: files open with the old release'

  # The new download.
  if ($Case -ne 'beside') { Quit-App }
  New-Item -ItemType Directory -Force (Split-Path -Parent $New) | Out-Null
  Copy-Item -LiteralPath "$Built\new\htmlclay.exe" $New -Force
  if ($Case -eq 'over') { Start-Process $Links['desktop shortcut'] } elseif ($Case -eq 'beside') { Start-Process $New "`"$Document`"" } else { Start-Process $New }
  if ($Case -eq 'beside') {
    # Started with a file while the old one is open: the old one opens it, and a box says what to do.
    Check (Wait-For { Select-String -LiteralPath $Log -SimpleMatch 'Serving rename-check.htmlclay at http' -Quiet } 20) 'the file opens in the old one, which is still open'
    Check (Wait-For { @(Get-Process hyperclay -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowTitle -eq 'Quit HTML Clay first' }).Count -eq 1 } 20) 'and a box says to quit that one first'
    Get-Process hyperclay -ErrorAction SilentlyContinue | ForEach-Object { $_.CloseMainWindow() | Out-Null }
    Check (Wait-For { @(Running).Count -eq 1 -and @(Running)[0].ExecutablePath -ieq $OldExe } 10) 'the old one goes on alone'
    Quit-App
    Remove-Item -LiteralPath $Log
    Start-Process $New
  }

  Check (Wait-For { $now = @(Running); $now.Count -eq 1 -and $now[0].ExecutablePath -ieq $Want } 60) "one program runs, $Want"
  @(Running) | ForEach-Object { Write-Output "     $($_.ProcessId) $($_.ExecutablePath)" }
  Check (Wait-For { Answers } 60) 'it answers'
  Check (Wait-For { -not (Test-Path -LiteralPath "$Config\renamed-from.txt") } 30) 'the follow-up work ended'
  Check (-not (Test-Path -LiteralPath $OldExe)) 'the old program is gone'
  # A shortcut starts the app in the old folder, and Windows keeps a folder a program
  # started in. So it can stay, empty, until the next start.
  Check (@(Get-ChildItem -LiteralPath (Split-Path -Parent $OldExe) -Force -ErrorAction SilentlyContinue).Count -eq 0) 'its folder is gone or empty'
  foreach ($name in $Links.Keys) { $to = $Shell.CreateShortcut($Links[$name]).TargetPath; Check ($to -ieq $Want) "the $name opens it ($to)" }
  $path = User-Path
  Check ($path -notmatch 'Programs\\HTMLClay' -and ($path -split ';' | Where-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') -ieq (Split-Path -Parent $Want) })) "the PATH names its folder ($path)"
  $env:PATH = "$(Split-Path -Parent $Want);$env:PATH"
  foreach ($word in 'htmlclay', 'hyperclay') { $said = @(& cmd /c "$word wire help 2>&1"); Check ($LASTEXITCODE -eq 0 -and $said.Count -gt 1) "the command $word runs" }
  Check (Wait-For { (Get-ItemProperty $RunKey).HTMLClay -like "*$Want*" } 20) "it starts at login ($((Get-ItemProperty $RunKey).HTMLClay))"
  Check (Wait-For { (Get-ItemProperty "$Classes\HTMLClay.Document\shell\open\command").'(default)' -like "*$Want*" } 20) 'files open with it'
  Start-Process $Document
  Check (Wait-For { Select-String -LiteralPath $Log -SimpleMatch 'Serving rename-check.htmlclay at http' -Quiet } 30) 'a double-clicked file opens'
  Copy-Item -LiteralPath $Document $NewDocument
  Start-Process $NewDocument
  Check (Wait-For { Select-String -LiteralPath $Log -SimpleMatch 'Serving rename-check.hyperclay at http' -Quiet } 30) 'a double-clicked .hyperclay file opens'
  Check (@(Running).Count -eq 1) 'still one program runs'

  # The next start, as after a log out: the login entry's own command.
  Quit-App
  $login = (Get-ItemProperty $RunKey).HTMLClay
  Start-Process -FilePath ($login -split '"')[1] -ArgumentList (($login -split '"')[2].Trim())
  Check (Wait-For { $now = @(Running); $now.Count -eq 1 -and $now[0].ExecutablePath -ieq $Want -and (Answers) } 60) 'the login entry starts it again'
  Check (-not (Test-Path -LiteralPath (Split-Path -Parent $OldExe))) 'and nothing of the old one came back'
} catch {
  $script:Failed++
  Write-Output "FAIL the check itself stopped: $($_.Exception.Message) at $($_.InvocationInfo.ScriptLineNumber)"
}
if (Test-Path -LiteralPath $Log) { Get-Content -LiteralPath $Log -Tail 40 | ForEach-Object { "LOG $_" } }
Running | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }
if ($script:Failed) { Write-Output "RENAME FAILED ${Case}: $script:Failed"; exit 1 }
Write-Output "RENAME OK $Case"
