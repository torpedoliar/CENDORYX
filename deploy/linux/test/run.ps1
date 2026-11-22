# Linux installer test, start to finish, in an Ubuntu 24.04 container with systemd as PID 1
# (pilot plan Task 7; ports chosen at install time per Task 8). Needs Docker Desktop, Go,
# pnpm and node with web/node_modules (playwright-core, Chrome). Results go to
# release\linux-lifecycle-result.txt.
#
#   pwsh -File deploy/linux/test/run.ps1 [-SkipBuild] [-Keep]
#
#  1. builds two amd64 packages (0.2.0-pilot1 to install, 0.2.0-pilot2 to upgrade to) and a
#     broken one whose server exits with code 3;
#  2. installs pilot1 interactively, answering the questions through a pipe: a port another
#     program holds, a proxy that is not an IPv4 address and the same port twice are refused,
#     then 9080/9443 with the proxy 172.17.0.1 (the Docker gateway) are taken, with ufw active;
#  3. runs the setup wizard end to end from the host (web/dev/e2e-setup.cjs, Chrome);
#  4. runs deploy/linux/test/lifecycle.sh in the container.
param([switch]$SkipBuild, [switch]$Keep)
$ErrorActionPreference = 'Stop'
$repo = Split-Path (Split-Path (Split-Path $PSScriptRoot -Parent) -Parent) -Parent
$release = Join-Path $repo 'release'
$result = Join-Path $release 'linux-lifecycle-result.txt'
$name = 'cdx-linux'
$image = 'cendoryx-systemd-test'
$lines = New-Object System.Collections.Generic.List[string]
$script:fails = 0
function Say([string]$m) { Write-Output $m; $lines.Add($m) }
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Say "ok   $label = $actual" } else { Say "FAIL $label = $actual (want $expected)"; $script:fails++ }
}
function CheckTrue([string]$label, [bool]$cond, [string]$detail) {
    if ($cond) { Say "ok   $label" } else { Say "FAIL $label ($detail)"; $script:fails++ }
}
function Dx([string]$command) {
    # One shell command in the container; output and exit code back.
    $out = & docker exec $name bash -c $command 2>&1
    return @{ Out = ($out | Out-String).Replace("`r", "").TrimEnd(); Rc = $LASTEXITCODE }
}
function FreeHostPort([int]$start) {
    for ($p = $start; $p -lt $start + 3000; $p++) {
        if (@([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners() | Where-Object { $_.Port -eq $p }).Count) { continue }
        $s = [Net.Sockets.Socket]::new('InterNetwork', 'Stream', 'Tcp')
        try { $s.ExclusiveAddressUse = $true; $s.Bind([Net.IPEndPoint]::new([Net.IPAddress]::Any, $p)); return $p } catch { } finally { $s.Close() }
    }
    throw "no free host port from $start"
}

try {
    $lines.Add("=== Cendoryx Linux installer test ($(Get-Date -Format 'o')) ===")
    & docker info --format '{{.ServerVersion}}' *> $null
    if ($LASTEXITCODE -ne 0) { throw 'Docker is not running (start Docker Desktop)' }
    $pkgA = 'cendoryx-0.2.0-pilot1-linux-amd64'; $pkgB = 'cendoryx-0.2.0-pilot2-linux-amd64'; $pkgBroken = 'cendoryx-broken-linux-amd64'
    if (-not $SkipBuild) {
        & pwsh -NoProfile -File (Join-Path $repo 'deploy/build-release.ps1') -Version 0.2.0-pilot1 -Arch amd64 | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'building the pilot1 package failed' }
        & pwsh -NoProfile -File (Join-Path $repo 'deploy/build-release.ps1') -Version 0.2.0-pilot2 -Arch amd64 -SkipWeb | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'building the pilot2 package failed' }
        $broken = Join-Path $release $pkgBroken
        if (Test-Path $broken) { Remove-Item -Recurse -Force $broken }
        Copy-Item -Recurse (Join-Path $release $pkgB) $broken
        $stub = Join-Path $env:TEMP ('cdx-linux-broken-' + [guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Force $stub | Out-Null
        Set-Content (Join-Path $stub 'main.go') "package main`n`nimport `"os`"`n`nfunc main() { os.Exit(3) }`n"
        Set-Content (Join-Path $stub 'go.mod') 'module cdxbroken'
        Push-Location $stub
        try {
            $env:GOOS = 'linux'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
            go build -buildvcs=false -o (Join-Path $broken 'cendoryx') .
            if ($LASTEXITCODE -ne 0) { throw 'building the broken stub failed' }
        } finally { Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue; Pop-Location; Remove-Item -Recurse -Force $stub }
    }
    # Shell scripts with LF endings whatever the checkout does.
    $lifecycle = Join-Path $env:TEMP 'cdx-lifecycle.sh'
    [IO.File]::WriteAllText($lifecycle, [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'lifecycle.sh')).Replace("`r`n", "`n"))

    & docker build -q -t $image $PSScriptRoot | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'docker build failed' }
    & docker rm -f $name *> $null
    $hostPort = FreeHostPort 29080
    & docker run -d --name $name --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw -p "${hostPort}:9080" $image | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'docker run failed' }
    for ($i = 0; $i -lt 60 -and (Dx 'systemctl is-system-running').Out -notmatch 'running|degraded'; $i++) { Start-Sleep 1 }
    foreach ($p in $pkgA, $pkgB, $pkgBroken) { & docker cp (Join-Path $release $p) "${name}:/root/$p"; if ($LASTEXITCODE -ne 0) { throw "docker cp $p failed" } }
    & docker cp $lifecycle "${name}:/root/lifecycle.sh" | Out-Null
    # ufw on (as on a server), and another program on port 9555.
    $r = Dx 'ufw --force enable >/dev/null && systemd-run --unit=cdx-busy /usr/bin/systemd-socket-activate -l 9555 /bin/cat >/dev/null 2>&1 && sleep 1 && ufw status | head -1'
    Check 'ufw active and port 9555 held by another program' $r.Out 'Status: active'

    # --- interactive install ---------------------------------------------------------------
    Say '--- interactive install of pilot1 ---'
    $answers = "9555\n9443\nabc\n9443\n\n-\n9080\n9443\n172.17.0.1\n"
    $r = Dx "cd /root/$pkgA && printf '$answers' | CENDORYX_INSTALL_INTERACTIVE=1 bash install.sh 2>&1"
    $r.Out -split "`n" | Where-Object { $_ -match 'warning|error|ports:|==> (network|Cendoryx is running)' } | ForEach-Object { $lines.Add("     install: $_") }
    Check 'interactive install exit' $r.Rc 0
    CheckTrue 'a port another program holds is refused with a free one named' ($r.Out -match 'dashboard port 9555 is already used by another program \(free: \d+\)') $r.Out
    CheckTrue 'a proxy that is not an IPv4 address is refused' ($r.Out -match 'proxy address abc is not an IPv4 address') $r.Out
    CheckTrue 'the same port twice is refused' ($r.Out -match 'need different ports \(both 9443\)') $r.Out
    CheckTrue 'the third answers are taken' ($r.Out -match 'ports: dashboard 9080, devices 9443; proxy 172\.17\.0\.1') $r.Out
    CheckTrue 'the address printed at the end uses the chosen port' ($r.Out -match 'Cendoryx is running: http://[0-9.]+:9080/ \(devices: port 9443\)') $r.Out
    Check 'bootstrap listeners' (Dx "grep LISTEN_ADDR /etc/cendoryx/cendoryx.conf | tr '\n' ' '").Out 'CENDORYX_LISTEN_ADDR=0.0.0.0:9080 CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:9443'
    Check 'server listens on the chosen ports' (Dx "curl -fsS -o /dev/null -w '%{http_code}' http://127.0.0.1:9080/readyz; echo; (exec 3<>/dev/tcp/127.0.0.1/9443) 2>/dev/null && echo agent-tls").Out "200`nagent-tls"

    # --- setup wizard from the host ----------------------------------------------------------
    Say '--- setup wizard (host Chrome -> container) ---'
    $codeTmp = Join-Path $env:TEMP ('cdx-linux-code-' + [guid]::NewGuid().ToString('N') + '.txt')
    Set-Content -Path $codeTmp -Value (Dx 'cat /var/lib/cendoryx/setup-code.txt').Out -NoNewline
    Push-Location (Join-Path $repo 'web')
    try {
        $env:CENDORYX_DASHBOARD = "http://localhost:$hostPort"; $env:CENDORYX_API = "http://localhost:$hostPort"; $env:CENDORYX_SETUP_CODE_COPY = '1'
        $e2e = & node dev/e2e-setup.cjs $codeTmp 2>&1
        $e2eRc = $LASTEXITCODE
        $e2e | ForEach-Object { $lines.Add("     e2e: $_") }
    } finally {
        Remove-Item Env:CENDORYX_DASHBOARD, Env:CENDORYX_API, Env:CENDORYX_SETUP_CODE_COPY -ErrorAction SilentlyContinue
        Remove-Item $codeTmp -Force -ErrorAction SilentlyContinue
        Pop-Location
    }
    Check 'setup wizard e2e exit' $e2eRc 0
    Check 'the setup code file is gone on the server' (Dx 'test -e /var/lib/cendoryx/setup-code.txt && echo present || echo gone').Out 'gone'

    # --- lifecycle ---------------------------------------------------------------------------
    Say '--- lifecycle.sh ---'
    $r = Dx "DASH=9080 AGENT=9443 DASH2=9180 BUSY=9555 PROXY=172.17.0.1 PKG_B=/root/$pkgB PKG_BROKEN=/root/$pkgBroken bash /root/lifecycle.sh"
    $r.Out -split "`n" | ForEach-Object { Say "     $_" }
    Check 'lifecycle.sh failures' $r.Rc 0
} catch {
    Say "FAIL aborted: $($_.Exception.Message)"
    $script:fails++
} finally {
    Say "=== SUMMARY: failures=$($script:fails) ==="
    [IO.File]::WriteAllLines($result, $lines, (New-Object Text.UTF8Encoding $false))
    if (-not $Keep) { & docker rm -f $name *> $null }
}
exit $script:fails
