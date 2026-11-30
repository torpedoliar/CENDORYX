# Cendoryx License Server setup for Windows Server (pilot plan Task 13).
# Runs under SYSTEM from the MSI, or manually from elevated Windows PowerShell 5.1.
#
#   setup-license-server.ps1 -Mode install [-ProxyIp 10.0.0.2] [-Port 18800]
#   setup-license-server.ps1 -Mode upgrade
#   setup-license-server.ps1 -Mode uninstall [-Purge]
#   setup-license-server.ps1 -Mode restore -Backup C:\path\backup.zip [-Passphrase <pass>]
#   setup-license-server.ps1 -Mode backup
#   setup-license-server.ps1 -Mode start
[CmdletBinding()]
param(
    [ValidateSet('install', 'upgrade', 'preupgrade', 'uninstall', 'restore', 'backup', 'start')][string]$Mode = 'install',
    [string]$ProxyIp = '',
    [int]$Port = 0,
    [string]$Backup = '',
    [string]$Passphrase = '',
    [switch]$Purge
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

$App = Split-Path -Parent $MyInvocation.MyCommand.Path
$Root = Join-Path $env:ProgramData 'CendoryxLicenseServer'
if ($env:CENDORYX_LS_TEST_ROOT) { $Root = $env:CENDORYX_LS_TEST_ROOT }
$Conf = Join-Path $Root 'license-server.conf'
$DataDir = Join-Path $Root 'data'
$PgData = Join-Path $Root 'pgdata'
$Logs = Join-Path $Root 'logs'
$Backups = Join-Path $Root 'backups'
$SuperPw = Join-Path $Root 'pgsuper.pw'
$PgBin = Join-Path $App 'pgsql\bin'

function ConfPort([string]$path, [string]$pattern) {
    if (-not (Test-Path $path)) { return 0 }
    $m = @(Select-String -Path $path -Pattern $pattern)
    if ($m.Count -eq 0) { return 0 }
    return [int]$m[-1].Matches[0].Groups[1].Value
}

if ($Port -le 0) { $Port = ConfPort $Conf '^CENDORYX_CENTRAL_LISTEN_ADDR=.*:(\d+)\s*$' }
if ($Port -le 0) { $Port = 18800 }
$PgPort = ConfPort (Join-Path $PgData 'postgresql.conf') '^\s*port\s*=\s*(\d+)'
if ($PgPort -le 0) { $PgPort = 54330 }
if ($env:CENDORYX_LS_TEST_PGPORT) { $PgPort = [int]$env:CENDORYX_LS_TEST_PGPORT }

$PgService = 'CendoryxLicenseServerPG'
$Service = 'CendoryxLicenseServer'
$UpdaterService = 'CendoryxLicenseUpdater'
$UpdaterConf = Join-Path $Root 'updater.conf'
$UpdaterPort = 18911
$ServiceAccount = 'NT SERVICE\CendoryxLicenseServer'
$Db = 'cendoryx_central'
$DbRole = 'cendoryx_license'

New-Item -ItemType Directory -Force -Path $Root, $Logs | Out-Null
$LogFile = Join-Path $Logs 'setup.log'
function Log([string]$m) {
    $line = '{0} {1}' -f (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ'), $m
    Add-Content -Path $LogFile -Value $line
    [Console]::Out.WriteLine($line)
}
function Fail([string]$m) { Log ('ERROR ' + $m); throw $m }

function RandomString([int]$bytes) {
    $b = New-Object byte[] $bytes
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
    return [Convert]::ToBase64String($b)
}
function RandomPassword { return ((RandomString 32) -replace '[+/=]', '').Substring(0, 32) }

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

function ImagePath([int]$processId) {
    if (-not ('CdxLsProc' -as [type])) {
        Add-Type -TypeDefinition @'
using System; using System.Runtime.InteropServices; using System.Text;
public static class CdxLsProc {
    [DllImport("kernel32.dll", SetLastError = true)] static extern IntPtr OpenProcess(uint access, bool inherit, int pid);
    [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)] static extern bool QueryFullProcessImageName(IntPtr h, int flags, StringBuilder name, ref int size);
    [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr h);
    public static string ImagePath(int pid) {
        IntPtr h = OpenProcess(0x1000, false, pid);
        if (h == IntPtr.Zero) return null;
        try { var sb = new StringBuilder(1024); int n = sb.Capacity; return QueryFullProcessImageName(h, 0, sb, ref n) ? sb.ToString() : null; }
        finally { CloseHandle(h); }
    }
}
'@
    }
    return [CdxLsProc]::ImagePath($processId)
}

function PackagePostgres {
    $pgExe = Join-Path $PgBin 'postgres.exe'
    $all = @(Get-CimInstance Win32_Process -Filter "Name='postgres.exe'")
    $alive = @{}
    Get-Process | ForEach-Object { $alive[$_.Id] = $true }
    foreach ($p in $all) {
        $path = ImagePath ([int]$p.ProcessId)
        if (-not $path) { $path = $p.ExecutablePath }
        $parentGone = -not $alive.ContainsKey([int]$p.ParentProcessId)
        if ($path -eq $pgExe -or ($path -like '*\Config.Msi\*' -and $parentGone)) {
            $forked = ([string]$p.CommandLine -match '--fork') -or [string]::IsNullOrEmpty([string]$p.CommandLine)
            [pscustomobject]@{ Id = [int]$p.ProcessId; Orphan = ($forked -and $parentGone) -or ($path -like '*\Config.Msi\*') }
        }
    }
}

function StopStrayPostgres {
    for ($i = 0; $i -lt 20; $i++) {
        $left = @(PackagePostgres)
        if ($left.Count -eq 0) { return }
        $kill = @(if ($i -ge 10) { $left } else { $left | Where-Object { $_.Orphan } })
        if ($kill.Count -gt 0) {
            foreach ($k in $kill) {
                try { Stop-Process -Id $k.Id -Force -ErrorAction Stop } catch {}
            }
        }
        Start-Sleep -Seconds 1
    }
}

function PortProblem([int]$p) {
    if ($p -lt 1 -or $p -gt 65535) { return 'must be 1..65535' }
    if (@([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners() | Where-Object { $_.Port -eq $p }).Count -gt 0) {
        return 'is already used by another program'
    }
    $s = New-Object Net.Sockets.Socket([Net.Sockets.AddressFamily]::InterNetwork, [Net.Sockets.SocketType]::Stream, [Net.Sockets.ProtocolType]::Tcp)
    try {
        $s.ExclusiveAddressUse = $true
        $s.Bind((New-Object Net.IPEndPoint([Net.IPAddress]::Any, $p)))
        return $null
    } catch {
        $code = $_.Exception.InnerException.SocketErrorCode
        if (-not $code) { $code = $_.Exception.SocketErrorCode }
        if ("$code" -eq 'AccessDenied') { return 'is reserved by Windows (Hyper-V, WSL or Docker)' }
        if ("$code" -eq 'AddressAlreadyInUse') { return 'is already used by another program' }
        return "cannot be used ($code)"
    } finally { $s.Close() }
}

function FreePort([int]$start, [int[]]$avoid) {
    for ($p = $start; $p -lt $start + 400; $p++) {
        if ($avoid -contains $p) { continue }
        if (-not (PortProblem $p)) { return $p }
    }
    Fail "no free port found from $start"
}

function CheckPorts {
    $why = PortProblem $Port
    if ($why) {
        $free = FreePort ($Port + 100) @($PgPort)
        Fail "License Server port $Port $why (free: $free). Run the installer again with PORT=$free."
    }
}

function InitCluster {
    if (-not (Test-Path (Join-Path $PgBin 'postgres.exe'))) { Fail "the package has no PostgreSQL under $PgBin" }
    if (-not (Test-Path (Join-Path $PgData 'PG_VERSION'))) {
        Log 'initialising License Server PostgreSQL cluster'
        New-Item -ItemType Directory -Force -Path $PgData | Out-Null
        Set-Content -Path $SuperPw -Value (RandomPassword) -NoNewline -Encoding ASCII
        Restrict $SuperPw @()
        $pwFile = Join-Path $env:TEMP ('cdx-ls-pw-' + [guid]::NewGuid().ToString('N'))
        Set-Content -Path $pwFile -Value (SuperPassword) -NoNewline -Encoding ASCII
        try { Exec (Join-Path $PgBin 'initdb.exe') @('-D', $PgData, '-U', 'postgres', '-E', 'UTF8', '--locale=C', '-A', 'scram-sha-256', "--pwfile=$pwFile") | Out-Null }
        finally { Remove-Item $pwFile -Force -ErrorAction SilentlyContinue }
        if (PortProblem $PgPort) {
            $script:PgPort = FreePort ($PgPort + 1) @($Port)
        }
        Add-Content -Path (Join-Path $PgData 'postgresql.conf') -Value "`nlisten_addresses = '127.0.0.1'`nport = $PgPort`n"
    }
    Exec 'icacls.exe' @($PgData, '/grant', '*S-1-5-20:(OI)(CI)M') | Out-Null
}

function EnsurePostgres {
    InitCluster
    $svc = Get-Service $PgService -ErrorAction SilentlyContinue
    if (-not $svc -or $svc.Status -ne 'Running') { StopStrayPostgres }
    if (-not (Get-Service $PgService -ErrorAction SilentlyContinue)) {
        Log 'registering License Server PostgreSQL service'
        Exec (Join-Path $PgBin 'pg_ctl.exe') @('register', '-N', $PgService, '-D', $PgData, '-S', 'auto', '-w') | Out-Null
    }
    if ((Get-Service $PgService).Status -ne 'Running') { Start-Service $PgService }
    WaitPostgres
}

function AppPassword {
    if (Test-Path $Conf) {
        $m = Select-String -Path $Conf -Pattern "^CENDORYX_CENTRAL_DATABASE_URL=postgres://${DbRole}:([^@]*)@"
        if ($m) { return $m.Matches[0].Groups[1].Value }
    }
    return RandomPassword
}

function Migrate([string]$appPw) {
    Log 'applying License Server database migrations'
    if ((Scalar 'postgres' "SELECT count(*) FROM pg_database WHERE datname = '$Db'") -ne '1') { Psql 'postgres' @('-c', "CREATE DATABASE $Db") | Out-Null }
    Psql $Db @('-c', 'CREATE SCHEMA IF NOT EXISTS cendoryx_deploy', '-c', 'CREATE TABLE IF NOT EXISTS cendoryx_deploy.applied_migration (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())', '-c', 'REVOKE ALL ON SCHEMA cendoryx_deploy FROM PUBLIC') | Out-Null
    $applied = @(Psql $Db @('-tAc', 'SELECT name FROM cendoryx_deploy.applied_migration') | ForEach-Object { "$_".Trim() })
    $n = 0
    foreach ($f in (Get-ChildItem (Join-Path $App 'migrations-central') -Filter '*.sql' | Sort-Object Name)) {
        if ($applied -contains $f.Name) { continue }
        Psql $Db @('-1', '-f', $f.FullName, '-c', "INSERT INTO cendoryx_deploy.applied_migration (name) VALUES ('$($f.Name)')") | Out-Null
        $n++
    }
    Log "migrations applied: $n"
    $exists = Scalar 'postgres' "SELECT count(*) FROM pg_roles WHERE rolname = '$DbRole'"
    if ($exists -ne '1') { Psql 'postgres' @('-c', "CREATE ROLE $DbRole LOGIN PASSWORD '$appPw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT") | Out-Null }
    Psql $Db @('-f', (Join-Path $App 'license-server-role.sql')) | Out-Null
    Psql 'postgres' @('-c', "ALTER ROLE $DbRole PASSWORD '$appPw'") | Out-Null
}

function SetConfLine([string]$key, [string]$value) {
    $lines = [IO.File]::ReadAllLines($Conf)
    $want = "$key=$value"
    $changed = $false
    for ($i = 0; $i -lt $lines.Count; $i++) {
        if ($lines[$i].StartsWith("$key=") -and $lines[$i] -ne $want) { $lines[$i] = $want; $changed = $true }
    }
    if ($changed) { [IO.File]::WriteAllText($Conf, ($lines -join "`r`n") + "`r`n", (New-Object Text.UTF8Encoding $false)) }
    return $changed
}

function SyncBootstrap {
    $url = (Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_DATABASE_URL=(.*)$').Matches[0].Groups[1].Value
    $newUrl = $url -replace '@127\.0\.0\.1:\d+/', "@127.0.0.1:$PgPort/"
    if (SetConfLine 'CENDORYX_CENTRAL_DATABASE_URL' $newUrl) { Log "bootstrap file: database port is now $PgPort" }
    if (SetConfLine 'CENDORYX_CENTRAL_LISTEN_ADDR' "0.0.0.0:$Port") { Log "bootstrap file: port is now $Port" }
    EnsureUpdaterConfig
}

function EnsureUpdaterConfig {
    if (-not (Test-Path (Join-Path $App 'cendoryx-updater.exe'))) { return }
    $tok = ''
    $m = Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_UPDATER_TOKEN=(.+)$' -ErrorAction SilentlyContinue
    if ($m) { $tok = $m.Matches[0].Groups[1].Value.Trim() }
    if (-not $tok) {
        $tok = RandomPassword
        Add-Content -Path $Conf -Value ("CENDORYX_CENTRAL_UPDATER_URL=http://127.0.0.1:$UpdaterPort`r`nCENDORYX_CENTRAL_UPDATER_TOKEN=$tok") -Encoding ASCII
    }
    $spw = if (Test-Path $SuperPw) { SuperPassword } else { '' }
    $ulines = @(
        "CENDORYX_UPDATER_PRODUCT=cendoryx-license-server",
        "CENDORYX_UPDATER_LISTEN_ADDR=127.0.0.1:$UpdaterPort",
        "CENDORYX_UPDATER_TOKEN=$tok",
        "CENDORYX_UPDATER_MODE=native",
        "CENDORYX_UPDATER_DATA_DIR=$DataDir",
        "CENDORYX_UPDATER_BIN_DIR=$App",
        "CENDORYX_UPDATER_MIGRATIONS_DIR=$(Join-Path $App 'migrations-central')",
        "CENDORYX_UPDATER_APP_ROLE_SQL=$(Join-Path $App 'license-server-role.sql')",
        "CENDORYX_UPDATER_PG_BIN_DIR=$PgBin",
        "CENDORYX_UPDATER_DATABASE_URL=postgres://postgres:${spw}@127.0.0.1:${PgPort}/${Db}?sslmode=disable",
        "CENDORYX_UPDATER_TARGET_SERVICE=$Service",
        "CENDORYX_UPDATER_READY_URL=http://127.0.0.1:$Port/readyz",
        "CENDORYX_UPDATER_VERSION_URL=http://127.0.0.1:$Port/v1/version"
    )
    [IO.File]::WriteAllText($UpdaterConf, ($ulines -join "`r`n") + "`r`n", (New-Object Text.UTF8Encoding $false))
}

function WriteBootstrap([string]$appPw) {
    if (Test-Path $Conf) { Log "keeping existing bootstrap file $Conf"; SyncBootstrap; return }
    Log "writing bootstrap file $Conf"
    $lines = @(
        "# Written once by Cendoryx License Server installer on $((Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')).",
        "CENDORYX_CENTRAL_DATABASE_URL=postgres://${DbRole}:${appPw}@127.0.0.1:${PgPort}/${Db}?sslmode=disable",
        "CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:${Port}",
        "CENDORYX_CENTRAL_DATA_DIR=$DataDir",
        "CENDORYX_CENTRAL_MASTER_KEY=$(RandomString 32)"
    )
    [IO.File]::WriteAllText($Conf, ($lines -join "`r`n") + "`r`n", (New-Object Text.UTF8Encoding $false))
    EnsureUpdaterConfig
}

function SecureFiles {
    New-Item -ItemType Directory -Force -Path $DataDir, $Backups, (Join-Path $DataDir 'releases') | Out-Null
    Restrict $Root @()
    Exec 'icacls.exe' @($Root, '/grant', ($ServiceAccount + ':(RX)')) | Out-Null
    Exec 'icacls.exe' @($Conf, '/grant', ($ServiceAccount + ':(R)')) | Out-Null
    Exec 'icacls.exe' @($DataDir, '/grant', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($Logs, '/grant', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($PgData, '/grant', '*S-1-5-20:(OI)(CI)M') | Out-Null
    Exec 'icacls.exe' @($Backups, '/inheritance:r', '/grant:r', '*S-1-5-18:(OI)(CI)F', '/grant:r', '*S-1-5-32-544:(OI)(CI)F', '/grant:r', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($SuperPw, '/inheritance:r', '/grant:r', '*S-1-5-18:F', '/grant:r', '*S-1-5-32-544:F') | Out-Null
    if (Test-Path $UpdaterConf) {
        Exec 'icacls.exe' @($UpdaterConf, '/inheritance:r', '/grant:r', '*S-1-5-18:F', '/grant:r', '*S-1-5-32-544:F') | Out-Null
    }
}

function ScBinPath {
    $exe = Join-Path $App 'cendoryx-license-server.exe'
    return '"\"{0}\" -config \"{1}\""' -f $exe, $Conf
}

function Invoke-ScExe([string]$commandLine) {
    $out = Join-Path $env:TEMP ('cdx-ls-sc-' + [guid]::NewGuid().ToString('N') + '.txt')
    $p = Start-Process -FilePath (Join-Path $env:windir 'System32\sc.exe') -ArgumentList $commandLine -NoNewWindow -Wait -PassThru -RedirectStandardOutput $out
    $text = (Get-Content -Raw $out -ErrorAction SilentlyContinue)
    Remove-Item $out -Force -ErrorAction SilentlyContinue
    if ($p.ExitCode -ne 0) { Fail ("sc.exe {0} failed ({1}): {2}" -f $commandLine, $p.ExitCode, $text) }
}

function EnsureService {
    $bin = ScBinPath
    if (-not (Get-Service $Service -ErrorAction SilentlyContinue)) {
        Log 'registering CendoryxLicenseServer service'
        Invoke-ScExe ('create {0} binPath= {1} start= delayed-auto obj= "{2}" depend= {3} DisplayName= "Cendoryx License Server"' -f $Service, $bin, $ServiceAccount, $PgService)
        Invoke-ScExe ('description {0} "Cendoryx central license authority server."' -f $Service)
        Invoke-ScExe ('failure {0} reset= 86400 actions= restart/5000/restart/10000/restart/30000' -f $Service)
    } else {
        Invoke-ScExe ('config {0} binPath= {1}' -f $Service, $bin)
    }
    $updExe = Join-Path $App 'cendoryx-updater.exe'
    if (Test-Path $updExe) {
        $updBin = '"\"{0}\" -config \"{1}\""' -f $updExe, $UpdaterConf
        if (-not (Get-Service $UpdaterService -ErrorAction SilentlyContinue)) {
            Log 'registering CendoryxLicenseUpdater service'
            Invoke-ScExe ('create {0} binPath= {1} start= delayed-auto depend= {2} DisplayName= "Cendoryx License Server Updater"' -f $UpdaterService, $updBin, $PgService)
            Invoke-ScExe ('description {0} "Cendoryx License Server transactional updater service."' -f $UpdaterService)
            Invoke-ScExe ('failure {0} reset= 86400 actions= restart/5000/restart/10000/restart/30000' -f $UpdaterService)
        } else {
            Invoke-ScExe ('config {0} binPath= {1}' -f $UpdaterService, $updBin)
        }
    }
}

function EnsureFirewall {
    Get-NetFirewallRule -DisplayName 'Cendoryx License Server' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
    if ($ProxyIp) {
        New-NetFirewallRule -DisplayName 'Cendoryx License Server' -Direction Inbound -Protocol TCP -LocalPort $Port -RemoteAddress $ProxyIp -Action Allow | Out-Null
        Log "firewall: port $Port allowed from $ProxyIp only"
    } else {
        New-NetFirewallRule -DisplayName 'Cendoryx License Server' -Direction Inbound -Protocol TCP -LocalPort $Port -RemoteAddress LocalSubnet -Action Allow | Out-Null
        Log "warning: port $Port open to LocalSubnet; pass -ProxyIp to restrict"
    }
}

function WaitReady {
    $p = $Port
    if (Test-Path $Conf) {
        $m = Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_LISTEN_ADDR=.*:(\d+)$'
        if ($m) { $p = [int]$m.Matches[0].Groups[1].Value }
    }
    for ($i = 0; $i -lt 60; $i++) {
        try {
            $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$p/readyz"
            if ($r.StatusCode -eq 200) { return $true }
        } catch {}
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
    if ((Get-Service $UpdaterService -ErrorAction SilentlyContinue) -and (Get-Service $UpdaterService).Status -ne 'Running') { Start-Service $UpdaterService }
}

function DoBackup([string]$label) {
    New-Item -ItemType Directory -Force -Path $Backups | Out-Null
    $ts = (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmssZ')
    $stage = Join-Path $env:TEMP ('cdx-ls-bk-' + $ts)
    New-Item -ItemType Directory -Force -Path $stage | Out-Null
    try {
        $env:PGPASSWORD = SuperPassword
        Exec (Join-Path $PgBin 'pg_dump.exe') @('-h', '127.0.0.1', '-p', "$PgPort", '-U', 'postgres', '-Fc', '-d', $Db, '-f', (Join-Path $stage 'db.dump')) | Out-Null
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        Copy-Item $Conf (Join-Path $stage 'license-server.conf')
        if (Get-ChildItem -Force -Path $DataDir -ErrorAction SilentlyContinue) {
            Compress-Archive -Path (Join-Path $DataDir '*') -DestinationPath (Join-Path $stage 'data.zip') -Force
        } else {
            Add-Type -AssemblyName System.IO.Compression.FileSystem
            [IO.Compression.ZipFile]::Open((Join-Path $stage 'data.zip'), [IO.Compression.ZipArchiveMode]::Create).Dispose()
        }
        $out = Join-Path $Backups ("cendoryx-license-$label-$ts.zip")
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
    # The code is a credential: name the restricted file, never copy the value into the log.
    if (Test-Path $f) { Log "SETUP REQUIRED: read the License Server one-time code from $f" }
}

function DoPreUpgrade {
    if (-not (Get-Service $Service -ErrorAction SilentlyContinue)) { return }
    if ((Test-Path $Conf) -and (Test-Path $SuperPw)) {
        StartAll
        DoBackup 'pre-upgrade' | Out-Null
    }
    if ((Get-Service $UpdaterService -ErrorAction SilentlyContinue) -and (Get-Service $UpdaterService).Status -ne 'Stopped') { Stop-Service $UpdaterService -Force }
    if ((Get-Service $Service).Status -ne 'Stopped') { Stop-Service $Service -Force }
    if ((Get-Service $PgService -ErrorAction SilentlyContinue) -and (Get-Service $PgService).Status -ne 'Stopped') { Stop-Service $PgService -Force }
    StopStrayPostgres
}

$SettingsKey = 'HKLM:\SOFTWARE\Cendoryx\LicenseServer'
function RememberSettings {
    if ($env:CENDORYX_LS_TEST_ROOT) { return }
    New-Item -Path $SettingsKey -Force | Out-Null
    Set-ItemProperty -Path $SettingsKey -Name Port -Value "$Port"
    Set-ItemProperty -Path $SettingsKey -Name ProxyIp -Value "$ProxyIp"
}
function RememberedProxyIp {
    if ($env:CENDORYX_LS_TEST_ROOT -or -not (Test-Path $SettingsKey)) { return '' }
    return [string](Get-ItemProperty -Path $SettingsKey -Name ProxyIp -ErrorAction SilentlyContinue).ProxyIp
}

function DoInstall {
    if ((Get-Service $Service -ErrorAction SilentlyContinue) -and (Get-Service $Service).Status -ne 'Stopped') { Stop-Service $Service -Force }
    if ((Get-Service $UpdaterService -ErrorAction SilentlyContinue) -and (Get-Service $UpdaterService).Status -ne 'Stopped') { Stop-Service $UpdaterService -Force }
    Log "License Server port $Port"
    CheckPorts
    EnsurePostgres
    $pw = AppPassword
    Migrate $pw
    WriteBootstrap $pw
    EnsureService
    SecureFiles
    EnsureFirewall
    Start-Service $Service
    if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Start-Service $UpdaterService }
    if (-not (WaitReady)) { Fail "License Server did not become ready on port $Port" }
    RememberSettings
    Log "Cendoryx License Server is running on port $Port"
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
    Get-NetFirewallRule -DisplayName 'Cendoryx License Server' -ErrorAction SilentlyContinue | Remove-NetFirewallRule
    if (Get-Service $PgService -ErrorAction SilentlyContinue) {
        Stop-Service $PgService -Force -ErrorAction SilentlyContinue
        StopStrayPostgres
        $ErrorActionPreference = 'Continue'; & (Join-Path $PgBin 'pg_ctl.exe') unregister -N $PgService 2>$null | Out-Null; $ErrorActionPreference = 'Stop'
        if (Get-Service $PgService -ErrorAction SilentlyContinue) { & sc.exe delete $PgService | Out-Null }
    }
    if ($Purge) {
        Remove-Item -Recurse -Force $Root -ErrorAction SilentlyContinue
        if (-not $env:CENDORYX_LS_TEST_ROOT) { Remove-Item -Recurse -Force 'HKLM:\SOFTWARE\Cendoryx\LicenseServer' -ErrorAction SilentlyContinue }
        Write-Output 'Cendoryx License Server and its data were removed'
    } else {
        Log "Cendoryx License Server was removed; database and $Root were kept"
    }
}

function DoRestore {
    if (-not (Test-Path $Backup)) { Fail 'usage: setup-license-server.ps1 -Mode restore -Backup <file.zip>' }
    $stage = Join-Path $env:TEMP ('cdx-ls-restore-' + [guid]::NewGuid().ToString('N'))
    Expand-Archive -Path $Backup -DestinationPath $stage
    if (-not (Test-Path (Join-Path $stage 'db.dump'))) { Fail 'not a License Server backup: db.dump missing' }
    $plainConf = Join-Path $stage 'license-server.conf'
    $encConf = Join-Path $stage 'license-server.conf.enc'
    if (-not (Test-Path $plainConf)) {
        if (-not (Test-Path $encConf)) { Fail 'not a License Server backup: license-server.conf(.enc) missing' }
        $pass = if ($Passphrase) { $Passphrase } else { $env:CENDORYX_BACKUP_PASSPHRASE }
        if (-not $pass) { Fail 'encrypted bootstrap requires -Passphrase or CENDORYX_BACKUP_PASSPHRASE' }
        $env:CENDORYX_BACKUP_PASSPHRASE = $pass
        try {
            Exec (Join-Path $App 'cendoryx-license-server.exe') @('decrypt-bootstrap', $encConf, $plainConf) | Out-Null
        } finally { Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue }
    }
    EnsurePostgres
    if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Stop-Service $UpdaterService -Force -ErrorAction SilentlyContinue }
    if (Get-Service $Service -ErrorAction SilentlyContinue) { Stop-Service $Service -Force -ErrorAction SilentlyContinue }
    Copy-Item $plainConf $Conf -Force
    $script:Port = ConfPort $Conf '^CENDORYX_CENTRAL_LISTEN_ADDR=.*:(\d+)\s*$'
    if ($script:Port -le 0) { $script:Port = 18800 }
    SyncBootstrap
    CheckPorts
    if (-not $ProxyIp) { $script:ProxyIp = RememberedProxyIp }
    $pw = AppPassword
    if ((Scalar 'postgres' "SELECT count(*) FROM pg_roles WHERE rolname = '$DbRole'") -ne '1') {
        Psql 'postgres' @('-c', "CREATE ROLE $DbRole LOGIN PASSWORD '$pw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT") | Out-Null
    }
    Log 'restoring database'
    Psql 'postgres' @('-c', "DROP DATABASE IF EXISTS $Db WITH (FORCE)", '-c', "CREATE DATABASE $Db") | Out-Null
    $env:PGPASSWORD = SuperPassword
    $prevEap = $ErrorActionPreference; $ErrorActionPreference = 'Continue'
    try {
        & (Join-Path $PgBin 'pg_restore.exe') -h 127.0.0.1 -p $PgPort -U postgres --no-owner --role=postgres -d $Db (Join-Path $stage 'db.dump') 2>&1 | Out-Null
    } finally {
        $ErrorActionPreference = $prevEap
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
    }
    if (Test-Path (Join-Path $stage 'data.zip')) {
        if (Test-Path $DataDir) { Remove-Item -Recurse -Force $DataDir }
        New-Item -ItemType Directory -Force -Path $DataDir | Out-Null
        Expand-Archive -Path (Join-Path $stage 'data.zip') -DestinationPath $DataDir -Force
    }
    Remove-Item -Recurse -Force $stage
    Migrate $pw
    EnsureService
    SecureFiles
    EnsureFirewall
    Start-Service $Service
    if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Start-Service $UpdaterService }
    if (-not (WaitReady)) { Fail 'restored License Server did not become ready' }
    RememberSettings
    Log 'restore complete'
}

if ($MyInvocation.InvocationName -eq '.') { return }

try {
    Log "setup-license-server.ps1 -Mode $Mode (package $App)"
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
