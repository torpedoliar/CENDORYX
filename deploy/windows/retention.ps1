# Daily custody retention sweep (scheduled task "Cendoryx custody retention", runs as
# SYSTEM). It needs the cluster's superuser because the runtime role cannot delete custody
# history (ADR 0025); the window comes from the dashboard setting.
$ErrorActionPreference = 'Stop'
$App = Split-Path -Parent $MyInvocation.MyCommand.Path
$Root = Join-Path $env:ProgramData 'Cendoryx'
$pw = (Get-Content -Raw (Join-Path $Root 'pgsuper.pw')).Trim()
$env:CENDORYX_DATABASE_URL = "postgres://postgres:$([uri]::EscapeDataString($pw))@127.0.0.1:54329/cendoryx?sslmode=disable"
$ErrorActionPreference = 'Continue'
$out = & (Join-Path $App 'cendoryx-admin.exe') retention custody 2>&1
$rc = $LASTEXITCODE
Add-Content -Path (Join-Path $Root 'logs\retention.log') -Value ("{0} exit={1} {2}" -f (Get-Date).ToUniversalTime().ToString('s'), $rc, ($out -join ' '))
exit $rc
