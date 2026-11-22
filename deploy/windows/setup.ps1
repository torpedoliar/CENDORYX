# Cendoryx server setup for Windows Server (pilot plan Task 8). The MSI installs the files
# under Program Files\Cendoryx and runs this script as SYSTEM; it can also be run by hand from
# an elevated Windows PowerShell 5.1 (Windows Server 2019/2022 have no PowerShell 7).
#
#   setup.ps1 -Mode install [-ProxyIp 10.0.0.2] [-DashboardPort 8080] [-AgentPort 8443]
#   setup.ps1 -Mode upgrade        (the MSI runs it on a major upgrade: backup, migrate, check)
#   setup.ps1 -Mode uninstall [-Purge]
#   setup.ps1 -Mode restore -Backup C:\path\cendoryx-backup.zip
#   setup.ps1 -Mode backup         (writes ProgramData\Cendoryx\backups\cendoryx-manual-*.zip)
#   setup.ps1 -Mode start          (MSI rollback: start the services again)
#
# Layout: Program Files\Cendoryx\{cendoryx.exe, cendoryx-admin.exe, pgsql\, migrations\,
# app-role.sql}; ProgramData\Cendoryx\{cendoryx.conf, data\, pgdata\, logs\, backups\}.
# Nothing has to be edited afterwards; the dashboard's setup wizard takes over.
[CmdletBinding()]
param(
    [ValidateSet('install', 'upgrade', 'preupgrade', 'uninstall', 'restore', 'backup', 'start')][string]$Mode = 'install',
    [string]$ProxyIp = '',
    [int]$DashboardPort = 8080,
    [int]$AgentPort = 8443,
    [string]$Backup = '',
    [switch]$Purge
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$App = Split-Path -Parent $MyInvocation.MyCommand.Path
$Root = Join-Path $env:ProgramData 'Cendoryx'
# The unelevated check (deploy/windows/test/check-unelevated.ps1) works in its own folder.
if ($env:CENDORYX_SETUP_TEST_ROOT) { $Root = $env:CENDORYX_SETUP_TEST_ROOT }
$Conf = Join-Path $Root 'cendoryx.conf'
$DataDir = Join-Path $Root 'data'
$PgData = Join-Path $Root 'pgdata'
$Logs = Join-Path $Root 'logs'
$Backups = Join-Path $Root 'backups'
$SuperPw = Join-Path $Root 'pgsuper.pw'
$PgBin = Join-Path $App 'pgsql\bin'
$PgPort = 54329
if ($env:CENDORYX_SETUP_TEST_PGPORT) { $PgPort = [int]$env:CENDORYX_SETUP_TEST_PGPORT }
$PgService = 'CendoryxPostgreSQL'
$Service = 'Cendoryx'
$ServiceAccount = 'NT SERVICE\Cendoryx'
$Db = 'cendoryx'
$Task = 'Cendoryx custody retention'

New-Item -ItemType Directory -Force -Path $Root, $Logs | Out-Null
$LogFile = Join-Path $Logs 'setup.log'
function Log([string]$m) {
    $line = '{0} {1}' -f (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ'), $m
    Add-Content -Path $LogFile -Value $line
    # Straight to the console (the MSI log captures it), never into a function's return value.
    [Console]::Out.WriteLine($line)
}
function Fail([string]$m) { Log ('ERROR ' + $m); throw $m }

function RandomString([int]$bytes) {
    $b = New-Object byte[] $bytes
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
    return [Convert]::ToBase64String($b)
}
function RandomPassword { return ((RandomString 32) -replace '[+/=]', '').Substring(0, 32) }

# Run a native tool; throw with its output when it fails.
# PS 5.1 turns stderr (e.g. psql NOTICE:) redirected via 2>&1 into terminating errors under
# $ErrorActionPreference = 'Stop'; temporarily relax it and rely on $LASTEXITCODE.
function Exec([string]$file, [string[]]$arguments) {
    $prev = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $out = & $file @arguments 2>&1
        $rc = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $prev
    }
    if ($rc -ne 0) { Fail ("{0} {1} failed ({2}): {3}" -f $file, ($arguments -join ' '), $rc, ($out -join "`n")) }
    return ($out | Where-Object { $_ -isnot [System.Management.Automation.ErrorRecord] })
}

function Restrict([string]$path, [string[]]$extraModify) {
    # Only SYSTEM and Administrators (plus the named accounts) may touch it.
    $inh = if (Test-Path -LiteralPath $path -PathType Container) { '(OI)(CI)' } else { '' }
    Exec 'icacls.exe' @($path, '/inheritance:r', '/grant:r', "*S-1-5-18:${inh}F", '/grant:r', "*S-1-5-32-544:${inh}F") | Out-Null
    foreach ($a in $extraModify) { Exec 'icacls.exe' @($path, '/grant:r', ($a + ":${inh}M")) | Out-Null }
}

function SuperPassword {
    if (-not (Test-Path $SuperPw)) { Fail "missing $SuperPw" }
    return (Get-Content -Raw $SuperPw).Trim()
}

function Psql([string]$database, [string[]]$arguments) {
    $env:PGPASSWORD = SuperPassword
    try { return Exec (Join-Path $PgBin 'psql.exe') (@('-h', '127.0.0.1', '-p', "$PgPort", '-U', 'postgres', '-d', $database, '-v', 'ON_ERROR_STOP=1', '-q', '-X') + $arguments) }
    finally { Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue }
}
function Scalar([string]$database, [string]$sql) { return ((Psql $database @('-tAc', $sql)) -join '').Trim() }

function WaitPostgres {
    for ($i = 0; $i -lt 60; $i++) {
        $env:PGPASSWORD = SuperPassword
        $ErrorActionPreference = 'Continue'; & (Join-Path $PgBin 'pg_isready.exe') -h 127.0.0.1 -p $PgPort -U postgres -q 2>$null; $ErrorActionPreference = 'Stop'
        $ok = $LASTEXITCODE -eq 0
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        if ($ok) { return }
        Start-Sleep -Seconds 1
    }
    Fail 'PostgreSQL does not answer'
}

# ImagePath asks the kernel for a process's executable. WMI's ExecutablePath and .NET's
# Process.Path read the process's module list, which is empty for a process that was created
# suspended: PostgreSQL starts every backend suspended and resumes it after handing over the
# shared memory, so a postmaster killed in that window leaves a child nothing can identify.
function ImagePath([int]$processId) {
    if (-not ('CdxProc' -as [type])) {
        Add-Type -TypeDefinition @'
using System; using System.Runtime.InteropServices; using System.Text;
public static class CdxProc {
    [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr OpenProcess(uint access, bool inherit, int pid);
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] static extern bool QueryFullProcessImageName(IntPtr h, int flags, StringBuilder name, ref int size);
    [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr h);
    [DllImport("kernel32.dll")] static extern IntPtr GetCurrentProcess();
    [DllImport("advapi32.dll", SetLastError = true)] static extern bool OpenProcessToken(IntPtr p, uint access, out IntPtr token);
    [DllImport("advapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)] static extern bool LookupPrivilegeValue(string sys, string name, out long luid);
    [StructLayout(LayoutKind.Sequential, Pack = 4)] struct TOKEN_PRIVILEGES { public int Count; public long Luid; public int Attr; }
    [DllImport("advapi32.dll", SetLastError = true)] static extern bool AdjustTokenPrivileges(IntPtr token, bool disableAll, ref TOKEN_PRIVILEGES p, int len, IntPtr prev, IntPtr retLen);
    // PostgreSQL runs as NetworkService, whose processes grant Administrators neither query
    // nor terminate rights. SYSTEM (the MSI) has them; an administrator running setup.ps1 by
    // hand needs SeDebugPrivilege enabled. Returns 0, or the Win32 error (1300 = not held).
    public static int EnableDebug() {
        IntPtr tok;
        if (!OpenProcessToken(GetCurrentProcess(), 0x28, out tok)) return Marshal.GetLastWin32Error();
        try {
            var tp = new TOKEN_PRIVILEGES { Count = 1, Attr = 2 };
            if (!LookupPrivilegeValue(null, "SeDebugPrivilege", out tp.Luid)) return Marshal.GetLastWin32Error();
            AdjustTokenPrivileges(tok, false, ref tp, 0, IntPtr.Zero, IntPtr.Zero);
            return Marshal.GetLastWin32Error();
        } finally { CloseHandle(tok); }
    }
    public static string ImagePath(int pid) {
        IntPtr h = OpenProcess(0x1000, false, pid); // PROCESS_QUERY_LIMITED_INFORMATION
        if (h == IntPtr.Zero) return null;
        try { var sb = new StringBuilder(1024); int n = sb.Capacity; return QueryFullProcessImageName(h, 0, sb, ref n) ? sb.ToString() : null; }
        finally { CloseHandle(h); }
    }
}
'@
        [void][CdxProc]::EnableDebug()
    }
    return [CdxProc]::ImagePath($processId)
}

# PackagePostgres lists the postgres.exe processes started from this package's pgsql\bin.
function PackagePostgres {
    $pgExe = Join-Path $PgBin 'postgres.exe'
    $all = @(Get-CimInstance Win32_Process -Filter "Name='postgres.exe'")
    $alive = @{}
    Get-Process | ForEach-Object { $alive[$_.Id] = $true }
    foreach ($p in $all) {
        $path = ImagePath ([int]$p.ProcessId)
        if (-not $path) { $path = $p.ExecutablePath }
        $parentGone = -not $alive.ContainsKey([int]$p.ParentProcessId)
        if ($path -eq $pgExe) {
            # Only a forked child (postgres.exe --forkbackend/--forkchild ...) counts as an
            # orphan; a postmaster whose pg_ctl parent left is still shutting down.
            $forked = [string]$p.CommandLine -match '--fork'
            [pscustomobject]@{ Id = [int]$p.ProcessId; Orphan = $forked -and $parentGone }
        } elseif ($path -like '*\Config.Msi\*' -and $parentGone) {
            # Windows Installer moves a file that is in use into Config.Msi (as *.rbf) before
            # it removes or replaces it, so a leftover postgres.exe of an uninstalled or
            # upgraded package runs from there. Its parent being gone makes it ours to stop.
            [pscustomobject]@{ Id = [int]$p.ProcessId; Orphan = $true }
        }
    }
}

# StopStrayPostgres makes sure no postgres.exe of this installation outlives its service. A
# leftover process keeps the cluster's shared memory, and the next start fails with
# "pre-existing shared memory block is still in use" (found by the elevated MSI test). A child
# whose postmaster is gone never exits on its own, so it is killed at once; anything else gets
# ten seconds to finish its shutdown.
function StopStrayPostgres {
    for ($i = 0; $i -lt 20; $i++) {
        $left = @(PackagePostgres)
        if ($left.Count -eq 0) { return }
        # @() around the if: PowerShell 5.1 unrolls a one-element result to the object itself,
        # and a [pscustomobject] there has no .Count.
        $kill = @(if ($i -ge 10) { $left } else { $left | Where-Object { $_.Orphan } })
        if ($kill.Count -gt 0) {
            Log "stopping $($kill.Count) leftover postgres processes ($(($kill | ForEach-Object { $_.Id }) -join ', '))"
            foreach ($k in $kill) {
                try { Stop-Process -Id $k.Id -Force -ErrorAction Stop }
                catch { Log "cannot stop postgres.exe $($k.Id): $($_.Exception.Message)" }
            }
        }
        Start-Sleep -Seconds 1
    }
    Fail 'postgres processes of this installation do not stop'
}

function EnsurePostgres {
    InitCluster
    $svc = Get-Service $PgService -ErrorAction SilentlyContinue
    if (-not $svc -or $svc.Status -ne 'Running') { StopStrayPostgres }
    if (-not (Get-Service $PgService -ErrorAction SilentlyContinue)) {
        Log 'registering the PostgreSQL service'
        Exec (Join-Path $PgBin 'pg_ctl.exe') @('register', '-N', $PgService, '-D', $PgData, '-S', 'auto', '-w') | Out-Null
    }
    if ((Get-Service $PgService).Status -ne 'Running') { Start-Service $PgService }
    WaitPostgres
}

function InitCluster {
    if (-not (Test-Path (Join-Path $PgBin 'postgres.exe'))) { Fail "the package has no PostgreSQL under $PgBin" }
    if (-not (Test-Path (Join-Path $PgData 'PG_VERSION'))) {
        Log 'initialising the PostgreSQL cluster'
        New-Item -ItemType Directory -Force -Path $PgData | Out-Null
        Set-Content -Path $SuperPw -Value (RandomPassword) -NoNewline -Encoding ASCII
        Restrict $SuperPw @()
        $pwFile = Join-Path $env:TEMP ('cdx-pw-' + [guid]::NewGuid().ToString('N'))
        Set-Content -Path $pwFile -Value (SuperPassword) -NoNewline -Encoding ASCII
        try { Exec (Join-Path $PgBin 'initdb.exe') @('-D', $PgData, '-U', 'postgres', '-E', 'UTF8', '--locale=C', '-A', 'scram-sha-256', "--pwfile=$pwFile") | Out-Null }
        finally { Remove-Item $pwFile -Force -ErrorAction SilentlyContinue }
        Add-Content -Path (Join-Path $PgData 'postgresql.conf') -Value "`nlisten_addresses = '127.0.0.1'`nport = $PgPort`n"
    }
    # The cluster runs as NetworkService (pg_ctl register default); it owns pgdata.
    Exec 'icacls.exe' @($PgData, '/grant', '*S-1-5-20:(OI)(CI)M') | Out-Null
}

function AppPassword {
    if (Test-Path $Conf) {
        $m = Select-String -Path $Conf -Pattern '^CENDORYX_DATABASE_URL=postgres://cendoryx_app:([^@]*)@'
        if ($m) { return $m.Matches[0].Groups[1].Value }
    }
    return RandomPassword
}

# Same contract as deploy/migrate.sh: each file once, in name order, recorded in
# cendoryx_deploy.applied_migration; then the runtime role and its grants.
function Migrate([string]$appPw) {
    Log 'applying database migrations'
    if ((Scalar 'postgres' "SELECT count(*) FROM pg_database WHERE datname = '$Db'") -ne '1') { Psql 'postgres' @('-c', "CREATE DATABASE $Db") | Out-Null }
    Psql $Db @('-c', 'CREATE SCHEMA IF NOT EXISTS cendoryx_deploy', '-c', 'CREATE TABLE IF NOT EXISTS cendoryx_deploy.applied_migration (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())', '-c', 'REVOKE ALL ON SCHEMA cendoryx_deploy FROM PUBLIC') | Out-Null
    $applied = @(Psql $Db @('-tAc', 'SELECT name FROM cendoryx_deploy.applied_migration') | ForEach-Object { "$_".Trim() })
    $n = 0
    foreach ($f in (Get-ChildItem (Join-Path $App 'migrations') -Filter '*.sql' | Sort-Object Name)) {
        if ($applied -contains $f.Name) { continue }
        if ($f.Name -notmatch '^[A-Za-z0-9_.-]+$') { Fail "unexpected migration file name $($f.Name)" }
        $text = Get-Content -Raw $f.FullName
        if ($text -match '(?im)^\s*BEGIN\s*;') {
            Psql $Db @('-f', $f.FullName) | Out-Null
            Psql $Db @('-c', "INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('$($f.Name)')") | Out-Null
        } else {
            Psql $Db @('-1', '-f', $f.FullName, '-c', "INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('$($f.Name)')") | Out-Null
        }
        $n++
    }
    Log "migrations applied: $n"
    $exists = Scalar 'postgres' "SELECT count(*) FROM pg_roles WHERE rolname = 'cendoryx_app'"
    if ($exists -ne '1') { Psql 'postgres' @('-c', "CREATE ROLE cendoryx_app LOGIN PASSWORD '$appPw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT") | Out-Null }
    Psql $Db @('-f', (Join-Path $App 'app-role.sql')) | Out-Null
    Psql 'postgres' @('-c', "ALTER ROLE cendoryx_app PASSWORD '$appPw'") | Out-Null
}

function WriteBootstrap([string]$appPw) {
    if (Test-Path $Conf) { Log "keeping the existing bootstrap file $Conf"; return }
    Log "writing the bootstrap file $Conf"
    $lines = @(
        "# Written once by the Cendoryx installer on $((Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')). Do not edit:",
        '# everything else is configured in the dashboard. Keep a copy with the backups.',
        'CENDORYX_AUTH_ENABLED=1',
        "CENDORYX_DATABASE_URL=postgres://cendoryx_app:$appPw@127.0.0.1:$PgPort/${Db}?sslmode=disable",
        "CENDORYX_LISTEN_ADDR=0.0.0.0:$DashboardPort",
        "CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:$AgentPort",
        "CENDORYX_DATA_DIR=$DataDir",
        "CENDORYX_MASTER_KEY=$(RandomString 32)"
    )
    [IO.File]::WriteAllText($Conf, ($lines -join "`r`n") + "`r`n", (New-Object Text.UTF8Encoding $false))
}

function SecureFiles {
    New-Item -ItemType Directory -Force -Path $DataDir, $Backups | Out-Null
    Restrict $Root @()
    # The service's virtual account reads the bootstrap file and owns data and logs only.
    Exec 'icacls.exe' @($Root, '/grant', ($ServiceAccount + ':(RX)')) | Out-Null
    Exec 'icacls.exe' @($Conf, '/grant', ($ServiceAccount + ':(R)')) | Out-Null
    Exec 'icacls.exe' @($DataDir, '/grant', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($Logs, '/grant', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($PgData, '/grant', '*S-1-5-20:(OI)(CI)M') | Out-Null
    Exec 'icacls.exe' @($Backups, '/inheritance:r', '/grant:r', '*S-1-5-18:(OI)(CI)F', '/grant:r', '*S-1-5-32-544:(OI)(CI)F') | Out-Null
    Exec 'icacls.exe' @($SuperPw, '/inheritance:r', '/grant:r', '*S-1-5-18:F', '/grant:r', '*S-1-5-32-544:F') | Out-Null
}

# ScBinPath is the binPath= value as sc.exe must receive it: the whole service command line
# in quotes, with its own quotes escaped as \" (paths under Program Files contain spaces).
function ScBinPath {
    $exe = Join-Path $App 'cendoryx.exe'
    return '"\"{0}\" -config \"{1}\""' -f $exe, $Conf
}

# Sc runs sc.exe with a command line passed verbatim. PowerShell's own argument passing
# mangles the embedded quotes of binPath= (sc.exe then prints its usage, exit 1639).
function Invoke-ScExe([string]$commandLine) {
    $out = Join-Path $env:TEMP ('cdx-sc-' + [guid]::NewGuid().ToString('N') + '.txt')
    $p = Start-Process -FilePath (Join-Path $env:windir 'System32\sc.exe') -ArgumentList $commandLine -NoNewWindow -Wait -PassThru -RedirectStandardOutput $out
    $text = (Get-Content -Raw $out -ErrorAction SilentlyContinue)
    Remove-Item $out -Force -ErrorAction SilentlyContinue
    if ($p.ExitCode -ne 0) { Fail ("sc.exe {0} failed ({1}): {2}" -f $commandLine, $p.ExitCode, $text) }
}

function EnsureService {
    $bin = ScBinPath
    if (-not (Get-Service $Service -ErrorAction SilentlyContinue)) {
        Log 'registering the Cendoryx service'
        Invoke-ScExe ('create {0} binPath= {1} start= delayed-auto obj= "{2}" depend= {3} DisplayName= "Cendoryx MDM server"' -f $Service, $bin, $ServiceAccount, $PgService)
        Invoke-ScExe ('description {0} "Cendoryx device management server (dashboard and device API)."' -f $Service)
        Invoke-ScExe ('failure {0} reset= 86400 actions= restart/5000/restart/10000/restart/30000' -f $Service)
    } else {
        Invoke-ScExe ('config {0} binPath= {1}' -f $Service, $bin)
    }
    $path = (Get-CimInstance Win32_Service -Filter "Name='$Service'").PathName
    Log "service command line: $path"
}

function EnsureFirewall {
    foreach ($r in @(@('Cendoryx dashboard', $DashboardPort), @('Cendoryx devices', $AgentPort))) {
        Get-NetFirewallRule -DisplayName $r[0] -ErrorAction SilentlyContinue | Remove-NetFirewallRule
        if ($ProxyIp) {
            New-NetFirewallRule -DisplayName $r[0] -Direction Inbound -Protocol TCP -LocalPort $r[1] -RemoteAddress $ProxyIp -Action Allow | Out-Null
            Log "firewall: port $($r[1]) allowed from $ProxyIp only"
        } else {
            New-NetFirewallRule -DisplayName $r[0] -Direction Inbound -Protocol TCP -LocalPort $r[1] -RemoteAddress LocalSubnet -Action Allow | Out-Null
            Log "warning: no proxy address given; port $($r[1]) is open to the local subnet. Re-run with -ProxyIp <proxy> to restrict it."
        }
    }
}

function EnsureRetentionTask {
    # Custody retention is a privileged job (ADR 0025): a daily task as SYSTEM, reading the
    # cluster password from the protected file.
    $script = Join-Path $App 'retention.ps1'
    $action = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument ('-NoProfile -ExecutionPolicy Bypass -File "{0}"' -f $script)
    $trigger = New-ScheduledTaskTrigger -Daily -At '03:15'
    $principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
    Register-ScheduledTask -TaskName $Task -Action $action -Trigger $trigger -Principal $principal -Force | Out-Null
}

function WaitReady {
    $port = $DashboardPort
    if (Test-Path $Conf) {
        $m = Select-String -Path $Conf -Pattern '^CENDORYX_LISTEN_ADDR=.*:(\d+)$'
        if ($m) { $port = [int]$m.Matches[0].Groups[1].Value }
    }
    for ($i = 0; $i -lt 60; $i++) {
        try {
            $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$port/readyz"
            if ($r.StatusCode -eq 200) { return $true }
        } catch { }
        Start-Sleep -Seconds 1
    }
    return $false
}

function StartAll {
    if (Get-Service $PgService -ErrorAction SilentlyContinue) {
        if ((Get-Service $PgService).Status -ne 'Running') { Start-Service $PgService }
        WaitPostgres
    }
    if ((Get-Service $Service -ErrorAction SilentlyContinue) -and (Get-Service $Service).Status -ne 'Running') { Start-Service $Service }
}

function DoBackup([string]$label) {
    New-Item -ItemType Directory -Force -Path $Backups | Out-Null
    $ts = (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmssZ')
    $stage = Join-Path $env:TEMP ('cdx-backup-' + $ts)
    New-Item -ItemType Directory -Force -Path $stage | Out-Null
    try {
        $env:PGPASSWORD = SuperPassword
        Exec (Join-Path $PgBin 'pg_dump.exe') @('-h', '127.0.0.1', '-p', "$PgPort", '-U', 'postgres', '-Fc', '-d', $Db, '-f', (Join-Path $stage 'db.dump')) | Out-Null
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        Copy-Item $Conf (Join-Path $stage 'cendoryx.conf')
        if (Get-ChildItem -Force -Path $DataDir -ErrorAction SilentlyContinue) {
            Compress-Archive -Path (Join-Path $DataDir '*') -DestinationPath (Join-Path $stage 'data.zip') -Force
        } else {
            # Create an empty zip archive if DataDir has no entries.
            Add-Type -AssemblyName System.IO.Compression.FileSystem
            [IO.Compression.ZipFile]::Open((Join-Path $stage 'data.zip'), [IO.Compression.ZipArchiveMode]::Create).Dispose()
        }
        $out = Join-Path $Backups ("cendoryx-$label-$ts.zip")
        Compress-Archive -Path (Join-Path $stage '*') -DestinationPath $out -Force
        Log "backup written: $out"
        return $out
    } finally {
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        Remove-Item -Recurse -Force $stage -ErrorAction SilentlyContinue
    }
}

function PrintSetupCode {
    $f = Join-Path $DataDir 'setup-code.txt'
    for ($i = 0; $i -lt 20 -and -not (Test-Path $f); $i++) { Start-Sleep -Seconds 1 }
    if (Test-Path $f) { Log ('SETUP CODE for the dashboard wizard: ' + (Get-Content -Raw $f).Trim()) }
}

function DoPreUpgrade {
    # Runs before the MSI replaces any file: a running service holds cendoryx.exe open.
    if (-not (Get-Service $Service -ErrorAction SilentlyContinue)) { Log 'no installed service: nothing to prepare'; return }
    if ((Test-Path $Conf) -and (Test-Path $SuperPw)) {
        StartAll
        Log 'existing installation found: backing up before the upgrade'
        DoBackup 'pre-upgrade' | Out-Null
    }
    if ((Get-Service $Service).Status -ne 'Stopped') { Stop-Service $Service -Force }
    if ((Get-Service $PgService -ErrorAction SilentlyContinue) -and (Get-Service $PgService).Status -ne 'Stopped') { Stop-Service $PgService -Force }
    StopStrayPostgres
}

# ReservedPorts returns the ports Windows will not let any program bind. Hyper-V, WSL 2 and
# Docker Desktop reserve blocks of TCP ports at boot (netsh int ipv4 show excludedportrange);
# a server there fails with "bind: An attempt was made to access a socket in a way forbidden
# by its access permissions", which is how the elevated MSI test met it after a reboot.
function ReservedPorts([int[]]$ports) {
    $ErrorActionPreference = 'Continue'
    $out = & netsh.exe int ipv4 show excludedportrange protocol=tcp 2>$null
    $ErrorActionPreference = 'Stop'
    foreach ($line in $out) {
        if ($line -match '^\s*(\d+)\s+(\d+)') {
            $lo = [int]$Matches[1]; $hi = [int]$Matches[2]
            foreach ($p in $ports) { if ($p -ge $lo -and $p -le $hi) { "$p (reserved range $lo-$hi)" } }
        }
    }
}

function DoInstall {
    $reserved = @(ReservedPorts @($DashboardPort, $AgentPort, $PgPort))
    if ($reserved.Count -gt 0) {
        Fail ("Windows reserves port(s) $($reserved -join ', ') for Hyper-V/WSL/Docker (netsh int ipv4 show excludedportrange protocol=tcp); " +
            'install with other DASHBOARDPORT/AGENTPORT values, see README.md "Port already in use or reserved"')
    }
    EnsurePostgres
    if ((Get-Service $Service -ErrorAction SilentlyContinue) -and (Get-Service $Service).Status -ne 'Stopped') { Stop-Service $Service -Force }
    $pw = AppPassword
    Migrate $pw
    WriteBootstrap $pw
    EnsureService
    SecureFiles
    EnsureFirewall
    EnsureRetentionTask
    Start-Service $Service
    if (-not (WaitReady)) {
        $tail = ''
        $svcLog = Join-Path $Logs 'cendoryx.log'
        if (Test-Path $svcLog) { $tail = (Get-Content $svcLog -Tail 20) -join "`n" }
        Fail ("the server did not become ready on port $DashboardPort`n" + $tail)
    }
    Log "Cendoryx is running on port $DashboardPort (devices: port $AgentPort)"
    PrintSetupCode
}

function DoUninstall {
    if (Get-Service $Service -ErrorAction SilentlyContinue) {
        Stop-Service $Service -Force -ErrorAction SilentlyContinue
        Exec 'sc.exe' @('delete', $Service) | Out-Null
    }
    Unregister-ScheduledTask -TaskName $Task -Confirm:$false -ErrorAction SilentlyContinue
    Get-NetFirewallRule -DisplayName 'Cendoryx dashboard', 'Cendoryx devices' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
    if (Get-Service $PgService -ErrorAction SilentlyContinue) {
        Stop-Service $PgService -Force -ErrorAction SilentlyContinue
        StopStrayPostgres
        $ErrorActionPreference = 'Continue'; & (Join-Path $PgBin 'pg_ctl.exe') unregister -N $PgService 2>$null | Out-Null; $ErrorActionPreference = 'Stop'
        if (Get-Service $PgService -ErrorAction SilentlyContinue) { & sc.exe delete $PgService | Out-Null }
    }
    if ($Purge) {
        Remove-Item -Recurse -Force $Root -ErrorAction SilentlyContinue
        Write-Output 'Cendoryx and its data were removed'
    } else {
        Log "Cendoryx was removed; the database and $Root were kept (installing again picks them up)"
    }
}

function DoRestore {
    if (-not (Test-Path $Backup)) { Fail 'usage: setup.ps1 -Mode restore -Backup <file.zip>' }
    $stage = Join-Path $env:TEMP ('cdx-restore-' + [guid]::NewGuid().ToString('N'))
    Expand-Archive -Path $Backup -DestinationPath $stage
    foreach ($f in 'db.dump', 'cendoryx.conf', 'data.zip') { if (-not (Test-Path (Join-Path $stage $f))) { Fail "not a Cendoryx backup: $f missing" } }
    EnsurePostgres
    if (Get-Service $Service -ErrorAction SilentlyContinue) { Stop-Service $Service -Force -ErrorAction SilentlyContinue }
    Copy-Item (Join-Path $stage 'cendoryx.conf') $Conf -Force
    $pw = AppPassword
    if ((Scalar 'postgres' "SELECT count(*) FROM pg_roles WHERE rolname = 'cendoryx_app'") -ne '1') {
        Psql 'postgres' @('-c', "CREATE ROLE cendoryx_app LOGIN PASSWORD '$pw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT") | Out-Null
    }
    Log 'restoring the database'
    Psql 'postgres' @('-c', "DROP DATABASE IF EXISTS $Db WITH (FORCE)", '-c', "CREATE DATABASE $Db") | Out-Null
    $env:PGPASSWORD = SuperPassword
    $prevEap = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $ErrorActionPreference = 'Continue'; & (Join-Path $PgBin 'pg_restore.exe') -h 127.0.0.1 -p $PgPort -U postgres --no-owner --role=postgres -d $Db (Join-Path $stage 'db.dump') 2>&1 | Out-Null; $ErrorActionPreference = 'Stop'
    } finally {
        $ErrorActionPreference = $prevEap
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
    }
    Log 'restoring the data dir'
    if (Test-Path $DataDir) { Remove-Item -Recurse -Force $DataDir }
    New-Item -ItemType Directory -Force -Path $DataDir | Out-Null
    Expand-Archive -Path (Join-Path $stage 'data.zip') -DestinationPath $DataDir -Force
    Remove-Item -Recurse -Force $stage
    Migrate $pw
    EnsureService
    SecureFiles
    EnsureFirewall
    EnsureRetentionTask
    Start-Service $Service
    if (-not (WaitReady)) { Fail 'the restored server did not become ready' }
    Log 'restore complete'
}

# Dot-sourcing (deploy/windows/test/check-unelevated.ps1) loads the functions only.
if ($MyInvocation.InvocationName -eq '.') { return }

try {
    Log "setup.ps1 -Mode $Mode (package $App)"
    switch ($Mode) {
        'install' { DoInstall }
        'upgrade' { DoPreUpgrade; DoInstall }
        'preupgrade' { DoPreUpgrade }
        'uninstall' { DoUninstall }
        'restore' { DoRestore }
        'backup' { DoBackup 'manual' | Out-Null }
        'start' { StartAll }
    }
    exit 0
} catch {
    Log ('FAILED: ' + $_.Exception.Message)
    exit 1
}
