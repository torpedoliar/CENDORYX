# Linux installer test, start to finish, in an Ubuntu 24.04 container with systemd as PID 1
# (pilot plan Task 7 and Task 7b; ports chosen at install time per Task 8). Needs Docker Desktop,
# Go, pnpm and node with web/node_modules (playwright-core, Chrome). Results go to
# release\linux-lifecycle-result.txt (online) or release\linux-offline-result.txt (offline).
#
#   pwsh -File deploy/linux/test/run.ps1 [-Variant online|offline] [-SkipBuild] [-Keep] [-AllowDevWithoutLicenseKeys]
#
#  1. builds two amd64 packages (0.2.0-pilot1 to install, 0.2.0-pilot2 to upgrade to) and a
#     broken one whose server exits with code 3;
#  2. installs pilot1 interactively, answering the questions through a pipe: a port another
#     program holds, a proxy that is not an IPv4 address and the same port twice are refused,
#     then 9080/9443 with the proxy 172.17.0.1 (the Docker gateway) are taken, with ufw active;
#     for -Variant offline, the container runs with --network none;
#  3. runs the setup wizard end to end from the host (web/dev/e2e-setup.cjs, Chrome);
#  4. runs deploy/linux/test/lifecycle.sh in the container;
#  5. for -Variant offline, also checks mismatched distro failure (--network none) and
#     checksum/installability of the bundled ubuntu-22.04 and debian-12 PostgreSQL 16 .debs.
param(
    [ValidateSet('online', 'offline')][string]$Variant = 'online',
    [switch]$SkipBuild,
    [switch]$Keep,
    [switch]$AllowDevWithoutLicenseKeys
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path (Split-Path (Split-Path $PSScriptRoot -Parent) -Parent) -Parent
$release = Join-Path $repo 'release'
$result = Join-Path $release $(if ($Variant -eq 'offline') { 'linux-offline-result.txt' } else { 'linux-lifecycle-result.txt' })
$name = if ($Variant -eq 'offline') { 'cdx-linux-offline' } else { 'cdx-linux' }
$image = 'cendoryx-systemd-test'
$lines = New-Object System.Collections.Generic.List[string]
$script:fails = 0
$fwdProc = $null
$fwdFiles = @()
$extraContainers = New-Object System.Collections.Generic.List[string]
$hadLicenseKeysEnv = Test-Path Env:CENDORYX_EMBEDDED_LICENSE_KEYS
$prevLicenseKeysEnv = $env:CENDORYX_EMBEDDED_LICENSE_KEYS
$tempLicenseKeyDir = $null
function Say([string]$m) { Write-Output $m; $lines.Add($m) }
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Say "ok   $label = $actual" } else { Say "FAIL $label = $actual (want $expected)"; $script:fails++ }
}
function CheckTrue([string]$label, [bool]$cond, [string]$detail) {
    if ($cond) { Say "ok   $label" } else { Say "FAIL $label ($detail)"; $script:fails++ }
}
function Dx([string]$command, [string]$container = $name) {
    # One shell command in the container; output and exit code back.
    $out = & docker exec $container bash -c $command 2>&1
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
    $lines.Add("=== Cendoryx Linux installer test ($Variant, $(Get-Date -Format 'o')) ===")
    & docker info --format '{{.ServerVersion}}' *> $null
    if ($LASTEXITCODE -ne 0) { throw 'Docker is not running (start Docker Desktop)' }
    $pkgA = "cendoryx-0.2.0-pilot1-linux-amd64-$Variant"
    $pkgB = "cendoryx-0.2.0-pilot2-linux-amd64-$Variant"
    $pkgBroken = "cendoryx-broken-linux-amd64-$Variant"
    if (-not $SkipBuild) {
        $isOffline = ($Variant -eq 'offline')
        if (-not $AllowDevWithoutLicenseKeys -and [string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_LICENSE_KEYS)) {
            $tempLicenseKeyDir = Join-Path $env:TEMP ('cdx-linux-lickeys-' + [guid]::NewGuid().ToString('N'))
            New-Item -ItemType Directory -Force $tempLicenseKeyDir | Out-Null
            Push-Location (Join-Path $repo 'server')
            try {
                go run ./cmd/license-dev keygen -out (Join-Path $tempLicenseKeyDir 'lic') -id test1 | Out-Null
                if ($LASTEXITCODE -ne 0) { throw 'generating synthetic license key for Linux lifecycle test failed' }
            } finally { Pop-Location }
            $pubB64 = ([IO.File]::ReadAllText((Join-Path $tempLicenseKeyDir 'lic.pub'))).Trim()
            $env:CENDORYX_EMBEDDED_LICENSE_KEYS = "test1:$pubB64"
            Say "generated synthetic CENDORYX_EMBEDDED_LICENSE_KEYS (test1) for lifecycle test"
        }
        & (Join-Path $repo 'deploy/build-release.ps1') -Version 0.2.0-pilot1 -Arch amd64 -Offline:$isOffline -AllowDevWithoutLicenseKeys:$AllowDevWithoutLicenseKeys | Out-Null
        & (Join-Path $repo 'deploy/build-release.ps1') -Version 0.2.0-pilot2 -Arch amd64 -SkipWeb -Offline:$isOffline -AllowDevWithoutLicenseKeys:$AllowDevWithoutLicenseKeys | Out-Null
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
    if ($Variant -eq 'offline') {
        foreach ($d in @('ubuntu-22.04', 'ubuntu-24.04', 'debian-12')) {
            $dir = Join-Path $release "$pkgA/debs/$d"
            CheckTrue "offline bundle has $d/SHA256SUMS" (Test-Path (Join-Path $dir 'SHA256SUMS')) $dir
            $pgDebs = @(Get-ChildItem $dir -Filter 'postgresql-16_*.deb' -ErrorAction SilentlyContinue)
            CheckTrue "offline bundle has $d/postgresql-16_*.deb" ($pgDebs.Count -gt 0) $dir
        }
    }
    # Shell scripts with LF endings whatever the checkout does.
    $lifecycle = Join-Path $env:TEMP 'cdx-lifecycle.sh'
    [IO.File]::WriteAllText($lifecycle, [IO.File]::ReadAllText((Join-Path $PSScriptRoot 'lifecycle.sh')).Replace("`r`n", "`n"))

    & docker build -q -t $image $PSScriptRoot | Out-Null
    if ($LASTEXITCODE -ne 0) { throw 'docker build failed' }
    & docker rm -f $name *> $null
    $hostPort = FreeHostPort 29080
    if ($Variant -eq 'offline') {
        & docker run -d --name $name --network none --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw $image | Out-Null
    } else {
        & docker run -d --name $name --privileged --cgroupns=host -v /sys/fs/cgroup:/sys/fs/cgroup:rw -p "${hostPort}:9080" $image | Out-Null
    }
    if ($LASTEXITCODE -ne 0) { throw 'docker run failed' }
    for ($i = 0; $i -lt 60 -and (Dx 'systemctl is-system-running').Out -notmatch 'running|degraded'; $i++) { Start-Sleep 1 }
    foreach ($p in $pkgA, $pkgB, $pkgBroken) { & docker cp (Join-Path $release $p) "${name}:/root/$p"; if ($LASTEXITCODE -ne 0) { throw "docker cp $p failed" } }
    & docker cp $lifecycle "${name}:/root/lifecycle.sh" | Out-Null
    if ($Variant -eq 'offline') {
        $netIfaces = (Dx 'ls -1 /sys/class/net | tr "\n" " " | xargs').Out
        Check 'offline container has loopback only' $netIfaces 'lo'
    }
    # ufw on (as on a server), and another program on port 9555.
    $r = Dx 'ufw --force enable >/dev/null && systemd-run --unit=cdx-busy /usr/bin/systemd-socket-activate -l 9555 /bin/cat >/dev/null 2>&1 && sleep 1 && ufw status | head -1'
    Check 'ufw active and port 9555 held by another program' $r.Out 'Status: active'

    # --- interactive install ---------------------------------------------------------------
    Say '--- interactive install of pilot1 ---'
    $answers = "9555\n9443\nabc\n9443\n\n-\n9080\n9443\n172.17.0.1\n"
    $r = Dx "cd /root/$pkgA && printf '$answers' | CENDORYX_INSTALL_INTERACTIVE=1 bash install.sh 2>&1"
    $r.Out -split "`n" | Where-Object { $_ -match 'warning|error|ports:|==> (network|Cendoryx is running|installing PostgreSQL)' } | ForEach-Object { $lines.Add("     install: $_") }
    Check 'interactive install exit' $r.Rc 0
    if ($Variant -eq 'offline') {
        CheckTrue 'install uses offline PostgreSQL bundle' ($r.Out -match 'installing PostgreSQL offline \(ubuntu-24\.04\)') $r.Out
    }
    CheckTrue 'a port another program holds is refused with a free one named' ($r.Out -match 'dashboard port 9555 is already used by another program \(free: \d+\)') $r.Out
    CheckTrue 'a proxy that is not an IPv4 address is refused' ($r.Out -match 'proxy address abc is not an IPv4 address') $r.Out
    CheckTrue 'the same port twice is refused' ($r.Out -match 'need different ports \(both 9443\)') $r.Out
    CheckTrue 'the third answers are taken' ($r.Out -match 'ports: dashboard 9080, devices 9443; proxy 172\.17\.0\.1') $r.Out
    CheckTrue 'the address printed at the end uses the chosen port' ($r.Out -match 'Cendoryx is running: http://[0-9.]+:9080/ \(devices: port 9443\)') $r.Out
    Check 'bootstrap listeners' (Dx "grep LISTEN_ADDR /etc/cendoryx/cendoryx.conf | tr '\n' ' '").Out 'CENDORYX_LISTEN_ADDR=0.0.0.0:9080 CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:9443'
    Check 'server listens on the chosen ports' (Dx "curl -fsS -o /dev/null -w '%{http_code}' http://127.0.0.1:9080/readyz; echo; (exec 3<>/dev/tcp/127.0.0.1/9443) 2>/dev/null && echo agent-tls").Out "200`nagent-tls"

    # --- setup wizard from the host ----------------------------------------------------------
    Say '--- setup wizard (host Chrome -> container) ---'
    if ($Variant -eq 'offline') {
        $fwdScript = Join-Path $env:TEMP ('cdx-fwd-' + [guid]::NewGuid().ToString('N') + '.cjs')
        $fwdReady = Join-Path $env:TEMP ('cdx-fwd-' + [guid]::NewGuid().ToString('N') + '.ready')
        $fwdFiles = @($fwdScript, $fwdReady)
        @'
const fs = require('node:fs');
const net = require('node:net');
const { spawn } = require('node:child_process');
const port = Number(process.argv[2]);
const cname = process.argv[3];
const readyFile = process.argv[4];
const srv = net.createServer((sock) => {
  const p = spawn('docker', ['exec', '-i', cname, 'socat', 'STDIO', 'TCP:127.0.0.1:9080'], { stdio: ['pipe', 'pipe', 'ignore'] });
  sock.pipe(p.stdin);
  p.stdout.pipe(sock);
  const bye = () => { if (!sock.destroyed) sock.destroy(); if (!p.killed) p.kill(); };
  sock.on('error', bye);
  sock.on('close', () => { if (!p.killed) p.kill(); });
  p.on('error', bye);
  p.on('exit', () => { if (!sock.destroyed) sock.end(); });
});
srv.listen(port, '127.0.0.1', () => fs.writeFileSync(readyFile, '1'));
'@ | Set-Content -Path $fwdScript -Encoding UTF8
        $fwdProc = Start-Process -FilePath 'node' -ArgumentList @($fwdScript, "$hostPort", $name, $fwdReady) -WindowStyle Hidden -PassThru
        for ($i = 0; $i -lt 50 -and -not (Test-Path $fwdReady); $i++) { Start-Sleep -Milliseconds 200 }
        if (-not (Test-Path $fwdReady)) { throw 'socat forwarder did not become ready' }
    }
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
        if ($fwdProc -and -not $fwdProc.HasExited) { Stop-Process -Id $fwdProc.Id -Force -ErrorAction SilentlyContinue }
        $fwdProc = $null
    }
    Check 'setup wizard e2e exit' $e2eRc 0
    Check 'the setup code file is gone on the server' (Dx 'test -e /var/lib/cendoryx/setup-code.txt && echo present || echo gone').Out 'gone'

    # --- lifecycle ---------------------------------------------------------------------------
    Say '--- lifecycle.sh ---'
    $r = Dx "DASH=9080 AGENT=9443 DASH2=9180 BUSY=9555 PROXY=172.17.0.1 PKG_B=/root/$pkgB PKG_BROKEN=/root/$pkgBroken bash /root/lifecycle.sh"
    $r.Out -split "`n" | ForEach-Object { Say "     $_" }
    Check 'lifecycle.sh failures' $r.Rc 0

    if ($Variant -eq 'offline') {
        Say '--- mismatched distro without network ---'
        $mismatch = 'cdx-linux-offline-mismatch'
        $extraContainers.Add($mismatch)
        & docker rm -f $mismatch *> $null
        & docker run -d --name $mismatch --network none $image sleep 300 | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "docker run $mismatch failed" }
        & docker cp (Join-Path $release $pkgA) "${mismatch}:/root/$pkgA" | Out-Null
        if ($LASTEXITCODE -ne 0) { throw "docker cp to $mismatch failed" }
        $mr = Dx "printf 'ID=ubuntu\nVERSION_ID=20.04\n' >/etc/os-release && cd /root/$pkgA && bash install.sh --unattended --proxy-ip 172.17.0.1 2>&1" $mismatch
        $mr.Out -split "`n" | ForEach-Object { $lines.Add("     mismatch: $_") }
        CheckTrue 'mismatched distro exits non-zero' ($mr.Rc -ne 0) "rc=$($mr.Rc)"
        CheckTrue 'mismatched distro message names OS, bundled distros, and network/repo' (
            $mr.Out -match 'ubuntu-20\.04' -and
            $mr.Out -match 'debian-12' -and
            $mr.Out -match 'ubuntu-22\.04' -and
            $mr.Out -match 'ubuntu-24\.04' -and
            $mr.Out -match 'online repository'
        ) $mr.Out

        Say '--- ubuntu-22.04 and debian-12 offline .deb verification ---'
        foreach ($pair in @(@('ubuntu-22.04', 'ubuntu:22.04'), @('debian-12', 'debian:12'))) {
            $d = $pair[0]; $baseImg = $pair[1]; $cname = "cdx-offline-$d"
            $extraContainers.Add($cname)
            & docker rm -f $cname *> $null
            & docker run -d --name $cname --network none $baseImg sleep 300 | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "docker run $cname failed" }
            & docker cp (Join-Path $release "$pkgA/debs/$d") "${cname}:/debs" | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "docker cp $d debs failed" }
            $dr = Dx 'cd /debs && sha256sum -c SHA256SUMS >/dev/null && mkdir -p /tmp/cdx-apt && : >/tmp/cdx-apt/sources.list && DEBIAN_FRONTEND=noninteractive apt-get install -y -qq --no-download -o APT::Sandbox::User=root -o Dir::Cache::archives=/debs -o Dir::Etc::sourcelist=/tmp/cdx-apt/sources.list -o Dir::Etc::sourceparts=/tmp/cdx-apt /debs/*.deb >/dev/null && rm -rf /tmp/cdx-apt && psql --version' $cname
            Check "$d offline deb install exit" $dr.Rc 0
            CheckTrue "$d psql version is 16" ($dr.Out -match 'psql \(PostgreSQL\) 16\.') $dr.Out
        }
    }
} catch {
    Say "FAIL aborted: $($_.Exception.Message)"
    $script:fails++
} finally {
    if ($fwdProc -and -not $fwdProc.HasExited) { Stop-Process -Id $fwdProc.Id -Force -ErrorAction SilentlyContinue }
    foreach ($f in $fwdFiles) { Remove-Item $f -Force -ErrorAction SilentlyContinue }
    if ($tempLicenseKeyDir -and (Test-Path $tempLicenseKeyDir)) { Remove-Item -Recurse -Force $tempLicenseKeyDir -ErrorAction SilentlyContinue }
    if ($hadLicenseKeysEnv) { $env:CENDORYX_EMBEDDED_LICENSE_KEYS = $prevLicenseKeysEnv } else { Remove-Item Env:CENDORYX_EMBEDDED_LICENSE_KEYS -ErrorAction SilentlyContinue }
    Say "=== SUMMARY: failures=$($script:fails) ==="
    [IO.File]::WriteAllLines($result, $lines, (New-Object Text.UTF8Encoding $false))
    if (-not $Keep) {
        & docker rm -f $name *> $null
        foreach ($c in $extraContainers) { & docker rm -f $c *> $null }
    }
}
exit $script:fails
