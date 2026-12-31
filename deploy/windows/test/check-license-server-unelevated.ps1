# Unelevated Windows PowerShell 5.1 check of deploy/windows/setup-license-server.ps1 (PR-A2b).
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
function CheckTrue([string]$label, [bool]$cond, [string]$detail = '') {
    if ($cond) { Write-Output ('ok   {0}' -f $label) }
    else { Write-Output ('FAIL {0} ({1})' -f $label, $detail); $script:fails++ }
}
function ZipEntries([string]$zipPath) {
    $zf = [IO.Compression.ZipFile]::OpenRead($zipPath)
    try { return @($zf.Entries | ForEach-Object { $_.FullName.Replace('\', '/') }) }
    finally { $zf.Dispose() }
}

. (Join-Path $PSScriptRoot '..\setup-license-server.ps1')
$realEnsureService = ${function:EnsureService}  # the restore checks below replace it with a stand-in
$App = $Stage
$PgBin = Join-Path $Stage 'pgsql\bin'
if ($HttpPort -le 0) { $HttpPort = FreePort 29891 @() }
$Port = $HttpPort
if (PortProblem $PgPort) { $PgPort = FreePort ($PgPort + 1) @($HttpPort) }
Write-Output "ports: license-server $HttpPort, database $PgPort"

function Restrict([string]$path, [string[]]$extraModify) { }
function SecureFiles { New-Item -ItemType Directory -Force -Path $DataDir, $Backups, $Snapshots, (Join-Path $DataDir 'releases') | Out-Null }
$pgLog = Join-Path $testRoot 'pg.log'
function PgStart {
    Start-Process -FilePath (Join-Path $PgBin 'pg_ctl.exe') -ArgumentList @('start', '-D', "`"$PgData`"", '-l', "`"$pgLog`"", '-W') -WindowStyle Hidden | Out-Null
    WaitPostgres
}
function PgStop {
    $prev = $ErrorActionPreference; $ErrorActionPreference = 'Continue'
    try { & (Join-Path $PgBin 'pg_ctl.exe') stop -D $PgData -m fast -w 2>&1 | Out-Null }
    finally { $ErrorActionPreference = $prev }
}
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
    # Role passwords: the statement psql quotes back must not reach the error or the log.
    $secret = 'Cdx-Secret-' + [guid]::NewGuid().ToString('N')
    $msg = try { PsqlPassword 'postgres' $secret "ALTER ROLE cendoryx_license PASSWORD :'pw' BOGUS;"; '' } catch { $_.Exception.Message }
    Check 'a failing password statement is reported' ($msg -match 'BOGUS') True
    Check 'without the password in the error' $msg.Contains($secret) False
    Check 'or in setup.log' (Get-Content -Raw $LogFile).Contains($secret) False
    $env:PGPASSWORD = $pw
    Check 'the runtime role signs in with its password' ((Exec (Join-Path $PgBin 'psql.exe') @('-h', '127.0.0.1', '-p', "$PgPort", '-U', 'cendoryx_license', '-d', $Db, '-X', '-tAc', 'SELECT 1')) -join '') '1'
    Remove-Item Env:PGPASSWORD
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
    Check 'setup log points at the code file' ([bool](Select-String -Path $LogFile -Pattern 'SETUP REQUIRED' -Quiet)) True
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

    # Plant synthetic files in DataDir: keep-me.txt must be archived; releases/, data/releases/, and setup-code.txt must NOT.
    New-Item -ItemType Directory -Force -Path (Join-Path $DataDir 'data\releases') | Out-Null
    Set-Content -Path (Join-Path $DataDir 'keep-me.txt') -Value 'keep-data' -NoNewline
    Set-Content -Path (Join-Path $DataDir 'releases\rel.bin') -Value 'release-artifact' -NoNewline
    Set-Content -Path (Join-Path $DataDir 'data\releases\nested.bin') -Value 'nested-release-artifact' -NoNewline

    # WIN-01: DoBackup without passphrase / < 12 chars fails before creating any zip.
    Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue
    $NonInteractive = $true
    $w01Empty = try { DoBackup 'win01' | Out-Null; $false } catch { $true }
    Check 'WIN-01 empty passphrase rejected' $w01Empty True
    $env:CENDORYX_BACKUP_PASSPHRASE = 'short-11ch'
    $w01Short = try { DoBackup 'win01' | Out-Null; $false } catch { $true }
    Check 'WIN-01 short passphrase (<12) rejected' $w01Short True
    Check 'WIN-01 no zip written on failure' (@(Get-ChildItem $Backups -Filter '*.zip' -ErrorAction SilentlyContinue).Count) 0

    # WIN-02: -Passphrase in argv rejected fail-closed without logging value.
    $scriptCopy = Join-Path $App 'setup-license-server.ps1'
    $argvProbe = 'fixture-argv-probe-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
    $pOutBk = & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $scriptCopy -Mode backup -Passphrase $argvProbe 2>&1
    CheckTrue 'WIN-02 backup -Passphrase rejected' ($LASTEXITCODE -ne 0) "rc=$LASTEXITCODE"
    Check 'WIN-02 backup probe absent from stdout/stderr' ((($pOutBk -join "`n").Contains($argvProbe))) False
    $pOutRs = & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $scriptCopy -Mode restore -Backup (Join-Path $testRoot 'nonexistent.zip') -Passphrase $argvProbe 2>&1
    CheckTrue 'WIN-02 restore -Passphrase rejected' ($LASTEXITCODE -ne 0) "rc=$LASTEXITCODE"
    Check 'WIN-02 restore probe absent from stdout/stderr' ((($pOutRs -join "`n").Contains($argvProbe))) False
    $logText = Get-Content -Raw $LogFile
    Check 'WIN-02 probe absent from setup.log' ($logText.Contains($argvProbe)) False

    # WIN-03: DoBackup with env var and with -PassphraseFile (encrypted A2, no plaintext conf, exclusions).
    $env:CENDORYX_BACKUP_PASSPHRASE = 'win03-env-passphrase-123'
    $bkEnv = DoBackup 'win03env'
    Check 'WIN-03 env cleared after DoBackup' (Test-Path Env:CENDORYX_BACKUP_PASSPHRASE) False
    $entriesEnv = ZipEntries $bkEnv
    Check 'WIN-03 archive contains db.dump' ($entriesEnv -contains 'db.dump') True
    Check 'WIN-03 archive contains license-server.conf.enc' ($entriesEnv -contains 'license-server.conf.enc') True
    Check 'WIN-03 archive omits plaintext license-server.conf' ($entriesEnv -contains 'license-server.conf') False

    $passFilePath = Join-Path $testRoot 'bk-pass.txt'
    Set-Content -Path $passFilePath -Value "win03-file-passphrase-123`r`n" -NoNewline -Encoding ASCII
    $PassphraseFile = $passFilePath
    $bk = DoBackup 'win03file'
    $PassphraseFile = ''
    $entriesFile = ZipEntries $bk
    Check 'WIN-03 (-PassphraseFile) omits plaintext conf' ($entriesFile -contains 'license-server.conf') False
    $checkDataDir = Join-Path $testRoot 'check-data-zip'
    New-Item -ItemType Directory -Force -Path $checkDataDir | Out-Null
    SafeExtractZip $bk $checkDataDir $false
    $dataEntries = ZipEntries (Join-Path $checkDataDir 'data.zip')
    Check 'WIN-03 data.zip includes keep-me.txt' ($dataEntries -contains 'keep-me.txt') True
    Check 'WIN-03 data.zip excludes setup-code.txt' ($dataEntries -contains 'setup-code.txt') False
    Check 'WIN-03 data.zip excludes releases/' (@($dataEntries | Where-Object { $_ -like 'releases/*' -or $_ -eq 'releases' -or $_ -like 'data/releases/*' -or $_ -eq 'data/releases' }).Count) 0
    Check 'WIN-03 active releases\rel.bin preserved on disk' (Test-Path (Join-Path $DataDir 'releases\rel.bin')) True
    Check 'WIN-03 active data\releases\nested.bin preserved on disk' (Test-Path (Join-Path $DataDir 'data\releases\nested.bin')) True

    # Parity check: SafeExtractZip($skipReservedData=$true) skips releases/* and data/releases/* during restore.
    $relZip = Join-Path $testRoot 'rel-restore-check.zip'
    $zfRel = [IO.Compression.ZipFile]::Open($relZip, [IO.Compression.ZipArchiveMode]::Create)
    try {
        foreach ($pair in @(@('keep-me.txt', 'keep'), @('releases/stale.bin', 'stale'), @('data/releases/nested.bin', 'nested'))) {
            $e = $zfRel.CreateEntry($pair[0])
            $sw = New-Object IO.StreamWriter($e.Open())
            $sw.Write($pair[1])
            $sw.Dispose()
        }
    } finally { $zfRel.Dispose() }
    $relOut = Join-Path $testRoot 'rel-extract-check'
    New-Item -ItemType Directory -Force -Path $relOut | Out-Null
    SafeExtractZip $relZip $relOut $true
    Check 'WIN-03 SafeExtractZip keeps keep-me.txt' (Test-Path (Join-Path $relOut 'keep-me.txt')) True
    Check 'WIN-03 SafeExtractZip skips releases/*' (Test-Path (Join-Path $relOut 'releases\stale.bin')) False
    Check 'WIN-03 SafeExtractZip skips data/releases/*' (Test-Path (Join-Path $relOut 'data\releases\nested.bin')) False

    # WIN-04 & WIN-05: DoPreUpgrade snapshot + fail-before-mutate check.
    $script:stoppedServices = New-Object System.Collections.Generic.List[string]
    $script:startedServices = New-Object System.Collections.Generic.List[string]
    $script:mockPgStatus = 'Running'
    function Get-Service {
        param($Name, $ErrorAction)
        if ($Name -eq $PgService) { return [pscustomobject]@{ Name = $Name; Status = $script:mockPgStatus } }
        if ($Name -in @($Service, $UpdaterService)) { return [pscustomobject]@{ Name = $Name; Status = 'Running' } }
        return $null
    }
    function Start-Service { param($Name) $script:startedServices.Add($Name) }
    function Stop-Service { param($Name, [switch]$Force, $ErrorAction) $script:stoppedServices.Add($Name) }

    # WIN-05: invalid PgBin aborts DoPreUpgrade BEFORE stopping/starting any service or creating $Snapshots.
    if (Test-Path -LiteralPath $Snapshots) { Remove-Item -Recurse -Force $Snapshots }
    $savedPgBin = $PgBin
    $PgBin = Join-Path $testRoot 'missing-pgbin'
    $w05Failed = try { DoPreUpgrade; $false } catch { $true }
    $PgBin = $savedPgBin
    Check 'WIN-05 DoPreUpgrade fails when PgBin invalid' $w05Failed True
    Check 'WIN-05 no services stopped on missing PgBin' $script:stoppedServices.Count 0
    Check 'WIN-05 no services started on missing PgBin' $script:startedServices.Count 0
    Check 'WIN-05 Snapshots dir not created on missing PgBin' (Test-Path -LiteralPath $Snapshots) False

    # WIN-05: stopped PostgreSQL service aborts DoPreUpgrade read-only without starting PG or creating $Snapshots.
    $script:mockPgStatus = 'Stopped'
    $w05PgStopped = try { DoPreUpgrade; $false } catch { $true }
    $script:mockPgStatus = 'Running'
    Check 'WIN-05 DoPreUpgrade fails when PostgreSQL service Stopped' $w05PgStopped True
    Check 'WIN-05 PostgreSQL not started on stopped-PG failure' $script:startedServices.Count 0
    Check 'WIN-05 no services stopped on stopped-PG failure' $script:stoppedServices.Count 0
    Check 'WIN-05 Snapshots dir not created on stopped-PG failure' (Test-Path -LiteralPath $Snapshots) False

    # WIN-05: pg_dump.exe failure aborts DoPreUpgrade before creating $Snapshots or stopping services.
    $badDumpBin = Join-Path $testRoot 'bad-pgdump-bin'
    New-Item -ItemType Directory -Force -Path $badDumpBin | Out-Null
    Copy-Item (Join-Path $savedPgBin '*') $badDumpBin -Force
    Copy-Item (Join-Path $env:windir 'System32\whoami.exe') (Join-Path $badDumpBin 'pg_dump.exe') -Force
    $PgBin = $badDumpBin
    $w05DumpFail = try { DoPreUpgrade; $false } catch { $true }
    $PgBin = $savedPgBin
    Check 'WIN-05 DoPreUpgrade fails when pg_dump.exe fails' $w05DumpFail True
    Check 'WIN-05 no services stopped on pg_dump failure' $script:stoppedServices.Count 0
    Check 'WIN-05 no services started on pg_dump failure' $script:startedServices.Count 0
    Check 'WIN-05 Snapshots dir not created on pg_dump failure' (Test-Path -LiteralPath $Snapshots) False

    # WIN-04: valid DoPreUpgrade writes local snapshot without plaintext conf and saves .pre-upgrade conf.
    $script:stoppedServices.Clear()
    DoPreUpgrade
    $snapFile = Get-ChildItem $Snapshots -Filter 'cendoryx-license-pre-upgrade-*.local.zip' | Select-Object -Last 1
    Check 'WIN-04 snapshot zip written in snapshots/' ([bool]$snapFile) True
    Check 'WIN-04 .pre-upgrade conf saved on host' (Test-Path ($Conf + '.pre-upgrade')) True
    $snapEntries = ZipEntries $snapFile.FullName
    Check 'WIN-04 snapshot has db.dump' ($snapEntries -contains 'db.dump') True
    Check 'WIN-04 snapshot has snapshot-manifest.json' ($snapEntries -contains 'snapshot-manifest.json') True
    Check 'WIN-04 snapshot has NO license-server.conf' ($snapEntries -contains 'license-server.conf') False
    Check 'WIN-04 snapshot has NO license-server.conf.enc' ($snapEntries -contains 'license-server.conf.enc') False
    $snapCheckDir = Join-Path $testRoot 'check-snap'
    New-Item -ItemType Directory -Force -Path $snapCheckDir | Out-Null
    SafeExtractZip $snapFile.FullName $snapCheckDir $false
    $manifest = Get-Content -Raw (Join-Path $snapCheckDir 'snapshot-manifest.json') | ConvertFrom-Json
    Check 'WIN-04 manifest kind' $manifest.kind 'local-pre-upgrade'
    Check 'WIN-04 manifest has_bootstrap' $manifest.has_bootstrap False
    $snapDataEntries = ZipEntries (Join-Path $snapCheckDir 'data.zip')
    Check 'WIN-04 snapshot data.zip excludes setup-code.txt' ($snapDataEntries -contains 'setup-code.txt') False
    Check 'WIN-04 snapshot data.zip excludes releases/' (@($snapDataEntries | Where-Object { $_ -like 'releases/*' }).Count) 0

    # DoPreUpgrade stops Postgres; restart the test cluster for pre-mutation DoRestore checks.
    PgStart

    # Restore mocks for DoRestore tests.
    function EnsureService { }
    function EnsureFirewall { }
    function EnsureRecoveryTask { }
    function EnsurePostgres { WaitPostgres }
    function Start-Service { param($Name) if ($Name -eq $Service -and -not (ServerStart)) { throw 'restored server not ready' } }
    function Stop-Service { param($Name, [switch]$Force, $ErrorAction) }
    function Get-Service { param($Name, $ErrorAction) $null }

    # WIN-06 (part 1): Wrong passphrase fails BEFORE dropping DB or overwriting Conf or leaving %TEMP% stage.
    $confHashBefore = (Get-FileHash $Conf -Algorithm SHA256).Hash
    $stageBefore = @(Get-ChildItem $env:TEMP -Filter 'cdx-ls-restore-*' -ErrorAction SilentlyContinue).Count
    $env:CENDORYX_BACKUP_PASSPHRASE = 'wrong-passphrase-123'
    $Backup = $bk
    $w06Wrong = try { DoRestore; $false } catch { $true }
    Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue
    Check 'WIN-06 wrong passphrase rejected' $w06Wrong True
    Check 'WIN-06 DB untouched after wrong passphrase' (Facts) $before
    Check 'WIN-06 conf untouched after wrong passphrase' ((Get-FileHash $Conf -Algorithm SHA256).Hash) $confHashBefore
    Check 'WIN-06 staging dir cleaned up' (@(Get-ChildItem $env:TEMP -Filter 'cdx-ls-restore-*' -ErrorAction SilentlyContinue).Count) $stageBefore

    # WIN-08: Ambiguous archive, corrupt dump, and path traversal fail-closed BEFORE mutating DB/Conf.
    $ambigZip = Join-Path $testRoot 'ambiguous.zip'
    $ambigStage = Join-Path $testRoot 'ambig-src'
    New-Item -ItemType Directory -Force -Path $ambigStage | Out-Null
    SafeExtractZip $bk $ambigStage $false
    Copy-Item $Conf (Join-Path $ambigStage 'license-server.conf')
    WriteZipAtomic $ambigZip @((Join-Path $ambigStage 'db.dump'), (Join-Path $ambigStage 'license-server.conf'), (Join-Path $ambigStage 'license-server.conf.enc'), (Join-Path $ambigStage 'data.zip')) $false
    $Backup = $ambigZip
    $w08Ambig = try { DoRestore; $false } catch { $true }
    Check 'WIN-08 ambiguous archive rejected' $w08Ambig True
    Check 'WIN-08 DB untouched after ambiguous archive' (Facts) $before

    $corruptZip = Join-Path $testRoot 'corrupt.zip'
    $corruptStage = Join-Path $testRoot 'corrupt-src'
    New-Item -ItemType Directory -Force -Path $corruptStage | Out-Null
    Set-Content -Path (Join-Path $corruptStage 'db.dump') -Value 'NOT-A-PG-DUMP' -NoNewline
    Copy-Item $Conf (Join-Path $corruptStage 'license-server.conf')
    WriteZipAtomic $corruptZip @((Join-Path $corruptStage 'db.dump'), (Join-Path $corruptStage 'license-server.conf')) $false
    $Backup = $corruptZip
    $w08Corrupt = try { DoRestore; $false } catch { $true }
    Check 'WIN-08 corrupt db.dump rejected' $w08Corrupt True
    Check 'WIN-08 DB untouched after corrupt db.dump' (Facts) $before

    $travZip = Join-Path $testRoot 'traversal.zip'
    $zfTrav = [IO.Compression.ZipFile]::Open($travZip, [IO.Compression.ZipArchiveMode]::Create)
    $eTrav = $zfTrav.CreateEntry('..\evil.txt')
    $swTrav = New-Object IO.StreamWriter($eTrav.Open())
    $swTrav.Write('evil')
    $swTrav.Dispose()
    $zfTrav.Dispose()
    $Backup = $travZip
    $w08Trav = try { DoRestore; $false } catch { $true }
    Check 'WIN-08 traversal archive rejected' $w08Trav True

    # WIN-09 (part 1): Local snapshot rejected on empty host AND without -UseLocalConf.
    $Backup = $snapFile.FullName
    $UseLocalConf = $false
    $w09NoFlag = try { DoRestore; $false } catch { $true }
    Check 'WIN-09 local snapshot rejected without -UseLocalConf' $w09NoFlag True
    Check 'WIN-09 DB untouched without -UseLocalConf' (Facts) $before

    # WIN-06 (part 2): Wipe host and restore encrypted A2 archive with right passphrase.
    PgStop
    Remove-Item -Recurse -Force $PgData, $DataDir
    Remove-Item $Conf, ($Conf + '.pre-upgrade') -ErrorAction SilentlyContinue
    InitCluster
    PgStart

    # WIN-09 (part 2): Empty host with -UseLocalConf must still fail-closed because $Conf is missing.
    $UseLocalConf = $true
    $Backup = $snapFile.FullName
    $w09Empty = try { DoRestore; $false } catch { $true }
    $UseLocalConf = $false
    Check 'WIN-09 local snapshot rejected on empty host even with -UseLocalConf' $w09Empty True

    $Backup = $bk
    $PassphraseFile = $passFilePath
    DoRestore
    $PassphraseFile = ''
    Check 'WIN-06 encrypted restore brings back migrations, setup state, and authority key' (Facts) $before
    Check 'WIN-06 restored DataDir has keep-me.txt' (Test-Path (Join-Path $DataDir 'keep-me.txt')) True
    ServerStop

    # WIN-06 (part 3): End-to-end in-place DoRestore preserves active releases\ and data\releases\ while skipping archive releases and cleaning stale files.
    $inPlaceStage = Join-Path $testRoot 'inplace-src'
    $inPlaceDataDir = Join-Path $inPlaceStage 'data-src'
    New-Item -ItemType Directory -Force -Path $inPlaceDataDir | Out-Null
    SafeExtractZip $bk $inPlaceStage $false
    SafeExtractZip (Join-Path $inPlaceStage 'data.zip') $inPlaceDataDir $false
    New-Item -ItemType Directory -Force -Path (Join-Path $inPlaceDataDir 'Releases'), (Join-Path $inPlaceDataDir 'Data\Releases'), (Join-Path $inPlaceDataDir 'sub\releases') | Out-Null
    Set-Content -Path (Join-Path $inPlaceDataDir 'Releases\stale.bin') -Value 'stale' -NoNewline
    Set-Content -Path (Join-Path $inPlaceDataDir 'Data\Releases\stale-nested.bin') -Value 'stale-nested' -NoNewline
    Set-Content -Path (Join-Path $inPlaceDataDir 'sub\releases\keep-sub.txt') -Value 'keep-sub-release' -NoNewline
    $inPlaceDataZip = Join-Path $inPlaceStage 'data.zip'
    Remove-Item -LiteralPath $inPlaceDataZip -Force
    $zfIp = [IO.Compression.ZipFile]::Open($inPlaceDataZip, [IO.Compression.ZipArchiveMode]::Create)
    try {
        $ipBase = ((Resolve-Path -LiteralPath $inPlaceDataDir).Path).TrimEnd('\', '/')
        foreach ($f in (Get-ChildItem -LiteralPath $inPlaceDataDir -Recurse -File -Force)) {
            $r = $f.FullName.Substring($ipBase.Length).TrimStart('\', '/').Replace('\', '/')
            [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zfIp, $f.FullName, $r, [IO.Compression.CompressionLevel]::Optimal) | Out-Null
        }
    } finally { $zfIp.Dispose() }
    $inPlaceZip = Join-Path $testRoot 'inplace-legacy-rel.zip'
    WriteZipAtomic $inPlaceZip @((Join-Path $inPlaceStage 'db.dump'), (Join-Path $inPlaceStage 'license-server.conf.enc'), $inPlaceDataZip) $false

    New-Item -ItemType Directory -Force -Path (Join-Path $DataDir 'releases'), (Join-Path $DataDir 'data\releases') | Out-Null
    Set-Content -Path (Join-Path $DataDir 'releases\active-rel.bin') -Value 'active-rel' -NoNewline
    Set-Content -Path (Join-Path $DataDir 'data\releases\active-nested.bin') -Value 'active-nested' -NoNewline
    Set-Content -Path (Join-Path $DataDir 'stale-host.txt') -Value 'stale-host' -NoNewline

    $Backup = $inPlaceZip
    $PassphraseFile = $passFilePath
    DoRestore
    $PassphraseFile = ''
    Check 'WIN-06 in-place DoRestore preserves active releases\active-rel.bin' (Get-Content -Raw (Join-Path $DataDir 'releases\active-rel.bin')) 'active-rel'
    Check 'WIN-06 in-place DoRestore preserves active data\releases\active-nested.bin' (Get-Content -Raw (Join-Path $DataDir 'data\releases\active-nested.bin')) 'active-nested'
    Check 'WIN-06 in-place DoRestore skips archive Releases\stale.bin' (Test-Path (Join-Path $DataDir 'releases\stale.bin')) False
    Check 'WIN-06 in-place DoRestore skips archive Data\Releases\stale-nested.bin' (Test-Path (Join-Path $DataDir 'data\releases\stale-nested.bin')) False
    Check 'WIN-06 in-place DoRestore restores anchored sub\releases\keep-sub.txt' (Get-Content -Raw (Join-Path $DataDir 'sub\releases\keep-sub.txt')) 'keep-sub-release'
    Check 'WIN-06 in-place DoRestore cleans stale-host.txt' (Test-Path (Join-Path $DataDir 'stale-host.txt')) False
    ServerStop

    # WIN-07: Synthetic legacy plaintext archive restores with warning + setup-code cleanup; -RejectLegacyPlaintext blocks it.
    $legacyZip = Join-Path $testRoot 'legacy.zip'
    $legacyStage = Join-Path $testRoot 'legacy-src'
    $legacyData = Join-Path $legacyStage 'data-dir'
    New-Item -ItemType Directory -Force -Path $legacyData | Out-Null
    Copy-Item (Join-Path $ambigStage 'db.dump') (Join-Path $legacyStage 'db.dump')
    Copy-Item $Conf (Join-Path $legacyStage 'license-server.conf')
    Set-Content -Path (Join-Path $legacyData 'setup-code.txt') -Value 'LEAKED-CODE' -NoNewline
    Set-Content -Path (Join-Path $legacyData 'keep-me.txt') -Value 'keep-legacy' -NoNewline
    $zfLegData = [IO.Compression.ZipFile]::Open((Join-Path $legacyStage 'data.zip'), [IO.Compression.ZipArchiveMode]::Create)
    [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zfLegData, (Join-Path $legacyData 'setup-code.txt'), 'setup-code.txt') | Out-Null
    [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zfLegData, (Join-Path $legacyData 'keep-me.txt'), 'keep-me.txt') | Out-Null
    $zfLegData.Dispose()
    WriteZipAtomic $legacyZip @((Join-Path $legacyStage 'db.dump'), (Join-Path $legacyStage 'license-server.conf'), (Join-Path $legacyStage 'data.zip')) $false

    $Backup = $legacyZip
    $RejectLegacyPlaintext = $true
    $w07Rejected = try { DoRestore; $false } catch { $true }
    $RejectLegacyPlaintext = $false
    Check 'WIN-07 -RejectLegacyPlaintext rejects legacy archive' $w07Rejected True

    PgStop
    Remove-Item -Recurse -Force $PgData, $DataDir
    Remove-Item $Conf
    InitCluster
    PgStart
    $bkCountBefore = @(Get-ChildItem $Backups -Filter '*.zip' -ErrorAction SilentlyContinue).Count
    $Backup = $legacyZip
    DoRestore
    Check 'WIN-07 legacy restore restores facts' (Facts) $before
    Check 'WIN-07 legacy warning logged' ([bool](Select-String -Path $LogFile -Pattern 'LEGACY PLAINTEXT BACKUP' -Quiet)) True
    $scAfter = if (Test-Path (Join-Path $DataDir 'setup-code.txt')) { Get-Content -Raw (Join-Path $DataDir 'setup-code.txt') } else { '' }
    Check 'WIN-07 archived setup-code.txt (LEAKED-CODE) not restored' ($scAfter -eq 'LEAKED-CODE') False
    Check 'WIN-07 no new backup zip created' (@(Get-ChildItem $Backups -Filter '*.zip' -ErrorAction SilentlyContinue).Count) $bkCountBefore
    ServerStop

    # WIN-09 (part 3): Same-host restore from local snapshot with -UseLocalConf after DB mutation.
    Psql $Db @('-c', 'DELETE FROM license_authority_key') | Out-Null
    $UseLocalConf = $true
    $Backup = $snapFile.FullName
    DoRestore
    $UseLocalConf = $false
    Check 'WIN-09 same-host snapshot restore brings back facts' (Facts) $before
    ServerStop

    # N-1 -> N transition detection: warn non-destructively on legacy backups\cendoryx-license-pre-upgrade-*.zip.
    $legacyPreUp = Join-Path $Backups 'cendoryx-license-pre-upgrade-20260101T000000Z.zip'
    Copy-Item $legacyZip $legacyPreUp -Force
    WarnLegacyPreUpgradeArchives
    Check 'N-1 -> N legacy pre-upgrade warning logged' ([bool](Select-String -Path $LogFile -Pattern 'legacy N-1 pre-upgrade archive contains plaintext license-server\.conf' -Quiet)) True
    Check 'N-1 -> N legacy pre-upgrade file preserved (non-destructive)' (Test-Path $legacyPreUp) True

    # WIN-10: Type E restore contract (-RecoveryPack), argv hygiene, and SCM failureflag wiring (mocked).
    $recProbe = 'fixture-rec-probe-' + [guid]::NewGuid().ToString('N').Substring(0, 8)
    $pOutRec = & powershell.exe -NoProfile -ExecutionPolicy Bypass -File $scriptCopy -Mode restore -Backup $bk -RecoveryPack (Join-Path $testRoot 'missing.json') -RecoveryPassphrase $recProbe 2>&1
    CheckTrue 'WIN-10 -RecoveryPassphrase argv rejected' ($LASTEXITCODE -ne 0) "rc=$LASTEXITCODE"
    Check 'WIN-10 recovery probe absent from stdout/stderr' ((($pOutRec -join "`n").Contains($recProbe))) False
    Check 'WIN-10 recovery probe absent from setup.log' ((Get-Content -Raw $LogFile).Contains($recProbe)) False

    # Mock Invoke-ScExe to verify EnsureService emits failureflag 1 for service and updater without mutating host services.
    $script:scCalls = New-Object System.Collections.Generic.List[string]
    function Invoke-ScExe { param([string]$commandLine) $script:scCalls.Add($commandLine) }
    $fakeUpd = Join-Path $App 'cendoryx-updater.exe'
    $hadFakeUpd = Test-Path -LiteralPath $fakeUpd
    if (-not $hadFakeUpd) { Set-Content -Path $fakeUpd -Value 'stub' -NoNewline }
    try {
        & $realEnsureService
    } finally {
        if (-not $hadFakeUpd) { Remove-Item -LiteralPath $fakeUpd -Force -ErrorAction SilentlyContinue }
    }
    Check 'WIN-10 EnsureService sets failureflag 1 on CendoryxLicenseServer' (@($script:scCalls | Where-Object { $_ -eq "failureflag $Service 1" }).Count -ge 1) True
    Check 'WIN-10 EnsureService sets failureflag 1 on CendoryxLicenseUpdater' (@($script:scCalls | Where-Object { $_ -eq "failureflag $UpdaterService 1" }).Count -ge 1) True

    # Create a real recovery pack + operator with 2FA sealed under old master key, snapshot DB, then restore Type E under a new master key.
    $oldMasterLine = (Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_MASTER_KEY=').Line
    $pubKeyBefore = Scalar $Db 'SELECT public_key FROM license_authority_key WHERE active = true'
    Check 'WIN-10 server started for recovery pack export' (ServerStart) True
    $setupCode = (Get-Content -Raw (Join-Path $DataDir 'setup-code.txt')).Trim()
    $recPassVal = 'win10-recovery-passphrase-123'
    $recBody = @{ code = $setupCode; passphrase = $recPassVal } | ConvertTo-Json
    $recResp = Invoke-WebRequest -UseBasicParsing -Method Post -Uri "http://127.0.0.1:$HttpPort/v1/setup/recovery-pack" -ContentType 'application/json' -Body $recBody
    $recPackObj = ($recResp.Content | ConvertFrom-Json).recovery_pack
    $recPackPath = Join-Path $testRoot 'win10-recovery.json'
    [IO.File]::WriteAllText($recPackPath, ($recPackObj | ConvertTo-Json -Depth 10), (New-Object Text.UTF8Encoding $false))
    ServerStop

    Exec (Join-Path $App 'cendoryx-license-server.exe') @('-config', $Conf, 'bootstrap-operator', '--email', 'win10@vendor.example', '--password', 'win10-operator-pass-123') | Out-Null
    $snapTypeE = CreateLocalPreUpgradeSnapshot
    $factsTypeE = Facts

    # Wrong recovery passphrase fails BEFORE dropping DB or changing $Conf.
    $confHashTypeE = (Get-FileHash $Conf -Algorithm SHA256).Hash
    $Backup = $snapTypeE
    $RecoveryPack = $recPackPath
    $env:CENDORYX_RECOVERY_PASSPHRASE = 'wrong-recovery-passphrase-123'
    $w10Wrong = try { DoRestore; $false } catch { $true }
    Remove-Item Env:CENDORYX_RECOVERY_PASSPHRASE -ErrorAction SilentlyContinue
    $RecoveryPack = ''
    Check 'WIN-10 wrong recovery passphrase rejected before mutation' $w10Wrong True
    Check 'WIN-10 DB untouched after wrong recovery passphrase' (Facts) $factsTypeE
    Check 'WIN-10 conf untouched after wrong recovery passphrase' ((Get-FileHash $Conf -Algorithm SHA256).Hash) $confHashTypeE

    # Wipe host completely and perform Type E restore with -RecoveryPack + -RecoveryPassphraseFile.
    PgStop
    Remove-Item -Recurse -Force $PgData, $DataDir
    Remove-Item $Conf, ($Conf + '.pre-upgrade') -ErrorAction SilentlyContinue
    InitCluster
    PgStart

    $recPassFilePath = Join-Path $testRoot 'rec-pass.txt'
    [IO.File]::WriteAllText($recPassFilePath, $recPassVal, (New-Object Text.UTF8Encoding $false))
    $Backup = $snapTypeE
    $RecoveryPack = $recPackPath
    $RecoveryPassphraseFile = $recPassFilePath
    DoRestore
    $RecoveryPack = ''
    $RecoveryPassphraseFile = ''
    $newMasterLine = (Select-String -Path $Conf -Pattern '^CENDORYX_CENTRAL_MASTER_KEY=').Line
    Check 'WIN-10 Type E generated new master key' ($newMasterLine -ne $oldMasterLine) True
    Check 'WIN-10 Type E preserved authority public key' (Scalar $Db 'SELECT public_key FROM license_authority_key WHERE active = true') $pubKeyBefore
    Check 'WIN-10 Type E cleared unreadable operator TOTP' (Scalar $Db "SELECT totp_secret_sealed FROM license_operator WHERE email='win10@vendor.example'") ''
    $loginBody = @{ email = 'win10@vendor.example'; password = 'win10-operator-pass-123' } | ConvertTo-Json
    $loginResp = Invoke-WebRequest -UseBasicParsing -Method Post -Uri "http://127.0.0.1:$HttpPort/v1/auth/login" -ContentType 'application/json' -Body $loginBody
    Check 'WIN-10 Type E operator login requires TOTP re-enrollment' ([bool]($loginResp.Content -match '"totp_enrollment_required":true')) True
    ServerStop
} finally {
    ServerStop
    PgStop
    StopStrayPostgres
    Remove-Item Env:CENDORYX_LS_TEST_ROOT, Env:CENDORYX_LS_TEST_PGPORT, Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $testRoot -ErrorAction SilentlyContinue
}
if ($script:fails -gt 0) { exit 1 }
Write-Output 'PASS check-license-server-unelevated'
