# Cendoryx License Server setup for Windows Server (pilot plan Task 13).
# Runs under SYSTEM from the MSI, or manually from elevated Windows PowerShell 5.1.
#
#   setup-license-server.ps1 -Mode install [-ProxyIp 10.0.0.2] [-Port 18800]
#   setup-license-server.ps1 -Mode upgrade
#   setup-license-server.ps1 -Mode uninstall [-Purge]
#   setup-license-server.ps1 -Mode restore -Backup C:\path\backup.zip [-PassphraseFile C:\path\pass.txt | -PassphraseStdin] [-RecoveryPack C:\path\recovery.json -RecoveryPassphraseFile C:\path\rec.txt | -RecoveryPassphraseStdin] [-UseLocalConf] [-RejectLegacyPlaintext]
#   setup-license-server.ps1 -Mode backup [-PassphraseFile C:\path\pass.txt | -PassphraseStdin]
#   setup-license-server.ps1 -Mode start
[CmdletBinding()]
param(
    [ValidateSet('install', 'upgrade', 'preupgrade', 'uninstall', 'restore', 'backup', 'start')][string]$Mode = 'install',
    [string]$ProxyIp = '',
    [int]$Port = 0,
    [string]$Backup = '',
    [string]$Passphrase = '',
    [string]$PassphraseFile = '',
    [switch]$PassphraseStdin,
    [string]$RecoveryPack = '',
    [string]$RecoveryPassphrase = '',
    [string]$RecoveryPassphraseFile = '',
    [switch]$RecoveryPassphraseStdin,
    [switch]$UseLocalConf,
    [switch]$RejectLegacyPlaintext,
    [switch]$NonInteractive,
    [switch]$Purge
)
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

Add-Type -AssemblyName System.IO.Compression -ErrorAction SilentlyContinue
Add-Type -AssemblyName System.IO.Compression.FileSystem -ErrorAction SilentlyContinue

$App = Split-Path -Parent $MyInvocation.MyCommand.Path
$Root = Join-Path $env:ProgramData 'CendoryxLicenseServer'
if ($env:CENDORYX_LS_TEST_ROOT) { $Root = $env:CENDORYX_LS_TEST_ROOT }
$Conf = Join-Path $Root 'license-server.conf'
$DataDir = Join-Path $Root 'data'
$PgData = Join-Path $Root 'pgdata'
$Logs = Join-Path $Root 'logs'
$Backups = Join-Path $Root 'backups'
$Snapshots = Join-Path $Root 'snapshots'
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
$RecoveryTask = 'Cendoryx license update recovery'
$RecoveryDir = Join-Path $Root 'recovery'
$StateDir = Join-Path $Root 'updater-state'
$UpgradeCode = '{8E7B4D0F-6A9C-4C55-9E21-3F1C2B8E6A0D}'

New-Item -ItemType Directory -Force -Path $Root, $Logs | Out-Null
$LogFile = Join-Path $Logs 'setup.log'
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
    if ($Passphrase) { $s = $s.Replace($Passphrase, '***') }
    if ($RecoveryPassphrase) { $s = $s.Replace($RecoveryPassphrase, '***') }
    if ($env:CENDORYX_BACKUP_PASSPHRASE) { $s = $s.Replace($env:CENDORYX_BACKUP_PASSPHRASE, '***') }
    if ($env:CENDORYX_RECOVERY_PASSPHRASE) { $s = $s.Replace($env:CENDORYX_RECOVERY_PASSPHRASE, '***') }
    return $s
}
function Log([string]$m) {
    $line = '{0} {1}' -f (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ'), (SanitizeLog $m)
    Add-Content -Path $LogFile -Value $line
    [Console]::Out.WriteLine($line)
}
function Fail([string]$m) { Log ('ERROR ' + $m); throw (SanitizeLog $m) }

function RejectArgvPassphrase {
    if ($PSBoundParameters.ContainsKey('Passphrase') -or $Passphrase) {
        $script:Passphrase = ''
        Fail '-Passphrase on the command line is rejected; use -PassphraseFile, -PassphraseStdin, or CENDORYX_BACKUP_PASSPHRASE'
    }
    if ($PSBoundParameters.ContainsKey('RecoveryPassphrase') -or $RecoveryPassphrase) {
        $script:RecoveryPassphrase = ''
        Fail '-RecoveryPassphrase on the command line is rejected; use -RecoveryPassphraseFile, -RecoveryPassphraseStdin, or CENDORYX_RECOVERY_PASSPHRASE'
    }
}

function RandomString([int]$bytes) {
    $b = New-Object byte[] $bytes
    [Security.Cryptography.RandomNumberGenerator]::Create().GetBytes($b)
    return [Convert]::ToBase64String($b)
}
function RandomPassword { return ((RandomString 32) -replace '[+/=]', '').Substring(0, 32) }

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
    $inh = if (Test-Path -LiteralPath $path -PathType Container) { '(OI)(CI)' } else { '' }
    Exec 'icacls.exe' @($path, '/inheritance:r', '/grant:r', "*S-1-5-18:${inh}F", '/grant:r', "*S-1-5-32-544:${inh}F") | Out-Null
    foreach ($a in $extraModify) { Exec 'icacls.exe' @($path, '/grant:r', ($a + ":${inh}M")) | Out-Null }
}

