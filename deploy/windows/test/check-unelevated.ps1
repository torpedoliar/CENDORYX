# Unelevated check of deploy/windows/setup.ps1 (pilot plan Task 8). It dot-sources setup.ps1
# and runs its real functions in a throw-away folder: initdb, migrations, the bootstrap file,
# the server from that file (setup wizard pending), a backup, a restore into a wiped cluster.
# What it cannot do without administrator rights is stubbed and named below: Windows
# services (PostgreSQL runs under pg_ctl, Cendoryx as a console process), firewall rules,
# the scheduled task and the system-wide ACLs. Those are covered by the elevated MSI test.
#
#   powershell.exe -NoProfile -ExecutionPolicy Bypass -File deploy\windows\test\check-unelevated.ps1 -Stage release\cendoryx-server-0.2.0-windows
param(
    [Parameter(Mandatory = $true)][string]$Stage,
    [int]$PgPortTest = 54339,
    [int]$HttpPort = 0
)
$ErrorActionPreference = 'Stop'
$Stage = (Resolve-Path $Stage).Path
$testRoot = Join-Path $env:TEMP ('cdx-setup-check-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$env:CENDORYX_SETUP_TEST_ROOT = $testRoot
$env:CENDORYX_SETUP_TEST_PGPORT = "$PgPortTest"
$script:fails = 0
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Write-Output ('ok   {0} = {1}' -f $label, $actual) }
    else { Write-Output ('FAIL {0} = {1} (want {2})' -f $label, $actual, $expected); $script:fails++ }
}

