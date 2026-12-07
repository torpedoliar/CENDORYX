# Builds the Cendoryx server release packages (pilot plan Task 7 and Task 7b):
#   1. the dashboard for the same origin (VITE_API_BASE=.), copied into the server binary
#      (server/internal/webui/site, go:embed);
#   2. cendoryx and cendoryx-admin for Linux amd64 and arm64;
#   3. release/cendoryx-<version>-linux-<arch>-online.tar.gz (or -offline.tar.gz with
#      -Offline, bundling PostgreSQL 16 .debs and SHA256SUMS for Ubuntu 22.04/24.04 and
#      Debian 12) with the installer, migrations and runtime-role grants.
#
#   pwsh -File deploy/build-release.ps1 [-Version 0.2.0] [-Arch amd64,arm64] [-SkipWeb] [-Offline] [-AllowDevWithoutLicenseKeys]
param(
    [string]$Version = '0.2.0-dev',
    [string[]]$Arch = @('amd64', 'arm64'),
    [switch]$SkipWeb,
    [switch]$Offline,
    [string[]]$Distros = @('ubuntu-22.04', 'ubuntu-24.04', 'debian-12'),
    [string]$DebCache = '',
    [switch]$AllowDevWithoutLicenseKeys
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$site = Join-Path $root 'server/internal/webui/site'
$out = Join-Path $root 'release'
if ([string]::IsNullOrWhiteSpace($DebCache)) { $DebCache = Join-Path $out '.deb-cache' }

function Test-EmbeddedLicenseKeySpec([string]$Spec) {
    $trimmed = $Spec.Trim()
    if ($trimmed -match '\s') {
        throw 'CENDORYX_EMBEDDED_LICENSE_KEYS must not contain whitespace (use comma-separated "<key_id>:<base64>" entries)'
    }
    $seen = @{}
    foreach ($entry in $trimmed.Split(',')) {
        if ($entry -notmatch '^([A-Za-z0-9._-]{1,64}):([A-Za-z0-9+/=]+)$') {
            throw "Invalid CENDORYX_EMBEDDED_LICENSE_KEYS entry '$entry' (expected <key_id>:<base64>)"
        }
        $keyId = $Matches[1]
        $b64 = $Matches[2]
        if ($seen.ContainsKey($keyId)) {
            throw "Duplicate key_id '$keyId' in CENDORYX_EMBEDDED_LICENSE_KEYS"
        }
        $seen[$keyId] = $true
        try {
            $raw = [Convert]::FromBase64String($b64)
        } catch {
            throw "Invalid base64 for license key '$keyId' in CENDORYX_EMBEDDED_LICENSE_KEYS"
        }
        if ($raw.Length -ne 32) {
            throw "License key '$keyId' in CENDORYX_EMBEDDED_LICENSE_KEYS must decode to 32 bytes (Ed25519 public key), got $($raw.Length)"
        }
    }
    return $trimmed
}

$embeddedLicenseKeys = ''
if (-not [string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_LICENSE_KEYS)) {
    $embeddedLicenseKeys = Test-EmbeddedLicenseKeySpec $env:CENDORYX_EMBEDDED_LICENSE_KEYS
} elseif ($Arch.Count -gt 0) {
    if (-not $AllowDevWithoutLicenseKeys) {
        throw 'CENDORYX_EMBEDDED_LICENSE_KEYS is required for release builds (expected "<key_id>:<base64>[,<key_id>:<base64>...]"; pass -AllowDevWithoutLicenseKeys only for unembedded dev/test builds)'
    }
    Write-Warning 'Building DEV package WITHOUT embedded authority license keys (-AllowDevWithoutLicenseKeys). Do NOT ship to customers.'
}

$distroMap = @{
    'ubuntu-22.04' = @{ Image = 'ubuntu:22.04'; Codename = 'jammy'; Pgdg = $true }
    'ubuntu-24.04' = @{ Image = 'ubuntu:24.04'; Codename = 'noble'; Pgdg = $false }
    'debian-12'    = @{ Image = 'debian:12';    Codename = 'bookworm'; Pgdg = $true }
}

function Test-DebCacheHit([string]$CacheDir) {
    $sumsFile = Join-Path $CacheDir 'SHA256SUMS'
    if (-not (Test-Path $sumsFile)) { return $false }
    $lines = [IO.File]::ReadAllLines($sumsFile) | Where-Object { $_ -ne '' }
    if ($lines.Count -eq 0) { return $false }
    $hasPg16 = $false
    foreach ($line in $lines) {
        if ($line -notmatch '^([0-9a-f]{64})  (.+)$') { return $false }
        $expected = $Matches[1]; $fname = $Matches[2]
        if ($fname -like 'postgresql-16_*.deb') { $hasPg16 = $true }
        $fpath = Join-Path $CacheDir $fname
        if (-not (Test-Path $fpath)) { return $false }
        if ((Get-FileHash $fpath -Algorithm SHA256).Hash.ToLowerInvariant() -ne $expected) { return $false }
    }
    return $hasPg16
}

function Ensure-PostgresDebs([string]$TargetArch, [string]$Distro, [string]$CacheDir, [string]$PgdgKey) {
    if (Test-DebCacheHit $CacheDir) {
        Write-Output "reusing cached PostgreSQL 16 .debs for $Distro ($TargetArch)"
        return
    }
    $info = $distroMap[$Distro]
    if (Test-Path $CacheDir) { Remove-Item -Recurse -Force $CacheDir }
    New-Item -ItemType Directory -Force $CacheDir | Out-Null
    Write-Output "downloading PostgreSQL 16 .debs for $Distro ($TargetArch)..."
    $dockerArgs = @('run', '--rm', '--platform', "linux/$TargetArch", '-v', "${CacheDir}:/out")
    $pgdgSetup = ''
    if ($info.Pgdg) {
        $dockerArgs += @('-v', "${PgdgKey}:/pgdg.asc:ro")
        $pgdgSetup = "printf 'deb [signed-by=/pgdg.asc] http://apt.postgresql.org/pub/repos/apt $($info.Codename)-pgdg main\n' >/etc/apt/sources.list.d/pgdg.list && "
    }
    $script = "${pgdgSetup}mkdir -p /out/partial && apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --download-only -o Dir::Cache::archives=/out postgresql-16 >/dev/null && rm -rf /out/partial /out/lock"
    $dockerArgs += @($info.Image, 'bash', '-c', $script)
    & docker @dockerArgs | Out-Host
    if ($LASTEXITCODE -ne 0) { throw "downloading PostgreSQL 16 .debs for $Distro ($TargetArch) failed" }
    if (@(Get-ChildItem $CacheDir -Filter 'postgresql-16_*.deb' -ErrorAction SilentlyContinue).Count -eq 0) {
        throw "postgresql-16 .deb missing after download for $Distro ($TargetArch)"
    }
    $debs = Get-ChildItem $CacheDir -Filter '*.deb' | Sort-Object Name
    $sumLines = foreach ($f in $debs) {
        $h = (Get-FileHash $f.FullName -Algorithm SHA256).Hash.ToLowerInvariant()
        "$h  $($f.Name)"
    }
    [IO.File]::WriteAllText((Join-Path $CacheDir 'SHA256SUMS'), (($sumLines -join "`n") + "`n"), [Text.UTF8Encoding]::new($false))
}

if (-not $SkipWeb) {
    Push-Location (Join-Path $root 'web')
    try {
        $env:VITE_API_BASE = '.'
        pnpm build | Out-Host
        if ($LASTEXITCODE -ne 0) { throw 'web build failed' }
    } finally { Remove-Item Env:VITE_API_BASE -ErrorAction SilentlyContinue; Pop-Location }
}
$dist = Join-Path $root 'web/dist'
if (-not (Test-Path (Join-Path $dist 'index.html'))) { throw "no dashboard build in $dist" }
Get-ChildItem $site -Force | Where-Object { $_.Name -ne 'README.txt' } | Remove-Item -Recurse -Force
Copy-Item -Recurse -Force (Join-Path $dist '*') $site
Write-Output "dashboard embedded from $dist"

New-Item -ItemType Directory -Force $out | Out-Null

$pgdgKey = ''
if ($Offline -and $Arch.Count -gt 0) {
    & docker info --format '{{.ServerVersion}}' *> $null
    if ($LASTEXITCODE -ne 0) { throw 'Docker is required for -Offline builds' }
    foreach ($d in $Distros) {
        if (-not $distroMap.ContainsKey($d)) { throw "unsupported offline distro: $d (supported: $($distroMap.Keys -join ', '))" }
    }
    if (@($Distros | Where-Object { $distroMap[$_].Pgdg }).Count -gt 0) {
        New-Item -ItemType Directory -Force $DebCache | Out-Null
        $pgdgKey = Join-Path $DebCache 'pgdg.asc'
        if (-not (Test-Path $pgdgKey) -or ([IO.File]::ReadAllText($pgdgKey) -notmatch 'BEGIN PGP PUBLIC KEY BLOCK')) {
            Write-Output 'downloading PGDG repository signing key...'
            Invoke-WebRequest -Uri 'https://www.postgresql.org/media/keys/ACCC4CF8.asc' -OutFile $pgdgKey
            if ([IO.File]::ReadAllText($pgdgKey) -notmatch 'BEGIN PGP PUBLIC KEY BLOCK') {
                Remove-Item $pgdgKey -Force -ErrorAction SilentlyContinue
                throw 'downloaded PGDG signing key does not look like an ASCII-armored PGP key'
            }
        }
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
if ($embeddedLicenseKeys -ne '') {
    $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/license.EmbeddedAuthorityKeys=$embeddedLicenseKeys"
}
if (-not [string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_RELEASE_KEYS)) {
    $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/release.EmbeddedReleaseKeys=$($env:CENDORYX_EMBEDDED_RELEASE_KEYS)"
}

$variant = if ($Offline) { 'offline' } else { 'online' }
foreach ($a in $Arch) {
    $name = "cendoryx-$Version-linux-$a-$variant"
    $stage = Join-Path $out $name
    if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
    New-Item -ItemType Directory -Force $stage | Out-Null
    Push-Location (Join-Path $root 'server')
    try {
        $env:GOOS = 'linux'; $env:GOARCH = $a; $env:CGO_ENABLED = '0'
        go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx') ./cmd/cendoryx
        if ($LASTEXITCODE -ne 0) { throw "build cendoryx $a failed" }
        go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx-admin') ./cmd/admin
        if ($LASTEXITCODE -ne 0) { throw "build cendoryx-admin $a failed" }
        go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx-updater') ./cmd/updater
        if ($LASTEXITCODE -ne 0) { throw "build cendoryx-updater $a failed" }
    } finally {
        Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
        Pop-Location
    }
    Copy-Item -Recurse (Join-Path $root 'server/migrations') (Join-Path $stage 'migrations')
    Copy-Item (Join-Path $root 'server/dev/app-role.sql') (Join-Path $stage 'app-role.sql')
    # Shell scripts must keep LF endings whatever the checkout does.
    foreach ($s in @(@('deploy/linux/install.sh', 'install.sh'), @('deploy/migrate.sh', 'migrate.sh'))) {
        $text = [IO.File]::ReadAllText((Join-Path $root $s[0])).Replace("`r`n", "`n")
        [IO.File]::WriteAllText((Join-Path $stage $s[1]), $text, [Text.UTF8Encoding]::new($false))
    }
    if ($Offline) {
        foreach ($d in $Distros) {
            $cacheDir = Join-Path $DebCache "$a/$d"
            Ensure-PostgresDebs -TargetArch $a -Distro $d -CacheDir $cacheDir -PgdgKey $pgdgKey
            $destDir = Join-Path $stage "debs/$d"
            New-Item -ItemType Directory -Force $destDir | Out-Null
            Copy-Item (Join-Path $cacheDir '*') $destDir
        }
    }
    Set-Content -Path (Join-Path $stage 'VERSION') -Value $Version -NoNewline
    Set-Content -Path (Join-Path $stage 'VARIANT') -Value $variant -NoNewline
    $tgz = Join-Path $out "$name.tar.gz"
    if (Test-Path $tgz) { Remove-Item $tgz }
    tar -C $out -czf $tgz $name
    if ($LASTEXITCODE -ne 0) { throw "tar failed for $name" }
    Write-Output "package: $tgz"
}