function NewStrictStage([string]$prefix) {
    $stage = Join-Path $env:TEMP ($prefix + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Force -Path $stage | Out-Null
    Restrict $stage @()
    return $stage
}

function IsInteractiveSession {
    if ($NonInteractive) { return $false }
    if (-not [Environment]::UserInteractive) { return $false }
    try {
        if ([Console]::IsInputRedirected) { return $false }
    } catch {}
    return $true
}

function ReadSecureLine([string]$prompt) {
    $sec = Read-Host -Prompt $prompt -AsSecureString
    $ptr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($sec)
    try { return [Runtime.InteropServices.Marshal]::PtrToStringAuto($ptr) }
    finally {
        [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($ptr)
        $sec.Dispose()
    }
}

function AssertStrictPassphraseFileAcl([string]$path, [string]$flagName) {
    $acl = Get-Acl -LiteralPath $path
    foreach ($rule in $acl.Access) {
        if ($rule.AccessControlType -ne [Security.AccessControl.AccessControlType]::Allow) { continue }
        $id = $rule.IdentityReference.Value
        if ($id -match '^(BUILTIN\\Users|Everyone|NT AUTHORITY\\Authenticated Users)$') {
            Fail "$flagName ACL is too open ($id allowed); restrict to Administrators/SYSTEM/owner only"
        }
    }
}

function ResolveSecretPassphrase([string]$purpose, [string]$flagPrefix, [string]$filePath, [bool]$useStdin, [string]$envName, [bool]$confirm, [string]$missingMsg) {
    RejectArgvPassphrase
    if ($filePath -and $useStdin) {
        Fail "specify at most one of ${flagPrefix}File or ${flagPrefix}Stdin"
    }
    $pass = ''
    try {
        if ($filePath) {
            if (-not (Test-Path -LiteralPath $filePath -PathType Leaf)) { Fail "${flagPrefix}File not found" }
            $item = Get-Item -LiteralPath $filePath -Force
            if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) {
                Fail "${flagPrefix}File must not be a symlink or reparse point"
            }
            AssertStrictPassphraseFileAcl $filePath "${flagPrefix}File"
            $pass = ([IO.File]::ReadAllText($filePath)).TrimEnd("`r", "`n")
        } elseif ($useStdin) {
            $line = [Console]::In.ReadLine()
            if ($null -ne $line) { $pass = $line.TrimEnd("`r", "`n") }
        } else {
            $envVal = [Environment]::GetEnvironmentVariable($envName, 'Process')
            if ($envVal) {
                $pass = $envVal
            } elseif (IsInteractiveSession) {
                if ($confirm) {
                    $p1 = ReadSecureLine "Passphrase ($purpose, min 12 chars)"
                    $p2 = ReadSecureLine 'Confirm passphrase'
                    if ($p1 -ne $p2) { Fail 'passphrases do not match' }
                    $pass = $p1
                } else {
                    $pass = ReadSecureLine "Passphrase ($purpose)"
                }
            }
        }
    } finally {
        [Environment]::SetEnvironmentVariable($envName, $null, 'Process')
    }

    if ($confirm) {
        $trimmed = if ($pass) { $pass.Trim() } else { '' }
        if ($trimmed.Length -lt 12) {
            Fail $missingMsg
        }
        return $trimmed
    }
    if (-not $pass) {
        Fail $missingMsg
    }
    return $pass
}

function ResolvePassphrase([string]$purpose, [bool]$confirm) {
    $msg = if ($confirm) {
        'backup passphrase must be at least 12 characters (use -PassphraseFile, -PassphraseStdin, or CENDORYX_BACKUP_PASSPHRASE)'
    } else {
        'encrypted bootstrap requires -PassphraseFile, -PassphraseStdin, or CENDORYX_BACKUP_PASSPHRASE'
    }
    return ResolveSecretPassphrase $purpose '-Passphrase' $PassphraseFile ([bool]$PassphraseStdin) 'CENDORYX_BACKUP_PASSPHRASE' $confirm $msg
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
        $ok = $false
        try {
            $prev = $ErrorActionPreference
            $ErrorActionPreference = 'Continue'
            & (Join-Path $PgBin 'pg_isready.exe') -h 127.0.0.1 -p $PgPort -U postgres -q 2>$null
            $ok = ($LASTEXITCODE -eq 0)
            $ErrorActionPreference = $prev
        } finally {
            Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        }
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
        try {
            Restrict $pwFile @()
            Exec (Join-Path $PgBin 'initdb.exe') @('-D', $PgData, '-U', 'postgres', '-E', 'UTF8', '--locale=C', '-A', 'scram-sha-256', "--pwfile=$pwFile") | Out-Null
        } finally { Remove-Item $pwFile -Force -ErrorAction SilentlyContinue }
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
    if ($exists -ne '1') { PsqlPassword 'postgres' $appPw "CREATE ROLE $DbRole LOGIN PASSWORD :'pw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT;" }
    Psql $Db @('-f', (Join-Path $App 'license-server-role.sql')) | Out-Null
    PsqlPassword 'postgres' $appPw "ALTER ROLE $DbRole PASSWORD :'pw';"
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
    if (SetConfLine 'CENDORYX_CENTRAL_DATA_DIR' $DataDir) { Log "bootstrap file: data directory is now $DataDir" }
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
        "CENDORYX_UPDATER_VERSION_URL=http://127.0.0.1:$Port/v1/version",
        # Must equal $StateDir: the MSI lock action and the boot recovery task use that folder.
        "CENDORYX_UPDATER_STATE_DIR=$StateDir"
    )
    [IO.File]::WriteAllText($UpdaterConf, ($ulines -join "`r`n") + "`r`n", (New-Object Text.UTF8Encoding $false))
}

function FormatBootstrapText([string]$appPw) {
    $lines = @(
        "# Written once by Cendoryx License Server installer on $((Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')).",
        "CENDORYX_CENTRAL_DATABASE_URL=postgres://${DbRole}:${appPw}@127.0.0.1:${PgPort}/${Db}?sslmode=disable",
        "CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:${Port}",
        "CENDORYX_CENTRAL_DATA_DIR=$DataDir",
        "CENDORYX_CENTRAL_MASTER_KEY=$(RandomString 32)"
    )
    return ($lines -join "`r`n") + "`r`n"
}

function WriteBootstrap([string]$appPw) {
    if (Test-Path $Conf) { Log "keeping existing bootstrap file $Conf"; SyncBootstrap; return }
    Log "writing bootstrap file $Conf"
    [IO.File]::WriteAllText($Conf, (FormatBootstrapText $appPw), (New-Object Text.UTF8Encoding $false))
    EnsureUpdaterConfig
}

function SecureFiles {
    New-Item -ItemType Directory -Force -Path $DataDir, $Backups, $Snapshots, (Join-Path $DataDir 'releases') | Out-Null
    Restrict $Root @()
    Exec 'icacls.exe' @($Root, '/grant', ($ServiceAccount + ':(RX)')) | Out-Null
    Exec 'icacls.exe' @($Conf, '/grant', ($ServiceAccount + ':(R)')) | Out-Null
    Exec 'icacls.exe' @($DataDir, '/grant', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($Logs, '/grant', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Exec 'icacls.exe' @($PgData, '/grant', '*S-1-5-20:(OI)(CI)M') | Out-Null
    Exec 'icacls.exe' @($Backups, '/inheritance:r', '/grant:r', '*S-1-5-18:(OI)(CI)F', '/grant:r', '*S-1-5-32-544:(OI)(CI)F', '/grant:r', ($ServiceAccount + ':(OI)(CI)M')) | Out-Null
    Restrict $Snapshots @()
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
    Invoke-ScExe ('failureflag {0} 1' -f $Service)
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
        Invoke-ScExe ('failureflag {0} 1' -f $UpdaterService)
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

function ListenPort {
    $p = $Port
    if (Test-Path $Conf) {
        $m = Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_LISTEN_ADDR=.*:(\d+)$'
        if ($m) { $p = [int]$m.Matches[0].Groups[1].Value }
    }
    return $p
}

function WaitReady {
    $p = ListenPort
    for ($i = 0; $i -lt 60; $i++) {
        try {
            $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$p/readyz"
            if ($r.StatusCode -eq 200) { return $true }
        } catch {}
        Start-Sleep -Seconds 1
    }
    return $false
}

# LiveVersion is the version of the server answering on $p, or '' when it is not ready.
function LiveVersion([int]$p) {
    try {
        $r = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$p/readyz"
        if ($r.StatusCode -ne 200) { return '' }
        $v = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 "http://127.0.0.1:$p/v1/version"
        if ($v.StatusCode -ne 200) { return '' }
        return (([string](($v.Content | ConvertFrom-Json).version)).Trim() -replace '^v')
    } catch { return '' }
}

# DoRollbackStart runs when an MSI upgrade or repair fails and the old files are back
# (RunRollbackStart). CendoryxLicenseServer and CendoryxLicenseUpdater of the failed version
# may still be running from memory, holding the restored files, so they are stopped and started
# again from the installed files. An installed version that already answers ready is left
# alone; the database and other services are never stopped.
# EnsureRecoveryTask copies recovery.ps1 beside ProgramData (outside the MSI's files) and
# registers the SYSTEM startup task; see deploy/windows/recovery.ps1.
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

function DoRollbackStart {
    $want = ''
    $verFile = Join-Path $App 'VERSION'
    if (Test-Path $verFile) { $want = ((Get-Content -Raw $verFile).Trim() -replace '^v') }
    $p = ListenPort
    $got = LiveVersion $p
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
        if (-not (WaitReady)) { Fail "rollback: License Server on port $p is not ready after the restart" }
        $got = LiveVersion $p
        if ($got -and $want -and $got -ne $want) { Fail "rollback: License Server reports version $got, but $want is installed" }
        if (-not $got) { Fail "rollback: License Server on port $p does not report its version" }
        Log 'the services of the failed version were stopped; the installed version is running again'
    }
    Log "rollback: License Server $got is answering on port $p"
}

function StartAll {
    if (Get-Service $PgService -ErrorAction SilentlyContinue) {
        if ((Get-Service $PgService).Status -ne 'Running') { Start-Service $PgService }
        WaitPostgres
    }
    if ((Get-Service $Service -ErrorAction SilentlyContinue) -and (Get-Service $Service).Status -ne 'Running') { Start-Service $Service }
    if ((Get-Service $UpdaterService -ErrorAction SilentlyContinue) -and (Get-Service $UpdaterService).Status -ne 'Running') { Start-Service $UpdaterService }
}

function PackDataZip([string]$destZip) {
    $zf = [IO.Compression.ZipFile]::Open($destZip, [IO.Compression.ZipArchiveMode]::Create)
    try {
        if (-not (Test-Path -LiteralPath $DataDir -PathType Container)) { return }
        $base = ((Resolve-Path -LiteralPath $DataDir).Path).TrimEnd('\', '/')
        foreach ($f in (Get-ChildItem -LiteralPath $DataDir -Recurse -File -Force -ErrorAction Stop)) {
            $rel = $f.FullName.Substring($base.Length).TrimStart('\', '/').Replace('\', '/')
            if ($rel -like 'updater-logs/*' -or $rel -like 'updater-cache/*' -or $rel -eq 'setup-code.txt' -or $rel -eq 'backups' -or $rel -like 'backups/*' -or $rel -eq 'snapshots' -or $rel -like 'snapshots/*' -or $rel -eq 'releases' -or $rel -like 'releases/*' -or $rel -eq 'data/releases' -or $rel -like 'data/releases/*') {
                continue
            }
            [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zf, $f.FullName, $rel, [IO.Compression.CompressionLevel]::Optimal) | Out-Null
        }
    } finally {
        $zf.Dispose()
    }
}

# updater-cache holds the MSI Windows Installer repairs the installed version from, and no
# restore brings one back from an archive.
function RestoreDataDir([string]$dataZip) {
    New-Item -ItemType Directory -Force -Path $DataDir | Out-Null
    foreach ($child in (Get-ChildItem -LiteralPath $DataDir -Force -ErrorAction SilentlyContinue)) {
        if ($child.Name -in @('backups', 'snapshots', 'releases', 'updater-cache', 'updater-logs')) { continue }
        if ($child.Name -ieq 'data' -and $child.PSIsContainer -and -not ($child.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
            foreach ($sub in (Get-ChildItem -LiteralPath $child.FullName -Force -ErrorAction SilentlyContinue)) {
                if ($sub.Name -ieq 'releases') { continue }
                Remove-Item -LiteralPath $sub.FullName -Recurse -Force
            }
            if (@(Get-ChildItem -LiteralPath $child.FullName -Force -ErrorAction SilentlyContinue).Count -eq 0) {
                Remove-Item -LiteralPath $child.FullName -Force
            }
            continue
        }
        Remove-Item -LiteralPath $child.FullName -Recurse -Force
    }
    SafeExtractZip $dataZip $DataDir $true
    $leftoverSetup = Join-Path $DataDir 'setup-code.txt'
    if (Test-Path -LiteralPath $leftoverSetup) { Remove-Item -LiteralPath $leftoverSetup -Force -ErrorAction SilentlyContinue }
}

function WriteZipAtomic([string]$destPath, [string[]]$filePaths, [bool]$strictAdminOnly) {
    $dir = Split-Path -Parent $destPath
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    $tmpPath = Join-Path $dir ('.tmp-' + [guid]::NewGuid().ToString('N') + '.zip')
    try {
        $zf = [IO.Compression.ZipFile]::Open($tmpPath, [IO.Compression.ZipArchiveMode]::Create)
        try {
            foreach ($fp in $filePaths) {
                $name = Split-Path -Leaf $fp
                [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zf, $fp, $name, [IO.Compression.CompressionLevel]::Optimal) | Out-Null
            }
        } finally {
            $zf.Dispose()
        }
        if ($strictAdminOnly) { Restrict $tmpPath @() }
        if (Test-Path -LiteralPath $destPath) { Remove-Item -LiteralPath $destPath -Force }
        Move-Item -LiteralPath $tmpPath -Destination $destPath -Force
    } finally {
        Remove-Item -LiteralPath $tmpPath -Force -ErrorAction SilentlyContinue
    }
}

function SafeExtractZip([string]$zipPath, [string]$destDir, [bool]$skipReservedData) {
    $destFull = [IO.Path]::GetFullPath($destDir).TrimEnd('\', '/') + '\'
    $zf = [IO.Compression.ZipFile]::OpenRead($zipPath)
    try {
        # Pre-validate every entry before writing anything.
        foreach ($entry in $zf.Entries) {
            $raw = $entry.FullName.Replace('\', '/')
            if ([string]::IsNullOrEmpty($raw)) { continue }
            if ($raw.StartsWith('/') -or $raw -match '^[A-Za-z]:') { Fail "unsafe absolute path in archive: $($entry.FullName)" }
            $segs = $raw.Split('/') | Where-Object { $_ -ne '' -and $_ -ne '.' }
            if ($segs -contains '..') { Fail "unsafe traversal path in archive: $($entry.FullName)" }
            # NTFS drops a trailing dot or space, answers to 8.3 short names and reads "name:stream" as the
            # file itself: any of them can reach a folder that a restore leaves alone.
            if (@($segs) -match '[. ]$|:|^[^~]{1,6}~\d{1,6}(\.[^.]{0,3})?$') { Fail "unsafe name in archive: $($entry.FullName)" }
            if ($segs.Count -eq 0) { continue }
            $target = [IO.Path]::GetFullPath((Join-Path $destDir ($segs -join '\')))
            if (-not $target.StartsWith($destFull, [StringComparison]::OrdinalIgnoreCase)) {
                Fail "archive entry escapes staging: $($entry.FullName)"
            }
        }
        foreach ($entry in $zf.Entries) {
            $raw = $entry.FullName.Replace('\', '/')
            if ([string]::IsNullOrEmpty($raw) -or $raw.EndsWith('/')) { continue }
            $segs = @($raw.Split('/') | Where-Object { $_ -ne '' -and $_ -ne '.' })
            if ($segs.Count -eq 0) { continue }
            # Folder names compare whole, so updater-cache2 is data and updater-cache is not.
            if ($skipReservedData -and ($segs[0] -in 'updater-cache', 'updater-logs', 'backups', 'snapshots', 'releases', 'setup-code.txt' -or
                    ($segs.Count -gt 1 -and $segs[0] -eq 'data' -and $segs[1] -eq 'releases'))) {
                continue
            }
            $target = [IO.Path]::GetFullPath((Join-Path $destDir ($segs -join '\')))
            $parent = Split-Path -Parent $target
            if (-not (Test-Path -LiteralPath $parent)) { New-Item -ItemType Directory -Force -Path $parent | Out-Null }
            [IO.Compression.ZipFileExtensions]::ExtractToFile($entry, $target, $true)
        }
    } finally {
        $zf.Dispose()
    }
}

function DoBackup([string]$label) {
    RejectArgvPassphrase
    if (-not (Test-Path -LiteralPath $Conf -PathType Leaf)) { Fail "missing bootstrap file $Conf" }
    $pass = ResolvePassphrase 'encrypt license-server.conf.enc' $true
    New-Item -ItemType Directory -Force -Path $Backups | Out-Null
    $ts = (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmssZ')
    $stage = NewStrictStage 'cdx-ls-bk-'
    $passFile = Join-Path $stage '.passphrase'
    try {
        $dumpPath = Join-Path $stage 'db.dump'
        $env:PGPASSWORD = SuperPassword
        try {
            Exec (Join-Path $PgBin 'pg_dump.exe') @('-h', '127.0.0.1', '-p', "$PgPort", '-U', 'postgres', '-Fc', '-d', $Db, '-f', $dumpPath) | Out-Null
        } finally {
            Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        }
        Exec (Join-Path $PgBin 'pg_restore.exe') @('-l', $dumpPath) | Out-Null

        [IO.File]::WriteAllText($passFile, $pass, (New-Object Text.UTF8Encoding $false))
        Restrict $passFile @()
        $encConf = Join-Path $stage 'license-server.conf.enc'
        Exec (Join-Path $App 'cendoryx-license-server.exe') @('encrypt-bootstrap', '--passphrase-file', $passFile, $Conf, $encConf) | Out-Null
        Remove-Item -LiteralPath $passFile -Force -ErrorAction SilentlyContinue

        $dataZip = Join-Path $stage 'data.zip'
        PackDataZip $dataZip

        $out = Join-Path $Backups ("cendoryx-license-$label-$ts.zip")
        WriteZipAtomic $out @($dumpPath, $encConf, $dataZip) $true
        Log "backup written: $out"
        return $out
    } finally {
        $pass = $null
        Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE, Env:PGPASSWORD -ErrorAction SilentlyContinue
        Remove-Item -LiteralPath $passFile -Force -ErrorAction SilentlyContinue
        Remove-Item -Recurse -Force $stage -ErrorAction SilentlyContinue
    }
}

function RequirePostgresReady {
    $psqlExe = Join-Path $PgBin 'psql.exe'
    $pgDumpExe = Join-Path $PgBin 'pg_dump.exe'
    $pgRestoreExe = Join-Path $PgBin 'pg_restore.exe'
    if (-not (Test-Path -LiteralPath $psqlExe -PathType Leaf)) { Fail "psql.exe not found under $PgBin; refusing upgrade without mutating installation" }
    if (-not (Test-Path -LiteralPath $pgDumpExe -PathType Leaf)) { Fail "pg_dump.exe not found under $PgBin; refusing upgrade without mutating installation" }
    if (-not (Test-Path -LiteralPath $pgRestoreExe -PathType Leaf)) { Fail "pg_restore.exe not found under $PgBin; refusing upgrade without mutating installation" }
    $pgSvc = Get-Service $PgService -ErrorAction SilentlyContinue
    if (-not $pgSvc -or $pgSvc.Status -ne 'Running') {
        Fail "PostgreSQL service $PgService is not running; refusing upgrade without mutating installation"
    }
    $env:PGPASSWORD = SuperPassword
    try {
        $prev = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        $out = & $psqlExe -h 127.0.0.1 -p "$PgPort" -U postgres -d $Db -v ON_ERROR_STOP=1 -qtAc 'SELECT 1' 2>&1
        $rc = $LASTEXITCODE
        $ErrorActionPreference = $prev
    } finally {
        Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
    }
    if ($rc -ne 0) {
        Fail ("PostgreSQL does not answer for database {0}; refusing upgrade without mutating installation: {1}" -f $Db, ($out -join "`n"))
    }
}

function CreateLocalPreUpgradeSnapshot {
    $ts = (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmssZ')
    $stage = NewStrictStage 'cdx-ls-snap-'
    try {
        $dumpPath = Join-Path $stage 'db.dump'
        $env:PGPASSWORD = SuperPassword
        try {
            Exec (Join-Path $PgBin 'pg_dump.exe') @('-h', '127.0.0.1', '-p', "$PgPort", '-U', 'postgres', '-Fc', '-d', $Db, '-f', $dumpPath) | Out-Null
        } finally {
            Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        }
        Exec (Join-Path $PgBin 'pg_restore.exe') @('-l', $dumpPath) | Out-Null

        $dbSha = (Get-FileHash -LiteralPath $dumpPath -Algorithm SHA256).Hash.ToLowerInvariant()
        $verPath = Join-Path $App 'VERSION'
        $ver = if (Test-Path -LiteralPath $verPath) { (Get-Content -Raw -LiteralPath $verPath).Trim() } else { 'unknown' }
        $manifestPath = Join-Path $stage 'snapshot-manifest.json'
        $manifest = [ordered]@{
            kind          = 'local-pre-upgrade'
            has_bootstrap = $false
            version       = $ver
            pg_port       = $PgPort
            listen_port   = $Port
            db_sha256     = $dbSha
            created_at    = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
        } | ConvertTo-Json -Depth 4
        [IO.File]::WriteAllText($manifestPath, $manifest + "`r`n", (New-Object Text.UTF8Encoding $false))

        $dataZip = Join-Path $stage 'data.zip'
        PackDataZip $dataZip

        New-Item -ItemType Directory -Force -Path $Snapshots | Out-Null
        Restrict $Snapshots @()
        $out = Join-Path $Snapshots ("cendoryx-license-pre-upgrade-$ts.local.zip")
        WriteZipAtomic $out @($dumpPath, $manifestPath, $dataZip) $true
        Log "local pre-upgrade snapshot written: $out"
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

function WarnLegacyPreUpgradeArchives {
    if (-not (Test-Path -LiteralPath $Backups -PathType Container)) { return }
    foreach ($f in (Get-ChildItem -LiteralPath $Backups -Filter 'cendoryx-license-pre-upgrade-*.zip' -File -ErrorAction SilentlyContinue)) {
        try {
            $zf = [IO.Compression.ZipFile]::OpenRead($f.FullName)
            try {
                $hasPlain = @($zf.Entries | Where-Object { $_.FullName -eq 'license-server.conf' }).Count -gt 0
                if ($hasPlain) {
                    Log ("WARNING: legacy N-1 pre-upgrade archive contains plaintext license-server.conf: {0}. Verify this upgrade succeeded, then delete it or create a new encrypted backup (-Mode backup)." -f $f.FullName)
                }
            } finally {
                $zf.Dispose()
            }
        } catch {}
    }
}

function DoPreUpgrade {
    if (-not (Get-Service $Service -ErrorAction SilentlyContinue)) { return }

    # Fail-before-mutate pre-checks before stopping any service.
    if (-not (Test-Path -LiteralPath $Conf -PathType Leaf)) { Fail "pre-upgrade check failed: missing $Conf" }
    if (-not (Test-Path -LiteralPath $SuperPw -PathType Leaf)) { Fail "pre-upgrade check failed: missing $SuperPw" }
    $pgDump = Join-Path $PgBin 'pg_dump.exe'
    $pgRestore = Join-Path $PgBin 'pg_restore.exe'
    if (-not (Test-Path -LiteralPath $pgDump -PathType Leaf)) { Fail "pre-upgrade check failed: missing $pgDump" }
    if (-not (Test-Path -LiteralPath $pgRestore -PathType Leaf)) { Fail "pre-upgrade check failed: missing $pgRestore" }

    $qual = Split-Path -Qualifier $Root
    if ($qual) {
        $drive = [IO.DriveInfo]::new($qual)
        if ($drive.AvailableFreeSpace -lt (32MB)) { Fail "pre-upgrade check failed: insufficient disk space on $qual" }
    }

    RequirePostgresReady
    CreateLocalPreUpgradeSnapshot | Out-Null

    Copy-Item -LiteralPath $Conf -Destination ($Conf + '.pre-upgrade') -Force
    Restrict ($Conf + '.pre-upgrade') @()
    if (Test-Path -LiteralPath $UpdaterConf -PathType Leaf) {
        Copy-Item -LiteralPath $UpdaterConf -Destination ($UpdaterConf + '.pre-upgrade') -Force
        Restrict ($UpdaterConf + '.pre-upgrade') @()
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
    EnsureRecoveryTask
    Start-Service $Service
    if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Start-Service $UpdaterService }
    if (-not (WaitReady)) { Fail "License Server did not become ready on port $Port" }
    RememberSettings
    WarnLegacyPreUpgradeArchives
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
    # Only a real removal drops the boot recovery task and its copy; install, upgrade and
    # restore keep them (they register the task again via EnsureRecoveryTask).
    Unregister-ScheduledTask -TaskName $RecoveryTask -Confirm:$false -ErrorAction SilentlyContinue
    Remove-Item -LiteralPath $RecoveryDir -Recurse -Force -ErrorAction SilentlyContinue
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
    RejectArgvPassphrase
    if (-not $Backup -or -not (Test-Path -LiteralPath $Backup -PathType Leaf)) {
        Fail 'usage: setup-license-server.ps1 -Mode restore -Backup <file.zip>'
    }
    if ($PassphraseStdin -and $RecoveryPassphraseStdin) {
        Fail 'specify at most one of -PassphraseStdin or -RecoveryPassphraseStdin'
    }
    $pgRestore = Join-Path $PgBin 'pg_restore.exe'
    if (-not (Test-Path -LiteralPath $pgRestore -PathType Leaf)) {
        Fail "missing $pgRestore"
    }
    $centralExe = Join-Path $App 'cendoryx-license-server.exe'

    $stage = NewStrictStage 'cdx-ls-restore-'
    $passFile = Join-Path $stage '.passphrase'
    $recPassFile = Join-Path $stage '.recovery-passphrase'
    try {
        # Pre-validate Type E recovery pack + passphrase before inspecting/mutating DB or conf.
        if ($RecoveryPack) {
            if (-not (Test-Path -LiteralPath $RecoveryPack -PathType Leaf)) { Fail '-RecoveryPack not found' }
            $rpItem = Get-Item -LiteralPath $RecoveryPack -Force
            if ($rpItem.Attributes -band [IO.FileAttributes]::ReparsePoint) {
                Fail '-RecoveryPack must not be a symlink or reparse point'
            }
            if (-not (Test-Path -LiteralPath $centralExe -PathType Leaf)) { Fail "missing $centralExe" }
            $recPass = ResolveSecretPassphrase 'decrypt recovery pack' '-RecoveryPassphrase' $RecoveryPassphraseFile ([bool]$RecoveryPassphraseStdin) 'CENDORYX_RECOVERY_PASSPHRASE' $false 'recovery pack requires -RecoveryPassphraseFile, -RecoveryPassphraseStdin, or CENDORYX_RECOVERY_PASSPHRASE'
            [IO.File]::WriteAllText($recPassFile, $recPass, (New-Object Text.UTF8Encoding $false))
            Restrict $recPassFile @()
            $recPass = $null
            Exec $centralExe @('restore-recovery-pack', '--verify-only', '--file', $RecoveryPack, '--passphrase-file', $recPassFile) | Out-Null
        }

        # Pre-mutation validation & classification inside isolated staging.
        SafeExtractZip $Backup $stage $false

        $dumpPath = Join-Path $stage 'db.dump'
        if (-not (Test-Path -LiteralPath $dumpPath -PathType Leaf)) { Fail 'not a License Server backup: db.dump missing' }

        $plainConf = Join-Path $stage 'license-server.conf'
        $encConf = Join-Path $stage 'license-server.conf.enc'
        $manifestPath = Join-Path $stage 'snapshot-manifest.json'
        $hasPlain = Test-Path -LiteralPath $plainConf -PathType Leaf
        $hasEnc = Test-Path -LiteralPath $encConf -PathType Leaf
        $hasManifest = Test-Path -LiteralPath $manifestPath -PathType Leaf

        # Type C: Ambiguous / tampered archive.
        if ($hasPlain -and $hasEnc) {
            Fail 'ambiguous backup archive: contains both license-server.conf and license-server.conf.enc; refusing restore'
        }

        # Validate data.zip entry paths before resolving bootstrap or mutating DB/conf.
        $dataZip = Join-Path $stage 'data.zip'
        if (Test-Path -LiteralPath $dataZip -PathType Leaf) {
            $dataStageCheck = Join-Path $stage '_datacheck'
            New-Item -ItemType Directory -Force -Path $dataStageCheck | Out-Null
            SafeExtractZip $dataZip $dataStageCheck $true
            Remove-Item -Recurse -Force $dataStageCheck -ErrorAction SilentlyContinue
        }

        $copyLocalConf = {
            $localSrc = if (Test-Path -LiteralPath $Conf -PathType Leaf) { $Conf } elseif (Test-Path -LiteralPath ($Conf + '.pre-upgrade') -PathType Leaf) { $Conf + '.pre-upgrade' } else { '' }
            if (-not $localSrc) {
                Fail '-UseLocalConf requested, but no existing license-server.conf(.pre-upgrade) found on this host; restore requires an encrypted off-host backup'
            }
            Copy-Item -LiteralPath $localSrc -Destination $plainConf -Force
            Restrict $plainConf @()
        }

        if ($hasManifest) {
            if ($hasPlain -or $hasEnc) {
                Fail 'invalid archive: snapshot-manifest.json cannot be combined with license-server.conf(.enc)'
            }
            $manifest = (Get-Content -Raw -LiteralPath $manifestPath | ConvertFrom-Json)
            if ($manifest.kind -ne 'local-pre-upgrade') {
                Fail "unsupported snapshot manifest kind: $($manifest.kind)"
            }
            if ($UseLocalConf) {
                & $copyLocalConf
            } elseif ($RecoveryPack) {
                [IO.File]::WriteAllText($plainConf, (FormatBootstrapText (RandomPassword)), (New-Object Text.UTF8Encoding $false))
                Restrict $plainConf @()
            } else {
                Fail 'local pre-upgrade snapshot does not contain license-server.conf(.enc); use an encrypted off-host backup on a fresh host, pass -UseLocalConf on the original host, or pass -RecoveryPack for Type E recovery'
            }
        } elseif ($UseLocalConf -and $RecoveryPack) {
            & $copyLocalConf
        } elseif ($hasEnc) {
            $pass = ResolvePassphrase 'decrypt license-server.conf.enc' $false
            [IO.File]::WriteAllText($passFile, $pass, (New-Object Text.UTF8Encoding $false))
            Restrict $passFile @()
            $pass = $null
            Exec $centralExe @('decrypt-bootstrap', '--passphrase-file', $passFile, $encConf, $plainConf) | Out-Null
            Remove-Item -LiteralPath $passFile -Force -ErrorAction SilentlyContinue
        } elseif ($hasPlain) {
            if ($RejectLegacyPlaintext) {
                Fail 'legacy plaintext backup rejected by -RejectLegacyPlaintext'
            }
            Log 'WARNING: LEGACY PLAINTEXT BACKUP: archive contains unencrypted license-server.conf; after restore, rotate CENDORYX_CENTRAL_MASTER_KEY and DB credentials and create a new encrypted backup'
        } elseif ($RecoveryPack) {
            [IO.File]::WriteAllText($plainConf, (FormatBootstrapText (RandomPassword)), (New-Object Text.UTF8Encoding $false))
            Restrict $plainConf @()
        } else {
            Fail 'not a License Server backup: license-server.conf(.enc) or snapshot-manifest.json missing'
        }

        Exec $pgRestore @('-l', $dumpPath) | Out-Null

        # Pre-check target port before stopping services, dropping DB, or overwriting $Conf.
        $currentConfPort = ConfPort $Conf '^CENDORYX_CENTRAL_LISTEN_ADDR=.*:(\d+)\s*$'
        $restoredPort = ConfPort $plainConf '^CENDORYX_CENTRAL_LISTEN_ADDR=.*:(\d+)\s*$'
        if (-not $PSBoundParameters.ContainsKey('Port') -or $Port -le 0) {
            $script:Port = if ($restoredPort -gt 0) { $restoredPort } else { 18800 }
        }
        $svcRunningOnSamePort = $false
        $existingSvc = Get-Service $Service -ErrorAction SilentlyContinue
        if ($existingSvc -and $existingSvc.Status -eq 'Running' -and $currentConfPort -gt 0 -and $Port -eq $currentConfPort) {
            $svcRunningOnSamePort = $true
        }
        if (-not $svcRunningOnSamePort) { CheckPorts }

        # Mutation phase starts here.
        EnsurePostgres
        if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Stop-Service $UpdaterService -Force -ErrorAction SilentlyContinue }
        if (Get-Service $Service -ErrorAction SilentlyContinue) { Stop-Service $Service -Force -ErrorAction SilentlyContinue }

        # Normalize CRLF and update paths/ports in bootstrap config.
        $confText = ([IO.File]::ReadAllText($plainConf)).Replace("`r`n", "`n").Replace("`n", "`r`n")
        [IO.File]::WriteAllText($Conf, $confText, (New-Object Text.UTF8Encoding $false))
        SyncBootstrap
        if (-not $ProxyIp) { $script:ProxyIp = RememberedProxyIp }

        $pw = AppPassword
        if ((Scalar 'postgres' "SELECT count(*) FROM pg_roles WHERE rolname = '$DbRole'") -ne '1') {
            PsqlPassword 'postgres' $pw "CREATE ROLE $DbRole LOGIN PASSWORD :'pw' NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT;"
        }
        Log 'restoring database'
        Psql 'postgres' @('-c', "DROP DATABASE IF EXISTS $Db WITH (FORCE)", '-c', "CREATE DATABASE $Db") | Out-Null
        $env:PGPASSWORD = SuperPassword
        $prevEap = $ErrorActionPreference; $ErrorActionPreference = 'Continue'
        try {
            $pgOut = & $pgRestore -h 127.0.0.1 -p $PgPort -U postgres --no-owner --role=postgres --exit-on-error -d $Db $dumpPath 2>&1
            $pgRc = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $prevEap
            Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
        }
        if ($pgRc -ne 0) { Fail ("pg_restore failed ({0}): {1}" -f $pgRc, ($pgOut -join "`n")) }

        if (Test-Path -LiteralPath $dataZip -PathType Leaf) { RestoreDataDir $dataZip }

        Migrate $pw
        if ($RecoveryPack) {
            Log 'restoring authority recovery pack and resetting unreadable secrets'
            Exec $centralExe @('-config', $Conf, 'restore-recovery-pack', '--file', $RecoveryPack, '--passphrase-file', $recPassFile, '--reset-unreadable-secrets') | Out-Null
            Remove-Item -LiteralPath $recPassFile -Force -ErrorAction SilentlyContinue
        }
        EnsureService
        SecureFiles
        EnsureFirewall
        EnsureRecoveryTask
        Start-Service $Service
        if (Get-Service $UpdaterService -ErrorAction SilentlyContinue) { Start-Service $UpdaterService }
        if (-not (WaitReady)) { Fail 'restored License Server did not become ready' }
        RememberSettings
        Log 'restore complete'
    } finally {
        Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE, Env:CENDORYX_RECOVERY_PASSPHRASE, Env:PGPASSWORD -ErrorAction SilentlyContinue
        Remove-Item -LiteralPath $passFile, $recPassFile -Force -ErrorAction SilentlyContinue
        Remove-Item -Recurse -Force $stage -ErrorAction SilentlyContinue
    }
}

if ($MyInvocation.InvocationName -eq '.') { return }

try {
    Log "setup-license-server.ps1 -Mode $Mode (package $App)"
    RejectArgvPassphrase
    switch ($Mode) {
        'install' { DoInstall }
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
