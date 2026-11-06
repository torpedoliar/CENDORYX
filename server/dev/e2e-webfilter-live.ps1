# Web-filter live panel E2E proof: a published policy whose web_filter rule must be
# mirrored on the dashboard's Web filter page (screen design-system §12 #7).
# The group, policy and version are disposable and removed in finally; no device is touched.
param([string]$Domain = 'probe-block.example')
$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$repoRoot = Split-Path $serverRoot -Parent
# Same host spelling as the other browser harnesses (localhost): the session cookie is
# stored for this host and the dashboard page must be same-site with the API for the
# browser to send it. 127.0.0.1 would silently 401 every authenticated fetch.
$base = 'http://localhost:18778'
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,10)
$admin = 'owner@sinarlogam.example'
$password = 'dev-password-change-me'
$totpSecret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
$script:failures = 0
$group = $null; $policy = $null
function Check([string]$label, $actual, $expected) { if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ } }
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  return (($raw -join "").Trim())
}
if (((docker compose -f "$serverRoot\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
try {
  Check 'host API reachable' ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode) 200
  $groupName = "WF probe $suffix"
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','$groupName','dedicated') RETURNING id::text").Trim()
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','WF probe $suffix') RETURNING id::text").Trim()
  $rules = @{ web_filter = @{ mode = 'blocklist'; domains = @($Domain) } } | ConvertTo-Json -Depth 5 -Compress
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','$rules'::jsonb,now())" | Out-Null
  $totp = (& "$serverRoot\totp.exe" -secret $totpSecret).Trim()
  $env:CENDORYX_WF_POLICY = "WF probe $suffix"
  $env:CENDORYX_WF_DOMAIN = $Domain
  $env:CENDORYX_WF_GROUP = $groupName
  $env:CENDORYX_API = $base
  $out = node "$repoRoot\web\dev\e2e-webfilter-live.cjs" $totp 2>&1
  $out | ForEach-Object { Write-Output $_ }
  $nodeFailures = ($out | Select-String '^failures: (\d+)$').Matches.Groups[1].Value
  $script:failures += [int]$nodeFailures
} finally {
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }
