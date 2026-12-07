# Creates and prepares the ISOLATED integration-test database (cendoryx_test) so the store
# tests stop littering the dev database. This is the Windows re-implementation of
# init-test-db.sh: it needs no host psql or bash — psql runs inside the docker-compose
# Postgres container (server/docker-compose.yml), and go runs the seed on the host.
#
#   pwsh -File dev/init-test-db.ps1
#
# Recreates cendoryx_test from scratch every run: migrations are append-only, so a fresh
# database is the only convergent state for a disposable TEST database. Run it from server/.
$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')

$PGUSER     = if ($env:PGUSER)      { $env:PGUSER }     else { 'cendoryx_migrator' }
$PGPASSWORD = if ($env:PGPASSWORD)  { $env:PGPASSWORD } else { 'local-development-only' }

# Stream one file through the container's psql. Get-Content -Raw keeps the bytes as text;
# pwsh (PowerShell 7) pipes UTF-8, which the migrations are written in.
function Invoke-MigrationFile {
    param([string]$Path, [string]$Database)
    Get-Content -LiteralPath $Path -Raw |
        docker compose exec -T -e "PGPASSWORD=$PGPASSWORD" postgres psql -v ON_ERROR_STOP=1 -q -U $PGUSER -d $Database
    if ($LASTEXITCODE -ne 0) { throw "psql failed for $Path (exit $LASTEXITCODE)" }
}

# Recreate from scratch: DROP with (FORCE) severs the test connections the previous run left.
docker compose exec -T -e "PGPASSWORD=$PGPASSWORD" postgres psql -v ON_ERROR_STOP=1 -q -U $PGUSER -d postgres     -c "DROP DATABASE IF EXISTS cendoryx_test WITH (FORCE)"     -c "CREATE DATABASE cendoryx_test"
if ($LASTEXITCODE -ne 0) { throw "recreate cendoryx_test failed" }
Write-Host "recreated cendoryx_test"

# Migrations are applied in file-name order (0001_, 0002_, ...), then the runtime role.
Get-ChildItem -Path 'migrations' -Filter '*.sql' | Sort-Object Name | ForEach-Object {
    Invoke-MigrationFile $_.FullName 'cendoryx_test'
}
Invoke-MigrationFile 'dev/app-role.sql' 'cendoryx_test'

# Seed runs as the migrator (superuser) so it can insert the dev fixtures the test DB needs.
$env:CENDORYX_DATABASE_URL = "postgres://${PGUSER}:${PGPASSWORD}@127.0.0.1:5432/cendoryx_test?sslmode=disable"
go run ./cmd/seed
if ($LASTEXITCODE -ne 0) { throw "seed failed" }
Write-Host "cendoryx_test ready"

# Prepare isolated License Server test database (cendoryx_central_test) and provision
# cendoryx_license before applying deploy/license-server-role.sql.
$LICENSE_DB_PASSWORD = if ($env:CENDORYX_LICENSE_DB_PASSWORD) { $env:CENDORYX_LICENSE_DB_PASSWORD } else { 'local-development-only' }
docker compose exec -T -e "PGPASSWORD=$PGPASSWORD" postgres psql -v ON_ERROR_STOP=1 -q -U $PGUSER -d postgres `
    -c "DROP DATABASE IF EXISTS cendoryx_central_test WITH (FORCE)" `
    -c "CREATE DATABASE cendoryx_central_test"
if ($LASTEXITCODE -ne 0) { throw "recreate cendoryx_central_test failed" }

"SELECT format('CREATE ROLE cendoryx_license LOGIN PASSWORD %L NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT', :'pw') WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'cendoryx_license')\gexec" |
    docker compose exec -T -e "PGPASSWORD=$PGPASSWORD" postgres psql -v ON_ERROR_STOP=1 -q -U $PGUSER -d postgres -v "pw=$LICENSE_DB_PASSWORD"
if ($LASTEXITCODE -ne 0) { throw "create cendoryx_license role failed" }

Get-ChildItem -Path 'migrations-central' -Filter '*.sql' | Sort-Object Name | ForEach-Object {
    Invoke-MigrationFile $_.FullName 'cendoryx_central_test'
}
$licenseRoleSql = Join-Path '..' 'deploy/license-server-role.sql'
if (Test-Path -LiteralPath $licenseRoleSql) {
    Invoke-MigrationFile $licenseRoleSql 'cendoryx_central_test'
}
Write-Host "cendoryx_central_test ready"
