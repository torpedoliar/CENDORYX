# Elevated Windows Server MSI lifecycle test for pilot plan Task 8 + Phase 4 silent MSI updater.
# Run from an elevated PowerShell prompt:
#   pwsh -File "E:\Vibe\Mobile Device Management\deploy\windows\test\lifecycle.ps1"
param(
    [string]$BaseVersion = '0.2.3',
    [string]$UpgradeVersion = '0.2.4',
    [string]$BrokenVersion = '0.2.5',
    [switch]$Build
)
$ErrorActionPreference = 'Stop'

$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($id)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Error 'Must be run as Administrator (elevated PowerShell).'
    exit 1
}

$repo = Split-Path (Split-Path (Split-Path $PSScriptRoot -Parent) -Parent) -Parent
$release = Join-Path $repo 'release'
$msiBase = Join-Path $release "cendoryx-server-$BaseVersion-x64.msi"
$msiUpgrade = Join-Path $release "cendoryx-server-$UpgradeVersion-x64.msi"
$msiBroken = Join-Path $release "cendoryx-server-$BrokenVersion-broken-x64.msi"
$relCli = Join-Path $release 'release-cli.exe'
$relPrivKey = Join-Path $repo 'keys\release-signing.key'
$relPubKey = Join-Path $repo 'keys\release-signing.pub'
# The MSIs are built by the developer account (Go, pnpm, WiX live in its profile); this
# elevated test only installs them. -Build rebuilds them here when that account is the same.
if ($Build) {
    $pgZip = 'E:\gotmp-k2\pg16-win.zip'
    if ([string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_LICENSE_KEYS)) {
        throw 'CENDORYX_EMBEDDED_LICENSE_KEYS must be set when running lifecycle.ps1 -Build (step 8 verifies embedded authority trust)'
    }
    if ((Test-Path $relPubKey) -and [string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_RELEASE_KEYS)) {
        $env:CENDORYX_EMBEDDED_RELEASE_KEYS = ([IO.File]::ReadAllText($relPubKey)).Trim()
    }
    foreach ($v in $BaseVersion, $UpgradeVersion) {
        & pwsh -NoProfile -File (Join-Path $repo 'deploy\build-windows-release.ps1') -Version $v -PgZip $pgZip
        if ($LASTEXITCODE -ne 0) { throw "building MSI $v failed" }
    }
    & pwsh -NoProfile -File (Join-Path $repo 'deploy\windows\test\build-broken-msi.ps1') -BaseVersion $UpgradeVersion -BrokenVersion $BrokenVersion
    if ($LASTEXITCODE -ne 0) { throw 'building the broken MSI failed' }
}
# The broken MSI is only a repack of the upgrade stage with a stub cendoryx.exe; it needs the
# Windows Installer service, which an unelevated developer shell cannot start (wix error
# 1631). Build it here when it is older than the upgrade MSI; the output goes to a log.
if ((Test-Path $msiUpgrade) -and (-not (Test-Path $msiBroken) -or (Get-Item $msiBroken).LastWriteTime -lt (Get-Item $msiUpgrade).LastWriteTime)) {
    $buildLog = Join-Path $release 'build-broken.log'
    Write-Output "building the broken MSI (log: $buildLog)"
    & pwsh -NoProfile -File (Join-Path $repo 'deploy\windows\test\build-broken-msi.ps1') -BaseVersion $UpgradeVersion -BrokenVersion $BrokenVersion *> $buildLog
    if ($LASTEXITCODE -ne 0) { Get-Content $buildLog -Tail 15; throw "building the broken MSI failed, see $buildLog" }
}
# PackagePostgresIds lists postgres.exe processes running from the install dir. It asks the
# kernel for the image path because Get-Process/WMI show none for a process that is still
# suspended (a PostgreSQL backend whose postmaster died while starting it).
Add-Type -TypeDefinition @"
using System; using System.Runtime.InteropServices; using System.Text;
public static class CdxTestProc {
    [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr OpenProcess(uint access, bool inherit, int pid);
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] static extern bool QueryFullProcessImageName(IntPtr h, int flags, StringBuilder name, ref int size);
    [DllImport("kernel32.dll", SetLastError = true)] static extern bool TerminateProcess(IntPtr h, uint code);
    [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr h);
    [DllImport("kernel32.dll")] static extern IntPtr GetCurrentProcess();
    [DllImport("advapi32.dll", SetLastError = true)] static extern bool OpenProcessToken(IntPtr p, uint access, out IntPtr token);
    [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)] static extern bool LookupPrivilegeValue(string sys, string name, out long luid);
    [StructLayout(LayoutKind.Sequential, Pack = 4)] struct TOKEN_PRIVILEGES { public int Count; public long Luid; public int Attr; }
    [DllImport("advapi32.dll", SetLastError = true)] static extern bool AdjustTokenPrivileges(IntPtr token, bool disableAll, ref TOKEN_PRIVILEGES p, int len, IntPtr prev, IntPtr retLen);
    // Processes of service accounts (PostgreSQL runs as NetworkService) grant Administrators
    // neither query nor terminate rights; SeDebugPrivilege bypasses that, as Task Manager does.
    public static int EnableDebug() {
        IntPtr tok;
        if (!OpenProcessToken(GetCurrentProcess(), 0x28, out tok)) return Marshal.GetLastWin32Error(); // ADJUST_PRIVILEGES | QUERY
        try {
            var tp = new TOKEN_PRIVILEGES { Count = 1, Attr = 2 }; // SE_PRIVILEGE_ENABLED
            if (!LookupPrivilegeValue(null, "SeDebugPrivilege", out tp.Luid)) return Marshal.GetLastWin32Error();
            AdjustTokenPrivileges(tok, false, ref tp, 0, IntPtr.Zero, IntPtr.Zero);
            return Marshal.GetLastWin32Error(); // 0, or 1300 = not held
        } finally { CloseHandle(tok); }
    }
    public static string ImagePath(int pid) {
        IntPtr h = OpenProcess(0x1000, false, pid);
        if (h == IntPtr.Zero) return null;
        try { var sb = new StringBuilder(1024); int n = sb.Capacity; return QueryFullProcessImageName(h, 0, sb, ref n) ? sb.ToString() : null; }
        finally { CloseHandle(h); }
    }
    // Returns 0 when the process was terminated, otherwise the Win32 error.
    public static int Kill(int pid) {
        IntPtr h = OpenProcess(0x0001, false, pid); // PROCESS_TERMINATE
        if (h == IntPtr.Zero) return Marshal.GetLastWin32Error();
        try { return TerminateProcess(h, 1) ? 0 : Marshal.GetLastWin32Error(); }
        finally { CloseHandle(h); }
    }
}
"@
$debugRc = [CdxTestProc]::EnableDebug()
Write-Output "SeDebugPrivilege enable: $(if ($debugRc -eq 0) { 'ok' } else { "error $debugRc" })"
function PackagePostgresIds {
    Get-Process postgres -ErrorAction SilentlyContinue |
        Where-Object { [string][CdxTestProc]::ImagePath($_.Id) -like "$env:ProgramFiles\Cendoryx\*" } |
        ForEach-Object { $_.Id }
}

# Preflight: everything this test depends on, checked before anything is installed, so a
# run never fails halfway for a reason that was knowable up front.
$problems = New-Object System.Collections.Generic.List[string]
Write-Output ("account: {0}  profile: {1}" -f [Security.Principal.WindowsIdentity]::GetCurrent().Name, $env:USERPROFILE)
$newestSource = (Get-ChildItem (Join-Path $repo 'deploy\windows') -Recurse -File -Include *.ps1, *.wxs | Where-Object { $_.FullName -notlike '*\test\*' } |
        Measure-Object LastWriteTime -Maximum).Maximum
foreach ($m in $msiBase, $msiUpgrade, $msiBroken) {
    if (-not (Test-Path $m)) { $problems.Add("missing MSI $m") }
    elseif ((Get-Item $m).LastWriteTime -lt $newestSource) { $problems.Add("stale MSI $(Split-Path $m -Leaf): built $((Get-Item $m).LastWriteTime), source changed $newestSource") }
}
if (-not (Test-Path $relCli)) { $problems.Add("missing $relCli (needed to sign updater test bundles)") }
if (-not (Test-Path $relPrivKey)) { $problems.Add("missing $relPrivKey (needed to sign updater test bundles)") }
if (-not (Test-Path $relPubKey)) { $problems.Add("missing $relPubKey") }
if (-not (Get-Command node -ErrorAction SilentlyContinue)) { $problems.Add('node is not on PATH for this account (needed for the setup wizard e2e)') }
if (-not (Test-Path (Join-Path $repo 'web\node_modules\playwright-core'))) { $problems.Add('web\node_modules\playwright-core is missing') }
# Ports are not checked here: the test picks free ones after the cleanup (PickPort).
if ((Get-Service msiserver).StartType -eq 'Disabled') { $problems.Add('the Windows Installer service is disabled') }
if ($problems.Count -gt 0) {
    Write-Output 'PREFLIGHT FAILED, nothing was installed:'
    $problems | ForEach-Object { Write-Output "  - $_" }
    [IO.File]::WriteAllLines((Join-Path $release 'windows-lifecycle-result.txt'), (@('PREFLIGHT FAILED') + $problems))
    exit 2
}
Write-Output 'preflight ok'

$installDir = Join-Path $env:ProgramFiles 'Cendoryx'
$programData = Join-Path $env:ProgramData 'Cendoryx'
$resultFile = Join-Path $release 'windows-lifecycle-result.txt'
$lines = New-Object System.Collections.Generic.List[string]
$script:failures = 0

function Check([string]$label, $actual, $expected) {
    $ok = ([string]$actual -eq [string]$expected)
    $msg = if ($ok) { "ok   $label = $actual" } else { "FAIL $label = $actual (want $expected)" }
    if (-not $ok) { $script:failures++ }
    Write-Output $msg
    $lines.Add($msg)
}

function CheckTrue([string]$label, [bool]$cond, [string]$detail = '') {
    $msg = if ($cond) { "ok   $label" + $(if ($detail) { " ($detail)" } else { '' }) } else { "FAIL $label" + $(if ($detail) { " ($detail)" } else { '' }) }
    if (-not $cond) { $script:failures++ }
    Write-Output $msg
    $lines.Add($msg)
}

function RunMsi([string[]]$msiArgs) {
    $quoted = $msiArgs | ForEach-Object { if ($_ -match '\s') { '"{0}"' -f $_ } else { $_ } }
    $p = Start-Process -FilePath 'msiexec.exe' -ArgumentList ($quoted -join ' ') -Wait -PassThru -NoNewWindow
    return $p.ExitCode
}

function SvcStatus([string]$name) {
    $s = Get-Service $name -ErrorAction SilentlyContinue
    if ($null -eq $s) { return 'Missing' }
    return [string]$s.Status
}

function DbScalar([string]$sql) {
    $pw = (Get-Content -Raw (Join-Path $programData 'pgsuper.pw')).Trim()
    $env:PGPASSWORD = $pw
    try {
        $psql = Join-Path $installDir 'pgsql\bin\psql.exe'
        $out = & $psql -h 127.0.0.1 -p (PgPortNow) -U postgres -d cendoryx -tAc $sql 2>&1
        if ($LASTEXITCODE -ne 0) { throw "psql failed: $out" }
        return ($out -join '').Trim()
    } finally {
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
    }
}

function HttpStatus([string]$url) {
    try {
        $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 5 $url
        return [int]$r.StatusCode
    } catch {
        if ($_.Exception.Response) { return [int]$_.Exception.Response.StatusCode }
        return 0
    }
}

# PickPort returns the first port from $start up that a server can bind on all addresses now
# (not reserved by Windows, not used by another program) and that is not in $avoid. The test
# deliberately avoids the defaults, so it proves that chosen ports are used everywhere.
function PickPort([int]$start, [int[]]$avoid) {
    for ($p = $start; $p -lt $start + 500; $p++) {
        if ($avoid -contains $p) { continue }
        $s = New-Object Net.Sockets.Socket([Net.Sockets.AddressFamily]::InterNetwork, [Net.Sockets.SocketType]::Stream, [Net.Sockets.ProtocolType]::Tcp)
        try { $s.ExclusiveAddressUse = $true; $s.Bind((New-Object Net.IPEndPoint([Net.IPAddress]::Any, $p))); return $p } catch { } finally { $s.Close() }
    }
    throw "no free port from $start"
}
function ConfValue([string]$key) {
    $m = Select-String -Path (Join-Path $programData 'cendoryx.conf') -Pattern "^$key=(.*)$"
    if ($m) { return $m.Matches[0].Groups[1].Value } else { return '' }
}
function Remembered([string]$name) { return [string](Get-ItemProperty -Path 'HKLM:\SOFTWARE\Cendoryx\Server' -Name $name -ErrorAction SilentlyContinue).$name }
function FirewallPort([string]$rule) { return [string](Get-NetFirewallRule -DisplayName $rule -ErrorAction SilentlyContinue | Get-NetFirewallPortFilter).LocalPort }
function PgPortNow { return [int]((Select-String -Path (Join-Path $programData 'pgdata\postgresql.conf') -Pattern '^\s*port\s*=\s*(\d+)' | Select-Object -Last 1).Matches[0].Groups[1].Value) }

function CleanPrior {
    # Ensure a clean starting slate if a previous run left Cendoryx installed.
    foreach ($svc in 'CendoryxUpdater', 'Cendoryx', 'CendoryxPostgreSQL') {
        if (Get-Service $svc -ErrorAction SilentlyContinue) {
            Stop-Service $svc -Force -ErrorAction SilentlyContinue
        }
    }
    if (Test-Path (Join-Path $installDir 'setup.ps1')) {
        & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $installDir 'setup.ps1') -Mode uninstall -Purge | Out-Null
    }
    # Uninstall any existing MSI product matching UpgradeCode via msiexec /x
    foreach ($m in $msiBase, $msiUpgrade, $msiBroken) {
        RunMsi @('/x', $m, 'PURGE=1', '/qn') | Out-Null
    }
    # A failed earlier run can leave the services registered without their files.
    foreach ($svc in 'CendoryxUpdater', 'Cendoryx', 'CendoryxPostgreSQL') {
        if (Get-Service $svc -ErrorAction SilentlyContinue) { & sc.exe delete $svc | Out-Null }
    }
    # Leftover postgres.exe from this package, plus (test machine only) any postgres.exe whose
    # parent is gone and whose path cannot be read. Every decision goes to the result file.
    $alive = @{}; Get-Process | ForEach-Object { $alive[$_.Id] = $true }
    foreach ($p in @(Get-CimInstance Win32_Process -Filter "Name='postgres.exe'")) {
        $procId = [int]$p.ProcessId
        $path = [CdxTestProc]::ImagePath($procId)
        $parentAlive = $alive.ContainsKey([int]$p.ParentProcessId)
        # Config.Msi: Windows Installer moved the in-use postgres.exe there (*.rbf) when it
        # removed the package, so a leftover runs from there.
        $ours = ([string]$path -like "$installDir\*") -or ([string]$path -like '*\Config.Msi\*' -and -not $parentAlive)
        if ($ours -or (-not $path -and -not $parentAlive)) {
            $rc = [CdxTestProc]::Kill($procId)
            if ($rc -ne 0) {
                # No SeDebugPrivilege (a policy can remove "Debug programs" from Administrators):
                # SYSTEM may always terminate a NetworkService process, so let a one-shot task do it.
                $tn = "CendoryxTestKill$procId"
                $action = New-ScheduledTaskAction -Execute 'taskkill.exe' -Argument "/F /PID $procId"
                Register-ScheduledTask -TaskName $tn -Action $action -User 'SYSTEM' -RunLevel Highest -Force | Out-Null
                Start-ScheduledTask -TaskName $tn
                for ($w = 0; $w -lt 15 -and (Get-Process -Id $procId -ErrorAction SilentlyContinue); $w++) { Start-Sleep -Seconds 1 }
                Unregister-ScheduledTask -TaskName $tn -Confirm:$false
                $rc = if (Get-Process -Id $procId -ErrorAction SilentlyContinue) { "$rc, and as SYSTEM: still alive" } else { 0 }
            }
            $msg = "cleanup: postgres.exe $procId (path '$path', parent $($p.ParentProcessId) alive=$parentAlive) kill=$(if ($rc -eq 0) { 'ok' } else { "error $rc" })"
        } else {
            $msg = "cleanup: postgres.exe $procId left alone (path '$path')"
        }
        Write-Output $msg; $lines.Add($msg)
    }
    Start-Sleep -Seconds 1
    $still = @(PackagePostgresIds)
    if ($still.Count -gt 0) { throw "postgres.exe $($still -join ', ') from $installDir cannot be stopped; reboot and run again" }
    foreach ($port in @(54329)) {
        $l = Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue | Select-Object -First 1
        if ($l) { throw "port $port is still in use after the cleanup (socket owner PID $($l.OwningProcess)); reboot and run again" }
    }
    Get-NetFirewallRule -DisplayName 'Cendoryx dashboard', 'Cendoryx devices' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
    Unregister-ScheduledTask -TaskName 'Cendoryx custody retention' -Confirm:$false -ErrorAction SilentlyContinue
    Start-Sleep -Seconds 2
    if (Test-Path $programData) {
        & takeown.exe /F $programData /A /R /D Y 2>$null | Out-Null
        & icacls.exe $programData /reset /T /Q 2>$null | Out-Null
        Remove-Item -Recurse -Force $programData
    }
    if (Test-Path $installDir) { Remove-Item -Recurse -Force $installDir -ErrorAction SilentlyContinue }
}

try {
    $lines.Add("=== Cendoryx Windows MSI Lifecycle Test ($(Get-Date -Format 'o')) ===")
    CleanPrior
    $dash = PickPort 9080 @()
    $agent = PickPort 9443 @($dash)
    $dash2 = PickPort 9180 @($dash, $agent)
    $base = "http://127.0.0.1:$dash"
    $lines.Add("info ports: dashboard $dash, devices $agent, dashboard after the reinstall $dash2")
    Write-Output "ports: dashboard $dash, devices $agent, dashboard after the reinstall $dash2"

    # 1. Clean install BaseVersion
    Write-Output "--- 1. Clean install $BaseVersion ---"
    $rc = RunMsi @('/i', $msiBase, 'PROXYIP=127.0.0.1', "DASHBOARDPORT=$dash", "AGENTPORT=$agent", '/qn', '/l*v', (Join-Path $release 'msi-install.log'))
    Check "install $BaseVersion msiexec exit" $rc 0
    Check 'service CendoryxPostgreSQL running' (SvcStatus 'CendoryxPostgreSQL') 'Running'
    Check 'service Cendoryx running' (SvcStatus 'Cendoryx') 'Running'
    Check 'service CendoryxUpdater running' (SvcStatus 'CendoryxUpdater') 'Running'
    Check 'VERSION file after install' (Get-Content -Raw (Join-Path $installDir 'VERSION')).Trim() $BaseVersion
    Check 'GET /readyz status' (HttpStatus "$base/readyz") 200
    $indexHtml = (Invoke-WebRequest -UseBasicParsing -TimeoutSec 5 "$base/").Content
    CheckTrue 'GET / serves embedded dashboard HTML' ($indexHtml -match '<!doctype html>|<html')
    Check 'GET /v1/devices before setup is 503' (HttpStatus "$base/v1/devices") 503
    $setupLog = Get-Content -Raw (Join-Path $programData 'logs\setup.log')
    CheckTrue 'setup.log points at the code file' ($setupLog -match 'SETUP REQUIRED: read the dashboard one-time code')
    $fwDash = Get-NetFirewallRule -DisplayName 'Cendoryx dashboard' -ErrorAction SilentlyContinue | Get-NetFirewallAddressFilter
    $fwDev = Get-NetFirewallRule -DisplayName 'Cendoryx devices' -ErrorAction SilentlyContinue | Get-NetFirewallAddressFilter
    Check 'firewall dashboard remote address' $fwDash.RemoteAddress '127.0.0.1'
    Check 'firewall devices remote address' $fwDev.RemoteAddress '127.0.0.1'
    Check 'bootstrap dashboard address' (ConfValue 'CENDORYX_LISTEN_ADDR') "0.0.0.0:$dash"
    Check 'bootstrap device address' (ConfValue 'CENDORYX_AGENT_LISTEN_ADDR') "0.0.0.0:$agent"
    Check 'firewall dashboard port' (FirewallPort 'Cendoryx dashboard') "$dash"
    Check 'firewall devices port' (FirewallPort 'Cendoryx devices') "$agent"
    Check 'settings remembered for the next MSI' ('{0}/{1}/{2}' -f (Remembered 'DashboardPort'), (Remembered 'AgentPort'), (Remembered 'ProxyIp')) "$dash/$agent/127.0.0.1"
    $schedTask = Get-ScheduledTask -TaskName 'Cendoryx custody retention' -ErrorAction SilentlyContinue
    CheckTrue 'retention scheduled task exists' ($null -ne $schedTask)

    # 2. First-run setup wizard E2E
    Write-Output '--- 2. Setup wizard E2E ---'
    $codeSrc = Join-Path $programData 'data\setup-code.txt'
    CheckTrue 'setup-code.txt exists before wizard' (Test-Path $codeSrc)
    $codeTmp = Join-Path $env:TEMP ('cdx-setup-code-' + [guid]::NewGuid().ToString('N') + '.txt')
    Copy-Item $codeSrc $codeTmp -Force
    Push-Location (Join-Path $repo 'web')
    try {
        $env:CENDORYX_DASHBOARD = "$base"
        $env:CENDORYX_API = "$base"
        $env:CENDORYX_SETUP_CODE_COPY = '1'
        $env:CENDORYX_E2E_SHOT = (Join-Path $release 'msi-setup-failure.png')
        $e2eOut = & node dev/e2e-setup.cjs $codeTmp 2>&1
        $e2eRc = $LASTEXITCODE
        $e2eOut | ForEach-Object { Write-Output $_; $lines.Add("     e2e: $_") }
        Check 'e2e-setup.cjs exit code' $e2eRc 0
        if ($e2eRc -ne 0) {
            # The agent shell cannot read ProgramData: copy what explains the failure.
            $svcLog = Join-Path $programData 'logs\cendoryx.log'
            if (Test-Path $svcLog) { Get-Content $svcLog -Tail 40 | ForEach-Object { $lines.Add("     svc: $_") } }
            $lines.Add("     code in file now: $((Get-Content -Raw $codeSrc -ErrorAction SilentlyContinue).Trim())")
            $lines.Add("     code copied for e2e: $((Get-Content -Raw $codeTmp -ErrorAction SilentlyContinue).Trim())")
        }
    } finally {
        Remove-Item Env:CENDORYX_DASHBOARD, Env:CENDORYX_API, Env:CENDORYX_SETUP_CODE_COPY, Env:CENDORYX_E2E_SHOT -ErrorAction SilentlyContinue
        Remove-Item $codeTmp -Force -ErrorAction SilentlyContinue
        Pop-Location
    }
    Check 'setup-code.txt removed after wizard' (Test-Path $codeSrc) $false

    $confHash = (Get-FileHash (Join-Path $programData 'cendoryx.conf') -Algorithm SHA256).Hash
    $caPath = Join-Path $programData 'data\pki\agent-server-ca.pem'
    CheckTrue 'agent-server-ca.pem created' (Test-Path $caPath)
    $caHash = (Get-FileHash $caPath -Algorithm SHA256).Hash
    $adminCount = DbScalar 'SELECT count(*) FROM admin_user'
    $tokenCount = DbScalar 'SELECT count(*) FROM enrollment_token'
    Check 'admin_user count after wizard' $adminCount '1'
    Check 'enrollment_token count after wizard' $tokenCount '1'
    $lines.Add("info confHash=$confHash caHash=$caHash")

    # 3. Upgrade BaseVersion -> UpgradeVersion
    Write-Output "--- 3. Upgrade $BaseVersion -> $UpgradeVersion ---"
    $rc = RunMsi @('/i', $msiUpgrade, '/qn', '/l*v', (Join-Path $release 'msi-upgrade.log'))
    Check "upgrade $UpgradeVersion msiexec exit" $rc 0
    Check 'VERSION file after upgrade' (Get-Content -Raw (Join-Path $installDir 'VERSION')).Trim() $UpgradeVersion
    Check 'service CendoryxPostgreSQL running after upgrade' (SvcStatus 'CendoryxPostgreSQL') 'Running'
    Check 'service Cendoryx running after upgrade' (SvcStatus 'Cendoryx') 'Running'
    Check 'service CendoryxUpdater running after upgrade' (SvcStatus 'CendoryxUpdater') 'Running'
    Check 'GET /readyz after upgrade' (HttpStatus "$base/readyz") 200
    $setupAfterUpgrade = (Invoke-RestMethod -TimeoutSec 5 "$base/v1/setup").required
    Check 'setup required after upgrade' $setupAfterUpgrade $false
    $preUpgrades = Get-ChildItem (Join-Path $programData 'backups') -Filter 'cendoryx-pre-upgrade-*.zip' | Sort-Object LastWriteTime -Descending
    CheckTrue 'pre-upgrade backup created' ($preUpgrades.Count -ge 1)
    Check 'quiet upgrade without settings keeps ports and proxy' ('{0} {1} {2}' -f (ConfValue 'CENDORYX_LISTEN_ADDR'), (ConfValue 'CENDORYX_AGENT_LISTEN_ADDR'), ((Get-NetFirewallRule -DisplayName 'Cendoryx dashboard' | Get-NetFirewallAddressFilter).RemoteAddress)) "0.0.0.0:$dash 0.0.0.0:$agent 127.0.0.1"
    Check 'conf hash preserved on upgrade' (Get-FileHash (Join-Path $programData 'cendoryx.conf') -Algorithm SHA256).Hash $confHash
    Check 'CA hash preserved on upgrade' (Get-FileHash $caPath -Algorithm SHA256).Hash $caHash
    Check 'admin_user count preserved on upgrade' (DbScalar 'SELECT count(*) FROM admin_user') $adminCount
    Check 'enrollment_token count preserved on upgrade' (DbScalar 'SELECT count(*) FROM enrollment_token') $tokenCount

    # 4. Broken upgrade UpgradeVersion -> BrokenVersion rolls back
    Write-Output "--- 4. Broken upgrade rollback ($UpgradeVersion -> $BrokenVersion) ---"
    $rc = RunMsi @('/i', $msiBroken, '/qn', '/l*v', (Join-Path $release 'msi-broken.log'))
    CheckTrue 'broken upgrade fails non-zero' ($rc -ne 0) "exit=$rc"
    Check "VERSION rolled back to $UpgradeVersion" (Get-Content -Raw (Join-Path $installDir 'VERSION')).Trim() $UpgradeVersion
    Check 'service CendoryxPostgreSQL running after rollback' (SvcStatus 'CendoryxPostgreSQL') 'Running'
    Check 'service Cendoryx running after rollback' (SvcStatus 'Cendoryx') 'Running'
    Check 'service CendoryxUpdater running after rollback' (SvcStatus 'CendoryxUpdater') 'Running'
    Check 'GET /readyz after rollback' (HttpStatus "$base/readyz") 200
    Check 'CA hash preserved after rollback' (Get-FileHash $caPath -Algorithm SHA256).Hash $caHash
    Check 'admin_user count preserved after rollback' (DbScalar 'SELECT count(*) FROM admin_user') $adminCount

    # 5. Uninstall keeps data, reinstall picks it up
    Write-Output '--- 5. Uninstall keeps data & reinstall ---'
    $rc = RunMsi @('/x', $msiUpgrade, '/qn', '/l*v', (Join-Path $release 'msi-uninstall.log'))
    Check 'uninstall msiexec exit' $rc 0
    Check 'Cendoryx service removed on uninstall' ($null -eq (Get-Service 'Cendoryx' -ErrorAction SilentlyContinue)) $true
    Check 'ProgramData kept on uninstall' (Test-Path (Join-Path $programData 'cendoryx.conf')) $true
    Check 'pgdata kept on uninstall' (Test-Path (Join-Path $programData 'pgdata\PG_VERSION')) $true

    $rc = RunMsi @('/i', $msiUpgrade, "DASHBOARDPORT=$dash2", '/qn', '/l*v', (Join-Path $release 'msi-reinstall.log'))
    Check "reinstall $UpgradeVersion msiexec exit" $rc 0
    # The reinstall moves the dashboard to another port: the server and firewall follow.
    $base = "http://127.0.0.1:$dash2"
    Check 'reinstall: bootstrap file follows the new dashboard port' (ConfValue 'CENDORYX_LISTEN_ADDR') "0.0.0.0:$dash2"
    Check 'reinstall: firewall follows the new dashboard port' (FirewallPort 'Cendoryx dashboard') "$dash2"
    Check 'reinstall: device port and proxy kept' ('{0} {1}' -f (ConfValue 'CENDORYX_AGENT_LISTEN_ADDR'), (Remembered 'ProxyIp')) "0.0.0.0:$agent 127.0.0.1"
    Check 'GET /readyz after reinstall' (HttpStatus "$base/readyz") 200
    Check 'setup required after reinstall' ((Invoke-RestMethod -TimeoutSec 5 "$base/v1/setup").required) $false
    Check 'CA hash preserved after reinstall' (Get-FileHash $caPath -Algorithm SHA256).Hash $caHash

    # 6. Purge + clean install BaseVersion + restore + retention
    Write-Output '--- 6. Purge, clean install, restore & retention ---'
    $backupCopy = Join-Path $env:TEMP 'cdx-restore-test.zip'
    if (-not $preUpgrades) { throw 'no pre-upgrade backup to restore from (see section 3); stopping here' }
    Copy-Item $preUpgrades[0].FullName $backupCopy -Force
    $rc = RunMsi @('/x', $msiUpgrade, 'PURGE=1', '/qn', '/l*v', (Join-Path $release 'msi-purge.log'))
    Check 'uninstall purge msiexec exit' $rc 0
    Check 'ProgramData removed on purge' (Test-Path $programData) $false
    Check 'remembered settings removed on purge' (Test-Path 'HKLM:\SOFTWARE\Cendoryx') $false

    Check 'no postgres.exe of the package left after purge' (@(PackagePostgresIds).Count) 0

    $rc = RunMsi @('/i', $msiBase, 'PROXYIP=127.0.0.1', "DASHBOARDPORT=$dash", "AGENTPORT=$agent", '/qn', '/l*v', (Join-Path $release 'msi-clean-for-restore.log'))
    Check 'clean install before restore msiexec exit' $rc 0
    if ($rc -ne 0) { throw 'the clean install failed, so there is nothing to restore into (see msi-clean-for-restore.log); stopping here' }
    & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $installDir 'setup.ps1') -Mode restore -Backup $backupCopy
    Check 'setup.ps1 -Mode restore exit' $LASTEXITCODE 0
    Remove-Item $backupCopy -Force -ErrorAction SilentlyContinue
    # The backup was taken before the dashboard moved: the restored server is back on $dash.
    $base = "http://127.0.0.1:$dash"
    Check 'GET /readyz after restore' (HttpStatus "$base/readyz") 200
    Check 'setup required after restore' ((Invoke-RestMethod -TimeoutSec 5 "$base/v1/setup").required) $false
    Check 'conf hash restored' (Get-FileHash (Join-Path $programData 'cendoryx.conf') -Algorithm SHA256).Hash $confHash
    Check 'CA hash restored' (Get-FileHash $caPath -Algorithm SHA256).Hash $caHash
    Check 'admin_user count restored' (DbScalar 'SELECT count(*) FROM admin_user') $adminCount
    Check 'enrollment_token count restored' (DbScalar 'SELECT count(*) FROM enrollment_token') $tokenCount

    & powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $installDir 'retention.ps1')
    Check 'retention.ps1 exit' $LASTEXITCODE 0

    # 7. Silent MSI updater cycle (CendoryxUpdater: updater-pending.json + reconcilePending + auto-rollback)
    Write-Output "--- 7. CendoryxUpdater silent MSI cycle ($BaseVersion -> $UpgradeVersion -> $BrokenVersion rollback) ---"
    $updConfPath = Join-Path $programData 'updater.conf'
    $updToken = ((Select-String -Path $updConfPath -Pattern '^CENDORYX_UPDATER_TOKEN=(.+)$').Matches[0].Groups[1].Value).Trim()
    CheckTrue 'updater.conf holds token' ($updToken.Length -ge 16)
    $updHeaders = @{ Authorization = "Bearer $updToken" }
    $updHealth = Invoke-RestMethod -TimeoutSec 5 -Headers $updHeaders 'http://127.0.0.1:18910/v1/health'
    Check 'updater /v1/health mode' $updHealth.mode 'native'
    Check 'updater /v1/health version' ([string]$updHealth.version).TrimStart('v') $BaseVersion

    $keyId = 'r1'
    $pubRaw = ([IO.File]::ReadAllText($relPubKey)).Trim()
    if ($pubRaw -match '^([^:]+):') { $keyId = $Matches[1] }

    function New-SignedWindowsBundle([string]$bundleVer, [string]$minFrom, [string]$msiSource, [string]$outZip) {
        $bDir = Join-Path $env:TEMP ('cdx-win-bundle-' + [guid]::NewGuid().ToString('N'))
        New-Item -ItemType Directory -Force -Path $bDir | Out-Null
        try {
            $msiLeaf = Split-Path $msiSource -Leaf
            Copy-Item $msiSource (Join-Path $bDir $msiLeaf) -Force
            $manPath = Join-Path $bDir 'manifest.json'
            & $relCli sign -product cendoryx -version $bundleVer -channel stable -min-from $minFrom `
                -dir $bDir -key $relPrivKey -key-id $keyId -out $manPath | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "release-cli sign failed for $bundleVer" }
            & $relCli verify -manifest $manPath -dir $bDir -pub $relPubKey | Out-Null
            if ($LASTEXITCODE -ne 0) { throw "release-cli verify failed for $bundleVer" }
            if (Test-Path $outZip) { Remove-Item $outZip -Force }
            Compress-Archive -Path (Join-Path $bDir '*') -DestinationPath $outZip -Force
        } finally {
            Remove-Item -Recurse -Force $bDir -ErrorAction SilentlyContinue
        }
    }

    function Post-UpdaterBundle([string]$zipPath, [string]$curVer) {
        Add-Type -AssemblyName System.Net.Http
        $handler = New-Object System.Net.Http.HttpClientHandler
        $client = New-Object System.Net.Http.HttpClient($handler)
        $client.Timeout = [TimeSpan]::FromSeconds(120)
        $client.DefaultRequestHeaders.Authorization = New-Object System.Net.Http.Headers.AuthenticationHeaderValue('Bearer', $updToken)
        $mp = New-Object System.Net.Http.MultipartFormDataContent
        $fs = [IO.File]::OpenRead($zipPath)
        try {
            $sc = New-Object System.Net.Http.StreamContent($fs)
            $mp.Add($sc, 'bundle', (Split-Path $zipPath -Leaf))
            $mp.Add((New-Object System.Net.Http.StringContent('1')), 'async')
            $mp.Add((New-Object System.Net.Http.StringContent('manual')), 'trigger')
            $mp.Add((New-Object System.Net.Http.StringContent($curVer)), 'current_version')
            $resp = $client.PostAsync('http://127.0.0.1:18910/v1/apply', $mp).GetAwaiter().GetResult()
            $body = $resp.Content.ReadAsStringAsync().GetAwaiter().GetResult()
            return @{ Status = [int]$resp.StatusCode; Body = $body }
        } finally {
            $fs.Dispose()
            $mp.Dispose()
            $client.Dispose()
            $handler.Dispose()
        }
    }

    function Wait-UpdaterReconciled([int]$timeoutSec) {
        $pendingFile = Join-Path $programData 'data\updater-pending.json'
        $sawPending = $false
        $deadline = (Get-Date).AddSeconds($timeoutSec)
        while ((Get-Date) -lt $deadline) {
            if (Test-Path $pendingFile) { $sawPending = $true }
            if (-not (Test-Path $pendingFile)) {
                try {
                    $h = Invoke-RestMethod -TimeoutSec 3 -Headers $updHeaders 'http://127.0.0.1:18910/v1/health'
                    if (-not $h.busy -and $h.history -and $h.history.Count -gt 0 -and $h.history[0].status -ne 'running') {
                        return @{ Done = $true; SawPending = $sawPending; Health = $h }
                    }
                } catch { }
            }
            Start-Sleep -Seconds 2
        }
        return @{ Done = $false; SawPending = $sawPending; Health = $null }
    }

    $updBundleZip = Join-Path $env:TEMP "cdx-win-upd-$UpgradeVersion.zip"
    $brkBundleZip = Join-Path $env:TEMP "cdx-win-upd-$BrokenVersion.zip"
    try {
        New-SignedWindowsBundle $UpgradeVersion $BaseVersion $msiUpgrade $updBundleZip
        New-SignedWindowsBundle $BrokenVersion $UpgradeVersion $msiBroken $brkBundleZip

        $applyOk = Post-UpdaterBundle $updBundleZip $BaseVersion
        Check 'updater POST /v1/apply upgrade accepted (202)' $applyOk.Status 202
        $resOk = Wait-UpdaterReconciled 180
        CheckTrue 'updater silent MSI upgrade reconciled' $resOk.Done "sawPending=$($resOk.SawPending)"
        Check 'updater pending file removed after upgrade' (Test-Path (Join-Path $programData 'data\updater-pending.json')) $false
        Check 'updater upgrade latest run status' $resOk.Health.history[0].status 'succeeded'
        Check 'updater upgrade latest run to_version' $resOk.Health.history[0].to_version $UpgradeVersion
        CheckTrue 'updater pre-update DB backup recorded' (-not [string]::IsNullOrWhiteSpace($resOk.Health.history[0].backup_file))
        Check 'updater cached upgrade MSI' (Test-Path (Join-Path $programData "data\updater-cache\cendoryx-server-$UpgradeVersion-x64.msi")) $true
        Check "VERSION file after silent updater upgrade" (Get-Content -Raw (Join-Path $installDir 'VERSION')).Trim() $UpgradeVersion
        Check 'GET /readyz after silent updater upgrade' (HttpStatus "$base/readyz") 200
        $verOk = (Invoke-RestMethod -TimeoutSec 5 "$base/v1/version").version
        Check 'GET /v1/version after silent updater upgrade' ([string]$verOk).TrimStart('v') $UpgradeVersion

        $applyBrk = Post-UpdaterBundle $brkBundleZip $UpgradeVersion
        Check 'updater POST /v1/apply broken MSI accepted (202)' $applyBrk.Status 202
        $resBrk = Wait-UpdaterReconciled 180
        CheckTrue 'updater broken MSI auto-rollback reconciled' $resBrk.Done "sawPending=$($resBrk.SawPending)"
        Check 'updater pending file removed after rollback' (Test-Path (Join-Path $programData 'data\updater-pending.json')) $false
        Check 'updater broken MSI run status is rolled_back' $resBrk.Health.history[0].status 'rolled_back'
        CheckTrue 'updater broken MSI error records exit status' ($resBrk.Health.history[0].error_message -match '1603') $resBrk.Health.history[0].error_message
        Check 'service Cendoryx running after updater rollback' (SvcStatus 'Cendoryx') 'Running'
        Check 'service CendoryxUpdater running after updater rollback' (SvcStatus 'CendoryxUpdater') 'Running'
        Check 'GET /readyz after updater rollback' (HttpStatus "$base/readyz") 200
        $verBrk = (Invoke-RestMethod -TimeoutSec 5 "$base/v1/version").version
        Check "GET /v1/version stays $UpgradeVersion after updater rollback" ([string]$verBrk).TrimStart('v') $UpgradeVersion
    } finally {
        Remove-Item $updBundleZip, $brkBundleZip -Force -ErrorAction SilentlyContinue
    }

    # 8. Embedded license verification (k1), packaging isolation & CENDORYX_LICENSE_PUBLIC_KEY override rejection
    Write-Output '--- 8. Embedded license verification (k1) & CENDORYX_LICENSE_PUBLIC_KEY override rejection ---'
    $svcLogPath = Join-Path $programData 'logs\cendoryx.log'
    $svcLogBefore = if (Test-Path $svcLogPath) { Get-Content -Raw $svcLogPath } else { '' }
    CheckTrue 'server log contains license verification enabled on startup' ($svcLogBefore -match 'license verification enabled')

    $adminExe = Join-Path $installDir 'cendoryx-admin.exe'
    Check 'release package does not ship license-dev.exe' (Test-Path (Join-Path $installDir 'license-dev.exe')) $false
    & $adminExe license keygen *> $null
    Check 'cendoryx-admin rejects license keygen' ($LASTEXITCODE -ne 0) $true
    & $adminExe license issue *> $null
    Check 'cendoryx-admin rejects license issue' ($LASTEXITCODE -ne 0) $true

    $devLicDir = Join-Path $env:TEMP ('cdx-lic-test-' + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Force -Path $devLicDir | Out-Null
    $confPath = Join-Path $programData 'cendoryx.conf'
    $origConfRaw = [IO.File]::ReadAllText($confPath)
    $licVerifyScript = Join-Path $devLicDir 'verify-lic.cjs'
    try {
        $pgPw = (Get-Content -Raw (Join-Path $programData 'pgsuper.pw')).Trim()
        $env:CENDORYX_DATABASE_URL = "postgres://postgres:${pgPw}@127.0.0.1:$(PgPortNow)/cendoryx?sslmode=disable"
        try {
            $totpOut = (& $adminExe reset-totp 'it.admin@sinarlogam.example' 2>&1 | Out-String)
            if ($LASTEXITCODE -ne 0) { throw "reset-totp failed: $totpOut" }
        } finally { Remove-Item Env:CENDORYX_DATABASE_URL -ErrorAction SilentlyContinue }
        $totpSecret = ''
        if ($totpOut -match 'new secret:\s*([A-Z2-7]+)') { $totpSecret = $Matches[1] }
        CheckTrue 'reset-totp produced secret for license UI check' ($totpSecret.Length -ge 16)

        @'
const crypto = require('node:crypto');
const { chromium } = require('playwright-core');
const base = process.argv[2];
const secret = process.argv[3];
function totp(sec) {
  const alpha = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const c of sec.replace(/=+$/, '').toUpperCase()) bits += alpha.indexOf(c).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g).map((b) => parseInt(b, 2)));
  const ctr = Buffer.alloc(8);
  ctr.writeBigUInt64BE(BigInt(Math.floor(Date.now() / 30000)));
  const h = crypto.createHmac('sha1', key).update(ctr).digest();
  const o = h[h.length - 1] & 0xf;
  return String((h.readUInt32BE(o) & 0x7fffffff) % 1000000).padStart(6, '0');
}
(async () => {
  const b = await chromium.launch({ channel: 'chrome', headless: true });
  const p = await b.newPage();
  await p.goto(base + '/', { waitUntil: 'domcontentloaded' });
  await p.locator('input[autocomplete="username"]').fill('it.admin@sinarlogam.example');
  await p.locator('input[autocomplete="current-password"]').fill('setup-e2e-password-123');
  await p.getByRole('button', { name: 'Continue' }).click();
  await p.getByLabel('Authenticator code').fill(totp(secret));
  await p.getByRole('button', { name: 'Verify code' }).click();
  await p.waitForTimeout(1000);
  const st = await p.evaluate(async () => {
    const r = await fetch('./v1/license', { credentials: 'include' });
    const req = await fetch('./v1/instance/license/request', { credentials: 'include' });
    return {
      status: r.status,
      body: await r.json(),
      req: req.ok ? await req.json() : null,
    };
  });
  await p.goto(base + '/#/settings', { waitUntil: 'domcontentloaded' });
  await p.locator('input[name="code"]').waitFor({ timeout: 15000 });
  const hasUrl = await p.locator('input[name="url"]').isVisible();
  console.log(JSON.stringify({
    status: st.status,
    configured: st.body.configured,
    managed: st.body.managed,
    state: st.body.state,
    override_ignored: !!st.body.override_ignored,
    hasForm: hasUrl,
    instance_id: st.req ? st.req.instance_id : '',
    key_fingerprint: st.req ? st.req.key_fingerprint : '',
  }));
  await b.close();
})().catch((e) => { console.error(e); process.exit(1); });
'@ | Set-Content -Path $licVerifyScript -Encoding UTF8
        Push-Location (Join-Path $repo 'web')
        $env:NODE_PATH = (Join-Path $repo 'web\node_modules')
        try {
            $licUiRaw = (& node $licVerifyScript $base $totpSecret 2>&1 | Out-String).Trim()
            $licUiRc = $LASTEXITCODE
        } finally {
            Remove-Item Env:NODE_PATH -ErrorAction SilentlyContinue
            Pop-Location
        }
        Check 'license activation UI check exit' $licUiRc 0
        $instId = ''
        $instFp = ''
        if ($licUiRc -eq 0) {
            $licUi = $licUiRaw | ConvertFrom-Json
            Check 'GET /v1/license status' $licUi.status 200
            Check 'GET /v1/license configured' $licUi.configured $true
            Check 'GET /v1/license managed' $licUi.managed $true
            Check 'GET /v1/license override_ignored before override' $licUi.override_ignored $false
            Check 'Dashboard Settings License card shows activation form' $licUi.hasForm $true
            $instId = [string]$licUi.instance_id
            $instFp = [string]$licUi.key_fingerprint
        }
        CheckTrue 'offline request returned installation identity' (($instId -ne '') -and ($instFp.Length -eq 64))

        $licOutPrefix = Join-Path $devLicDir 'devlic'
        $devLicJson = Join-Path $devLicDir 'dev-signed-license.json'
        Push-Location (Join-Path $repo 'server')
        try {
            $kgOut = & go run ./cmd/license-dev keygen -id devtest1 -out $licOutPrefix 2>&1
            if ($LASTEXITCODE -ne 0) { throw "license-dev keygen failed: $kgOut" }
            $issOut = & go run ./cmd/license-dev issue -private "$licOutPrefix.ed25519" -key-id devtest1 -instance $instId -fingerprint $instFp -seats 50 -edition professional -term annual -months 12 -out $devLicJson 2>&1
            if ($LASTEXITCODE -ne 0) { throw "license-dev issue failed: $issOut" }
        } finally { Pop-Location }
        $pubB64 = ([IO.File]::ReadAllText("$licOutPrefix.pub")).Trim()
        $licLine = "CENDORYX_LICENSE_PUBLIC_KEY=devtest1:$pubB64"
        $logOffset = (Get-Item $svcLogPath).Length
        [IO.File]::WriteAllText($confPath, ($origConfRaw.TrimEnd("`r", "`n") + "`r`n$licLine`r`n"), (New-Object Text.UTF8Encoding $false))
        Restart-Service 'Cendoryx' -Force
        $readyAfterLic = $false
        for ($i = 0; $i -lt 30; $i++) {
            if ((HttpStatus "$base/readyz") -eq 200) { $readyAfterLic = $true; break }
            Start-Sleep -Seconds 1
        }
        Check 'GET /readyz after CENDORYX_LICENSE_PUBLIC_KEY override' $readyAfterLic $true

        $fsLog = [IO.File]::Open($svcLogPath, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::ReadWrite)
        try {
            $fsLog.Seek($logOffset, [IO.SeekOrigin]::Begin) | Out-Null
            $srLog = New-Object System.IO.StreamReader($fsLog)
            $newLogText = $srLog.ReadToEnd()
        } finally { $fsLog.Close() }
        CheckTrue 'server logs license verification enabled with embedded keys' ($newLogText -match 'license verification enabled')
        CheckTrue 'server logs non-secret warning ignoring CENDORYX_LICENSE_PUBLIC_KEY override' (($newLogText -match 'ignoring CENDORYX_LICENSE_PUBLIC_KEY override') -and ($newLogText -notmatch [regex]::Escape($pubB64)))

        # Verify release binary rejects dev-signed license even when CENDORYX_LICENSE_PUBLIC_KEY is set.
        $env:CENDORYX_DATABASE_URL = "postgres://postgres:${pgPw}@127.0.0.1:$(PgPortNow)/cendoryx?sslmode=disable"
        $env:CENDORYX_LICENSE_PUBLIC_KEY = "devtest1:$pubB64"
        try {
            $actEnvOut = (& $adminExe license activate -file $devLicJson 2>&1 | Out-String)
            Check 'release cendoryx-admin rejects dev-signed license despite CENDORYX_LICENSE_PUBLIC_KEY' ($LASTEXITCODE -ne 0) $true
            $actPubOut = (& $adminExe license activate -file $devLicJson -public "devtest1:$pubB64" 2>&1 | Out-String)
            Check 'release cendoryx-admin rejects -public flag on embedded binary' ($LASTEXITCODE -ne 0) $true
        } finally {
            Remove-Item Env:CENDORYX_DATABASE_URL, Env:CENDORYX_LICENSE_PUBLIC_KEY -ErrorAction SilentlyContinue
        }
    } finally {
        [IO.File]::WriteAllText($confPath, $origConfRaw, (New-Object Text.UTF8Encoding $false))
        Restart-Service 'Cendoryx' -Force -ErrorAction SilentlyContinue
        Remove-Item -Recurse -Force $devLicDir -ErrorAction SilentlyContinue
    }
    $readyRestored = $false
    for ($i = 0; $i -lt 30; $i++) {
        if ((HttpStatus "$base/readyz") -eq 200) { $readyRestored = $true; break }
        Start-Sleep -Seconds 1
    }
    Check 'GET /readyz after restoring cendoryx.conf' $readyRestored $true

    $lines.Add("=== SUMMARY: failures=$($script:failures) ===")
    Write-Output "=== SUMMARY: failures=$($script:failures) ==="
} finally {
    [IO.File]::WriteAllLines($resultFile, $lines, (New-Object Text.UTF8Encoding $false))
    Write-Output "Results written to: $resultFile"
}
exit $(if ($script:failures -eq 0) { 0 } else { 1 })
