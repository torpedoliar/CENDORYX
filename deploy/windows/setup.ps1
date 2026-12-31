# Cendoryx server setup for Windows Server (pilot plan Task 8). The MSI installs the files
# under Program Files\Cendoryx and runs this script as SYSTEM; it can also be run by hand from
# an elevated Windows PowerShell 5.1 (Windows Server 2019/2022 have no PowerShell 7).
#
#   setup.ps1 -Mode install [-ProxyIp 10.0.0.2] [-DashboardPort 8080] [-AgentPort 8443] [-DashboardHttps]
#                  [-MapSource D:\Peta\package]
#                  (a port left out keeps the one in cendoryx.conf; a new install uses 8080/8443;
#                  -MapSource is the MSI's MAPSOURCE property; without it the map package is
#                  looked for beside the MSI, and a missing map never fails the install)
#   setup.ps1 -Mode upgrade        (the MSI runs it on a major upgrade: backup, migrate, check)
#   setup.ps1 -Mode uninstall [-Purge]
#   setup.ps1 -Mode restore -Backup C:\path\cendoryx-backup.zip
#   setup.ps1 -Mode backup         (writes ProgramData\Cendoryx\backups\cendoryx-manual-*.zip)
#   setup.ps1 -Mode start          (MSI rollback: stop the failed version's services, start the installed one, check it)
#
# Layout: Program Files\Cendoryx\{cendoryx.exe, cendoryx-admin.exe, pgsql\, migrations\,
# app-role.sql}; ProgramData\Cendoryx\{cendoryx.conf, data\, pgdata\, logs\, backups\}.
# Nothing has to be edited afterwards; the dashboard's setup wizard takes over.
[CmdletBinding()]
param(
    [ValidateSet('install', 'install-basemap', 'upgrade', 'preupgrade', 'uninstall', 'restore', 'backup', 'start')][string]$Mode = 'install',
    [string]$ProxyIp = '',
    [switch]$DashboardHttps,
    [int]$DashboardPort = 0,
    [int]$AgentPort = 0,
    [string]$Backup = '',
    [string]$Passphrase = '',
    # Local folder holding a signed basemap package to install (never a URL): the manifest
    # is verified and every asset hashed before anything is copied into the maps dir.
    [string]$BasemapPath = '',
    # Folder holding a signed basemap package, given by the MSI as MAPSOURCE; see
    # InstallBasemapIfNeeded. MapSearchDir is the MSI's [SourceDir], searched when empty.
    [string]$MapSource = '',
    [string]$MapSearchDir = '',
    [switch]$Purge
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$App = Split-Path -Parent $MyInvocation.MyCommand.Path
# The map package helpers (search order, package validity, version comparison) live in
# map-package.ps1, shipped next to this script and shared with Pasang-Peta.ps1.
if (Test-Path (Join-Path $App 'map-package.ps1')) { . (Join-Path $App 'map-package.ps1') }
# The map signing key the installer trusts. The build writes it from keys/map-signing.pub
# (public); it is never taken from the package folder, or a signature would prove nothing.
# Empty in a build without that file: then nothing is written and the server falls back.
$MapPublicKey = 'm1:Tlh1X4apm+hy9sdkJMGy/hcYNf0DSaWGqCYcb3oFquA='
$Root = Join-Path $env:ProgramData 'Cendoryx'
# The unelevated check (deploy/windows/test/check-unelevated.ps1) works in its own folder.
if ($env:CENDORYX_SETUP_TEST_ROOT) { $Root = $env:CENDORYX_SETUP_TEST_ROOT }
$Conf = Join-Path $Root 'cendoryx.conf'
$DataDir = Join-Path $Root 'data'
# The basemap package lives beside the data dir, never inside it: backups zip only
# $DataDir, the MSI never includes maps, and an uninstall without -Purge keeps $Root.
$MapsDir = Join-Path $Root 'maps'
$PgData = Join-Path $Root 'pgdata'
$Logs = Join-Path $Root 'logs'
$Backups = Join-Path $Root 'backups'
$SuperPw = Join-Path $Root 'pgsuper.pw'
$PgBin = Join-Path $App 'pgsql\bin'
# ConfPort reads a port from an existing file: cendoryx.conf (KEY=host:port) or
# postgresql.conf (port = N, the last one wins as in PostgreSQL). 0 when absent.
function ConfPort([string]$path, [string]$pattern) {
    if (-not (Test-Path $path)) { return 0 }
    $m = @(Select-String -Path $path -Pattern $pattern)
    if ($m.Count -eq 0) { return 0 }
    return [int]$m[-1].Matches[0].Groups[1].Value
}
# Ports: what the caller asked for, else what this installation already uses, else defaults.
if ($DashboardPort -le 0) { $DashboardPort = ConfPort $Conf '^CENDORYX_LISTEN_ADDR=.*:(\d+)\s*$' }
if ($DashboardPort -le 0) { $DashboardPort = 8080 }
if ($AgentPort -le 0) { $AgentPort = ConfPort $Conf '^CENDORYX_AGENT_LISTEN_ADDR=.*:(\d+)\s*$' }
if ($AgentPort -le 0) { $AgentPort = 8443 }
# The private cluster keeps the port it was created with; a new one starts at 54329 and moves
# on when Windows reserved that port or another program holds it (see InitCluster).
$PgPort = ConfPort (Join-Path $PgData 'postgresql.conf') '^\s*port\s*=\s*(\d+)'
if ($PgPort -le 0) { $PgPort = 54329 }
if ($env:CENDORYX_SETUP_TEST_PGPORT) { $PgPort = [int]$env:CENDORYX_SETUP_TEST_PGPORT }
$PgService = 'CendoryxPostgreSQL'
$Service = 'Cendoryx'
$UpdaterService = 'CendoryxUpdater'
$UpdaterConf = Join-Path $Root 'updater.conf'
$UpdaterPort = 18910
$ServiceAccount = 'NT SERVICE\Cendoryx'
$Db = 'cendoryx'
$Task = 'Cendoryx custody retention'
$RecoveryTask = 'Cendoryx update recovery'
$RecoveryDir = Join-Path $Root 'recovery'
$StateDir = Join-Path $Root 'updater-state'
$UpgradeCode = '{3F1C2B8E-6A0D-4C55-9E21-7B4D0F6A9C13}'

New-Item -ItemType Directory -Force -Path $Root, $Logs | Out-Null
$LogFile = Join-Path $Logs 'setup.log'
# Passwords never reach the log or the MSI log: psql quotes the failing statement back.
$script:Secrets = @()
function SanitizeLog([string]$text) {
    if (-not $text) { return $text }
    $s = [regex]::Replace($text, '(postgres://[^:\s]+:)[^@\s]+(@)', '$1***$2')
    $s = [regex]::Replace($s, "(?i)(PASSWORD\s+E?')(?:[^']|'')*(')", '$1***$2')
    # Also as psql writes it in SQL: quotes doubled, and backslashes too inside E'...'.
    foreach ($secret in $script:Secrets) {
        if (-not $secret) { continue }
        $sql = $secret.Replace("'", "''")
        foreach ($form in $sql.Replace('\', '\\'), $sql, $secret) { $s = $s.Replace($form, '***') }
    }
    return $s
}
function Log([string]$m) {
    $line = '{0} {1}' -f (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ'), (SanitizeLog $m)
    Add-Content -Path $LogFile -Value $line
    # Straight to the console (the MSI log captures it), never into a function's return value.
    [Console]::Out.WriteLine($line)
}
function Fail([string]$m) { Log ('ERROR ' + $m); throw (SanitizeLog $m) }

function RandomString([int]$bytes) {
    $b = New-Object byte[] $bytes
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
    return [Convert]::ToBase64String($b)
}
function RandomPassword { return ((RandomString 32) -replace '[+/=]', '').Substring(0, 32) }

# Run a native tool; throw with its output when it fails.
# PS 5.1 turns stderr (e.g. psql NOTICE:) redirected via 2>&1 into terminating errors under
# $ErrorActionPreference = 'Stop'; temporarily relax it and rely on $LASTEXITCODE.
function Exec([string]$file, [string[]]$arguments, [string]$stdin) {
    $prev = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $out = if ($stdin) { $stdin | & $file @arguments 2>&1 } else { & $file @arguments 2>&1 }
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

function Psql([string]$database, [string[]]$arguments, [string]$stdin) {
    $env:PGPASSWORD = SuperPassword
    try { return Exec (Join-Path $PgBin 'psql.exe') (@('-h', '127.0.0.1', '-p', "$PgPort", '-U', 'postgres', '-d', $database, '-v', 'ON_ERROR_STOP=1', '-q', '-X') + $arguments) $stdin }
    finally { Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue }
}
# PsqlPassword runs SQL that sets a role password, written :'pw'. The password reaches psql
# through the environment and the SQL through stdin, so neither is in an argument list; a
# failing statement is not echoed back (terse) or written to the PostgreSQL server log.
function PsqlPassword([string]$database, [string]$password, [string]$sql) {
    $script:Secrets += $password
    $env:CENDORYX_ROLE_PASSWORD = $password
    try { Psql $database @('-f', '-') ("\getenv pw CENDORYX_ROLE_PASSWORD`n\set VERBOSITY terse`nSET log_min_error_statement = panic;`n" + $sql) | Out-Null }
    finally { Remove-Item Env:CENDORYX_ROLE_PASSWORD -ErrorAction SilentlyContinue }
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
            # A child that is still suspended may show no command line at all (the elevated
            # run's leftover did not), so an unreadable one counts as a child too.
            $forked = ([string]$p.CommandLine -match '--fork') -or [string]::IsNullOrEmpty([string]$p.CommandLine)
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
        if (PortProblem $PgPort) {
            $was = $PgPort
            $script:PgPort = FreePort ($PgPort + 1) @($DashboardPort, $AgentPort)
            Log "database port $was $(PortProblem $was); the cluster uses port $PgPort"
        }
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
    if ($exists -ne '1') { PsqlPassword 'postgres' $appPw "CREATE ROLE cendoryx_app LOGIN PASSWORD :'pw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT;" }
    Psql $Db @('-f', (Join-Path $App 'app-role.sql')) | Out-Null
    PsqlPassword 'postgres' $appPw "ALTER ROLE cendoryx_app PASSWORD :'pw';"
    # In-app backup reads every table (pg_dump takes ACCESS SHARE locks) while the API role
    # deliberately cannot, so it gets a dedicated read-only role instead of a superuser.
    $bpwFile = Join-Path $Root 'backup-role.pw'
    $bpw = if (Test-Path $bpwFile) { (Get-Content $bpwFile -Raw).Trim() } else { '' }
    if (-not $bpw) {
        $bpw = RandomPassword
        [IO.File]::WriteAllText($bpwFile, $bpw, (New-Object Text.UTF8Encoding $false))
    }
    $exists = Scalar 'postgres' "SELECT count(*) FROM pg_roles WHERE rolname = 'cendoryx_backup'"
    if ($exists -ne '1') { PsqlPassword 'postgres' $bpw "CREATE ROLE cendoryx_backup LOGIN PASSWORD :'pw' NOSUPERUSER NOCREATEDB NOCREATEROLE BYPASSRLS;" }
    PsqlPassword 'postgres' $bpw "ALTER ROLE cendoryx_backup PASSWORD :'pw';"
    Psql $Db @('-c', 'GRANT USAGE ON SCHEMA public TO cendoryx_backup', '-c', 'GRANT SELECT ON ALL TABLES IN SCHEMA public TO cendoryx_backup', '-c', 'GRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO cendoryx_backup', '-c', 'GRANT USAGE ON SCHEMA cendoryx_deploy TO cendoryx_backup', '-c', 'GRANT SELECT ON ALL TABLES IN SCHEMA cendoryx_deploy TO cendoryx_backup', '-c', 'GRANT SELECT ON ALL SEQUENCES IN SCHEMA cendoryx_deploy TO cendoryx_backup') | Out-Null
    $script:BackupRolePassword = $bpw
}

# SetConfLine replaces KEY=... in the bootstrap file, keeping every other line as it is.
function SetConfLine([string]$key, [string]$value) {
    $lines = [IO.File]::ReadAllLines($Conf)
    $want = "$key=$value"
    $changed = $false
    for ($i = 0; $i -lt $lines.Count; $i++) {
        if ($lines[$i].StartsWith("$key=") -and $lines[$i] -ne $want) { $lines[$i] = $want; $changed = $true }
    }
    if ($changed) {
        # Swapped in one step: a cut in the middle leaves the old file. The file's rights stay.
        [IO.File]::WriteAllText("$Conf.new", ($lines -join "`r`n") + "`r`n", (New-Object Text.UTF8Encoding $false))
        [IO.File]::Replace("$Conf.new", $Conf, [NullString]::Value)
    }
    return $changed
}

# SecureMapsDir grants the Cendoryx service read-only, inheritable access to the basemap
# package. Root's grant to the service account is not inheritable, so without this ACE the
# server process cannot open any file under maps\ and the map falls back for everyone.
# The service must never be able to modify the package it serves.
function SecureMapsDir {
    if (-not (Test-Path -LiteralPath $MapsDir)) { return }
    # The maps are optional, so this never fails an install. The service account only
    # resolves once the service is registered: on a new install the first call comes before
    # EnsureService, so it grants SYSTEM and Administrators only; DoInstall calls it again
    # after EnsureService (and before Start-Service) to add the service's read access.
    $acl = @($MapsDir, '/inheritance:r', '/grant:r', '*S-1-5-18:(OI)(CI)F', '/grant:r', '*S-1-5-32-544:(OI)(CI)F')
    $withService = ServiceAccountResolves
    if ($withService) { $acl += @('/grant:r', ($ServiceAccount + ':(OI)(CI)RX')) }
    else { Log 'maps dir: the Cendoryx service is not registered yet; its read access is added after registration' }
    try { Exec 'icacls.exe' $acl | Out-Null }
    catch { Log "warning: could not set the maps dir permissions ($($_.Exception.Message)); the dashboard works without maps until this is fixed" }
}

# ServiceAccountResolves is true once Windows knows the service's virtual account (the
# service is registered); icacls fails with 1332 for NT SERVICE\<name> before that.
function ServiceAccountResolves {
    try { [void](New-Object Security.Principal.NTAccount($ServiceAccount)).Translate([Security.Principal.SecurityIdentifier]); return $true }
    catch { return $false }
}

# Test-ManifestPath validates one manifest-supplied relative path and returns its absolute
# location under the package root. It refuses absolute paths, drive letters, parent
# segments and backslashes, so a manifest can never point outside the imported package.
function Test-ManifestPath([string]$root, [string]$rel, [string]$label) {
    if (-not $rel) { Fail "basemap manifest is missing $label" }
    # Absolute paths, drive letters, UNC shares and any '..' segment are refused: a
    # manifest-supplied name may only point inside the imported package.
    if ($rel -match '^([\\/])' -or $rel -match '^[a-zA-Z]:' -or
        ($rel -split '[\\/]') -contains '..') {
        Fail "basemap manifest has an unsafe $label path: $rel"
    }
    return (Join-Path $root $rel)
}

# Assert-RegularAsset refuses anything that is not a real file inside the package: a
# symlink, junction or other reparse point could redirect the copy to a system path.
function Assert-RegularAsset([string]$path, [string]$label) {
    $item = Get-Item -LiteralPath $path -Force -ErrorAction Stop
    if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
        Fail "basemap $label is a link or reparse point, which is never imported: $path"
    }
    if (-not $item.PSIsContainer -and -not (Test-Path -LiteralPath $path -PathType Leaf)) {
        Fail "basemap $label is not a file: $path"
    }
}

# AssertPackageHashes verifies the manifest and every asset it names (PMTiles, style and
# each glyph) in $packageDir. It is run twice: once on the source, and again on the staged
# copy, so a change between verification and swap is caught before anything is served.
function AssertPackageHashes([string]$packageDir, $manifest) {
    foreach ($name in @('pmtiles_file', 'pmtiles_sha256', 'style_file', 'style_sha256', 'glyphs_dir')) {
        if (-not $manifest.$name) { Fail "basemap manifest is missing $name" }
    }
    $verify = {
        param([string]$rel, [string]$want, [string]$label)
        $path = Test-ManifestPath $packageDir $rel $label
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { Fail "basemap package is missing $label file: $rel" }
        Assert-RegularAsset $path $label
        $got = (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash.ToLowerInvariant()
        if ($got -ne "$want".ToLowerInvariant()) { Fail "basemap $label does not match the manifest hash: $rel" }
        return $path
    }
    $files = @(
        (& $verify $manifest.pmtiles_file $manifest.pmtiles_sha256 'pmtiles'),
        (& $verify $manifest.style_file $manifest.style_sha256 'style')
    )
    if ($manifest.glyphs) {
        foreach ($prop in $manifest.glyphs.PSObject.Properties) {
            $files += (& $verify (Join-Path $manifest.glyphs_dir $prop.Name) $prop.Value 'glyph')
        }
    }
    return $files
}

# SetMapConf writes CENDORYX_MAP_DIR into the bootstrap file, including on upgrade and on
# a first run that already has a conf. It adds the line when an older file lacks it, so an
# upgrade from a pre-map install starts pointing at the persistent maps dir.
function SetMapConf {
    if (-not (Test-Path $Conf)) { return }
    if (Select-String -Path $Conf -Pattern '^CENDORYX_MAP_DIR=' -Quiet) {
        if (SetConfLine 'CENDORYX_MAP_DIR' $MapsDir) { Log "bootstrap file: maps dir is now $MapsDir" }
        return
    }
    Add-Content -Path $Conf -Value "CENDORYX_MAP_DIR=$MapsDir"
    Log "bootstrap file: maps dir added ($MapsDir)"
}

# SetMapKeyConf writes the map signing key the installer trusts (CENDORYX_MAP_PUBLIC_KEY)
# once. An existing value belongs to the owner (a rotated keyring) and is never replaced.
function SetMapKeyConf {
    if (-not (Test-Path $Conf) -or -not $MapPublicKey) { return }
    if (Select-String -Path $Conf -Pattern '^CENDORYX_MAP_PUBLIC_KEY=' -Quiet) { return }
    Add-Content -Path $Conf -Value "CENDORYX_MAP_PUBLIC_KEY=$MapPublicKey"
    Log 'bootstrap file: map signing key added (CENDORYX_MAP_PUBLIC_KEY)'
}

# InstallBasemapIfNeeded installs the map package given (-MapSource) or found beside the
# MSI, but only when MapsDir holds no valid package of the same or a newer version. It
# NEVER fails the installation: a missing, incomplete or unreadable package is logged as a
# warning and the dashboard comes up without maps, as before maps existed. The package is
# installed once; a later MSI without MAPSOURCE skips it because a valid package is there.
# MapSearchRoots is the auto-detection order, documented in deploy/windows/README.md: the
# MSI source folder ([SourceDir], given by the MSI as -MapSearchDir; the install folder when
# it was not given), its parent, then the fixed data folder <SystemDrive>\Peta.
function MapSearchRoots {
    # The MSI passes [SourceDir] with a trailing '.' and MAPSOURCE possibly with a trailing
    # backslash (which escapes the closing quote): strip those artifacts.
    $script:MapSearchDir = ($MapSearchDir.Trim('"')).TrimEnd('.', [char]92)
    $script:MapSource = ($MapSource.Trim('"')).TrimEnd([char]92)
    $roots = @()
    if ($MapSearchDir) { $roots += $MapSearchDir } else { $roots += $App }
    # A drive root ('C:') has no parent and Split-Path throws on it: skip the parent then.
    $parent = $null
    try { $parent = Split-Path -Parent $roots[0] } catch { }
    if ($parent) { $roots += $parent }
    $roots += (Join-Path $env:SystemDrive 'Peta')
    return , $roots
}

function InstallBasemapIfNeeded([string]$source) {
    if (-not $source) {
        # Under each root: Peta-Indonesia\package, then peta\package (or the root itself if
        # it already is a package).
        $dir = $null
        if (Get-Command Find-MapPackage -ErrorAction SilentlyContinue) {
            $dir = Find-MapPackage -Root (MapSearchRoots)
        }
        if ($dir) { Log "map package found automatically: $dir"; $source = $dir }
        else { Log 'no map package given (MAPSOURCE) or found beside the MSI; continuing without installing maps' }
    }
    if (-not $source) { return }
    $reason = ''
    try {
        $decision = Get-MapPackageDecision $source $MapsDir ([ref]$reason)
    } catch {
        Log "warning: the map package in $source could not be read ($($_.Exception.Message)); no maps were installed"
        return
    }
    switch ($decision) {
        'none' { return }
        'invalid' { Log "warning: $reason. No maps were installed; run C:\Program Files\Cendoryx\Pasang-Peta.cmd with a good package later."; return }
        'skip' { Log "map package: $reason"; return }
        'install' {
            Log "installing the map package from $source ($reason)"
            try {
                ImportBasemap $source
            } catch {
                Log "warning: installing the map package failed ($($_.Exception.Message)); the server continues without (new) maps"
                return
            }
            SetMapKeyConf
        }
    }
}

# ImportBasemap installs a packaged basemap from local media into $MapsDir. It never
# accepts a URL: only a local folder. Only the manifest and the exact assets it names are
# copied (never extra files the folder happens to contain), links and reparse points are
# refused, the source is verified, the staged copy is verified again, and only then is the
# old package swapped out. The Cendoryx service is stopped for the swap and restarted
# afterwards so it never holds an open handle to a half-replaced package.
function ImportBasemap([string]$source) {
    if (-not $source) { Fail 'usage: setup.ps1 -Mode install-basemap -BasemapPath <local folder>' }
    if ($source -match '^[a-zA-Z][a-zA-Z0-9+.-]*://') { Fail "basemap source must be a local folder, not a URL: $source" }
    $source = (Resolve-Path -LiteralPath $source -ErrorAction Stop).Path
    $manifestPath = Join-Path $source 'manifest.json'
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) { Fail "basemap package has no manifest.json: $source" }
    Assert-RegularAsset $manifestPath 'manifest'
    $m = Get-Content -Raw -LiteralPath $manifestPath | ConvertFrom-Json
    $files = AssertPackageHashes $source $m

    New-Item -ItemType Directory -Force -Path $Root | Out-Null
    $stage = Join-Path $Root ('maps.new-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
    New-Item -ItemType Directory -Force -Path $stage | Out-Null
    $wasRunning = $false
    try {
        Copy-Item -LiteralPath $manifestPath -Destination (Join-Path $stage 'manifest.json') -Force
        foreach ($file in $files) {
            $rel = $file.Substring($source.Length).TrimStart([char]92, [char]47)
            $dest = Join-Path $stage $rel
            New-Item -ItemType Directory -Force -Path (Split-Path -Parent $dest) | Out-Null
            Copy-Item -LiteralPath $file -Destination $dest -Force
        }
        # Re-verify what actually landed in staging before touching the live package.
        $null = AssertPackageHashes $stage $m
        # Stop the service for the swap so no reader holds a half-replaced package. A service
        # that is installed but cannot be stopped aborts the import: swapping underneath a
        # running server would serve a mixture of old and new files.
        $svc = Get-Service $Service -ErrorAction SilentlyContinue
        if ($svc -and $svc.Status -ne 'Stopped') {
            try {
                Stop-Service $Service -Force -ErrorAction Stop
                $wasRunning = $true
            } catch {
                # Only the staging folder is cleaned up (the finally below); MapsDir is untouched.
                throw "cannot stop $Service for the basemap swap ($($_.Exception.Message)); the import was not applied"
            }
        }
        if (Test-Path -LiteralPath $MapsDir) { Remove-Item -Recurse -Force -Confirm:$false -LiteralPath $MapsDir }
        Move-Item -LiteralPath $stage -Destination $MapsDir
        # The ACL comes next, before the service is allowed to start again below: the server
        # must never come up against a package it cannot read.
        SecureMapsDir
    } finally {
        if (Test-Path -LiteralPath $stage) { Remove-Item -Recurse -Force -Confirm:$false -LiteralPath $stage -ErrorAction SilentlyContinue }
        if ($wasRunning) { Start-Service $Service }
    }
    Log "basemap package installed into $MapsDir (version $($m.version))"
}

# SyncBootstrap makes an existing bootstrap file match the chosen ports and the cluster's
# port; secrets and every other line stay.
# Up to 0.5.0 the backup role's password was raw base64, and a '/' in it ends the host part of
# the URL: every backup from the dashboard failed. The URL gets the role's password (Migrate
# sets the role from the same file) percent-encoded. The password itself does not change, so
# an older version reads the line too, and there is no moment the two disagree.
function SyncBackupPassword {
    $bpwFile = Join-Path $Root 'backup-role.pw'
    if (-not (Test-Path $bpwFile)) { return }
    $m = Select-String -Path $Conf -Pattern '^CENDORYX_BACKUP_DATABASE_URL=(postgres://cendoryx_backup:)[^@]*(@.*)$'
    if (-not $m) { return }
    $g = $m.Matches[0].Groups
    $url = $g[1].Value + [uri]::EscapeDataString((Get-Content $bpwFile -Raw).Trim()) + $g[2].Value
    if (SetConfLine 'CENDORYX_BACKUP_DATABASE_URL' $url) { Log 'bootstrap file: the backup URL now carries the backup role''s password' }
}

function SyncBootstrap {
    $url = (Select-String -Path $Conf -Pattern '^CENDORYX_DATABASE_URL=(.*)$').Matches[0].Groups[1].Value
    $newUrl = $url -replace '@127\.0\.0\.1:\d+/', "@127.0.0.1:$PgPort/"
    if (SetConfLine 'CENDORYX_DATABASE_URL' $newUrl) { Log "bootstrap file: database port is now $PgPort" }
    SyncBackupPassword
    if (SetConfLine 'CENDORYX_LISTEN_ADDR' "0.0.0.0:$DashboardPort") { Log "bootstrap file: dashboard port is now $DashboardPort" }
    if (SetConfLine 'CENDORYX_AGENT_LISTEN_ADDR' "0.0.0.0:$AgentPort") { Log "bootstrap file: device port is now $AgentPort" }
    # Add the flag when the operator now declares https; an existing value is theirs.
    if ($DashboardHttps -and -not (Select-String -Path $Conf -Pattern '^CENDORYX_COOKIE_SECURE=' -Quiet)) {
        Add-Content -Path $Conf -Value 'CENDORYX_COOKIE_SECURE=1'
        Log "bootstrap file: session cookies will be Secure (dashboard is https)"
    }
    EnsureUpdaterConfig
}

function EnsureUpdaterConfig {
    if (-not (Test-Path (Join-Path $App 'cendoryx-updater.exe'))) { return }
    $tok = ''
    $m = Select-String -Path $Conf -Pattern '^CENDORYX_UPDATER_TOKEN=(.+)$' -ErrorAction SilentlyContinue
    if ($m) { $tok = $m.Matches[0].Groups[1].Value.Trim() }
    if (-not $tok) {
        $tok = RandomPassword
        Add-Content -Path $Conf -Value ("CENDORYX_UPDATER_URL=http://127.0.0.1:$UpdaterPort`r`nCENDORYX_UPDATER_TOKEN=$tok") -Encoding ASCII
    }
    $spw = if (Test-Path $SuperPw) { SuperPassword } else { '' }
    $ulines = @(
        "CENDORYX_UPDATER_PRODUCT=cendoryx",
        "CENDORYX_UPDATER_LISTEN_ADDR=127.0.0.1:$UpdaterPort",
        "CENDORYX_UPDATER_TOKEN=$tok",
        "CENDORYX_UPDATER_MODE=native",
        "CENDORYX_UPDATER_DATA_DIR=$DataDir",
        "CENDORYX_UPDATER_BIN_DIR=$App",
        "CENDORYX_UPDATER_MIGRATIONS_DIR=$(Join-Path $App 'migrations')",
        "CENDORYX_UPDATER_APP_ROLE_SQL=$(Join-Path $App 'app-role.sql')",
        "CENDORYX_UPDATER_PG_BIN_DIR=$PgBin",
        "CENDORYX_UPDATER_DATABASE_URL=postgres://postgres:${spw}@127.0.0.1:${PgPort}/${Db}?sslmode=disable",
        "CENDORYX_UPDATER_TARGET_SERVICE=$Service",
        "CENDORYX_UPDATER_READY_URL=http://127.0.0.1:$DashboardPort/readyz",
        "CENDORYX_UPDATER_VERSION_URL=http://127.0.0.1:$DashboardPort/v1/version",
        "CENDORYX_UPDATER_APK_DIR=$(Join-Path $DataDir 'apk')"
    )
    [IO.File]::WriteAllText($UpdaterConf, ($ulines -join "`r`n") + "`r`n", (New-Object Text.UTF8Encoding $false))
}

function WriteBootstrap([string]$appPw, [string]$backupPw) {
    if (Test-Path $Conf) { Log "keeping the existing bootstrap file $Conf"; SyncBootstrap; return }
    Log "writing the bootstrap file $Conf"
    $lines = @(
        "# Written once by the Cendoryx installer on $((Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')). Do not edit:",
        '# everything else is configured in the dashboard. Keep a copy with the backups.',
        'CENDORYX_AUTH_ENABLED=1',
        "CENDORYX_DATABASE_URL=postgres://cendoryx_app:$appPw@127.0.0.1:$PgPort/${Db}?sslmode=disable",
        # In-app backup reads every table (pg_dump takes ACCESS SHARE locks) while the API
        # role deliberately cannot, so it uses a dedicated read-only role instead of a
        # database-owner credential.
        "CENDORYX_BACKUP_DATABASE_URL=postgres://cendoryx_backup:$backupPw@127.0.0.1:$PgPort/${Db}?sslmode=disable",
        "CENDORYX_LISTEN_ADDR=0.0.0.0:$DashboardPort",
        "CENDORYX_AGENT_LISTEN_ADDR=0.0.0.0:$AgentPort",
        "CENDORYX_DATA_DIR=$DataDir",
        "CENDORYX_MAP_DIR=$MapsDir",
        "CENDORYX_MASTER_KEY=$(RandomString 32)"
    )
    # The key that makes a signed map package trustworthy; the installer brings it, the
    # package folder never does.
    if ($MapPublicKey) { $lines += "CENDORYX_MAP_PUBLIC_KEY=$MapPublicKey" }
    # The Secure cookie flag is written only when the operator declared an https dashboard.
    if ($DashboardHttps) { $lines += 'CENDORYX_COOKIE_SECURE=1' }
    [IO.File]::WriteAllText($Conf, ($lines -join "`r`n") + "`r`n", (New-Object Text.UTF8Encoding $false))
    EnsureUpdaterConfig
}

# Rollback runs what is in updater-cache as SYSTEM, while the service may write the rest of the
# data folder: this one belongs to SYSTEM and Administrators only.
function SecureMsiCache {
    $cache = Join-Path $DataDir 'updater-cache'
    $item = Get-Item -LiteralPath $cache -Force -ErrorAction SilentlyContinue
    # A file or a link planted under the name would send the rights somewhere else.
    if ($item -and (-not $item.PSIsContainer -or ($item.Attributes -band [IO.FileAttributes]::ReparsePoint))) { $item.Delete() }
    New-Item -ItemType Directory -Force -Path $cache | Out-Null
    Exec 'icacls.exe' @($cache, '/setowner', '*S-1-5-32-544', '/L') | Out-Null
    # Drops rights planted on the folder itself; Restrict only replaces the inherited ones.
    Exec 'icacls.exe' @($cache, '/reset', '/L') | Out-Null
    Restrict $cache @()
    # Links inside go (never what they point at); files keep no rights of their own. No /T:
    # nothing here walks into a folder.
    Get-ChildItem -Force -LiteralPath $cache | Where-Object { $_.Attributes -band [IO.FileAttributes]::ReparsePoint } | ForEach-Object { $_.Delete() }
    if (Get-ChildItem -Force -LiteralPath $cache) {
        Exec 'icacls.exe' @((Join-Path $cache '*'), '/setowner', '*S-1-5-32-544', '/C', '/L') | Out-Null
        Exec 'icacls.exe' @((Join-Path $cache '*'), '/reset', '/C', '/L') | Out-Null
    }
}

function SecureFiles {
    New-Item -ItemType Directory -Force -Path $DataDir, $Backups | Out-Null
    Restrict $Root @()
    # The service's virtual account reads the bootstrap file and owns data and logs only.
    Exec 'icacls.exe' @($Root, '/grant', ($ServiceAccount + ':(RX)')) | Out-Null
    Exec 'icacls.exe' @($Conf, '/grant', ($ServiceAccount + ':(R)')) | Out-Null
    Exec 'icacls.exe' @($DataDir, '/grant', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    SecureMsiCache
    Exec 'icacls.exe' @($Logs, '/grant', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($PgData, '/grant', '*S-1-5-20:(OI)(CI)M') | Out-Null
    Exec 'icacls.exe' @($Backups, '/inheritance:r', '/grant:r', '*S-1-5-18:(OI)(CI)F', '/grant:r', '*S-1-5-32-544:(OI)(CI)F', '/grant:r', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($SuperPw, '/inheritance:r', '/grant:r', '*S-1-5-18:F', '/grant:r', '*S-1-5-32-544:F') | Out-Null
    $bpwFile = Join-Path $Root 'backup-role.pw'
    if (Test-Path $bpwFile) { Exec 'icacls.exe' @($bpwFile, '/inheritance:r', '/grant:r', '*S-1-5-18:F', '/grant:r', '*S-1-5-32-544:F') | Out-Null }
    if (Test-Path $UpdaterConf) {
        Exec 'icacls.exe' @($UpdaterConf, '/inheritance:r', '/grant:r', '*S-1-5-18:F', '/grant:r', '*S-1-5-32-544:F') | Out-Null
    }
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
    $updExe = Join-Path $App 'cendoryx-updater.exe'
    if (Test-Path $updExe) {
        $updBin = '"\"{0}\" -config \"{1}\""' -f $updExe, $UpdaterConf
        if (-not (Get-Service $UpdaterService -ErrorAction SilentlyContinue)) {
            Log 'registering CendoryxUpdater service'
            Invoke-ScExe ('create {0} binPath= {1} start= delayed-auto depend= {2} DisplayName= "Cendoryx MDM Updater"' -f $UpdaterService, $updBin, $PgService)
            Invoke-ScExe ('description {0} "Cendoryx MDM transactional updater service."' -f $UpdaterService)
            Invoke-ScExe ('failure {0} reset= 86400 actions= restart/5000/restart/10000/restart/30000' -f $UpdaterService)
        } else {
            Invoke-ScExe ('config {0} binPath= {1}' -f $UpdaterService, $updBin)
        }
    }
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

# EnsureRecoveryTask copies the boot recovery script (recovery.ps1, shipped in INSTALLFOLDER)
# beside ProgramData, outside every file the MSI replaces, and registers a startup task as
# SYSTEM (no login needed). It runs when a power cut left a Windows update half done; see
# recovery.ps1 and docs/modules/deploy.md.
function EnsureRecoveryTask {
    $src = Join-Path $App 'recovery.ps1'
    if (-not (Test-Path -LiteralPath $src)) { Log 'warning: recovery.ps1 is not in the package; boot recovery is not installed'; return }
    New-Item -ItemType Directory -Force -Path $RecoveryDir | Out-Null
    $rc = Get-Item -LiteralPath $RecoveryDir -Force -ErrorAction SilentlyContinue
    if ($rc -and ($rc.Attributes -band [IO.FileAttributes]::ReparsePoint)) { Fail "$RecoveryDir is a link (reparse point); refusing to install boot recovery" }
    Restrict $RecoveryDir @()
    $dst = Join-Path $RecoveryDir 'recovery.ps1'
    # Write through a temp file, flush to disk, then replace: a power cut while the copy is in
    # flight must never leave a zero-filled recovery.ps1 (unlike Copy-Item, no flush at all).
    $tmp = $dst + '.tmp'
    $bytes = [IO.File]::ReadAllBytes($src)
    $fs = [IO.File]::Open($tmp, [IO.FileMode]::Create, [IO.FileAccess]::Write, [IO.FileShare]::None)
    try { $fs.Write($bytes, 0, $bytes.Length); $fs.Flush($true) } finally { $fs.Close() }
    if (Test-Path -LiteralPath $dst) { [IO.File]::Replace($tmp, $dst, [NullString]::Value) } else { [IO.File]::Move($tmp, $dst) }
    Exec 'icacls.exe' @($dst, '/inheritance:r', '/grant:r', '*S-1-5-18:F', '/grant:r', '*S-1-5-32-544:F') | Out-Null
    $arg = '-NoProfile -NonInteractive -ExecutionPolicy Bypass -File "{0}" -Root "{1}" -StateDir "{2}" -Service "{3}" -PgService "{4}" -UpdaterService "{5}" -UpgradeCode "{6}"' -f $dst, $Root, $StateDir, $Service, $PgService, $UpdaterService, $UpgradeCode
    $action = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument $arg
    $trigger = New-ScheduledTaskTrigger -AtStartup
    $principal = New-ScheduledTaskPrincipal -UserId 'SYSTEM' -LogonType ServiceAccount -RunLevel Highest
    $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable -MultipleInstances IgnoreNew -ExecutionTimeLimit (New-TimeSpan -Minutes 60)
    Register-ScheduledTask -TaskName $RecoveryTask -Action $action -Trigger $trigger -Principal $principal -Settings $settings -Force | Out-Null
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

function ListenPort {
    $port = $DashboardPort
    if (Test-Path $Conf) {
        $m = Select-String -Path $Conf -Pattern '^CENDORYX_LISTEN_ADDR=.*:(\d+)$'
        if ($m) { $port = [int]$m.Matches[0].Groups[1].Value }
    }
    return $port
}

function WaitReady {
    $port = ListenPort
    for ($i = 0; $i -lt 60; $i++) {
        try {
            $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$port/readyz"
            if ($r.StatusCode -eq 200) { return $true }
        } catch { }
        Start-Sleep -Seconds 1
    }
    return $false
}

# LiveVersion is the version of the server answering on $port, or '' when it is not ready.
function LiveVersion([int]$port) {
    try {
        $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$port/readyz"
        if ($r.StatusCode -ne 200) { return '' }
        $v = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$port/v1/version"
        if ($v.StatusCode -ne 200) { return '' }
        return (([string](($v.Content | ConvertFrom-Json).version)).Trim() -replace '^v')
    } catch { return '' }
}

# DoRollbackStart runs when an MSI upgrade or repair fails and the old files are back
# (RunRollbackStart). Cendoryx and CendoryxUpdater of the failed version may still be running
# from memory, holding the restored files and answering 503, so they are stopped and started
# again from the installed files. An installed version that already answers ready is left
# alone; the database and other services are never stopped.
function DoRollbackStart {
    $want = ''
    $verFile = Join-Path $App 'VERSION'
    if (Test-Path $verFile) { $want = ((Get-Content -Raw $verFile).Trim() -replace '^v') }
    $port = ListenPort
    $got = LiveVersion $port
    if ($got -and (-not $want -or $got -eq $want)) {
        $upd = Get-Service $UpdaterService -ErrorAction SilentlyContinue
        if ($upd -and $upd.Status -ne 'Running') { Start-Service $UpdaterService }
    } else {
        $upd = Get-Service $UpdaterService -ErrorAction SilentlyContinue
        if ($upd -and $upd.Status -ne 'Stopped') { Stop-Service $UpdaterService -Force }
        $svc = Get-Service $Service -ErrorAction SilentlyContinue
        if ($svc -and $svc.Status -ne 'Stopped') { Stop-Service $Service -Force }
        if (Get-Service $PgService -ErrorAction SilentlyContinue) {
            if ((Get-Service $PgService).Status -ne 'Running') { Start-Service $PgService }
            WaitPostgres
        }
        if (Get-Service $Service -ErrorAction SilentlyContinue) { Start-Service $Service }
        if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Start-Service $UpdaterService }
        if (-not (WaitReady)) { Fail "rollback: the server on port $port is not ready after the restart" }
        $got = LiveVersion $port
        if ($got -and $want -and $got -ne $want) { Fail "rollback: the server reports version $got, but $want is installed" }
        if (-not $got) { Fail "rollback: the server on port $port does not report its version" }
        Log 'the services of the failed version were stopped; the installed version is running again'
    }
    Log "rollback: Cendoryx $got is answering on port $port"
}

function StartAll {
    if (Get-Service $PgService -ErrorAction SilentlyContinue) {
        if ((Get-Service $PgService).Status -ne 'Running') { Start-Service $PgService }
        WaitPostgres
    }
    if ((Get-Service $Service -ErrorAction SilentlyContinue) -and (Get-Service $Service).Status -ne 'Running') { Start-Service $Service }
    if ((Get-Service $UpdaterService -ErrorAction SilentlyContinue) -and (Get-Service $UpdaterService).Status -ne 'Running') { Start-Service $UpdaterService }
}

# CompressDataDir zips the data directory only. The basemap package lives in $MapsDir,
# deliberately outside $DataDir, so a backup never carries gigabytes of map tiles; this
# is the single place that decides what a backup contains.
function CompressDataDir([string]$destination) {
    # Regenerable data (map snapshots, updater downloads) stays out of the backup, and so do the
    # installer logs: msiexec holds the one of a running update open.
    # No data folder still gives an empty zip; a folder that cannot be listed fails the backup.
    $items = @(if (Test-Path -LiteralPath $DataDir) {
            Get-ChildItem -Force -LiteralPath $DataDir -ErrorAction Stop |
                Where-Object { $_.Name -notin 'backups', 'maps-cache', 'updater-cache', 'updater-logs', 'update-staging' }
        })
    if ($items) {
        # Stop: run through -Command, the module would otherwise leave unreadable files out silently.
        Compress-Archive -LiteralPath $items.FullName -DestinationPath $destination -Force -ErrorAction Stop
    } else {
        # Create an empty zip archive if DataDir has no entries.
        # ZipArchiveMode lives in the first assembly; Windows PowerShell loads neither.
        Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem
        [IO.Compression.ZipFile]::Open($destination, [IO.Compression.ZipArchiveMode]::Create).Dispose()
    }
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
        CompressDataDir (Join-Path $stage 'data.zip')
        $out = Join-Path $Backups ("cendoryx-$label-$ts.zip")
        Compress-Archive -Path (Join-Path $stage '*') -DestinationPath $out -Force -ErrorAction Stop
        Log "backup written: $out"
        return $out
    } finally {
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        Remove-Item -Recurse -Force $stage -ErrorAction SilentlyContinue
    }
}

function PrintSetupCode {
    # The code is a credential: the installer names the restricted file instead of copying
    # the value into setup.log, which is retained and shipped with support bundles.
    $f = Join-Path $DataDir 'setup-code.txt'
    for ($i = 0; $i -lt 20 -and -not (Test-Path $f); $i++) { Start-Sleep -Seconds 1 }
    if (Test-Path $f) { Log "SETUP REQUIRED: read the dashboard one-time code from $f" }
}

function DoPreUpgrade {
    # Runs before the MSI replaces any file: a running service holds cendoryx.exe open.
    if (-not (Get-Service $Service -ErrorAction SilentlyContinue)) { Log 'no installed service: nothing to prepare'; return }
    if ((Test-Path $Conf) -and (Test-Path $SuperPw)) {
        StartAll
        Log 'existing installation found: backing up before the upgrade'
        DoBackup 'pre-upgrade' | Out-Null
    }
    if ((Get-Service $UpdaterService -ErrorAction SilentlyContinue) -and (Get-Service $UpdaterService).Status -ne 'Stopped') { Stop-Service $UpdaterService -Force }
    if ((Get-Service $Service).Status -ne 'Stopped') { Stop-Service $Service -Force }
    if ((Get-Service $PgService -ErrorAction SilentlyContinue) -and (Get-Service $PgService).Status -ne 'Stopped') { Stop-Service $PgService -Force }
    StopStrayPostgres
}

# PortProblem tries to bind the port on all IPv4 addresses, as the server will. It returns
# $null when that works, otherwise the reason. Hyper-V, WSL 2 and Docker Desktop reserve blocks
# of TCP ports at boot (netsh int ipv4 show excludedportrange protocol=tcp); binding one fails
# with "access denied", which is how the elevated MSI test met 8080/8443 after a reboot.
# The MSI's network dialog does the same check (deploy/windows/ca/PortCheck.cs).
function PortProblem([int]$port) {
    # Listeners first, IPv4 and IPv6: a Go server (Cendoryx itself) listens on a dual-stack [::]
    # socket, which an IPv4 bind does not collide with.
    if (@([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners() | Where-Object { $_.Port -eq $port }).Count -gt 0) {
        return 'is already used by another program'
    }
    $s = New-Object Net.Sockets.Socket([Net.Sockets.AddressFamily]::InterNetwork, [Net.Sockets.SocketType]::Stream, [Net.Sockets.ProtocolType]::Tcp)
    try {
        $s.ExclusiveAddressUse = $true
        $s.Bind((New-Object Net.IPEndPoint([Net.IPAddress]::Any, $port)))
        return $null
    } catch {
        $code = $_.Exception.InnerException.SocketErrorCode
        if (-not $code) { $code = $_.Exception.SocketErrorCode }
        # An exclusive bind over another program's wildcard listener also fails with "access
        # denied", so a listener decides between "in use" and "reserved".
        $listening = @([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners() | Where-Object { $_.Port -eq $port }).Count -gt 0
        if ($listening) { return 'is already used by another program' }
        if ("$code" -eq 'AccessDenied') { return 'is reserved by Windows (Hyper-V, WSL or Docker)' }
        if ("$code" -eq 'AddressAlreadyInUse') { return 'is already used by another program' }
        return "cannot be used ($code)"
    } finally { $s.Close() }
}

# FreePort returns the first port from $start up that can be bound and is not in $avoid.
function FreePort([int]$start, [int[]]$avoid) {
    for ($p = $start; $p -lt $start + 200; $p++) {
        if ($avoid -contains $p) { continue }
        if (-not (PortProblem $p)) { return $p }
    }
    Fail "no free port found from $start to $($start + 199)"
}

# RememberSettings records the network settings where the next MSI (upgrade, reinstall) reads
# them back (RegistrySearch in cendoryx-server.wxs), so a quiet upgrade keeps them.
$SettingsKey = 'HKLM:\SOFTWARE\Cendoryx\Server'
function RememberSettings {
    if ($env:CENDORYX_SETUP_TEST_ROOT) { return }
    New-Item -Path $SettingsKey -Force | Out-Null
    Set-ItemProperty -Path $SettingsKey -Name DashboardPort -Value "$DashboardPort"
    Set-ItemProperty -Path $SettingsKey -Name AgentPort -Value "$AgentPort"
    Set-ItemProperty -Path $SettingsKey -Name ProxyIp -Value "$ProxyIp"
}
function RememberedProxyIp {
    if ($env:CENDORYX_SETUP_TEST_ROOT -or -not (Test-Path $SettingsKey)) { return '' }
    return [string](Get-ItemProperty -Path $SettingsKey -Name ProxyIp -ErrorAction SilentlyContinue).ProxyIp
}

# CheckPorts runs with the Cendoryx service stopped, so its own ports are free again.
function CheckPorts {
    if ($DashboardPort -eq $AgentPort) { Fail "the dashboard and the devices need different ports (both $DashboardPort)" }
    $problems = @()
    foreach ($p in @(@('dashboard', $DashboardPort), @('device', $AgentPort))) {
        $why = PortProblem $p[1]
        if ($why) { $problems += "$($p[0]) port $($p[1]) $why (free: $(FreePort ($p[1] + 1000) @($DashboardPort, $AgentPort, $PgPort)))" }
    }
    if ($problems.Count -gt 0) {
        Fail ("cannot use the chosen ports: " + ($problems -join '; ') + '. Run the installer again and pick other ports (DASHBOARDPORT/AGENTPORT).')
    }
}
function DoInstall {
    if ((Get-Service $Service -ErrorAction SilentlyContinue) -and (Get-Service $Service).Status -ne 'Stopped') { Stop-Service $Service -Force }
    if ((Get-Service $UpdaterService -ErrorAction SilentlyContinue) -and (Get-Service $UpdaterService).Status -ne 'Stopped') { Stop-Service $UpdaterService -Force }
    Log "ports: dashboard $DashboardPort, devices $AgentPort"
    CheckPorts
    EnsurePostgres
    $pw = AppPassword
    Migrate $pw
    WriteBootstrap $pw $script:BackupRolePassword
    # Persistent basemap directory: created on install and upgrade, readable by the
    # service, kept by uninstall without -Purge, and never part of the MSI or a backup.
    New-Item -ItemType Directory -Force -Path $MapsDir | Out-Null
    SecureMapsDir
    SetMapConf
    SetMapKeyConf
    if ($BasemapPath) { ImportBasemap $BasemapPath }
    else {
        try { MapSearchRoots | Out-Null; InstallBasemapIfNeeded $MapSource }
        catch { Log "warning: the map step failed ($($_.Exception.Message)); continuing without maps" }
    }
    EnsureService
    SecureMapsDir
    SecureFiles
    EnsureFirewall
    EnsureRetentionTask
    EnsureRecoveryTask
    Start-Service $Service
    if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Start-Service $UpdaterService }
    if (-not (WaitReady)) {
        $tail = ''
        $svcLog = Join-Path $Logs 'cendoryx.log'
        if (Test-Path $svcLog) { $tail = (Get-Content $svcLog -Tail 20) -join "`n" }
        Fail ("the server did not become ready on port $DashboardPort`n" + $tail)
    }
    RememberSettings
    Log "Cendoryx is running on port $DashboardPort (devices: port $AgentPort)"
    $script:MapsInstalled = Test-MapPackage $MapsDir
    if (-not $script:MapsInstalled) {
        Log 'WARNING: no map package is installed; the dashboard works without maps. Install one later with C:\Program Files\Cendoryx\Pasang-Peta.cmd (or setup.ps1 -Mode install-basemap -BasemapPath <folder>).'
    }
    PrintSetupCode
}

function DoUninstall {
    if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) {
        Stop-Service $UpdaterService -Force -ErrorAction SilentlyContinue
        Exec 'sc.exe' @('delete', $UpdaterService) | Out-Null
    }
    if (Get-Service $Service -ErrorAction SilentlyContinue) {
        Stop-Service $Service -Force -ErrorAction SilentlyContinue
        Exec 'sc.exe' @('delete', $Service) | Out-Null
    }
    Unregister-ScheduledTask -TaskName $Task -Confirm:$false -ErrorAction SilentlyContinue
    Unregister-ScheduledTask -TaskName $RecoveryTask -Confirm:$false -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $RecoveryDir -Recurse -Force -ErrorAction SilentlyContinue
    Get-NetFirewallRule -DisplayName 'Cendoryx dashboard', 'Cendoryx devices' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
    if (Get-Service $PgService -ErrorAction SilentlyContinue) {
        Stop-Service $PgService -Force -ErrorAction SilentlyContinue
        StopStrayPostgres
        $ErrorActionPreference = 'Continue'; & (Join-Path $PgBin 'pg_ctl.exe') unregister -N $PgService 2>$null | Out-Null; $ErrorActionPreference = 'Stop'
        if (Get-Service $PgService -ErrorAction SilentlyContinue) { & sc.exe delete $PgService | Out-Null }
    }
    if ($Purge) {
        Remove-Item -Recurse -Force $Root -ErrorAction SilentlyContinue
        if (-not $env:CENDORYX_SETUP_TEST_ROOT) { Remove-Item -Recurse -Force 'HKLM:\SOFTWARE\Cendoryx' -ErrorAction SilentlyContinue }
        Write-Output 'Cendoryx and its data were removed'
    } else {
        Log "Cendoryx was removed; the database, $Root and the basemap package in $MapsDir were kept (installing again picks them up)"
    }
}

# NTFS drops a trailing dot or space, answers to 8.3 short names and reads "name:stream" as the
# file itself: any of them can reach a folder that a restore leaves alone, so such an archive is
# refused.
function AssertSafeZipNames([string]$zipPath) {
    Add-Type -AssemblyName System.IO.Compression, System.IO.Compression.FileSystem
    $zf = [IO.Compression.ZipFile]::OpenRead($zipPath)
    try {
        foreach ($entry in $zf.Entries) {
            $segs = @($entry.FullName.Replace('\', '/').Split('/') | Where-Object { $_ -ne '' -and $_ -ne '.' })
            if ($segs -match '[. ]$|:|^[^~]{1,6}~\d{1,6}(\.[^.]{0,3})?$') { Fail "unsafe name in the backup archive: $($entry.FullName)" }
        }
    } finally {
        $zf.Dispose()
    }
}

# A restore replaces the data, not the files that are no part of it: the backup archives, the
# installer logs, and updater-cache, which holds the MSI that Windows Installer repairs the
# installed version from. What an older backup carries under those names is left in the archive.
function RestoreDataDir([string]$dataZip, [string]$unpacked) {
    $keep = 'backups', 'updater-cache', 'updater-logs'
    AssertSafeZipNames $dataZip
    # Unpack before deleting: a damaged archive leaves the data as it was.
    New-Item -ItemType Directory -Force -Path $unpacked, $DataDir | Out-Null
    Expand-Archive -LiteralPath $dataZip -DestinationPath $unpacked -Force
    Get-ChildItem -Force -LiteralPath $DataDir | Where-Object { $_.Name -notin $keep } | Remove-Item -Recurse -Force
    Get-ChildItem -Force -LiteralPath $unpacked | Where-Object { $_.Name -notin $keep } | Copy-Item -Destination $DataDir -Recurse -Force
}

function DoRestore {
    if (-not (Test-Path $Backup)) { Fail 'usage: setup.ps1 -Mode restore -Backup <file.zip>' }
    $stage = Join-Path $env:TEMP ('cdx-restore-' + [guid]::NewGuid().ToString('N'))
    Expand-Archive -Path $Backup -DestinationPath $stage
    foreach ($f in 'db.dump', 'data.zip') { if (-not (Test-Path (Join-Path $stage $f))) { Fail "not a Cendoryx backup: $f missing" } }
    AssertSafeZipNames (Join-Path $stage 'data.zip')  # before anything is changed
    $plainConf = Join-Path $stage 'cendoryx.conf'
    $encConf = Join-Path $stage 'cendoryx.conf.enc'
    if (-not (Test-Path $plainConf)) {
        if (-not (Test-Path $encConf)) { Fail 'not a Cendoryx backup: cendoryx.conf(.enc) missing' }
        $pass = if ($Passphrase) { $Passphrase } else { $env:CENDORYX_BACKUP_PASSPHRASE }
        if (-not $pass) { Fail 'encrypted bootstrap cendoryx.conf.enc requires -Passphrase or CENDORYX_BACKUP_PASSPHRASE' }
        $env:CENDORYX_BACKUP_PASSPHRASE = $pass
        try {
            Exec (Join-Path $App 'cendoryx-admin.exe') @('decrypt-bootstrap', $encConf, $plainConf) | Out-Null
        } finally {
            Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue
        }
    }
    EnsurePostgres
    if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Stop-Service $UpdaterService -Force -ErrorAction SilentlyContinue }
    if (Get-Service $Service -ErrorAction SilentlyContinue) { Stop-Service $Service -Force -ErrorAction SilentlyContinue }
    Copy-Item (Join-Path $stage 'cendoryx.conf') $Conf -Force
    # The devices know the backed-up ports, so those come back; the cluster here may have been
    # created on another port than the one in the backup.
    $script:DashboardPort = ConfPort $Conf '^CENDORYX_LISTEN_ADDR=.*:(\d+)\s*$'
    $script:AgentPort = ConfPort $Conf '^CENDORYX_AGENT_LISTEN_ADDR=.*:(\d+)\s*$'
    SyncBootstrap
    CheckPorts
    if (-not $ProxyIp) { $script:ProxyIp = RememberedProxyIp }
    $pw = AppPassword
    if ((Scalar 'postgres' "SELECT count(*) FROM pg_roles WHERE rolname = 'cendoryx_app'") -ne '1') {
        PsqlPassword 'postgres' $pw "CREATE ROLE cendoryx_app LOGIN PASSWORD :'pw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT;"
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
    RestoreDataDir (Join-Path $stage 'data.zip') (Join-Path $stage 'data')
    Remove-Item -Recurse -Force $stage
    Migrate $pw
    EnsureService
    SecureFiles
    EnsureFirewall
    EnsureRetentionTask
    EnsureRecoveryTask
    Start-Service $Service
    if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Start-Service $UpdaterService }
    if (-not (WaitReady)) { Fail 'the restored server did not become ready' }
    RememberSettings
    Log 'restore complete (map packages are not part of a backup: reinstall the map package on a new server)'
}

# Dot-sourcing (deploy/windows/test/check-unelevated.ps1) loads the functions only.
if ($MyInvocation.InvocationName -eq '.') { return }

try {
    Log "setup.ps1 -Mode $Mode (package $App)"
    switch ($Mode) {
        'install' { DoInstall }
        'install-basemap' {
            if (-not $BasemapPath) {
                $found = $null
                if (Get-Command Find-MapPackage -ErrorAction SilentlyContinue) {
                    $found = Find-MapPackage -Root (MapSearchRoots)
                }
                if (-not $found) { Fail 'no map package given (-BasemapPath) and none found beside the installer' }
                $BasemapPath = $found
                Log "map package found automatically: $found"
            }
            New-Item -ItemType Directory -Force -Path $MapsDir | Out-Null
            ImportBasemap $BasemapPath
            SetMapConf
            SetMapKeyConf
            SecureMapsDir
        }
        'upgrade' { DoPreUpgrade; DoInstall }
        'preupgrade' { DoPreUpgrade }
        'uninstall' { DoUninstall }
        'restore' { DoRestore }
        'backup' { DoBackup 'manual' | Out-Null }
        'start' { DoRollbackStart }
    }
    exit 0
} catch {
    Log ('FAILED: ' + $_.Exception.Message)
    exit 1
}
