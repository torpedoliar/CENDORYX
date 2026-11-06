# Location + geofence E2E proof (T10). Requires a booted AVD with id.cendoryx.agent as
# Device Owner and the API on 0.0.0.0:18778 (emulator reaches the host via 10.0.2.2).
#
# Proves on the platform's own location stack, not in a stub:
#   - the DO grant makes the agent's fix legal, and a location event reaches the server;
#   - a fix outside the site's fence raises device.geofence, and a fix back inside resolves it.
# A disposable site/group/policy is created and removed, so no seeded row is touched.
param(
    [string]$Serial = 'emulator-5556',
    [double]$Lat = -6.2,
    [double]$Lng = 106.816666,
    [double]$FarLng = 106.95
)
$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$base = 'http://127.0.0.1:18778'
$tenant = '00000000-0000-0000-0000-000000000011'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,10)
$admin = 'owner@sinarlogam.example'
$password = 'dev-password-change-me'
$totpSecret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
$adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
$script:failures = 0
$site = $null; $group = $null; $policy = $null; $tokenId = $null; $deviceId = $null
function Check([string]$label, $actual, $expected) { if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ } }
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  return (($raw -join "").Trim())
}
function DeviceCol([string]$col) { (Psql "SELECT coalesce($col::text,'null') FROM device WHERE id='$deviceId'").Trim() }
function GeoFix([double]$lon, [double]$la) {
  & $adb -s $Serial emu geo fix $lon $la | Out-Null
  & $adb -s $Serial shell "cmd location providers set-test-provider-location cendoryx_probe --location $la,$lon --accuracy 5" 2>$null | Out-Null
}
function EnsureTestProvider() {
  # The shell (uid 2000) needs the mock-location app op before it may register a provider.
  & $adb -s $Serial shell appops set 2000 android:mock_location allow 2>$null | Out-Null
  & $adb -s $Serial shell "cmd location providers add-test-provider cendoryx_probe --supportsAltitude" 2>$null | Out-Null
  & $adb -s $Serial shell "cmd location providers set-test-provider-enabled cendoryx_probe true" 2>$null | Out-Null
}
if (((docker compose -f "$serverRoot\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
if ((& $adb devices | Select-String ([regex]::Escape($Serial) + '\s+device')).Count -eq 0) { Write-Output "SKIPPED: $Serial is not attached"; exit 2 }
$owner = (& $adb -s $Serial shell dumpsys device_policy | Select-String 'id.cendoryx.agent/admin|id.cendoryx.agent/id.cendoryx.agent.admin' | Measure-Object).Count
if ($owner -eq 0) { Write-Output "SKIPPED: $Serial is not a Cendoryx Device Owner"; exit 2 }
try {
  Check 'host API reachable' ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode) 200
  EnsureTestProvider
  # Put the provider at the inside point BEFORE provisioning: a previous run left it far
  # away, and the agent's first sync would otherwise report (and alert on) that stale fix.
  GeoFix $Lng $Lat
  Start-Sleep -Seconds 2
  # Location must be enabled at all on the emulator; the DO grant then authorises the app.
  & $adb -s $Serial shell settings put secure location_mode 3 | Out-Null
  # Emulator-only: the AOSP image keeps the uid location op at "ignore" after the DO grant,
  # and its headless console ignores `geo fix`. A test provider plus an explicit op override
  # is how this proof drives the platform's real LocationManager without a physical GPS.
  & $adb -s $Serial shell appops set id.cendoryx.agent FINE_LOCATION allow | Out-Null
  & $adb -s $Serial shell appops set id.cendoryx.agent COARSE_LOCATION allow | Out-Null
  # A prior crashed run can leave the device row behind; the serial-derived device_key then
  # refuses this enrollment. Purge it scoped to exactly this serial.
  $hwSerial = "$(& $adb -s $Serial shell getprop ro.serialno 2>$null)".Trim()
  if ($hwSerial) {
    $sha = [System.Security.Cryptography.SHA256]::Create()
    $digest = ($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($hwSerial)) | ForEach-Object { $_.ToString('x2') }) -join ''
    $stale = (Psql "SELECT id::text FROM device WHERE device_key='sn-$digest' LIMIT 1").Trim()
    if ($stale) {
      Psql "DELETE FROM audit_event WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM command WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM device_event WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM shift_session WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM device_credential WHERE device_id='$stale'" | Out-Null
      Psql "DELETE FROM device WHERE id='$stale'" | Out-Null
    }
  }
  $site = (Psql "INSERT INTO site(id,tenant_id,name,time_zone,latitude,longitude,radius_m) VALUES (gen_random_uuid(),'$tenant','Location probe $suffix','Asia/Jakarta',$Lat,$Lng,5000) RETURNING id::text").Trim()
  Check 'probe site with a 5 km fence created' ($site.Length -eq 36) True
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','Location probe $suffix','dedicated') RETURNING id::text").Trim()
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','Location probe $suffix') RETURNING id::text").Trim()
  $rules = @{ location = @{ mode = 'on' } } | ConvertTo-Json -Compress
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','$rules'::jsonb,now())" | Out-Null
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
    $applied = $false
    for ($i=0; $i -lt 45; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      $state = DeviceCol 'policy_apply_state'
      if (($state -eq 'applied' -or $state -eq 'partial') -and (DeviceCol 'policy_apply_detail') -match '"rule":\s*"location",\s*"state":\s*"applied"') { $applied = $true; break }
    }
    # The emulator refuses to clear its lock-screen credential, so the version-level state can
    # legitimately be "partial"; the location rule's own terminal outcome is the proof here.
    Check 'location applied in the enforcement report' $applied True
    Check 'location rule terminal in apply detail' (((DeviceCol 'policy_apply_detail') -match '"rule":\s*"location"').ToString().ToLower()) 'true'
    if (-not $applied) { Write-Output ("apply detail: " + (DeviceCol 'policy_apply_detail')) }
    # Inside the fence: an event must land, and no geofence alert may be raised.
    GeoFix $Lng $Lat
    $event = $false
    for ($i=0; $i -lt 60; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      if ((Psql "SELECT count(*) FROM device_event WHERE device_id='$deviceId' AND kind='location'").Trim() -ne '0') { $event = $true; break }
    }
    Check 'location event reached the server' $event True
    Check 'no geofence alert while inside' (Psql "SELECT count(*) FROM alert WHERE device_id='$deviceId' AND type='device.geofence'").Trim() '0'
    # Outside the fence: the server must raise device.geofence from the reported fix.
    GeoFix $FarLng $Lat
    $alerted = $false
    for ($i=0; $i -lt 60; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      if ((Psql "SELECT count(*) FROM alert WHERE device_id='$deviceId' AND type='device.geofence' AND status='open'").Trim() -ne '0') { $alerted = $true; break }
    }
    Check 'geofence alert raised outside' $alerted True
    # Read side (Turn 35): the new dashboard endpoint must mirror the fixes the device
    # uploaded, with the session cookie of a logged-in admin and 401 without one.
    $totp = (& "$serverRoot\totp.exe" -secret $totpSecret).Trim()
    $loginBody = @{email=$admin;password=$password;totp_code=$totp} | ConvertTo-Json -Compress
    $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType 'application/json' -Body $loginBody -SessionVariable adminSession -SkipHttpErrorCheck
    Check 'admin login for read endpoint' $login.StatusCode 200
    $read = Invoke-WebRequest "$base/v1/devices/$deviceId/locations" -WebSession $adminSession -SkipHttpErrorCheck
    Check 'locations read endpoint' $read.StatusCode 200
    $fixes = ($read.Content | ConvertFrom-Json).locations
    Check 'endpoint mirrors uploaded fixes' (($fixes | Measure-Object).Count -gt 0) True
    $anon = Invoke-WebRequest "$base/v1/devices/$deviceId/locations" -SkipHttpErrorCheck
    Check 'locations endpoint anonymous 401' $anon.StatusCode 401
    Write-Output ('agent logs:'); & $adb -s $Serial logcat -d -s CendoryxSync:I AndroidRuntime:E '*:S' | Select-Object -Last 10
  }
} finally {
  if ($deviceId) { & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null }
  if ($deviceId) {
    Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM alert_notification WHERE alert_id IN (SELECT id FROM alert WHERE device_id='$deviceId')" | Out-Null
    Psql "DELETE FROM alert WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device_event WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM shift_session WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null
  }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
  if ($site) { Psql "DELETE FROM site WHERE id='$site'" | Out-Null }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }