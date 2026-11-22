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
    [int]$HttpPort = 18891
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
$DashboardPort = $HttpPort
$AgentPort = $HttpPort + 1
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
    Migrate $pw
    Check 'a second migrate run applies nothing new' (Scalar $Db 'SELECT count(*) FROM cendoryx_deploy.applied_migration') $migs
    WriteBootstrap $pw
    $confLines = Get-Content $Conf
    Check 'bootstrap file has the six settings' (@($confLines | Where-Object { $_ -match '^CENDORYX_' })).Count 6
    Check 'bootstrap names the private cluster port' ([bool]($confLines -match ":$PgPortTest/cendoryx\?sslmode=disable")) True
    SecureFiles
    Check 'server starts from the bootstrap file and is ready' (ServerStart) True
    Check 'setup wizard pending' (Setup '/v1/setup') '{"required":true}'
    Check 'dashboard embedded' ([bool]((Setup '/') -match '<title>')) True
    PrintSetupCode
    Check 'setup code logged for the installer' ([bool](Select-String -Path $LogFile -Pattern 'SETUP CODE for the dashboard wizard: [A-Z2-7]{5}-' -Quiet)) True
    $before = Facts
    Write-Output "facts (migrations/code pending/ca): $before"

    # --- backup, wipe, restore --------------------------------------------------------------
    ServerStop
    $bk = DoBackup 'check'
    Check 'backup archive written' (Test-Path $bk) True
    PgStop
    Remove-Item -Recurse -Force $PgData, $DataDir
    Remove-Item $Conf
    InitCluster
    PgStart
    Check 'wiped cluster has no cendoryx database' (Scalar 'postgres' "SELECT count(*) FROM pg_database WHERE datname='$Db'") 0
    # DoRestore with the service calls replaced by the console server.
    function EnsureService { }
    function EnsureFirewall { }
    function EnsureRetentionTask { }
    function EnsurePostgres { WaitPostgres }
    function Start-Service { param($Name) if (-not (ServerStart)) { throw 'restored server not ready' } }
    function Get-Service { param($Name, $ErrorAction) $null }
    $Backup = $bk
    DoRestore
    Check 'restore brings back the same migrations, setup state and CA' (Facts) $before
    Check 'restored server still waits for the wizard' (Setup '/v1/setup') '{"required":true}'
    # --- leftover postgres.exe after a stop -------------------------------------------------
    ServerStop
    $running = @(PackagePostgres)
    Check 'running postmaster and backends are found, none counted as orphan' ("{0}/{1}" -f ($running.Count -gt 0), @($running | Where-Object { $_.Orphan }).Count) 'True/0'
    PgStop
    $orphanPid = [int](& powershell.exe -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'spawn-suspended.ps1') -Exe (Join-Path $PgBin 'postgres.exe'))
    $found = @(PackagePostgres)
    Check 'suspended backend without a postmaster is found as orphan' (@($found | Where-Object { $_.Id -eq $orphanPid -and $_.Orphan }).Count) 1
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
} finally {
    ServerStop
    PgStop
    Remove-Item -Recurse -Force $testRoot -ErrorAction SilentlyContinue
    Write-Output "failures: $script:fails"
}
exit $script:fails
