# Installs Hyperclay Desktop on Windows for the person running it, with no administrator rights.
#
#   powershell -ExecutionPolicy ByPass -c "irm https://htmlclay.com/install.ps1 | iex"
#   & ([scriptblock]::Create((irm https://htmlclay.com/install.ps1))) -DryRun
#
# It uses .NET for the checksum and the unzip, not Get-FileHash and Expand-Archive: in Windows
# PowerShell 5.1 those come from module script files that the default policy refuses to load.
#
# Versions and checksums are read from the release info file each time it runs, so this script
# never changes between releases. A file is installed only when its SHA-256 matches both the
# release info and SHA256SUMS, and hyperclay.exe only when its Authenticode signature is valid and signed by Hyperspace Systems LLC.
# -DryRun stops after the checksum check and says what it would install.
param([switch]$DryRun)

# Piped into iex this runs in the person's own session, so every setting it changes lives inside
# the function and goes away with it.
function Install-HTMLClay([switch]$DryRun) {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue'
  $base = 'https://download.htmlclay.com'
  if ($env:HTMLCLAY_RELEASE_BASE) { $base = $env:HTMLCLAY_RELEASE_BASE.TrimEnd('/') }
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

  # The processor Windows runs on, not the one this PowerShell emulates: an x64 PowerShell on
  # Windows on ARM reports AMD64 in its environment. Older .NET has no OSArchitecture.
  $processor = ''
  try { $processor = [string][System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture } catch {}
  if (-not $processor) {
    $processor = if ($env:PROCESSOR_ARCHITEW6432) { $env:PROCESSOR_ARCHITEW6432 } else { $env:PROCESSOR_ARCHITECTURE }
  }
  $arch = switch ($processor) {
    { $_ -in 'AMD64', 'X64' } { 'amd64' }
    'ARM64' { 'arm64' }
    default { throw "Hyperclay Desktop has no Windows build for $processor. Nothing was installed." }
  }
  # Older releases were named htmlclay-windows-<arch> and held htmlclay.exe.
  $names = "Hyperclay-Desktop-windows-$arch.zip", "htmlclay-windows-$arch.zip"

  Write-Host 'Reading the latest Hyperclay Desktop release...'
  $info = Invoke-RestMethod -Uri "$base/htmlclay-release-info.json" -UseBasicParsing -TimeoutSec 60
  $sums = (Invoke-WebRequest -Uri "$base/SHA256SUMS" -UseBasicParsing -TimeoutSec 60).Content
  if ($sums -is [byte[]]) { $sums = [Text.Encoding]::UTF8.GetString($sums) }
  if (-not $info.latest) { throw 'The release info names no version. Nothing was installed.' }
  $file = $names | Where-Object { @($info.files) -contains $_ } | Select-Object -First 1
  if (-not $file) { throw 'The release has no Hyperclay Desktop file for this computer. Nothing was installed.' }

  $listed = [string]$info.sha256.$file
  $summed = ''
  foreach ($line in ($sums -split '\r?\n')) {
    $parts = $line.Trim() -split '\s+'
    if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $file) { $summed = $parts[0]; break }
  }
  if ($listed -cnotmatch '^[0-9a-f]{64}$' -or $summed -cnotmatch '^[0-9a-f]{64}$') {
    throw "The release does not list a checksum for $file. Nothing was installed."
  }
  if ($listed -ne $summed) { throw 'The two checksum lists disagree. Nothing was installed.' }

  $session = [Diagnostics.Process]::GetCurrentProcess().SessionId
  if (-not $DryRun -and (Get-Process -Name 'hyperclay', 'htmlclay*' -ErrorAction SilentlyContinue | Where-Object { $_.SessionId -eq $session })) {
    throw 'Hyperclay Desktop is open. Quit it from the tray icon, then run this again. Nothing was installed.'
  }

  $dest = Join-Path $env:LOCALAPPDATA 'Programs\Hyperclay Desktop'
  $tmp = Join-Path ([IO.Path]::GetTempPath()) ('htmlclay-install-' + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $tmp | Out-Null
  try {
    $zip = Join-Path $tmp $file
    Write-Host "Downloading Hyperclay Desktop $($info.latest) ($file)..."
    Invoke-WebRequest -Uri "$base/$file" -OutFile $zip -UseBasicParsing -TimeoutSec 900
    $stream = [IO.File]::OpenRead($zip)
    try {
      $actual = -join ([Security.Cryptography.SHA256]::Create().ComputeHash($stream) | ForEach-Object { $_.ToString('x2') })
    } finally {
      $stream.Dispose()
    }
    if ($actual -ne $listed) { throw 'The checksum does not match. Nothing was installed.' }
    Write-Host 'Checksum matches.'

    if ($DryRun) {
      Write-Host "Dry run: would install Hyperclay Desktop $($info.latest) to $dest."
      return
    }

    $unpacked = Join-Path $tmp 'unpacked'
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    [IO.Compression.ZipFile]::ExtractToDirectory($zip, $unpacked)
    $exe = 'hyperclay.exe', 'htmlclay.exe' | ForEach-Object { Join-Path $unpacked $_ } |
      Where-Object { Test-Path -LiteralPath $_ } | Select-Object -First 1
    if (-not $exe) { throw 'The download holds no hyperclay.exe. Nothing was installed.' }
    $program = Split-Path -Leaf $exe
    $sig = Get-AuthenticodeSignature -LiteralPath $exe
    if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.GetNameInfo('SimpleName', $false) -ne 'Hyperspace Systems LLC') {
      throw "Hyperclay Desktop's signature does not check out. Nothing was installed."
    }
    New-Item -ItemType Directory -Path $dest -Force | Out-Null
    # Only the files a release zip holds: anything else in it (a stray DLL beside the exe) stays out.
    foreach ($name in $program, 'README.txt', 'register.bat') {
      $from = Join-Path $unpacked $name
      if (Test-Path -LiteralPath $from) { Copy-Item -LiteralPath $from -Destination (Join-Path $dest $name) -Force }
    }
    Write-Host "Installed to $dest."
    # Its first run registers .hyperclay files for this account only (see README.txt in the zip), and
    # puts an older htmlclay.exe in the Recycle Bin.
    Start-Process -FilePath (Join-Path $dest $program)
    Write-Host 'Hyperclay Desktop is starting.'
  } finally {
    Remove-Item -Recurse -Force -LiteralPath $tmp -ErrorAction SilentlyContinue
  }
}

try {
  Install-HTMLClay -DryRun:$DryRun
} catch {
  Write-Host $_.Exception.Message -ForegroundColor Red
  # Run as a file, the exit code tells the caller it failed. Piped into iex or dot-sourced, exit
  # would close the person's PowerShell window, so they get the message and a failed exit code.
  if ($PSCommandPath -and $MyInvocation.InvocationName -ne '.') { exit 1 }
  $global:LASTEXITCODE = 1
}
