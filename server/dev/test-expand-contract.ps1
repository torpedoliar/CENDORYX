# Expand/Contract backward-compatibility guard (pilot plan Task 15):
#   Builds N-1 binaries (default: HEAD~1 via temporary git worktree) for `cendoryx` and
#   `cendoryx-license-server`, applies CURRENT (schema N) migrations (`migrations/` and
#   `migrations-central/`), boots both N-1 binaries against schema N, and runs smoke tests.
#
# Usage:
#   pwsh -File server/dev/test-expand-contract.ps1 -PgHost 127.0.0.1 -PgPort 55434 -PgUser postgres -PgPassword ""
param(
    [string]$PrevRef = 'HEAD~1',
    [string]$PgHost = '127.0.0.1',
    [int]$PgPort = 5432,
    [string]$PgUser = 'cendoryx_migrator',
    [string]$PgPassword = 'local-development-only',
    [string]$PgBinDir = '',
    [string]$TempRoot = ''
)
$ErrorActionPreference = 'Stop'
$repo = Split-Path (Split-Path $PSScriptRoot -Parent) -Parent
if ([string]::IsNullOrWhiteSpace($TempRoot)) {
    $TempRoot = if ($IsWindows -or $env:OS -eq 'Windows_NT') { 'E:\gotmp-k2\ec-guard' } else { '/tmp/cdx-ec-guard' }
}
$wtDir = Join-Path $TempRoot 'wt-prev'
$exeExt = if ($IsWindows -or $env:OS -eq 'Windows_NT') { '.exe' } else { '' }
$psql = if ($PgBinDir) { Join-Path $PgBinDir "psql$exeExt" } else { 'psql' }

$prevSha = ((& git -C $repo rev-parse --short $PrevRef) | Out-String).Trim()
if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace($prevSha)) {
    throw "Cannot resolve previous revision $PrevRef"
}
Write-Output "=== Expand/Contract Guard: N-1 ($PrevRef=$prevSha) against schema N (workspace HEAD) ==="

$suffix = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
$dbMdm = "ec_mdm_$suffix"
$dbLS = "ec_ls_$suffix"

function Invoke-Psql([string]$db, [string[]]$argsExtra) {
    if (-not [string]::IsNullOrEmpty($PgPassword)) { $env:PGPASSWORD = $PgPassword }
    $baseArgs = @('-h', $PgHost, '-p', "$PgPort", '-U', $PgUser, '-d', $db, '-v', 'ON_ERROR_STOP=1')
    $out = & $psql @baseArgs @argsExtra 2>&1
    if ($LASTEXITCODE -ne 0) { throw "psql ($db) failed: $($out | Out-String)" }
    return $out
}

function Get-FreePort {
    $l = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    $l.Start(); $p = $l.LocalEndpoint.Port; $l.Stop(); return $p
}

$pCdx = $null
$pLS = $null
try {
    if (Test-Path $TempRoot) {
        if (Test-Path (Join-Path $wtDir '.git')) {
            & git -C $repo worktree remove --force $wtDir *> $null
        }
        Remove-Item -Recurse -Force $TempRoot -ErrorAction SilentlyContinue
    }
    New-Item -ItemType Directory -Force $TempRoot | Out-Null

    # 1. Worktree N-1 & compile binaries
    & git -C $repo worktree add --detach $wtDir $PrevRef | Out-Null
    if ($LASTEXITCODE -ne 0) { throw "git worktree add $PrevRef failed" }

    # Ensure embedded web placeholder exists cleanly in worktree (git already tracks README.txt)
    $prevCdxBin = Join-Path $TempRoot "cendoryx-prev$exeExt"
    $prevLSBin = Join-Path $TempRoot "cendoryx-ls-prev$exeExt"
    Push-Location (Join-Path $wtDir 'server')
    try {
        go build -buildvcs=false -o $prevCdxBin ./cmd/cendoryx
        if ($LASTEXITCODE -ne 0) { throw "compile N-1 cendoryx failed" }
        go build -buildvcs=false -o $prevLSBin ./cmd/central
        if ($LASTEXITCODE -ne 0) { throw "compile N-1 cendoryx-license-server failed" }
    } finally { Pop-Location }
    Write-Output "ok   built N-1 binaries from $prevSha"

    # 2. Provision fresh PostgreSQL DBs and apply ALL schema N migrations
    Invoke-Psql 'postgres' @('-c', "CREATE DATABASE $dbMdm;") | Out-Null
    Invoke-Psql 'postgres' @('-c', "CREATE DATABASE $dbLS;") | Out-Null

    $mdmMigs = Get-ChildItem (Join-Path $repo 'server/migrations') -Filter '*.sql' | Sort-Object Name
    foreach ($f in $mdmMigs) { Invoke-Psql $dbMdm @('-q', '-f', $f.FullName) | Out-Null }
    Invoke-Psql $dbMdm @('-q', '-f', (Join-Path $repo 'server/dev/app-role.sql')) | Out-Null

    $lsMigs = Get-ChildItem (Join-Path $repo 'server/migrations-central') -Filter '*.sql' | Sort-Object Name
    foreach ($f in $lsMigs) { Invoke-Psql $dbLS @('-q', '-f', $f.FullName) | Out-Null }
    Write-Output "ok   applied schema N ($($mdmMigs.Count) mdm migrations, $($lsMigs.Count) central migrations)"

    # 3. Boot N-1 cendoryx against schema N and run smoke checks
    $cdxPort = Get-FreePort
    $agentPort = Get-FreePort
    $cdxData = Join-Path $TempRoot 'cdx-data'
    New-Item -ItemType Directory -Force $cdxData | Out-Null

    $pwUrl = if ($PgPassword) { ":$PgPassword" } else { "" }
    $mdmConn = "postgres://cendoryx_app:local-development-only@${PgHost}:${PgPort}/${dbMdm}?sslmode=disable"
    $lsConn = "postgres://${PgUser}${pwUrl}@${PgHost}:${PgPort}/${dbLS}?sslmode=disable"
    $mkBytes = [byte[]]::new(32); [Security.Cryptography.RandomNumberGenerator]::Fill($mkBytes)
    $mkB64 = [Convert]::ToBase64String($mkBytes)

    $cdxLog = Join-Path $TempRoot 'cdx-prev.log'
    $cdxErr = Join-Path $TempRoot 'cdx-prev.err.log'
    $cdxEnv = @{
        CENDORYX_DATABASE_URL      = $mdmConn
        CENDORYX_LISTEN_ADDR       = "127.0.0.1:$cdxPort"
        CENDORYX_AGENT_LISTEN_ADDR = "127.0.0.1:$agentPort"
        CENDORYX_DATA_DIR          = $cdxData
        CENDORYX_MASTER_KEY        = $mkB64
        CENDORYX_AUTH_ENABLED      = '1'
    }
    $psiCdx = [Diagnostics.ProcessStartInfo]::new($prevCdxBin)
    $psiCdx.UseShellExecute = $false
    $psiCdx.RedirectStandardOutput = $true
    $psiCdx.RedirectStandardError = $true
    foreach ($kv in $cdxEnv.GetEnumerator()) { $psiCdx.Environment[$kv.Key] = $kv.Value }
    $pCdx = [Diagnostics.Process]::Start($psiCdx)

    $readyCdx = $false
    for ($i = 0; $i -lt 40; $i++) {
        Start-Sleep -Milliseconds 250
        try {
            $r = Invoke-RestMethod "http://127.0.0.1:$cdxPort/readyz" -TimeoutSec 2
            if ($r.status -eq 'ready') { $readyCdx = $true; break }
        } catch { }
    }
    if (-not $readyCdx) {
        $errTxt = $pCdx.StandardError.ReadToEnd()
        throw "N-1 cendoryx failed /readyz against schema N: $errTxt"
    }
    $hz = Invoke-RestMethod "http://127.0.0.1:$cdxPort/healthz"
    if ($hz.status -ne 'ok') { throw "N-1 cendoryx /healthz bad" }
    $st = Invoke-RestMethod "http://127.0.0.1:$cdxPort/v1/setup"
    if ($null -eq $st.required) { throw "N-1 cendoryx /v1/setup unexpected" }
    Write-Output "ok   N-1 cendoryx smoke checks against schema N (/healthz, /readyz, /v1/setup)"

    # 4. Boot N-1 cendoryx-license-server against schema N and run smoke checks
    $lsPort = Get-FreePort
    $lsData = Join-Path $TempRoot 'ls-data'
    New-Item -ItemType Directory -Force $lsData | Out-Null

    $psiLS = [Diagnostics.ProcessStartInfo]::new($prevLSBin)
    $psiLS.UseShellExecute = $false
    $psiLS.RedirectStandardOutput = $true
    $psiLS.RedirectStandardError = $true
    $psiLS.Environment['CENDORYX_CENTRAL_DATABASE_URL'] = $lsConn
    $psiLS.Environment['CENDORYX_CENTRAL_MASTER_KEY'] = $mkB64
    $psiLS.Environment['CENDORYX_CENTRAL_LISTEN_ADDR'] = "127.0.0.1:$lsPort"
    $psiLS.Environment['CENDORYX_CENTRAL_DATA_DIR'] = $lsData
    $pLS = [Diagnostics.Process]::Start($psiLS)

    $readyLS = $false
    for ($i = 0; $i -lt 40; $i++) {
        Start-Sleep -Milliseconds 250
        try {
            $r = Invoke-RestMethod "http://127.0.0.1:$lsPort/readyz" -TimeoutSec 2
            if ($r.status -eq 'ready') { $readyLS = $true; break }
        } catch { }
    }
    if (-not $readyLS) {
        $errTxt = $pLS.StandardError.ReadToEnd()
        throw "N-1 cendoryx-license-server failed /readyz against schema N: $errTxt"
    }
    $setupCode = ([IO.File]::ReadAllText((Join-Path $lsData 'setup-code.txt'))).Trim()
    $verifyResp = Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:$lsPort/v1/setup/verify" -ContentType 'application/json' -Body (@{ code = $setupCode } | ConvertTo-Json)
    if (-not $verifyResp.valid) { throw "N-1 setup/verify failed against schema N" }
    $totpResp = Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:$lsPort/v1/setup/totp" -ContentType 'application/json' -Body (@{ email = 'ec@vendor.example' } | ConvertTo-Json)
    if ([string]::IsNullOrWhiteSpace($totpResp.totp_secret)) { throw "N-1 setup/totp failed against schema N" }
    $packResp = Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:$lsPort/v1/setup/recovery-pack" -ContentType 'application/json' -Body (@{ code = $setupCode; passphrase = 'expand-contract-pass-2026' } | ConvertTo-Json)
    if (-not $packResp.recovery_pack) { throw "N-1 recovery-pack failed against schema N" }

    # Compute current 6-digit TOTP using server helper `cmd/totp` to complete setup & test login/CRUD on N-1!
    Push-Location (Join-Path $repo 'server')
    try {
        $totpCode = ((go run ./cmd/totp -secret $totpResp.totp_secret) | Out-String).Trim()
    } finally { Pop-Location }
    $compResp = Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:$lsPort/v1/setup/complete" -ContentType 'application/json' -Body (@{
        code = $setupCode; email = 'ec@vendor.example'; display_name = 'EC Owner'; password = 'ec-password-2026';
        totp_secret = $totpResp.totp_secret; totp_code = $totpCode
    } | ConvertTo-Json)
    if ($compResp.status -ne 'completed') { throw "N-1 setup/complete failed against schema N" }

    $sess = $null
    $loginResp = Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:$lsPort/v1/auth/login" -ContentType 'application/json' -SessionVariable sess -Body (@{
        email = 'ec@vendor.example'; password = 'ec-password-2026'; totp_code = $totpCode
    } | ConvertTo-Json)
    if ($loginResp.operator.email -ne 'ec@vendor.example') { throw "N-1 login failed against schema N" }
    $custResp = Invoke-RestMethod -Method Post -Uri "http://127.0.0.1:$lsPort/v1/customers" -WebSession $sess -ContentType 'application/json' -Body (@{ name = 'PT ExpandContract' } | ConvertTo-Json)
    if (-not $custResp.id) { throw "N-1 create customer failed against schema N" }
    $opsList = Invoke-RestMethod -Method Get -Uri "http://127.0.0.1:$lsPort/v1/operators" -WebSession $sess
    if ($opsList.operators.Count -lt 1) { throw "N-1 list operators failed against schema N" }
    $instList = Invoke-RestMethod -Method Get -Uri "http://127.0.0.1:$lsPort/v1/installations" -WebSession $sess
    if ($null -eq $instList.installations) { throw "N-1 list installations failed against schema N" }

    Write-Output "ok   N-1 cendoryx-license-server smoke checks against schema N (/readyz, setup, login, customers, operators, installations)"
    Write-Output "PASS expand-contract guard (N-1=$prevSha against schema N)"
} finally {
    if ($pCdx -and -not $pCdx.HasExited) { try { $pCdx.Kill($true); $pCdx.WaitForExit(3000) } catch {} }
    if ($pLS -and -not $pLS.HasExited) { try { $pLS.Kill($true); $pLS.WaitForExit(3000) } catch {} }
    try { Invoke-Psql 'postgres' @('-c', "DROP DATABASE IF EXISTS $dbMdm WITH (FORCE);") | Out-Null } catch {}
    try { Invoke-Psql 'postgres' @('-c', "DROP DATABASE IF EXISTS $dbLS WITH (FORCE);") | Out-Null } catch {}
    if (Test-Path (Join-Path $wtDir '.git')) { & git -C $repo worktree remove --force $wtDir *> $null }
    if (Test-Path $TempRoot) { Remove-Item -Recurse -Force $TempRoot -ErrorAction SilentlyContinue }
    Remove-Item Env:PGPASSWORD -ErrorAction SilentlyContinue
}
