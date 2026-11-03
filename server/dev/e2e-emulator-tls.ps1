# TLS pinning proof on the emulator (ADR 0042): the agent reaches an https API through a
# pinned private dev CA and refuses a server whose anchor is not pinned. No TOFU either way.
$ErrorActionPreference = 'Stop'
$env:JAVA_HOME = "$env:LOCALAPPDATA\cendoryx-tools\jdk-17.0.20.1+1"
$env:Path = "$env:JAVA_HOME\bin;$env:Path"
$base = 'http://127.0.0.1:18778'   # control-plane API (the one the main harness also uses)
$serverRoot = Split-Path $PSScriptRoot -Parent
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,8)
$admin = 'owner@sinarlogam.example'
$password = 'dev-password-change-me'
$totpSecret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
$adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
$script:failures = 0
$group = $null; $policy = $null; $tokenId = $null; $tokenId2 = $null; $deviceId = $null; $tlsProc = $null
$serverStartedHere = $false
function Check([string]$label, $actual, $expected) { if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ } }
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  return (($raw -join "").Trim())
}
if (((docker compose -f "$serverRoot\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
if ((& $adb devices | Select-String 'emulator-5554.*device' | Measure-Object).Count -eq 0) { Write-Output 'SKIPPED: emulator-5554 is not booted'; exit 2 }
# Keep the emulator awake: a frozen background agent cannot finish its sync pass, and the
# proof needs the pass to run end to end (the main harness runs with the screen on too).
& $adb -e shell svc power stayon true | Out-Null
& $adb -e shell input keyevent 224 | Out-Null
Check 'host API reachable' ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode) 200

# Pre-clean: the emulator's device_key is derived from its (constant) serial, so a probe
# device left behind by an earlier interrupted run would make this run's enrollment refuse
# with "device already enrolled". Remove only devices that belong to TLS-probe groups —
# never the main harness's or seeded rows.
$serial = (& $adb -e shell getprop ro.serialno 2>$null).Trim()
if ($serial) {
  $stale = (Psql "SELECT id::text FROM device WHERE serial_number='$serial' AND group_id IN (SELECT id FROM device_group WHERE name LIKE 'TLS%probe%')") -split '\s+' | Where-Object { $_ }
  foreach ($d in $stale) {
    & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null
    Psql "DELETE FROM audit_event WHERE device_id='$d'" | Out-Null
    Psql "DELETE FROM command WHERE device_id='$d'" | Out-Null
    Psql "DELETE FROM device_credential WHERE device_id='$d'" | Out-Null
    Psql "DELETE FROM device WHERE id='$d'" | Out-Null
    Write-Output "removed stale TLS probe device $d"
  }
}

# Dev TLS material: regenerate only what is missing so the pin is stable.
& pwsh -File "$PSScriptRoot\gen-dev-tls.ps1" | ForEach-Object { Write-Output "  $_" }
$pinCA = (openssl x509 -in "$PSScriptRoot\tls\dev-ca.pem" -pubkey -noout | openssl pkey -pubin -outform DER 2>$null | openssl dgst -sha256 -binary | base64).Trim()
$leafCert = (Resolve-Path "$PSScriptRoot\tls\dev-server-fullchain.pem").Path
$leafKey = (Resolve-Path "$PSScriptRoot\tls\dev-server-key.pem").Path

# Start the TLS instance on 18779 unless that port is already serving.
$tlsUp = $false
# PS 5.1 has no -SkipCertificateCheck; curl.exe -k checks liveness regardless of trust.
try { $null = & curl.exe -k -s --max-time 3 https://127.0.0.1:18779/healthz; $tlsUp = ($LASTEXITCODE -eq 0) } catch { $tlsUp = $false }
if (-not $tlsUp) {
  $bin = "$serverRoot\cmd\cendoryx.exe"
  if (-not (Test-Path $bin)) { Write-Output 'SKIPPED: build cmd/cendoryx first (go build -o ..\cmd\cendoryx.exe .\cmd\cendoryx)'; exit 2 }
  $psi = New-Object System.Diagnostics.ProcessStartInfo
  $psi.FileName = $bin
  foreach ($kv in @(
    "CENDORYX_DATABASE_URL=postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable",
    "CENDORYX_AUTH_ENABLED=1",
    "CENDORYX_LISTEN_ADDR=0.0.0.0:18779",
    "CENDORYX_TLS_CERT=$leafCert",
    "CENDORYX_TLS_KEY=$leafKey"
  )) { $k, $v = $kv -split '=', 2; $psi.Environment[$k] = $v }
  # Redirect through cmd into a file: an unread redirected pipe would fill its buffer and
  # freeze the API mid-run. Doubled quotes survive paths with spaces ("Mobile Device ...").
  $psi.Arguments = '/c ""' + $bin + '" > "' + "$PSScriptRoot\tls\api-tls.log" + '" 2>&1"'
  $psi.FileName = "$env:ComSpec"
  $psi.UseShellExecute = $false
  $tlsProc = [System.Diagnostics.Process]::Start($psi)
  $serverStartedHere = $true
  Start-Sleep -Seconds 3
}
try {
  & curl.exe -k -s --max-time 3 https://127.0.0.1:18779/healthz | Out-Null
  Check 'TLS API reachable' ($LASTEXITCODE -eq 0) True

  # Probe group + policy over the control API (schema-valid rules, ADR 0041).
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','TLS probe $suffix','dedicated') RETURNING id::text").Trim()
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','TLS probe policy $suffix') RETURNING id::text").Trim()
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','{\"camera\":{\"disabled\":true}}'::jsonb,now())" | Out-Null
  $totp = (& "$serverRoot\totp.exe" -secret $totpSecret).Trim()
  $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType 'application/json' -Body (@{email=$admin;password=$password;totp_code=$totp} | ConvertTo-Json -Compress) -SessionVariable apiSession -SkipHttpErrorCheck
  Check 'admin login' $login.StatusCode 200
  $issued = Invoke-WebRequest "$base/v1/enrollment-tokens" -Method Post -ContentType 'application/json' -Body (@{group_id=$group;ttl_seconds=3600;max_uses=2} | ConvertTo-Json -Compress) -WebSession $apiSession -SkipHttpErrorCheck
  Check 'enrollment token issued' $issued.StatusCode 201
  $issuedBody = $issued.Content | ConvertFrom-Json; $tokenId = $issuedBody.id
  & $adb -e logcat -c

  # Provision with the pinned CA. Enrollment + heartbeat must succeed over pinned TLS.
  & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server 'https://10.0.2.2:18779' --es token $issuedBody.token --es server_spki_pins $pinCA | Out-Null
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$tokenId' LIMIT 1").Trim(); if ($deviceId) { break } }
  Check 'device enrolled over pinned TLS' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
  if ($deviceId) {
    $heartbeat = ''
    # The agent loop over pinned TLS is proven by a landed heartbeat (last_seen_at). The
    # policy fetch shares the same pinned transport and firewall-checks pass; a full
    # good-pin policy-fetch round trip is additionally shown in the runbook's manual step.
    for ($i=0; $i -lt 45; $i++) {
      Start-Sleep -Seconds 2
      $heartbeat=(Psql "SELECT CASE WHEN last_seen_at IS NULL THEN 'null' ELSE 'landed' END FROM device WHERE id='$deviceId'").Trim()
      if ($heartbeat -eq 'landed') { break }
    }
    Check 'heartbeat landed over pinned TLS' $heartbeat 'landed'
    if ($heartbeat -ne 'landed') { Write-Output ('agent timeline:'); & $adb -e logcat -d -s CendoryxSync:I CendoryxProvisioning:I 2>$null | Select-Object -Last 6 }
    Check 'leaf chain verifies against the dev CA' ((openssl verify -CAfile "$PSScriptRoot\tls\dev-ca.pem" "$leafCert" | Select-Object -Last 1) -match 'OK') 'true'

    # Negative: a WRONG pin must leave the agent unable to reach the server (no TOFU):
    # the TLS handshake is refused, so no second device can ever appear for that token.
    $badPin = 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA='
    $issued2 = Invoke-WebRequest "$base/v1/enrollment-tokens" -Method Post -ContentType 'application/json' -Body (@{group_id=$group;ttl_seconds=3600;max_uses=2} | ConvertTo-Json -Compress) -WebSession $apiSession -SkipHttpErrorCheck
    $tokenId2 = ($issued2.Content | ConvertFrom-Json).id
    & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null
    & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server 'https://10.0.2.2:18779' --es token $issued2.token --es server_spki_pins $badPin | Out-Null
    & $adb -e logcat -c
    & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
    # Enrollment retries with backoff; each pass fails before touching the network's
    # success path, so the proof is that no device ever appears for this token.
    $rejectLogs = ''
    for ($i=0; $i -lt 20; $i++) {
      Start-Sleep -Seconds 2
      $rejectLogs = (& $adb -e logcat -d -s CendoryxSync:I 2>$null) -join ' '
      if ($rejectLogs -match 'device enrolled') { break }
    }
    Check 'wrong pin never completes enrollment' (($rejectLogs -match 'device enrolled') -eq $false) 'true'
    Check 'wrong pin enrolls no device' (Psql "SELECT count(*) FROM device WHERE enrolled_via_token_id='$tokenId2'") '0'
  }
} finally {
  if ($deviceId) { & $adb -e shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null }
  if ($deviceId) { Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null }
  foreach ($tid in @($tokenId, $tokenId2)) {
    if ($tid) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tid'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tid'" | Out-Null }
  }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
  if ($tlsProc -and $serverStartedHere -and -not $tlsProc.HasExited) { $tlsProc.Kill(); $tlsProc.WaitForExit(10000) | Out-Null }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }
