# Linux systemd container test for License Server installer (PR-A2b, LIN-01..LIN-08).
# Requires Docker + PostgreSQL container/systemd support.
#
#   pwsh -File deploy/linux/test/run-license-server.ps1 [-Variant online|offline] [-SkipBuild] [-Keep]
param(
    [ValidateSet('online', 'offline')][string]$Variant = 'online',
    [switch]$SkipBuild,
    [switch]$Keep
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path (Split-Path (Split-Path $PSScriptRoot -Parent) -Parent) -Parent
$release = Join-Path $repo 'release'
$result = Join-Path $release "linux-license-server-$Variant-result.txt"
$name = "cdx-ls-linux-$Variant"
$image = 'cendoryx-systemd-test'
$lines = New-Object System.Collections.Generic.List[string]
$script:fails = 0
function Say([string]$m) { Write-Output $m; $lines.Add($m) }
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Say "ok   $label = $actual" } else { Say "FAIL $label = $actual (want $expected)"; $script:fails++ }
}
function Dx([string]$command, [string]$container = $name) {
    $out = & docker exec $container bash -c $command 2>&1
    return @{ Out = ($out | Out-String).Replace("`r", "").TrimEnd(); Rc = $LASTEXITCODE }
}

try {
    $lines.Add("=== Cendoryx License Server Linux test ($Variant, $(Get-Date -Format 'o')) ===")
    & docker info --format '{{.ServerVersion}}' *> $null
    if ($LASTEXITCODE -ne 0) { throw 'Docker is not running' }

    $isOffline = ($Variant -eq 'offline')
    $pkgA = "cendoryx-license-server-0.2.0-ls1-linux-amd64-$Variant"
    $pkgB = "cendoryx-license-server-0.2.0-ls2-linux-amd64-$Variant"
    $pkgBroken = "cendoryx-license-server-broken-linux-amd64-$Variant"

    if (-not $SkipBuild) {
        & (Join-Path $repo 'deploy/build-license-server-release.ps1') -Version 0.2.0-ls1 -Arch amd64 -Offline:$isOffline | Out-Null
        & (Join-Path $repo 'deploy/build-license-server-release.ps1') -Version 0.2.0-ls2 -Arch amd64 -Offline:$isOffline | Out-Null
        $broken = Join-Path $release $pkgBroken
        if (Test-Path $broken) { Remove-Item -Recurse -Force $broken }
        Copy-Item -Recurse (Join-Path $release $pkgB) $broken
        $stub = Join-Path $env:TEMP ('cdx-ls-broken-' + [guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Force $stub | Out-Null
        Set-Content (Join-Path $stub 'main.go') "package main`n`nimport `"os`"`n`nfunc main() { os.Exit(3) }`n"
        Set-Content (Join-Path $stub 'go.mod') 'module cdxlsbroken'
        Push-Location $stub
        try {
            $env:GOOS = 'linux'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
            go build -buildvcs=false -o (Join-Path $broken 'cendoryx-license-server') .
            if ($LASTEXITCODE -ne 0) { throw 'building the broken License Server stub failed' }
        } finally {
            Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue
            Pop-Location
            Remove-Item -Recurse -Force $stub
        }
    }

    $lifecycle = Join-Path $env:TEMP 'cdx-ls-lifecycle.sh'
    [IO.File]::WriteAllText($lifecycle, [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'lifecycle-license-server.sh')).Replace("`r`n", "`n"))

    & docker build -q -t $image $PSScriptRoot | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'docker build failed' }
    & docker rm -f $name *> $null
    if ($isOffline) {
        & docker run -d --name $name --network none --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw $image | Out-Null
    } else {
        & docker run -d --name $name --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw -p 18821:18800 $image | Out-Null
    }
    if ($LASTEXITCODE -ne 0) { throw 'docker run failed' }

    for ($i = 0; $i -lt 60 -and (Dx 'systemctl is-system-running').Out -notmatch 'running|degraded'; $i++) { Start-Sleep 1 }
    foreach ($p in $pkgA, $pkgB, $pkgBroken) {
        & docker cp (Join-Path $release $p) "${name}:/root/$p" | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "docker cp $p failed" }
    }
    & docker cp $lifecycle "${name}:/root/lifecycle-license-server.sh" | Out-Null

    $r = Dx 'ufw --force enable >/dev/null && systemd-run --unit=cdx-ls-busy /usr/bin/systemd-socket-activate -l 18855 /bin/cat >/dev/null 2>&1 && sleep 1 && ufw status | head -1'
    Check 'ufw active and busy port 18855 held' $r.Out 'Status: active'

    $ir = Dx "cd /root/$pkgA && bash install-license-server.sh --unattended --port 18800 --proxy-ip 172.17.0.1"
    $ir.Out -split "`n" | ForEach-Object { $lines.Add("     install: $_") }
    Check 'initial install exit' $ir.Rc 0
    Check 'initial /readyz' (Dx "curl -fsS -o /dev/null -w '%{http_code}' http://127.0.0.1:18800/readyz").Out '200'

    Say '--- lifecycle-license-server.sh (LIN-01..LIN-08) ---'
    $lr = Dx "PORT=18800 BUSY=18855 PROXY=172.17.0.1 PKG_A=/root/$pkgA PKG_B=/root/$pkgB PKG_BROKEN=/root/$pkgBroken bash /root/lifecycle-license-server.sh"
    $lr.Out -split "`n" | ForEach-Object { Say "     $_" }
    Check 'lifecycle-license-server.sh failures' $lr.Rc 0
} catch {
    Say "FAIL aborted: $($_.Exception.Message)"
    $script:fails++
} finally {
    Say "=== SUMMARY: failures=$($script:fails) ==="
    New-Item -ItemType Directory -Force -Path $release | Out-Null
    [IO.File]::WriteAllLines($result, $lines, (New-Object Text.UTF8Encoding $false))
    if (-not $Keep) {
        & docker rm -f $name *> $null
    }
}
exit $script:fails
