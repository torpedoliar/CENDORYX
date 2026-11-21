# Creates an EMPTY Cendoryx database (all migrations + the runtime role grants, no seed) for
# first-run tests such as the setup wizard (pilot plan Task 5). Drops it first when present.
#
#   pwsh -File dev/fresh-db.ps1 -Name cendoryx_setup_e2e
#
# Runs psql inside the docker-compose Postgres container, as init-test-db.ps1 does.
param([Parameter(Mandatory = $true)][ValidatePattern('^[a-z_][a-z0-9_]*$')][string]$Name)
$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')
$PGUSER = if ($env:PGUSER) { $env:PGUSER } else { 'cendoryx_migrator' }
$PGPASSWORD = if ($env:PGPASSWORD) { $env:PGPASSWORD } else { 'local-development-only' }
function Psql([string]$db, [string[]]$extra) {
    docker compose exec -T -e "PGPASSWORD=$PGPASSWORD" postgres psql -v ON_ERROR_STOP=1 -q -U $PGUSER -d $db @extra
    if ($LASTEXITCODE -ne 0) { throw "psql failed on $db" }
}
Psql 'postgres' @('-c', "DROP DATABASE IF EXISTS $Name WITH (FORCE)", '-c', "CREATE DATABASE $Name")
$files = @(Get-ChildItem -Path 'migrations' -Filter '*.sql' | Sort-Object Name | ForEach-Object { $_.FullName }) + @((Resolve-Path 'dev/app-role.sql').Path)
foreach ($f in $files) {
    Get-Content -LiteralPath $f -Raw | docker compose exec -T -e "PGPASSWORD=$PGPASSWORD" postgres psql -v ON_ERROR_STOP=1 -q -U $PGUSER -d $Name
    if ($LASTEXITCODE -ne 0) { throw "psql failed for $f" }
}
Write-Output "empty database $Name ready ($($files.Count) files)"
