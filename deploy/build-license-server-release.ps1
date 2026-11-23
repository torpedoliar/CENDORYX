# Builds Cendoryx License Server Linux release packages (pilot plan Task 13).
# Output: release/cendoryx-license-server-<version>-linux-<arch>-{online,offline}.tar.gz
#
#   pwsh -File deploy/build-license-server-release.ps1 [-Version 0.2.0] [-Arch amd64,arm64] [-Offline]
param(
    [string]$Version = '0.2.0-dev',
    [string[]]$Arch = @('amd64', 'arm64'),
    [switch]$Offline,
    [string[]]$Distros = @('ubuntu-22.04', 'ubuntu-24.04', 'debian-12'),
    [string]$DebCache = ''
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$out = Join-Path $root 'release'
if ([string]::IsNullOrWhiteSpace($DebCache)) { $DebCache = Join-Path $out '.deb-cache' }

$distroMap = @{
    'ubuntu-22.04' = @{ Image = 'ubuntu:22.04'; Codename = 'jammy'; Pgdg = $true }
    'ubuntu-24.04' = @{ Image = 'ubuntu:24.04'; Codename = 'noble'; Pgdg = $false }
    'debian-12'    = @{ Image = 'debian:12';    Codename = 'bookworm'; Pgdg = $true }
}

if ($Offline -and $Arch.Count -gt 0) {
    & docker info --format '{{.ServerVersion}}' *> $null
    if ($LASTEXITCODE -ne 0) { throw 'Docker is required for -Offline builds' }
    $pgdgKey = Join-Path $DebCache 'pgdg.asc'
    New-Item -ItemType Directory -Force $DebCache | Out-Null
    if (-not (Test-Path $pgdgKey)) {
        Invoke-WebRequest -Uri 'https://www.postgresql.org/media/keys/ACCC4CF8.asc' -OutFile $pgdgKey
    }
}

$commit = ''
if (Test-Path (Join-Path $root '.git')) {
    $commit = ((& git -C $root rev-parse --short=12 HEAD 2>$null) | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { $commit = '' }
}
$builtAt = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
$ldflags = "-s -w -X github.com/cendoryx/cendoryx/server/internal/buildinfo.Version=$Version -X github.com/cendoryx/cendoryx/server/internal/buildinfo.BuiltAt=$builtAt"
if ($commit -ne '') { $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/buildinfo.Commit=$commit" }
if (-not [string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_RELEASE_KEYS)) {
    $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/release.EmbeddedReleaseKeys=$($env:CENDORYX_EMBEDDED_RELEASE_KEYS)"
}

New-Item -ItemType Directory -Force $out | Out-Null
$variant = if ($Offline) { 'offline' } else { 'online' }

foreach ($a in $Arch) {
    $name = "cendoryx-license-server-$Version-linux-$a-$variant"
    $stage = Join-Path $out $name
    if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
    New-Item -ItemType Directory -Force $stage | Out-Null

    Push-Location (Join-Path $root 'server')
    try {
        $env:GOOS = 'linux'; $env:GOARCH = $a; $env:CGO_ENABLED = '0'
        go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx-license-server') ./cmd/central
        if ($LASTEXITCODE -ne 0) { throw "build cendoryx-license-server $a failed" }
        go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx-updater') ./cmd/updater
        if ($LASTEXITCODE -ne 0) { throw "build cendoryx-updater $a failed" }
    } finally {
        Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
        Pop-Location
    }

    Copy-Item -Recurse (Join-Path $root 'server/migrations-central') (Join-Path $stage 'migrations-central')
    Copy-Item (Join-Path $root 'deploy/license-server-role.sql') (Join-Path $stage 'license-server-role.sql')
    $shText = [IO.File]::ReadAllText((Join-Path $root 'deploy/linux/install-license-server.sh')).Replace("`r`n", "`n")
    [IO.File]::WriteAllText((Join-Path $stage 'install-license-server.sh'), $shText, [Text.UTF8Encoding]::new($false))

    if ($Offline) {
        foreach ($d in $Distros) {
            $cacheDir = Join-Path $DebCache "$a/$d"
            if (-not (Test-Path (Join-Path $cacheDir 'SHA256SUMS'))) {
                throw "Missing cached offline debs at $cacheDir; run deploy/build-release.ps1 -Offline first"
            }
            $destDir = Join-Path $stage "debs/$d"
            New-Item -ItemType Directory -Force $destDir | Out-Null
            Copy-Item (Join-Path $cacheDir '*') $destDir
        }
    }

    Set-Content -Path (Join-Path $stage 'VERSION') -Value $Version -NoNewline
    Set-Content -Path (Join-Path $stage 'VARIANT') -Value $variant -NoNewline

    $tar = Join-Path $out "$name.tar.gz"
    if (Test-Path $tar) { Remove-Item $tar }
    tar -C $out -czf $tar $name
    if ($LASTEXITCODE -ne 0) { throw "tar $tar failed" }
    Write-Output "package: $tar"
}
