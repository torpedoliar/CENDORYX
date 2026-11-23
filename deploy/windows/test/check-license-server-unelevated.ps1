# Unelevated Windows PowerShell 5.1 check of deploy/windows/setup-license-server.ps1 (Task 13).
#   powershell.exe -NoProfile -ExecutionPolicy Bypass -File deploy\windows\test\check-license-server-unelevated.ps1 -Stage release\cendoryx-license-server-0.2.0-windows
param(
    [Parameter(Mandatory = $true)][string]$Stage,
    [int]$PgPortTest = 54341,
    [int]$HttpPort = 0
)
$ErrorActionPreference = 'Stop'
$Stage = (Resolve-Path $Stage).Path
$testRoot = Join-Path $env:TEMP ('cdx-ls-check-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$env:CENDORYX_LS_TEST_ROOT = $testRoot
$env:CENDORYX_LS_TEST_PGPORT = "$PgPortTest"
$script:fails = 0
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Write-Output ('ok   {0} = {1}' -f $label, $actual) }
    else { Write-Output ('FAIL {0} = {1} (want {2})' -f $label, $actual, $expected); $script:fails++ }
}

. (Join-Path $PSScriptRoot '..\setup-license-server.ps1')
$App = $Stage
$PgBin = Join-Path $Stage 'pgsql\bin'
if ($HttpPort -le 0) { $HttpPort = FreePort 29891 @() }
$Port = $HttpPort
if (PortProblem $PgPort) { $PgPort = FreePort ($PgPort + 1) @($HttpPort) }
Write-Output "ports: license-server $HttpPort, database $PgPort"

function Restrict([string]$path, [string[]]$extraModify) { }
function SecureFiles { New-Item -ItemType Directory -Force -Path $DataDir, $Backups, (Join-Path $DataDir 'releases') | Out-Null }
$pgLog = Join-Path $testRoot 'pg.log'
function PgStart {
    Start-Process -FilePath (Join-Path $PgBin 'pg_ctl.exe') -ArgumentList @('start', '-D', "`"$PgData`"", '-l', "`"$pgLog`"", '-W') -WindowStyle Hidden | Out-Null
    WaitPostgres
}
function PgStop { & (Join-Path $PgBin 'pg_ctl.exe') stop -D $PgData -m fast -w 2>&1 | Out-Null }
$server = $null
function ServerStart {
    $script:server = Start-Process -FilePath (Join-Path $App 'cendoryx-license-server.exe') -ArgumentList ('-config "{0}"' -f $Conf) -PassThru -WindowStyle Hidden `
        -RedirectStandardError (Join-Path $testRoot 'ls.err.log') -RedirectStandardOutput (Join-Path $testRoot 'ls.out.log')
    return (WaitReady)
}
function ServerStop { if ($script:server -and -not $script:server.HasExited) { Stop-Process -Id $script:server.Id -Force; $script:server.WaitForExit() } }
function CallLs([string]$path) { (Invoke-WebRequest -UseBasicParsing "http://127.0.0.1:$HttpPort$path").Content.Trim() }
function Facts { '{0}/{1}/{2}' -f (Scalar $Db 'SELECT count(*) FROM cendoryx_deploy.applied_migration'), (Scalar $Db "SELECT count(*) FROM license_setup_state WHERE code_hash IS NOT NULL"), (Scalar $Db 'SELECT public_key FROM license_authority_key WHERE active = true') }

try {
    InitCluster
    Check 'cluster initialised' (Test-Path (Join-Path $PgData 'PG_VERSION')) True
    PgStart
    $pw = AppPassword
    Migrate $pw
    $migs = (Get-ChildItem (Join-Path $App 'migrations-central') -Filter '*.sql').Count
    Check 'every central migration recorded' (Scalar $Db 'SELECT count(*) FROM cendoryx_deploy.applied_migration') $migs
    Check 'runtime role cendoryx_license is non-superuser' (Scalar 'postgres' "SELECT rolsuper FROM pg_roles WHERE rolname='cendoryx_license'") 'f'
    Migrate $pw
    Check 'idempotent second migrate run' (Scalar $Db 'SELECT count(*) FROM cendoryx_deploy.applied_migration') $migs
    WriteBootstrap $pw
    $confLines = Get-Content $Conf
    Check 'bootstrap names private cluster port' ([bool]($confLines -match ":$PgPort/cendoryx_central\?sslmode=disable")) True
    SecureFiles
    Check 'License Server starts from bootstrap and is ready' (ServerStart) True
    $setupJson = CallLs '/v1/setup'
    Check 'setup wizard pending' ([bool]($setupJson -match '"required":true')) True
    Check 'embedded License Server UI served' ([bool]((CallLs '/') -match 'Cendoryx License Server')) True
    PrintSetupCode
    Check 'setup code logged' ([bool](Select-String -Path $LogFile -Pattern 'SETUP CODE for the License Server wizard: [A-Z2-9]{5}-' -Quiet)) True
    $before = Facts

    $msg = try { CheckPorts; 'passed' } catch { $_.Exception.Message }
    Check 'CheckPorts refuses busy port with free suggestion' ([bool]($msg -match "License Server port $HttpPort is already used by another program \(free: \d+\)")) True

    $keyBefore = (Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_MASTER_KEY=').Line
    $Port = $HttpPort + 5
    WriteBootstrap 'unused'
    Check 'SyncBootstrap updates listen port' ((Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_LISTEN_ADDR=').Line) "CENDORYX_CENTRAL_LISTEN_ADDR=0.0.0.0:$($HttpPort + 5)"
    Check 'SyncBootstrap keeps master key' ((Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_MASTER_KEY=').Line) $keyBefore
    $Port = $HttpPort
    WriteBootstrap 'unused'

    ServerStop
    $bk = DoBackup 'check'
    Check 'backup zip written' (Test-Path $bk) True
    PgStop
    Remove-Item -Recurse -Force $PgData, $DataDir
    Remove-Item $Conf
    InitCluster
    PgStart
    function EnsureService { }
    function EnsureFirewall { }
    function EnsurePostgres { WaitPostgres }
    function Start-Service { param($Name) if (-not (ServerStart)) { throw 'restored server not ready' } }
    function Get-Service { param($Name, $ErrorAction) $null }
    $Backup = $bk
    DoRestore
    Check 'restore brings back migrations, setup state, and authority key' (Facts) $before
} finally {
    ServerStop
    PgStop
    StopStrayPostgres
    Remove-Item Env:CENDORYX_LS_TEST_ROOT, Env:CENDORYX_LS_TEST_PGPORT -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $testRoot -ErrorAction SilentlyContinue
}
if ($script:fails -gt 0) { exit 1 }
Write-Output 'PASS check-license-server-unelevated'