. (Join-Path $PSScriptRoot '..\setup.ps1')
# Point the functions at the built package instead of the source folder.
$App = $Stage
$PgBin = Join-Path $Stage 'pgsql\bin'
# Free ports picked now: Windows moves its reserved blocks (Hyper-V/WSL/Docker) at every boot.
if ($HttpPort -le 0) { $HttpPort = FreePort 28891 @() }
$DashboardPort = $HttpPort
$AgentPort = FreePort ($HttpPort + 1) @($HttpPort)
if (PortProblem $PgPort) { $PgPort = FreePort ($PgPort + 1) @($HttpPort, $AgentPort) }
Write-Output "ports: dashboard $HttpPort, devices $AgentPort, database $PgPort"
# Stubs for what needs administrator rights.
function Restrict([string]$path, [string[]]$extraModify) { }
function SecureFiles { New-Item -ItemType Directory -Force -Path $DataDir, $Backups | Out-Null }
$pgLog = Join-Path $testRoot 'pg.log'
# pg_ctl start leaves postgres holding its output handles, so it must not run through a pipe.
function PgStart {
    # Start-Process -Wait would also wait for the postmaster (a child); readiness is polled.
    Start-Process -FilePath (Join-Path $PgBin 'pg_ctl.exe') -ArgumentList @('start', '-D', "`"$PgData`"", '-l', "`"$pgLog`"", '-W') -WindowStyle Hidden | Out-Null
    WaitPostgres
}
function PgStop { & (Join-Path $PgBin 'pg_ctl.exe') stop -D $PgData -m fast -w 2>&1 | Out-Null }
$server = $null
function ServerStart {
    $script:server = Start-Process -FilePath (Join-Path $App 'cendoryx.exe') -ArgumentList ('-config "{0}"' -f $Conf) -PassThru -WindowStyle Hidden `
        -RedirectStandardError (Join-Path $testRoot 'server.err.log') -RedirectStandardOutput (Join-Path $testRoot 'server.out.log')
    return (WaitReady)
}
function ServerStop { if ($script:server -and -not $script:server.HasExited) { Stop-Process -Id $script:server.Id -Force; $script:server.WaitForExit() } }
function Setup([string]$path) { (Invoke-WebRequest -UseBasicParsing "http://127.0.0.1:$HttpPort$path").Content.Trim() }
function Facts { '{0}/{1}/{2}' -f (Scalar $Db 'SELECT count(*) FROM cendoryx_deploy.applied_migration'), (Scalar $Db "SELECT count(*) FROM setup_state WHERE code_hash IS NOT NULL"), (Get-FileHash (Join-Path $DataDir 'pki\agent-server-ca.pem')).Hash.Substring(0, 16) }

try {
    Write-Output "PowerShell $($PSVersionTable.PSVersion) (Windows PowerShell 5.1 on Windows Server), test root $testRoot"
    # --- install path -----------------------------------------------------------------------
    InitCluster
    Check 'cluster initialised' (Test-Path (Join-Path $PgData 'PG_VERSION')) True
    Check 'postgresql.conf listens on 127.0.0.1 only' ([bool](Select-String -Path (Join-Path $PgData 'postgresql.conf') -Pattern "^listen_addresses = '127.0.0.1'" -Quiet)) True
    PgStart
    $pw = AppPassword
    Migrate $pw
    $migs = (Get-ChildItem (Join-Path $App 'migrations') -Filter '*.sql').Count
    Check 'every migration recorded' (Scalar $Db 'SELECT count(*) FROM cendoryx_deploy.applied_migration') $migs
    Check 'runtime role is not superuser and cannot bypass RLS' (Scalar 'postgres' "SELECT rolsuper OR rolbypassrls FROM pg_roles WHERE rolname='cendoryx_app'") 'f'
    # Role passwords: the statement psql quotes back must not reach the error or the log.
    $secret = 'Cdx-Secret-' + [guid]::NewGuid().ToString('N')
    $msg = try { PsqlPassword 'postgres' $secret "ALTER ROLE cendoryx_app PASSWORD :'pw' BOGUS;"; '' } catch { $_.Exception.Message }
    Check 'a failing password statement is reported' ($msg -match 'BOGUS') True
    Check 'without the password in the error' $msg.Contains($secret) False
    Check 'or in setup.log' (Get-Content -Raw $LogFile).Contains($secret) False
    $env:PGPASSWORD = $pw
    Check 'the runtime role signs in with its password' ((Exec (Join-Path $PgBin 'psql.exe') @('-h', '127.0.0.1', '-p', "$PgPort", '-U', 'cendoryx_app', '-d', $Db, '-X', '-tAc', 'SELECT 1')) -join '') '1'
    Remove-Item Env:PGPASSWORD
    Migrate $pw
    Check 'a second migrate run applies nothing new' (Scalar $Db 'SELECT count(*) FROM cendoryx_deploy.applied_migration') $migs
    WriteBootstrap $pw $script:BackupRolePassword
    $confLines = Get-Content $Conf
    $want = 'AGENT_LISTEN_ADDR', 'AUTH_ENABLED', 'BACKUP_DATABASE_URL', 'DATABASE_URL', 'DATA_DIR', 'LISTEN_ADDR', 'MAP_DIR', 'MAP_PUBLIC_KEY', 'MASTER_KEY', 'UPDATER_TOKEN', 'UPDATER_URL'
    Check 'bootstrap file has exactly the expected settings' ((@($confLines | Where-Object { $_ -match '^CENDORYX_' } | ForEach-Object { ($_ -split '=', 2)[0] -replace '^CENDORYX_' }) | Sort-Object) -join ' ') (($want | Sort-Object) -join ' ')
    Check 'and the backup role password in its URL' ([bool]($confLines -match '^CENDORYX_BACKUP_DATABASE_URL=postgres://cendoryx_backup:[^@]+@')) True
    Check 'updater config written beside bootstrap' (Test-Path $UpdaterConf) True
    Check 'bootstrap names the private cluster port' ([bool]($confLines -match ":$PgPort/cendoryx\?sslmode=disable")) True
    SecureFiles
    Check 'server starts from the bootstrap file and is ready' (ServerStart) True
    Check 'setup wizard pending' (Setup '/v1/setup') '{"required":true}'
    Check 'dashboard embedded' ([bool]((Setup '/') -match '<title>')) True
    PrintSetupCode
    Check 'setup log points at the code file' ([bool](Select-String -Path $LogFile -Pattern 'SETUP REQUIRED: read the dashboard one-time code from' -Quiet)) True
    $before = Facts
    Write-Output "facts (migrations/code pending/ca): $before"

    # --- ports ------------------------------------------------------------------------------
    $msg = try { CheckPorts; 'passed' } catch { $_.Exception.Message }
    Write-Output "     CheckPorts said: $msg"
    Check 'CheckPorts refuses a dashboard port another program holds, and names a free one' ([bool]($msg -match "dashboard port $HttpPort is already used by another program \(free: \d+\)")) True
    $msg = try { $DashboardPort = $AgentPort; CheckPorts; 'passed' } catch { $_.Exception.Message } finally { $DashboardPort = $HttpPort }
    Check 'CheckPorts refuses the same port twice' ([bool]($msg -match 'need different ports')) True
    # A reserved port nothing listens on (port 80, for one, is reserved and held by http.sys).
    $listeners = @([Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties().GetActiveTcpListeners() | ForEach-Object { $_.Port })
    $reservedPort = 0
    foreach ($line in (& netsh.exe int ipv4 show excludedportrange protocol=tcp)) {
        if ($reservedPort -eq 0 -and $line -match '^\s*(\d+)\s+(\d+)\s*$') {
            for ($p = [int]$Matches[1]; $p -le [int]$Matches[2]; $p++) { if ($listeners -notcontains $p) { $reservedPort = $p; break } }
        }
    }
    if ($reservedPort -gt 0) {
        Check "PortProblem names a port Windows reserved ($reservedPort)" (PortProblem $reservedPort) 'is reserved by Windows (Hyper-V, WSL or Docker)'
    } else { Write-Output 'skip PortProblem on a reserved port: this machine reserves none' }
    $keyBefore = (Select-String -Path $Conf -Pattern '^CENDORYX_MASTER_KEY=').Line
    $DashboardPort = $HttpPort + 5
    WriteBootstrap 'unused'
    Check 'existing bootstrap file follows a new dashboard port' ((Select-String -Path $Conf -Pattern '^CENDORYX_LISTEN_ADDR=').Line) "CENDORYX_LISTEN_ADDR=0.0.0.0:$($HttpPort + 5)"
    Check 'and keeps its secrets' ((Select-String -Path $Conf -Pattern '^CENDORYX_MASTER_KEY=').Line) $keyBefore
    $DashboardPort = $HttpPort
    WriteBootstrap 'unused'
    Check 'and moves back' ((Select-String -Path $Conf -Pattern '^CENDORYX_LISTEN_ADDR=').Line) "CENDORYX_LISTEN_ADDR=0.0.0.0:$HttpPort"

    # --- backup, wipe, restore --------------------------------------------------------------
    ServerStop
    $bk = DoBackup 'check'
    Check 'backup archive written' (Test-Path $bk) True
    PgStop
    Remove-Item -Recurse -Force $PgData, $DataDir
    Remove-Item $Conf
    # Another program holds the database port: the new cluster takes the next free one, and the
    # restore below points the restored bootstrap file at it.
    $oldPgPort = $PgPort
    $blocker = New-Object Net.Sockets.TcpListener([Net.IPAddress]::Loopback, $PgPort)
    $blocker.Start()
    try { InitCluster } finally { $blocker.Stop() }
    Check 'new cluster moves off a database port that is taken' ($PgPort -ne $oldPgPort) True
    PgStart
    Check 'wiped cluster has no cendoryx database' (Scalar 'postgres' "SELECT count(*) FROM pg_database WHERE datname='$Db'") 0
    # DoRestore with the service calls replaced by the console server.
    function EnsureService { }
    function EnsureFirewall { }
    function EnsureRetentionTask { }
    function EnsureRecoveryTask { }
    function EnsurePostgres { WaitPostgres }
    function Start-Service { param($Name) if (-not (ServerStart)) { throw 'restored server not ready' } }
    function Get-Service { param($Name, $ErrorAction) $null }
    $Backup = $bk
    DoRestore
    Check 'restore brings back the same migrations, setup state and CA' (Facts) $before
    Check 'restored bootstrap file names the new database port' ([bool](Select-String -Path $Conf -Pattern ":$PgPort/cendoryx\?sslmode=disable" -Quiet)) True
    Check 'restored server still waits for the wizard' (Setup '/v1/setup') '{"required":true}'
    # --- leftover postgres.exe after a stop -------------------------------------------------
    ServerStop
    $running = @(PackagePostgres)
    Check 'running postmaster and backends are found, none counted as orphan' ("{0}/{1}" -f ($running.Count -gt 0), @($running | Where-Object { $_.Orphan }).Count) 'True/0'
    PgStop
    $orphanPid = [int](& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'spawn-suspended.ps1') -Exe (Join-Path $PgBin 'postgres.exe'))
    # The spawning process can take a moment to disappear from the process list; until then the
    # child still has a parent (StopStrayPostgres polls for 20 s for the same reason).
    for ($w = 0; $w -lt 10; $w++) {
        $found = @(PackagePostgres | Where-Object { $_.Id -eq $orphanPid -and $_.Orphan })
        if ($found.Count -gt 0) { break }
        Start-Sleep -Milliseconds 500
    }
    Check 'suspended backend without a postmaster is found as orphan' $found.Count 1
    $t = [Diagnostics.Stopwatch]::StartNew()
    StopStrayPostgres
    Check 'StopStrayPostgres kills it at once' ("{0}/{1}" -f (@(PackagePostgres).Count), ($t.Elapsed.TotalSeconds -lt 5)) '0/True'
    # Same, but the executable was moved into Config.Msi the way Windows Installer moves a file
    # in use before removing it (seen on the elevated run: C:\Config.Msi\22e327.rbf).
    $copyDir = Join-Path $testRoot 'pgcopy'
    $msiDir = Join-Path $testRoot 'Config.Msi'
    New-Item -ItemType Directory -Force -Path $copyDir, $msiDir | Out-Null
    Copy-Item (Join-Path $PgBin 'postgres.exe') $copyDir
    $movedPid = [int](& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'spawn-suspended.ps1') -Exe (Join-Path $copyDir 'postgres.exe'))
    Move-Item (Join-Path $copyDir 'postgres.exe') (Join-Path $msiDir '1a2b3c.rbf')
    Check 'suspended backend moved into Config.Msi is found as orphan' (@(PackagePostgres | Where-Object { $_.Id -eq $movedPid -and $_.Orphan }).Count) 1
    StopStrayPostgres
    Check 'StopStrayPostgres kills it too' ([bool](Get-Process -Id $movedPid -ErrorAction SilentlyContinue)) False
    PgStart
    Check 'cluster starts again afterwards' (Scalar 'postgres' 'SELECT 1') 1
} catch {
    Write-Output ('FAIL aborted: ' + $_.Exception.Message)
    $script:fails++
    # The test root is removed below: show what explains the failure first.
    foreach ($f in $pgLog, $LogFile, (Join-Path $testRoot 'server.err.log')) {
        if (Test-Path $f) { Write-Output "--- tail of $f"; Get-Content $f -Tail 15 | ForEach-Object { "    $_" } }
    }
} finally {
    ServerStop
    PgStop
    Remove-Item -Recurse -Force $testRoot -ErrorAction SilentlyContinue
    Write-Output "failures: $script:fails"
}
exit $script:fails
