# Self-update E2E proof (row 29): an enrolled emulator device is flagged
# agent_update_required once a NEWER build is published on the stable lane, downloads and
# reinstalls itself (Device Owner must survive), and the next heartbeat reports the new
# version_code. The upload must carry an APK whose MANIFEST versionCode is strictly higher
# than the device's installed one — PackageInstaller refuses non-upgrades — so build first:
#   gradlew :app:assembleDebug -PcdxVersionCode=<N>
# and pass that APK plus the same N. The device, policy and release are disposable.
param([string]$Serial = 'emulator-5556', [string]$VersionCode = '4', [string]$Apk = "$PSScriptRoot\..\..\agent-android\app\build\outputs\apk\debug\app-debug.apk")
$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$repoRoot = Split-Path $serverRoot -Parent
$base = 'http://127.0.0.1:18778'
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,10)
$admin = 'owner@sinarlogam.example'
$password = 'dev-password-change-me'
$totpSecret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
$adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
$apk = "$repoRoot\agent-android\app\build\outputs\apk\debug\app-debug.apk"
$script:failures = 0
$group = $null; $tokenId = $null; $deviceId = $null; $releaseId = $null
function Check([string]$label, $actual, $expected) { if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ } }
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -v ON_ERROR_STOP=1 -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  return (($raw -join "").Trim())
}
function DeviceCol([string]$col) { (Psql "SELECT coalesce($col::text,'null') FROM device WHERE id='$deviceId'").Trim() }
if (((docker compose -f "$serverRoot\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
if ((& $adb devices | Select-String ([regex]::Escape($Serial) + '\s+device')).Count -eq 0) { Write-Output "SKIPPED: $Serial is not attached"; exit 2 }
$owner = (& $adb -s $Serial shell dumpsys device_policy | Select-String 'id.cendoryx.agent/admin|id.cendoryx.agent/id.cendoryx.agent.admin' | Measure-Object).Count
if ($owner -eq 0) { Write-Output "SKIPPED: $Serial is not a Cendoryx Device Owner"; exit 2 }
try {
  Check 'host API reachable' ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode) 200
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
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','Self-update probe $suffix','dedicated') RETURNING id::text").Trim()
  $totp = (& "$serverRoot\totp.exe" -secret $totpSecret).Trim()
  $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType 'application/json' -Body (@{email=$admin;password=$password;totp_code=$totp} | ConvertTo-Json -Compress) -SessionVariable s -SkipHttpErrorCheck
  Check 'admin login' $login.StatusCode 200
  $issued = Invoke-WebRequest "$base/v1/enrollment-tokens" -Method Post -ContentType 'application/json' -Body (@{group_id=$group;ttl_seconds=3600;max_uses=1} | ConvertTo-Json -Compress) -WebSession $s -SkipHttpErrorCheck
  $ib = $issued.Content | ConvertFrom-Json; $tokenId = $ib.id; $token = $ib.token
  & $adb -s $Serial logcat -c
  & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server 'http://10.0.2.2:18778' --es token $token | Out-Null
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$tokenId' LIMIT 1").Trim(); if ($deviceId) { break } }
  Check 'device enrolled' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
  if ($deviceId) {
    $vc0 = DeviceCol 'agent_version_code'
    Check 'baseline version_code reported' ($vc0 -ne 'null') True
    # Publish the newer build on the stable lane for the agent's own package. The metadata
    # version_code MUST match the APK's manifest versionCode (PackageInstaller compares the
    # manifest, not the catalog metadata).
    $vc = $VersionCode
    $up = Invoke-WebRequest "$base/v1/apps" -WebSession $s -Method Post -SkipHttpErrorCheck `
      -Form @{ package = 'id.cendoryx.agent'; version_name = "probe-$vc"; version_code = "$vc"; channel = 'stable'; apk = Get-Item $Apk }
    $upObj = $up.Content | ConvertFrom-Json
    $releaseId = $upObj.id
    Check 'newer release uploaded to stable lane' ($null -ne $releaseId -and $releaseId.Length -eq 36) True
    # A queued sync pass waits behind the active long-poll; the agent then self-reinstalls
    # (the process dies mid-install), so the poll must also survive adb hiccups.
    $v3 = $false
    for ($i=0; $i -lt 90; $i++) {
      Start-Sleep -Seconds 3
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC 2>$null | Out-Null
      if ((DeviceCol 'agent_version_code') -eq "$vc") { $v3 = $true; break }
    }
    Check 'device self-updated to the new version_code' $v3 True
    $ownerAfter = (& $adb -s $Serial shell dumpsys device_policy | Select-String 'id.cendoryx.agent/admin|id.cendoryx.agent/id.cendoryx.agent.admin' | Measure-Object).Count
    Check 'device owner survived the self-reinstall' ($ownerAfter -gt 0) True
    # The agent reports its own BuildConfig versionName (the release metadata name is
    # informational only), so the authoritative proof is the version_code above.
    Check 'agent still reporting a version' ((DeviceCol 'agent_version') -ne 'null') True
  }
} finally {
  if ($deviceId) { & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET 2>$null | Out-Null }
  if ($deviceId) {
    Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device_event WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM shift_session WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null
  }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($releaseId) { Psql "DELETE FROM apk_release WHERE id='$releaseId'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }
