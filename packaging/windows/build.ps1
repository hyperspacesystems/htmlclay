$ErrorActionPreference = "Stop"

if (-not $env:VERSION) {
    $env:VERSION = (Select-String -Path "cmd/htmlclay/main.go" -Pattern 'var version = "(.+)"' | ForEach-Object { $_.Matches.Groups[1].Value })
}

# Embed the icons + version metadata into the .exe via a Windows resource.
# go-winres writes resource_windows_<arch>.syso, which `go build` links
# automatically for the matching GOARCH; both are written so a build on Windows
# on ARM works from the same command.
#
# go-winres rather than goversioninfo because the exe carries TWO icon groups.
# goversioninfo takes one -icon and numbers it itself; winres.json names the
# resource IDs, and the document icon's ID is what the DefaultIcon registry value
# points at (see docIconIndex in internal/platform/register_windows.go).
go run github.com/tc-hib/go-winres@v0.3.1 make `
    --in packaging/windows/winres.json `
    --out cmd/htmlclay/resource `
    --arch amd64,arm64 `
    --file-version $env:VERSION --product-version $env:VERSION
if ($LASTEXITCODE -ne 0) {
    Write-Error "go-winres failed"
    exit $LASTEXITCODE
}

$tailwindArch = (go env GOARCH)
$savedGoarch = $env:GOARCH
$savedGoos = $env:GOOS
$env:GOARCH = $null
$env:GOOS = $null
go run ./cmd/fetchtailwind -goos windows -goarch $tailwindArch
$fetchExit = $LASTEXITCODE
$env:GOARCH = $savedGoarch
$env:GOOS = $savedGoos
if ($fetchExit -ne 0) {
    Write-Error "fetchtailwind failed"
    exit $fetchExit
}

node service/build.mjs --goos windows --goarch $tailwindArch
if ($LASTEXITCODE -ne 0) {
    Write-Error "the service bundle did not build"
    exit $LASTEXITCODE
}

$env:CGO_ENABLED = "0"
go build -tags "tailwind_bundle service_bundle" -trimpath -ldflags="-s -w -X main.version=$($env:VERSION)" -o hyperclay.exe ./cmd/htmlclay
if ($LASTEXITCODE -ne 0) {
    Write-Error "go build failed"
    exit $LASTEXITCODE
}

if (-not (go version -m hyperclay.exe | Select-String -SimpleMatch -- '-tags=tailwind_bundle,service_bundle')) {
    Write-Error "hyperclay.exe was built without the Tailwind and service bundles"
    exit 1
}
if (-not (./hyperclay.exe update-info | Select-String -SimpleMatch -- '"service":true')) {
    Write-Error "hyperclay.exe does not carry the service"
    exit 1
}

Write-Host "Built hyperclay.exe v$($env:VERSION)"
