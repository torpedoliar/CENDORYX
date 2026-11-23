# Linux systemd container test for License Server installer (pilot plan Task 13).
# Requires Docker Desktop + web/node_modules (playwright-core, Chrome).
#
#   pwsh -File deploy/linux/test/run-license-server.ps1 [-Variant online|offline]
param(
    [ValidateSet('online', 'offline')][string]$Variant = 'online'
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path (Split-Path (Split-Path $PSScriptRoot -Parent) -Parent) -Parent
$release = Join-Path $repo 'release'
$name = "cdx-ls-linux-$Variant"
$image = 'cendoryx-systemd-test'

& docker info --format '{{.ServerVersion}}' *> $null
if ($LASTEXITCODE -ne 0) { throw 'Docker Desktop is not running' }

$isOffline = ($Variant -eq 'offline')
& (Join-Path $repo 'deploy/build-license-server-release.ps1') -Version 0.2.0-ls1 -Arch amd64 -Offline:$isOffline | Out-Null
$pkg = "cendoryx-license-server-0.2.0-ls1-linux-amd64-$Variant"

& docker build -q -t $image $PSScriptRoot | Out-Null
& docker rm -f $name *> $null
& docker run -d --name $name --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw -p 18821:18800 $image | Out-Null
try {
    for ($i = 0; $i -lt 60; $i++) {
        $st = (& docker exec $name systemctl is-system-running 2>$null | Out-String).Trim()
        if ($st -match 'running|degraded') { break }
        Start-Sleep 1
    }
    & docker cp (Join-Path $release $pkg) "${name}:/root/$pkg"
    & docker exec $name bash -c "cd /root/$pkg && bash install-license-server.sh --unattended --port 18800 --proxy-ip 172.17.0.1"
    if ($LASTEXITCODE -ne 0) { throw 'install-license-server.sh failed' }
    $ready = (& docker exec $name curl -fsS -o /dev/null -w '%{http_code}' http://127.0.0.1:18800/readyz).Trim()
    if ($ready -ne '200') { throw "License Server /readyz returned $ready" }
    $setup = (& docker exec $name curl -fsS http://127.0.0.1:18800/v1/setup).Trim()
    Write-Output "PASS License Server Linux ($Variant): /readyz=$ready /v1/setup=$setup"
} finally {
    & docker rm -f $name *> $null
}
