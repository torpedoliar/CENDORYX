# Logical backup of the production database (ADR 0027).
#   pwsh -File deploy/backup.ps1 [-OutDir <dir>]     default: deploy/backups
# Writes cendoryx-YYYYMMDD-HHMMSS.dump (pg_dump custom format, compressed).
#
# pg_dump runs as cendoryx_migrator (superuser), so FORCE ROW LEVEL SECURITY does not
# hide rows; a non-bypassing role would make pg_dump fail instead of dumping a subset.
#
# RESTORE (into an empty database; stop the API first):
#   docker compose -f deploy/compose.prod.yml stop api
#   docker compose -f deploy/compose.prod.yml cp .\cendoryx-XXXX.dump postgres:/tmp/restore.dump
#   docker compose -f deploy/compose.prod.yml exec -T postgres pg_restore -U cendoryx_migrator -d cendoryx --clean --if-exists --exit-on-error /tmp/restore.dump
#   docker compose -f deploy/compose.prod.yml run --rm migrate   # re-applies grants + app password
#   docker compose -f deploy/compose.prod.yml start api
# Roles are cluster-wide and not part of the dump; the migrate job recreates cendoryx_app.
#
# RESTORE the files archive (cendoryx-XXXX-files.tar.gz) BEFORE starting the stack:
#   mkdir restore; tar -xzf cendoryx-XXXX-files.tar.gz -C restore
#   Copy-Item -Recurse restore\config\tls deploy\tls; Copy-Item restore\config\.env deploy\.env
#   docker compose -f deploy/compose.prod.yml up -d api
#   docker compose -f deploy/compose.prod.yml cp restore/apk/. api:/var/lib/cendoryx/apk
# Test a restore regularly: an untested backup is not a backup.
param(
  [string]$OutDir = (Join-Path $PSScriptRoot 'backups'),
  # compose interpolates required secrets even for exec, so pass the env file the stack
  # was started with. COMPOSE_PROJECT_NAME is honoured as usual.
  [string]$EnvFile = (Join-Path $PSScriptRoot '.env')
)
$ErrorActionPreference = 'Stop'

$compose = Join-Path $PSScriptRoot 'compose.prod.yml'
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null
$stamp = (Get-Date).ToUniversalTime().ToString('yyyyMMdd-HHmmss')
$file = "cendoryx-$stamp.dump"

function Invoke-Compose {
  & docker compose --env-file $EnvFile -f $compose @args
  if ($LASTEXITCODE -ne 0) { throw "docker compose $($args -join ' ') failed with exit code $LASTEXITCODE" }
}

# Dump inside the container and copy the file out: PowerShell pipes would corrupt a binary stream.
Invoke-Compose exec -T postgres pg_dump -U cendoryx_migrator -d cendoryx -Fc -f "/tmp/$file"
$target = Join-Path (Resolve-Path $OutDir) $file
Invoke-Compose cp "postgres:/tmp/$file" $target
Invoke-Compose exec -T postgres rm -f "/tmp/$file"
Write-Output ("backup written: {0} ({1} bytes)" -f $target, (Get-Item $target).Length)

# The database alone does not restore an installation: the device CA key, the Agent Server
# key that agents pin, .env and the APK volume go into a second archive. It holds secrets;
# keep it as tightly as the CA keys (docs/runbooks/ca-backup-and-rotation.md).
$files = "cendoryx-$stamp-files.tar.gz"
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("cendoryx-backup-" + [guid]::NewGuid())
New-Item -ItemType Directory -Force -Path (Join-Path $tmp 'config') | Out-Null
try {
  $tls = Join-Path $PSScriptRoot 'tls'
  if (Test-Path $tls) { Copy-Item -Recurse $tls (Join-Path $tmp 'config\tls') }
  if (Test-Path $EnvFile) { Copy-Item $EnvFile (Join-Path $tmp 'config\.env') }
  # docker compose cp works on a stopped container too; the volume is mounted at the APK dir.
  Invoke-Compose cp api:/var/lib/cendoryx/apk (Join-Path $tmp 'apk')
  $archive = Join-Path (Resolve-Path $OutDir) $files
  & tar.exe -czf $archive -C $tmp .
  if ($LASTEXITCODE -ne 0) { throw "tar failed with exit code $LASTEXITCODE" }
  Write-Output ("files written:  {0} ({1} bytes; contains secrets)" -f $archive, (Get-Item $archive).Length)
} finally {
  Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
