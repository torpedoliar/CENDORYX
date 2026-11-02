# Emulator proof for A/B/C: fetch policy (reported as seen), heartbeat, single-device read,
# dispatch, agent pull/execute/ack. Requires an already booted Pixel_9_Pro_XL AVD with
# id.cendoryx.agent set as Device Owner; the debug-only provisioning receiver injects QR extras.
# API must be running on 0.0.0.0:18778; emulator reaches host via 10.0.2.2.
$ErrorActionPreference = 'Stop'
$base = 'http://127.0.0.1:18778'
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,10)
$groupName = 'Emulator probe ' + $suffix
$admin = 'owner@sinarlogam.example'
$password = 'dev-password-change-me'
$totpSecret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
$adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
$script:failures = 0
$group = $null; $policy = $null; $tokenId = $null; $deviceId = $null; $commandId = $null; $apiSession = $null
function Check([string]$label, $actual, $expected) { if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ } }
function Psql([string]$sql) {
  $raw = $sql | docker compose -f .\docker-compose.yml exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  return (($raw -join "").Trim())
}
if (((docker compose -f .\docker-compose.yml ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
if ((& $adb devices | Select-String 'emulator-5554.*device').Count -eq 0) { Write-Output 'SKIPPED: emulator-5554 is not booted'; exit 2 }
try {
  Check 'host API reachable' ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode) 200
  # Create an isolated group + published policy fixture; no seeded rows are modified.
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','$groupName','dedicated') RETURNING id::text").Trim()
  Check 'probe group created' ($group.Length -eq 36) True
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','Probe policy $suffix') RETURNING id::text").Trim()
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','{`"probe`":true}'::jsonb,now())" | Out-Null
  # Sign in and issue a one-use token for the isolated group.
  $totp = (& .\totp.exe -secret $totpSecret).Trim()
  $loginBody = @{email=$admin;password=$password;totp_code=$totp} | ConvertTo-Json -Compress
  $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType 'application/json' -Body $loginBody -SessionVariable apiSession -SkipHttpErrorCheck
  Check 'admin login' $login.StatusCode 200
  $issueBody = @{group_id=$group;ttl_seconds=3600;max_uses=1} | ConvertTo-Json -Compress
  $issued = Invoke-WebRequest "$base/v1/enrollment-tokens" -Method Post -ContentType 'application/json' -Body $issueBody -WebSession $apiSession -SkipHttpErrorCheck
  Check 'enrollment token issued' $issued.StatusCode 201
  $issuedBody = $issued.Content | ConvertFrom-Json; $tokenId = $issuedBody.id; $token = $issuedBody.token
  # The debug-only receiver uses the same Provisioning.accept path as QR extras.
  & $adb -e logcat -c
  & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server 'http://10.0.2.2:18778' --es token $token | Out-Null
  # Wait for WorkManager's one-shot: device, credential and heartbeat are atomic/server side.
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$tokenId' LIMIT 1").Trim(); if ($deviceId) { break } }
  Check 'device enrolled by emulator' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
  if ($deviceId) {
    $row = (Psql "SELECT coalesce(policy_version_seen::text,'null')||'|'||coalesce(battery_percent::text,'null')||'|'||coalesce(agent_version,'null') FROM device WHERE id='$deviceId'").Trim()
    $parts = $row.Split('|')
    Check 'agent fetched and reported policy version seen' $parts[0] '1'
    Check 'heartbeat reported battery' ($parts[1] -match '^\d+$') True
    Check 'heartbeat reported agent version' ($parts[2] -like '0.*') True
    # B: read the same device through the tenant-scoped endpoint.
    $detail = Invoke-WebRequest "$base/v1/devices/$deviceId" -WebSession $apiSession -SkipHttpErrorCheck
    Check 'single-device endpoint' $detail.StatusCode 200
    Check 'detail contains policy version seen' (($detail.Content | ConvertFrom-Json).policy_version_seen) 1
    # Dispatch a message, wake the agent's WorkManager one-shot, and wait for an ack.
    $idem = [guid]::NewGuid().ToString()
    $dispatchBody = @{type='message';text='Hello from emulator'} | ConvertTo-Json -Compress
    $dispatch = Invoke-WebRequest "$base/v1/devices/$deviceId/commands" -Method Post -ContentType 'application/json' -Headers @{'Idempotency-Key'=$idem} -Body $dispatchBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'command dispatched' $dispatch.StatusCode 201
    $commandId = ($dispatch.Content | ConvertFrom-Json).id
    & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
    for ($i=0; $i -lt 40; $i++) { Start-Sleep -Seconds 2; $status=(Psql "SELECT status FROM command WHERE id='$commandId'").Trim(); if ($status -eq 'succeeded' -or $status -eq 'failed') { break } }
    Check 'emulator executed and acked message' $status 'succeeded'
    # Summary widget endpoint and DTO contract.
    $summary = Invoke-WebRequest "$base/v1/commands/summary" -WebSession $apiSession -SkipHttpErrorCheck
    Check 'summary endpoint' $summary.StatusCode 200
    Check 'summary has succeeded count' ((($summary.Content | ConvertFrom-Json).succeeded) -ge 1) True
    Write-Output ('agent logs:'); & $adb -e logcat -d -s CendoryxSync:I CendoryxProvisioning:I AndroidRuntime:E '*:S' | Select-Object -Last 15
  }
} finally {
  # Clear the debug agent credential/work before removing its server-side device.
  if ($deviceId) { & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null }
  # Audit rows RESTRICT device deletion: history first, then command/credential/device.
  if ($deviceId) { Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }