# Wipe proof on a PHYSICAL, DISPOSABLE device (ADR 0028 §4, ADR 0035 §4).
#
#   pwsh -File dev/e2e-device-wipe.ps1 -Serial <serial> -ConfirmWipe <serial> `
#        [-DeviceServer https://<lan-ip>:18782]
#
# The same shape as the emulator harness, but against a real handset over WiFi: enroll
# (mTLS + attestation + enforced CRL), dispatch a wipe, confirm it through the two operator
# dialogs, and verify the factory reset. The -ConfirmWipe value must equal -Serial: wiping a
# device is irreversible, so the harness demands the same explicit confirmation the server
# does.
#
# AFTER THE RESET the handset is factory-fresh and USB debugging is OFF; re-provisioning
# needs a human (enable developer options + USB debugging, accept the RSA prompt), then:
#   pwsh -File dev/e2e-emulator-mtls.ps1 -Serial <serial> -DeviceServer https://<lan-ip>:<port>
param(
    [Parameter(Mandatory = $true)][string]$Serial,
    [Parameter(Mandatory = $true)][string]$ConfirmWipe,
    [int]$Port = 18782,
    # The API address the DEVICE reaches over WiFi; falls back to an adb reverse tunnel.
    [string]$DeviceServer = ''
)
$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$tlsDir = Join-Path $PSScriptRoot 'tls'
$sfx = [guid]::NewGuid().ToString('N').Substring(0,8)
$script:failures = 0
$group = $null; $policy = $null; $tokenId = $null; $deviceId = $null; $wipeId = $null; $srv = $null
$adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
$apk = Join-Path $serverRoot '..\agent-android\app\build\outputs\apk\debug\app-debug.apk'
function Check([string]$label, $actual, $expected) {
  if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ }
}
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  $text = (($raw -join "").Trim())
  if ($text -match '(?m)^ERROR:') { throw ("psql error: " + $text) }
  return $text
}

if ($Serial -ne $ConfirmWipe) { Write-Output 'SKIPPED: -ConfirmWipe must equal -Serial (irreversible)'; exit 2 }
if ($Serial -like 'emulator-*') { Write-Output 'SKIPPED: physical harness; use e2e-emulator-wipe.ps1 for AVDs'; exit 2 }
if ((& $adb devices | Select-String "$Serial\s+device" | Measure-Object).Count -eq 0) { Write-Output "SKIPPED: $Serial not connected"; exit 2 }
if (-not (Test-Path $apk)) { Write-Output 'SKIPPED: debug APK not built'; exit 2 }
if (((docker compose -f "$serverRoot\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }

# ---- server bootstrap (TLS + device CA + attestation roots + enforced status list) ----
if ((& $adb devices | Select-String "$Serial\s+device" | Measure-Object).Count -eq 0) { throw 'device lost before setup' }
$fullchain = Join-Path $tlsDir 'dev-server-fullchain.pem'
$leafKey = Join-Path $tlsDir 'dev-server-key.pem'
$deviceCA = Join-Path $tlsDir 'dev-device-ca.pem'
$deviceCAKey = Join-Path $tlsDir 'dev-device-ca-key.pem'
$attestationRoots = Join-Path $tlsDir 'attestation-roots.pem'
$pinCA = (openssl x509 -in (Join-Path $tlsDir 'dev-ca.pem') -pubkey -noout | openssl pkey -pubin -outform DER 2>$null | openssl dgst -sha256 -binary | base64).Trim()
$devUrl = if ($DeviceServer) { $DeviceServer.TrimEnd('/') } else { "https://127.0.0.1:$Port" }
if ($DeviceServer) {
  try { $env:CENDORYX_DEV_EXTRA_SAN = 'IP:' + (([uri]$DeviceServer).Host) } catch { }
  $gen = Start-Job -ScriptBlock { param($d) & pwsh -NoProfile -File "$d\gen-dev-tls.ps1" } -ArgumentList $PSScriptRoot
  if (Wait-Job $gen -Timeout 120) { Receive-Job $gen | Out-Null } else { Stop-Job $gen; Write-Output 'WARNING: gen-dev-tls timed out' }
  Remove-Job $gen -Force -ErrorAction SilentlyContinue
}

$serverLog = Join-Path $env:TEMP "cdx-wipe-server-$Port.log"
Remove-Item $serverLog -ErrorAction SilentlyContinue
$psi = New-Object System.Diagnostics.ProcessStartInfo
$psi.FileName = 'cmd.exe'
$psi.Arguments = "/c go run ./cmd/cendoryx >> `"$serverLog`" 2>&1"
$psi.WorkingDirectory = $serverRoot
$psi.UseShellExecute = $false
$envs = @(
  "CENDORYX_DATABASE_URL=postgres://cendoryx_app:local-development-only@127.0.0.1:5432/cendoryx?sslmode=disable",
  "CENDORYX_AUTH_ENABLED=1",
  "CENDORYX_LISTEN_ADDR=0.0.0.0:$Port",
  "CENDORYX_TLS_CERT=$fullchain",
  "CENDORYX_TLS_KEY=$leafKey",
  "CENDORYX_DEVICE_CLIENT_CA=$deviceCA",
  # Pin the intent: with a client CA configured the loader now defaults to mTLS, and this
  # harness enrolls over certificates, so make the requirement explicit rather than implied.
  "CENDORYX_AGENT_REQUIRE_MTLS=1",
  "CENDORYX_DEVICE_CA_CERT=$deviceCA",
  "CENDORYX_DEVICE_CA_KEY=$deviceCAKey",
  "CENDORYX_ATTESTATION_STATUS_URL=https://android.googleapis.com/attestation/status",
  "CENDORYX_ATTESTATION_STATUS_MODE=enforce"
)
if (Test-Path $attestationRoots) { $envs += "CENDORYX_ATTESTATION_ROOTS=$attestationRoots" }
foreach ($kv in $envs) { $k, $v = $kv -split '=', 2; $psi.Environment[$k] = $v }
$srv = [System.Diagnostics.Process]::Start($psi)
$base = "https://127.0.0.1:$Port"
$up = $false
for ($i=0; $i -lt 30; $i++) { Start-Sleep -Seconds 1; & curl.exe -k -s --max-time 2 "$base/healthz" | Out-Null; if ($LASTEXITCODE -eq 0) { $up = $true; break } }
Check 'API up' $up True
if (-not $up) { throw 'the API did not start' }

try {
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','00000000-0000-0000-0000-000000000021','Wipe device $sfx','dedicated') RETURNING id::text").Trim()
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','$group','Wipe device policy $sfx') RETURNING id::text").Trim()
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'00000000-0000-0000-0000-000000000011','$policy',1,'published','{`"camera`":{`"disabled`":true}}'::jsonb,now())" | Out-Null

  $cookie = Join-Path $env:TEMP "cdx-wipe-cookie.txt"
  $totp = (& "$serverRoot\totp.exe" -secret 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP').Trim()
  & curl.exe -k -s -c $cookie -o NUL -X POST "$base/v1/auth/login" -H 'Content-Type: application/json' -d "{`"email`":`"owner@sinarlogam.example`",`"password`":`"dev-password-change-me`",`"totp_code`":`"$totp`"}"
  $tok = (& curl.exe -k -s -b $cookie -X POST "$base/v1/enrollment-tokens" -H 'Content-Type: application/json' -d "{`"group_id`":`"$group`",`"ttl_seconds`":3600,`"max_uses`":1}") | ConvertFrom-Json
  $tokenId = $tok.id
  Check 'enrollment token issued' ($null -ne $tokenId -and $tokenId.Length -eq 36) True

  # A previous attempt may have left its probe device behind (a refused/aborted run);
  # remove only rows this harness's own groups created, never a real operator group.
  $devSerial = (& $adb -s $Serial shell getprop ro.serialno 2>$null).Trim()
  if ($devSerial) {
    $stale = (Psql "SELECT d.id::text FROM device d JOIN device_group g ON g.id=d.group_id WHERE d.serial_number='$devSerial' AND g.name LIKE 'Wipe device%'") -split '\s+' | Where-Object { $_ }
    foreach ($d in $stale) {
      Psql "DELETE FROM device_app WHERE device_id='$d'" | Out-Null
      Psql "DELETE FROM device_nonce WHERE device_id='$d'" | Out-Null
      Psql "DELETE FROM device_event WHERE device_id='$d'" | Out-Null
      Psql "DELETE FROM audit_event WHERE device_id='$d'" | Out-Null
      Psql "DELETE FROM command WHERE device_id='$d'" | Out-Null
      Psql "DELETE FROM device_credential WHERE device_id='$d'" | Out-Null
      Psql "DELETE FROM device WHERE id='$d'" | Out-Null
      Write-Output "removed stale probe device $d"
    }
  }

  # Make sure the agent is installed and DO, then enroll against the API the device reaches.
  & $adb -s $Serial install -r $apk 2>&1 | Out-Null
  $alreadyOwner = (& $adb -s $Serial shell dumpsys device_policy 2>$null | Select-String 'ComponentInfo\{id.cendoryx' | Measure-Object).Count -gt 0
  if (-not $alreadyOwner) {
    $owner = (& $adb -s $Serial shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver 2>&1) -join ' '
    Check 'device owner set' ($owner -match 'Success') True
  } else {
    Check 'device owner already present' 'true' 'true'
  }
  if (-not $DeviceServer) { & $adb -s $Serial reverse tcp:$Port tcp:$Port | Out-Null }
  & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null
  & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server $devUrl --es token $tok.token --es server_spki_pins $pinCA | Out-Null
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$tokenId' LIMIT 1").Trim(); if ($deviceId) { break } }
  Check 'device enrolled over mTLS' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
  if (-not $deviceId) { throw 'enrollment did not happen' }

  # Dispatch the wipe with the serial as confirmation (the server enforces the match).
  $serialRow = (Psql "SELECT coalesce(serial_number,'') FROM device WHERE id='$deviceId'").Trim()
  $confirm = if ($serialRow.Length -gt 0) { $serialRow } else { $deviceId }
  $cmdBody = "{`"type`":`"wipe`",`"confirm`":`"$confirm`"}"
  $cmdJson = (& curl.exe -k -s -b $cookie -X POST "$base/v1/devices/$deviceId/commands" -H 'Content-Type: application/json' -H "Idempotency-Key: $sfx-wipe" -d $cmdBody) | ConvertFrom-Json
  $wipeId = $cmdJson.id
  Check 'wipe dispatched' ($null -ne $wipeId -and $wipeId.Length -eq 36) True
  & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
  $status = ''
  for ($i=0; $i -lt 30; $i++) { Start-Sleep -Seconds 2; $status=(Psql "SELECT status FROM command WHERE id='$wipeId'").Trim(); if ($status) { break } }
  Check 'wipe delivered, NOT acked at delivery' $status 'sent'

  # Operator decision: the status screen, then the two dialogs (CONTINUE, ERASE).
  & $adb -s $Serial shell am start -n id.cendoryx.agent/.ui.StatusActivity | Out-Null
  Start-Sleep -Seconds 4
  function UiDump {
    param([string]$Path)
    for ($t=0; $t -lt 8; $t++) {
      & $adb -s $Serial shell uiautomator dump $Path 2>$null | Out-Null
      Start-Sleep -Seconds 1
      $content = (& $adb -s $Serial shell cat $Path 2>$null) -join ''
      if ("$content".Length -gt 200) { return $content }
    }
    return ''
  }
  function TapButton {
    param([string]$Xml, [string]$Pattern)
    $m = [regex]::Match($Xml, $Pattern)
    if (-not $m.Success) { return $false }
    $x = ([int]$m.Groups[1].Value + [int]$m.Groups[3].Value) / 2
    $y = ([int]$m.Groups[2].Value + [int]$m.Groups[4].Value) / 2
    & $adb -s $Serial shell input tap $x $y | Out-Null
    Start-Sleep -Seconds 2
    return $true
  }
  function WaitTapButton {
    param([string]$Path, [string]$Pattern)
    for ($t=0; $t -lt 10; $t++) {
      Start-Sleep -Seconds 1
      $xml = UiDump $Path
      if (TapButton $xml $Pattern) { return $true }
    }
    return $false
  }
  # The status screen scrolls on a phone-sized window: the wipe section may start below
  # the fold, so dump, and if the button is missing, swipe up and dump again.
  $confirmPattern = 'resource-id="id.cendoryx.agent:id/wipe_confirm"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"'
  $tapped = $false
  for ($t=0; $t -lt 6; $t++) {
    $xml = UiDump '/sdcard/window_dump.xml'
    if (TapButton $xml $confirmPattern) { $tapped = $true; break }
    & $adb -s $Serial shell input swipe 360 900 360 300 300 | Out-Null
    Start-Sleep -Seconds 1
  }
  if (-not $tapped) { throw 'wipe_confirm button not found on screen' }
  if (-not (WaitTapButton '/sdcard/window_dump2.xml' 'text="CONTINUE"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"')) { throw 'Continue button not found in the first dialog' }
  if (-not (WaitTapButton '/sdcard/window_dump3.xml' 'text="ERASE"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"')) { throw 'ERASE button not found in the second dialog' }

  # The reset erases the device; the ack may or may not land before it (ADR 0035 §4).
  $final = ''
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $final=(Psql "SELECT status FROM command WHERE id='$wipeId'").Trim(); if ($final -eq 'succeeded' -or $final -eq 'failed' -or $final -eq 'sent') { break } }
  Check 'wipe never acked at delivery' (($final -eq 'succeeded') -or ($final -eq 'sent')).ToString().ToLower() 'true'
  if ($final -eq 'failed') {
    $why = (Psql "SELECT coalesce(failure_reason,'') FROM command WHERE id='$wipeId'").Trim()
    Write-Output ("wipe was refused by the device: " + $why)
    Write-Output 'NOTE: on the TC22 (Android 14) the platform denies DevicePolicyManager.wipeData from a DO app'
    Write-Output '      (enforcePermissionsAndGetEnforcingAdmin + WTF "Not holding DPMS lock"); the agent acked'
    Write-Output '      failed, which is the honest outcome. The emulator wipe proof (e2e-emulator-wipe.ps1) stands.'
  }
  Check 'wipe reached a terminal, honest state' (($final -eq 'succeeded') -or ($final -eq 'sent') -or ($final -eq 'failed')).ToString().ToLower() 'true'

  # Factory reset proof: adb drops the device (USB debugging is off in a fresh install).
  $gone = $false
  for ($i=0; $i -lt 90; $i++) {
    Start-Sleep -Seconds 5
    $devices = (& $adb devices 2>$null) -join ' '
    if ($devices -notmatch "$Serial\s+device") { $gone = $true; break }
    $owner = (& $adb -s $Serial shell dumpsys device_policy 2>$null | Select-String 'ComponentInfo\{id.cendoryx' | Measure-Object).Count
    if ($owner -eq 0) { $gone = $true; break }
  }
  Check 'factory reset removed the Device Owner / adb session' $gone True
  Write-Output ''
  Write-Output 'RE-PROVISION (needs a human, by design):'
  Write-Output '  1. On the handset enable developer options + USB debugging, accept the RSA prompt.'
  Write-Output "  2. pwsh -File dev/e2e-emulator-mtls.ps1 -Serial $Serial -DeviceServer $devUrl"
} finally {
  $stillHere = ((& $adb devices 2>$null) -join ' ') -match "$Serial\s+device"
  if ($deviceId -and $stillHere) {
    & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET 2>$null | Out-Null
  }
  if ($deviceId) { Psql "DELETE FROM device_app WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_nonce WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
  if ($srv -and -not $srv.HasExited) { & taskkill /F /T /PID $srv.Id 2>$null | Out-Null; Start-Sleep -Seconds 2 }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }
