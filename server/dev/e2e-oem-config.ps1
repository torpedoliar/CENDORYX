# OEM-config E2E proof (row 23), on the emulator (the safe place for a new DPM path).
# The policy applies an oem_config rule that pushes one managed-config restriction to a
# target package; the agent logs how many keys it set and how many the platform read back,
# then clearing the rule restores the package to zero restrictions. The device, policy and
# group are disposable and removed in finally.
param([string]$Serial = 'emulator-5556', [string]$Target = 'id.cendoryx.agent')
$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$base = 'http://127.0.0.1:18778'
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,10)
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
function LogCat([string]$tag) { (& $adb -s $Serial logcat -d -s "$tag`:I" 2>$null) -join "`n" }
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
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','OEM config probe $suffix','dedicated') RETURNING id::text").Trim()
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','OEM config probe $suffix') RETURNING id::text").Trim()
  $rules = @{ oem_config = @{ package = $Target; restrictions = @{ mx_mode = 'off' } } } | ConvertTo-Json -Depth 5 -Compress
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','$rules'::jsonb,now())" | Out-Null
  $totp = (& "$serverRoot\totp.exe" -secret $totpSecret).Trim()
  $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType 'application/json' -Body (@{email=$admin;password=$password;totp_code=$totp} | ConvertTo-Json -Compress) -SessionVariable s -SkipHttpErrorCheck
  Check 'admin login' $login.StatusCode 200
  $issued = Invoke-WebRequest "$base/v1/enrollment-tokens" -Method Post -ContentType 'application/json' -Body (@{group_id=$group;ttl_seconds=3600;max_uses=1} | ConvertTo-Json -Compress) -WebSession $s -SkipHttpErrorCheck
  Check 'enrollment token issued' $issued.StatusCode 201
  $ib = $issued.Content | ConvertFrom-Json; $tokenId = $ib.id; $token = $ib.token
  & $adb -s $Serial logcat -c
  & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server 'http://10.0.2.2:18778' --es token $token | Out-Null
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$tokenId' LIMIT 1").Trim(); if ($deviceId) { break } }
  Check 'device enrolled' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
  if ($deviceId) {
    $appliedV1 = $false
    for ($i=0; $i -lt 45; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      if ((DeviceCol 'policy_apply_detail') -match 'oem_config.*applied') { $appliedV1 = $true; break }
    }
    Check 'oem_config rule applied in the report' $appliedV1 True
    Check 'restriction round-trip (set + read-back)' ((LogCat 'CendoryxApply') -match 'oem_config set 1 keys on .*read back 1 keys').ToString().ToLower() 'true'
    # v2 clears the rule: the same package must read back zero restrictions.
    Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',2,'published','{}'::jsonb,now())" | Out-Null
    $cleared = $false
    for ($i=0; $i -lt 45; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      if ((LogCat 'CendoryxApply') -match 'oem_config cleared on .*read back 0 keys') { $cleared = $true; break }
    }
    Check 'rule cleared and read-back zero' $cleared True
    Write-Output ('apply logs:'); & $adb -s $Serial logcat -d -s CendoryxApply:I '*:S' | Select-Object -Last 8
  }
} finally {
  if ($deviceId) { & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null }
  if ($deviceId) {
    Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device_event WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM shift_session WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null
    Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null
  }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }