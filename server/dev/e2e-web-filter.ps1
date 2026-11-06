# Web-filter E2E proof (T12). Requires a booted AVD with id.cendoryx.agent as Device Owner
# and the API on 0.0.0.0:18778 (emulator reaches the host via 10.0.2.2).
#
# Proves, with the DNS resolver the platform actually uses:
#   - a blocklisted domain stops resolving (the VpnService answers NXDOMAIN);
#   - an allowed domain still resolves (the forward path relays the upstream answer).
# Everything is reversible: the policy is removed and the device credential is cleared in
# the finally block. The blocklist uses example.com because it resolves normally before the
# filter, so "unknown host" afterwards is evidence of the filter, not of a broken domain.
param(
    [string]$Serial = 'emulator-5556',
    [string]$Bearer = '',
    [string]$BlockedDomain = 'example.com',
    [string]$AllowedDomain = 'www.google.com'
)
$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$base = 'http://127.0.0.1:18778'
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,10)
$groupName = 'Web filter probe ' + $suffix
$admin = 'owner@sinarlogam.example'
$password = 'dev-password-change-me'
$totpSecret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
$adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
$script:failures = 0
$group = $null; $policy = $null; $tokenId = $null; $deviceId = $null
function Check([string]$label, $actual, $expected) { if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ } }
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  return (($raw -join "").Trim())
}
function DeviceCol([string]$col) { (Psql "SELECT coalesce($col::text,'null') FROM device WHERE id='$deviceId'").Trim() }
function Resolves([string]$hostName) {
  # ping is the platform's own resolver client: a name that does not resolve prints
  # "unknown host"; a name that resolves prints a PING line with the address.
  $out = (& $adb -s $Serial shell "ping -c 1 -W 2 $hostName" 2>&1) -join ' '
  return ($out -notmatch 'unknown host' -and $out -match 'PING')
}
if (((docker compose -f "$serverRoot\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
if ((& $adb devices | Select-String ([regex]::Escape($Serial) + '\s+device')).Count -eq 0) { Write-Output "SKIPPED: $Serial is not attached"; exit 2 }
$owner = (& $adb -s $Serial shell dumpsys device_policy | Select-String 'id.cendoryx.agent/admin|id.cendoryx.agent/id.cendoryx.agent.admin' | Measure-Object).Count
if ($owner -eq 0) { Write-Output "SKIPPED: $Serial is not a Cendoryx Device Owner"; exit 2 }
try {
  Check 'host API reachable' ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode) 200
  Check 'baseline: blocked domain resolves before the filter' (Resolves $BlockedDomain) True
  # A prior crashed run can leave the device row behind; the serial-derived device_key then
  # refuses this enrollment ("serial already in use"). Purge it in FK order first — scoped to
  # exactly the serial this run targets, never another device.
  $hwSerial = "$(& $adb -s $Serial shell getprop ro.serialno 2>$null)".Trim()
  if ($hwSerial) {
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $digest = ($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($hwSerial)) | ForEach-Object { $_.ToString('x2') }) -join ''
    $staleKey = 'sn-' + $digest
    $stale = (Psql "SELECT id::text FROM device WHERE device_key='$staleKey' LIMIT 1").Trim()
    if ($stale) {
      Write-Output ("note: purging stale device row $stale for $Serial")
      Psql "DELETE FROM audit_event WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM command WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM device_event WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM shift_session WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM device_credential WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM device WHERE id='$stale'" | Out-Null
    }
  }
  # Isolated group + a published policy carrying only the web_filter rule: nothing else is
  # touched, so the proof is about the DNS transport alone.
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','$groupName','dedicated') RETURNING id::text").Trim()
  Check 'probe group created' ($group.Length -eq 36) True
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','Web filter probe $suffix') RETURNING id::text").Trim()
  # The policy carries the web_filter rule plus a password rule matching this AVD's existing
  # credential. Without the password rule the applier would clear it, and the platform refuses
  # to lower the quality on a device that already has a lock-screen credential — an honest
  # per-rule failure that would keep the version-level state at "partial" for a reason that
  # has nothing to do with the DNS filter.
  $rulesV1 = '{"web_filter":{"mode":"blocklist","domains":["' + $BlockedDomain + '"]},"password":{"quality":"numeric","min_length":4}}'
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','$rulesV1'::jsonb,now())" | Out-Null
  # Sign in and issue a one-use token for the isolated group.
  $totp = (& "$serverRoot\totp.exe" -secret $totpSecret).Trim()
  $loginBody = @{email=$admin;password=$password;totp_code=$totp} | ConvertTo-Json -Compress
  $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType 'application/json' -Body $loginBody -SessionVariable apiSession -SkipHttpErrorCheck
  Check 'admin login' $login.StatusCode 200
  $issueBody = @{group_id=$group;ttl_seconds=3600;max_uses=1} | ConvertTo-Json -Compress
  $issued = Invoke-WebRequest "$base/v1/enrollment-tokens" -Method Post -ContentType 'application/json' -Body $issueBody -WebSession $apiSession -SkipHttpErrorCheck
  Check 'enrollment token issued' $issued.StatusCode 201
  $issuedBody = $issued.Content | ConvertFrom-Json; $tokenId = $issuedBody.id; $token = $issuedBody.token
  & $adb -s $Serial logcat -c
  & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server 'http://10.0.2.2:18778' --es token $token | Out-Null
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$tokenId' LIMIT 1").Trim(); if ($deviceId) { break } }
  Check 'device enrolled by emulator' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
  if ($deviceId) {
    # The web_filter rule is applied only once the VpnService reports itself live; the first
    # sync starts the service (reported failed), the next sync sees webFilterActive and
    # reports applied. Poll, nudging a sync each pass.
    $applied = $false
    for ($i=0; $i -lt 45; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      if ((DeviceCol 'policy_apply_state') -eq 'applied' -and (DeviceCol 'applied_policy_version') -eq '1') { $applied = $true; break }
    }
    Check 'policy apply state reported' $(if ($applied) { DeviceCol 'policy_apply_state' } else { 'timeout' }) 'applied'
    Check 'web_filter rule terminal in apply detail' (((DeviceCol 'policy_apply_detail') -match '"rule":\s*"web_filter"').ToString().ToLower()) 'true'
    # Platform proof: the Device Owner made the agent the always-on VPN (secure settings).
    Check 'always-on VPN points at the agent' "$(& $adb -s $Serial shell settings get secure always_on_vpn_app 2>$null)".Trim() 'id.cendoryx.agent'
    Check 'VPN interface is up' ((((& $adb -s $Serial shell dumpsys connectivity) -join "`n") -match 'VPN').ToString().ToLower()) 'true'
    # Wait for the resolver to use the VPN DNS server, then prove both directions.
    $blocked = $false
    for ($i=0; $i -lt 15; $i++) {
      Start-Sleep -Seconds 2
      if (-not (Resolves $BlockedDomain)) { $blocked = $true; break }
    }
    Check 'blocklisted domain stops resolving (NXDOMAIN)' $blocked True
    $allowed = $false
    for ($i=0; $i -lt 15; $i++) {
      Start-Sleep -Seconds 2
      if (Resolves $AllowedDomain) { $allowed = $true; break }
    }
    Check 'allowed domain still resolves (forward path)' $allowed True
    Write-Output ('agent logs:'); & $adb -s $Serial logcat -d -s CendoryxSync:I CendoryxVpn:W CendoryxProvisioning:I AndroidRuntime:E '*:S' | Select-Object -Last 20
  }
} finally {
  if ($deviceId) { & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null }
  # Stop the VPN the harness started (the debug reset clears the credential, not the service).
  & $adb -s $Serial shell am startservice -n id.cendoryx.agent/.sync.DnsFilterVpnService -a id.cendoryx.agent.DNS_FILTER_STOP 2>$null | Out-Null
  # History first, then command/event/credential/device (FK order used by the repo harnesses).
  if ($deviceId) { Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM shift_session WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }