# Encrypted backup for Cendoryx MDM production Docker Compose stack (Windows/PowerShell).
# Captures PostgreSQL (pg_dump -Fc + pg_restore -l), cendoryx_data, cendoryx_apk,
# and encrypted .env (Argon2id + AES-256-GCM via cendoryx-admin).
#
# Usage:
#   pwsh -File deploy/backup.ps1 [-ProjectName <name>] [-ComposeFile deploy/compose.prod.yml]
#                                [-EnvFile deploy/.env] [-OutDir deploy/backups] [-PassphraseFile <path>]
param(
  [string]$ProjectName = $env:COMPOSE_PROJECT_NAME,
  [string]$ComposeFile = (Join-Path $PSScriptRoot 'compose.prod.yml'),
  [string]$EnvFile = $(if ($env:CENDORYX_ENV_FILE) { $env:CENDORYX_ENV_FILE } else { Join-Path $PSScriptRoot '.env' }),
  [string]$OutDir = (Join-Path $PSScriptRoot 'backups'),
  [string]$PassphraseFile = ''
)
$ErrorActionPreference = 'Stop'

if (-not (Test-Path $ComposeFile -PathType Leaf)) { throw "compose file not found: $ComposeFile" }
if (-not (Test-Path $EnvFile -PathType Leaf)) { throw "env file not found: $EnvFile" }
$envItem = Get-Item $EnvFile -Force
if ($envItem.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw "env file must not be a symlink: $EnvFile" }

function Read-EnvKey([string]$Path, [string]$Key) {
  $val = ''
  foreach ($line in Get-Content -Path $Path) {
    $t = $line.Trim()
    if (-not $t -or $t.StartsWith('#')) { continue }
    $idx = $t.IndexOf('=')
    if ($idx -le 0) { continue }
    $k = $t.Substring(0, $idx).Trim()
    if ($k -eq $Key) {
      $v = $t.Substring($idx + 1).Trim()
      if (($v.StartsWith('"') -and $v.EndsWith('"')) -or ($v.StartsWith("'") -and $v.EndsWith("'"))) {
        $v = $v.Substring(1, $v.Length - 2)
      }
      $val = $v
    }
  }
  return $val
}

if ([string]::IsNullOrWhiteSpace($ProjectName)) {
  $ProjectName = Read-EnvKey $EnvFile 'COMPOSE_PROJECT_NAME'
}
$apiImage = Read-EnvKey $EnvFile 'CENDORYX_API_IMAGE'
if ([string]::IsNullOrWhiteSpace($apiImage)) { throw "CENDORYX_API_IMAGE is not set in $EnvFile" }
if ($apiImage -notmatch '^[A-Za-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}$') {
  throw "CENDORYX_API_IMAGE must be pinned by immutable <repo>@sha256:<64hex> digest: $apiImage"
}

$pass = ''
if ($PassphraseFile) {
  if (-not (Test-Path $PassphraseFile -PathType Leaf)) { throw "passphrase file not found: $PassphraseFile" }
  $pass = (Get-Content -Raw -Path $PassphraseFile).TrimEnd("`r", "`n")
} elseif ($env:CENDORYX_BACKUP_PASSPHRASE) {
  $pass = $env:CENDORYX_BACKUP_PASSPHRASE
} else {
  $s1 = Read-Host 'Passphrase (encrypt .env.enc, min 12 chars)' -AsSecureString
  $s2 = Read-Host 'Confirm passphrase' -AsSecureString
  $p1 = [Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($s1))
  $p2 = [Runtime.InteropServices.Marshal]::PtrToStringAuto([Runtime.InteropServices.Marshal]::SecureStringToBSTR($s2))
  if ($p1 -ne $p2) { throw 'passphrases do not match' }
  $pass = $p1
}
$pass = $pass.Trim()
if ($pass.Length -lt 12) { throw 'backup passphrase must be at least 12 characters' }

function Invoke-Compose {
  $base = @('compose', '--env-file', $EnvFile, '-f', $ComposeFile)
  if (-not [string]::IsNullOrWhiteSpace($ProjectName)) { $base += @('-p', $ProjectName) }
  & docker @base @args
  if ($LASTEXITCODE -ne 0) { throw "docker compose $($args -join ' ') failed ($LASTEXITCODE)" }
}

function Resolve-Volume([string]$Service, [string]$Dest) {
  $cid = (Invoke-Compose ps -a -q $Service | Select-Object -First 1)
  if (-not $cid) { throw "container not found for service $Service" }
  $fmt = "{{range .Mounts}}{{if eq .Destination `"$Dest`"}}{{.Name}}{{end}}{{end}}"
  $vol = (& docker inspect --format $fmt $cid).Trim()
  if (-not $vol) { throw "could not resolve volume for $Service ($Dest)" }
  return $vol
}

New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$outAbs = (Resolve-Path $OutDir).Path
$stamp = (Get-Date).ToUniversalTime().ToString('yyyyMMddTHHmmssZ')
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("cdx-bk-" + [guid]::NewGuid())
New-Item -ItemType Directory -Force -Path $tmp | Out-Null

$prevPass = $env:CENDORYX_BACKUP_PASSPHRASE
try {
  $dumpInPg = "/tmp/cdx-bk-$stamp.dump"
  Write-Output '==> Dumping and verifying PostgreSQL database (pg_dump -Fc + pg_restore -l)'
  Invoke-Compose exec -T postgres pg_dump -U cendoryx_migrator -d cendoryx -Fc -f $dumpInPg
  Invoke-Compose exec -T postgres pg_restore -l $dumpInPg | Out-Null
  Invoke-Compose cp "postgres:$dumpInPg" (Join-Path $tmp 'db.dump')
  Invoke-Compose exec -T postgres rm -f $dumpInPg

  $dataVol = Resolve-Volume 'api' '/var/lib/cendoryx/data'
  $apkVol = Resolve-Volume 'api' '/var/lib/cendoryx/apk'

  Write-Output "==> Archiving cendoryx_data volume ($dataVol)"
  $dataTar = Join-Path $tmp 'cendoryx_data.tar.gz'
  $cmdData = "docker run --rm --user 0:0 -v `"${dataVol}:/src:ro`" --entrypoint sh `"$apiImage`" -c `"tar -C /src --exclude=./backups --exclude=./setup-code.txt --exclude=./maps-cache -czf - .`" > `"$dataTar`""
  cmd.exe /c $cmdData
  if ($LASTEXITCODE -ne 0) { throw "archive cendoryx_data failed ($LASTEXITCODE)" }

  Write-Output "==> Archiving cendoryx_apk volume ($apkVol)"
  $apkTar = Join-Path $tmp 'cendoryx_apk.tar.gz'
  $cmdApk = "docker run --rm --user 0:0 -v `"${apkVol}:/src:ro`" --entrypoint sh `"$apiImage`" -c `"tar -C /src -czf - .`" > `"$apkTar`""
  cmd.exe /c $cmdApk
  if ($LASTEXITCODE -ne 0) { throw "archive cendoryx_apk failed ($LASTEXITCODE)" }

  Write-Output "==> Encrypting $EnvFile with Argon2id + AES-256-GCM (cendoryx-admin)"
  $env:CENDORYX_BACKUP_PASSPHRASE = $pass
  $envAbs = (Resolve-Path $EnvFile).Path
  $encEnv = Join-Path $tmp '.env.enc'
  $cmdEnc = "docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE `"$apiImage`" cendoryx-admin encrypt-bootstrap - - < `"$envAbs`" > `"$encEnv`""
  cmd.exe /c $cmdEnc
  if ($LASTEXITCODE -ne 0 -or (Get-Item $encEnv).Length -eq 0) { throw 'encrypt .env.enc failed' }

  $bundleItems = @('db.dump', '.env.enc', 'cendoryx_data.tar.gz', 'cendoryx_apk.tar.gz')
  $tlsDir = Join-Path (Split-Path -Parent $ComposeFile) 'tls'
  if (Test-Path $tlsDir -PathType Container) {
    Write-Output "==> Encrypting optional static TLS directory ($tlsDir)"
    $tlsTar = Join-Path $tmp 'tls.tar.gz'
    & tar.exe -czf $tlsTar -C $tlsDir .
    if ($LASTEXITCODE -ne 0) { throw "tar tls failed ($LASTEXITCODE)" }
    $tlsEnc = Join-Path $tmp 'tls.tar.gz.enc'
    $cmdTls = "docker run --rm -i -e CENDORYX_BACKUP_PASSPHRASE `"$apiImage`" cendoryx-admin encrypt-bootstrap - - < `"$tlsTar`" > `"$tlsEnc`""
    cmd.exe /c $cmdTls
    if ($LASTEXITCODE -ne 0) { throw 'encrypt tls.tar.gz.enc failed' }
    Remove-Item -Force $tlsTar
    $bundleItems += 'tls.tar.gz.enc'
  }

  $outFile = Join-Path $outAbs "cendoryx-docker-$stamp.tar.gz"
  & tar.exe -czf $outFile -C $tmp @bundleItems
  if ($LASTEXITCODE -ne 0) { throw "bundle archive failed ($LASTEXITCODE)" }
  Write-Output ("==> Encrypted backup written: {0} ({1} bytes)" -f $outFile, (Get-Item $outFile).Length)
} finally {
  if ($null -eq $prevPass) { Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue }
  else { $env:CENDORYX_BACKUP_PASSPHRASE = $prevPass }
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
