# Installs the Indonesia basemap package into a running Cendoryx Docker stack from Windows
# (revisi pilot item 283), for hosts that drive Docker from PowerShell. Same steps as
# docker-install-maps.sh: verify, compare with the installed version, copy into the
# cendoryx_maps volume, pin the key in .env when empty, restart api.
#
#   pwsh -File deploy/docker-install-maps.ps1 -Path E:\Peta\package
#   ([string]$Path = '') uses the package found beside this script
param(
    [string]$Path = '',
    [string]$EnvFile = '',
    [string]$ComposeFile = ''
)
$ErrorActionPreference = 'Stop'
$here = $PSScriptRoot
# The same package helpers as the Windows installer (map-package.ps1 sits in windows/).
. (Join-Path $here 'windows/map-package.ps1')
if (-not $EnvFile) { $EnvFile = Join-Path $here '.env' }
if (-not $ComposeFile) { $ComposeFile = Join-Path $here 'compose.prod.yml' }
$MapsMount = '/var/lib/cendoryx/maps'

function Say([string]$m) { Write-Host "==> $m" }
function Die([string]$m) { Write-Error $m; exit 1 }
function EnvVar([string]$key) {
    if (-not (Test-Path -LiteralPath $EnvFile)) { return '' }
    $m = Select-String -Path $EnvFile -Pattern ("^\s*" + [regex]::Escape($key) + "=(.*)$") | Select-Object -Last 1
    if ($m) { return $m.Matches[0].Groups[1].Value.Trim() }
    return ''
}

if (-not (Get-Command docker -ErrorAction SilentlyContinue)) { Die 'docker is required' }
if (-not (Test-Path -LiteralPath $ComposeFile)) { Die "compose file not found: $ComposeFile" }
if (-not (Test-Path -LiteralPath $EnvFile)) { Die "env file not found: $EnvFile (copy deploy/.env.example first)" }

$src = if ($Path) { (Resolve-Path -LiteralPath $Path).Path } else { Find-MapPackage -Root @($here) }
if (-not $src) { Die 'no map package found; pass -Path <package folder>' }
Say "Verifying map package $src"
if (-not (Test-MapPackage $src)) { Die "the map package in $src is incomplete or does not match its manifest" }
$version = (Read-MapManifest $src).version

$project = EnvVar 'COMPOSE_PROJECT_NAME'
$compose = @('compose', '--env-file', $EnvFile, '-f', $ComposeFile)
if ($project) { $compose += @('-p', $project) }
$apiImage = EnvVar 'CENDORYX_API_IMAGE'
if (-not $apiImage) { Die "CENDORYX_API_IMAGE is not set in $EnvFile" }

$cid = (& docker @compose 'ps' '-a' '-q' 'api' | Select-Object -First 1)
if (-not $cid) { Die 'no api container found; start the stack first (docker compose up -d)' }
$mapsVol = (& docker inspect --format "{{range .Mounts}}{{if eq .Destination `"$MapsMount`"}}{{.Name}}{{end}}{{end}}" $cid)
if (-not $mapsVol) { Die "could not resolve the Docker volume mounted at $MapsMount" }

$installed = (& docker run --rm -v "${mapsVol}:/maps:ro" --entrypoint sh $apiImage -c 'cat /maps/manifest.json 2>/dev/null' | Out-String)
$installedVersion = ''
if ($installed -match '"version"\s*:\s*"([^"]*)"') { $installedVersion = $Matches[1] }
if ($installedVersion) {
    $cmp = Compare-MapPackageVersion $installedVersion $version
    if ($cmp -ne 'newer') { Say "Map package $installedVersion is already installed; nothing to do"; exit 0 }
}

$stage = Join-Path ([IO.Path]::GetTempPath()) ('cdx-maps-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
New-Item -ItemType Directory -Force $stage | Out-Null
try {
    Copy-Item -Recurse -Force (Join-Path $src '*') $stage
    if (-not (Test-MapPackage $stage)) { Die 'staged copy does not match the manifest' }
    $tar = Join-Path $stage '..' ("cdx-maps-" + [guid]::NewGuid().ToString('N').Substring(0, 8) + '.tar')
    & tar -C $stage -cf $tar .
    if ($LASTEXITCODE -ne 0) { Die 'tar failed' }
    try {
        Say "Copying the map package (version $version) into volume $mapsVol"
        Get-Content -Raw -AsByteStream $tar | & docker run --rm -i --user 0:0 -v "${mapsVol}:/target" --entrypoint sh $apiImage -c @'
set -eu
rm -rf /target/* /target/.[!.]* /target/..?* 2>/dev/null || true
tar -C /target -xf -
chown -R 10001:10001 /target
chmod -R u=rwX,go=rX /target
'@
        if ($LASTEXITCODE -ne 0) { Die 'copying the package into the volume failed' }
    } finally { Remove-Item -Force $tar -ErrorAction SilentlyContinue }
} finally { Remove-Item -Recurse -Force $stage -ErrorAction SilentlyContinue }

# The signing key is a trust anchor of the installer: from map-public-key.txt, only when empty.
$keyFile = Join-Path $here 'map-public-key.txt'
if (-not (EnvVar 'CENDORYX_MAP_PUBLIC_KEY') -and (Test-Path -LiteralPath $keyFile)) {
    $key = (Get-Content -Raw $keyFile).Trim()
    if ($key -match '^[A-Za-z0-9._-]+:[A-Za-z0-9+/=]+$') {
        $line = "CENDORYX_MAP_PUBLIC_KEY=$key"
        $text = [IO.File]::ReadAllText($EnvFile)
        if ($text -match '(?m)^\s*#?\s*CENDORYX_MAP_PUBLIC_KEY=') {
            $text = [regex]::Replace($text, '(?m)^\s*#?\s*CENDORYX_MAP_PUBLIC_KEY=.*$', $line, 1)
        } else {
            $text = $text.TrimEnd("`r", "`n") + "`n" + $line + "`n"
        }
        [IO.File]::WriteAllText($EnvFile, $text, [Text.UTF8Encoding]::new($false))
        Say "Pinned CENDORYX_MAP_PUBLIC_KEY in $EnvFile"
    }
}
if (-not (EnvVar 'CENDORYX_MAP_PUBLIC_KEY')) { Write-Warning 'CENDORYX_MAP_PUBLIC_KEY is empty: the server cannot trust any map package' }

Say 'Restarting the api container'
& docker @compose 'up' '-d' '--no-build' 'api'
if ($LASTEXITCODE -ne 0) { Die 'docker compose up api failed' }
Say "Map package $version installed; reload the dashboard"
