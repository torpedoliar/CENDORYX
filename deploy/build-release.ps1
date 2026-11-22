# Builds the Cendoryx server release packages (pilot plan Task 7):
#   1. the dashboard for the same origin (VITE_API_BASE=.), copied into the server binary
#      (server/internal/webui/site, go:embed);
#   2. cendoryx and cendoryx-admin for Linux amd64 and arm64;
#   3. release/cendoryx-<version>-linux-<arch>.tar.gz with the installer, migrations and
#      runtime-role grants.
#
#   pwsh -File deploy/build-release.ps1 [-Version 0.2.0] [-Arch amd64,arm64] [-SkipWeb]
param(
    [string]$Version = '0.2.0-dev',
    [string[]]$Arch = @('amd64', 'arm64'),
    [switch]$SkipWeb
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$site = Join-Path $root 'server/internal/webui/site'
$out = Join-Path $root 'release'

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
foreach ($a in $Arch) {
    $name = "cendoryx-$Version-linux-$a"
    $stage = Join-Path $out $name
    if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
    New-Item -ItemType Directory -Force $stage | Out-Null
    Push-Location (Join-Path $root 'server')
    try {
        $env:GOOS = 'linux'; $env:GOARCH = $a; $env:CGO_ENABLED = '0'
        go build -buildvcs=false -trimpath -ldflags '-s -w' -o (Join-Path $stage 'cendoryx') ./cmd/cendoryx
        if ($LASTEXITCODE -ne 0) { throw "build cendoryx $a failed" }
        go build -buildvcs=false -trimpath -ldflags '-s -w' -o (Join-Path $stage 'cendoryx-admin') ./cmd/admin
        if ($LASTEXITCODE -ne 0) { throw "build cendoryx-admin $a failed" }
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
    Set-Content -Path (Join-Path $stage 'VERSION') -Value $Version -NoNewline
    $tgz = Join-Path $out "$name.tar.gz"
    if (Test-Path $tgz) { Remove-Item $tgz }
    tar -C $out -czf $tgz $name
    if ($LASTEXITCODE -ne 0) { throw "tar failed for $name" }
    Write-Output "package: $tgz"
}
