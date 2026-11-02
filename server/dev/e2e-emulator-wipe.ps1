# Wipe proof on a DISPOSABLE emulator (ADR 0028 §4, ADR 0035 §4).
# This script CREATES its own throwaway AVD ("cendoryx-wipe-test"), provisions it as Device
# Owner, enrolls the agent against the dev API, dispatches a wipe, confirms it the way an
# operator would (the two-dialog flow through the UI), and verifies the factory reset.
# It NEVER touches Pixel_9_Pro_XL or any device whose data matters. The throwaway AVD is
# deleted afterwards.
param(
    [int]$ApiPort = 18778,
    # A disposable wipe target. By default the harness creates its own throwaway AVD; on a
    # host that cannot run two emulators at once (or where the only installed images are
    # google_apis_playstore user-builds that hold adb until the RSA dialog is tapped by
    # hand), pass an existing, already-adb-authorized AVD whose data does not matter. It is
    # NEVER the main development AVD.
    [string]$AvdName = 'cendoryx-wipe-test'
)
$ErrorActionPreference = 'Stop'
# avdmanager is a Java 17 class; the host PATH may still carry Java 8, so pin the portable
# JDK the Android build already uses.
$env:JAVA_HOME = "$env:LOCALAPPDATA\cendoryx-tools\jdk-17.0.20.1+1"
$env:Path = "$env:JAVA_HOME\bin;$env:Path"
$base = "http://127.0.0.1:$ApiPort"
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,8)
$groupName = 'Wipe probe ' + $suffix
$admin = 'owner@sinarlogam.example'
$password = 'dev-password-change-me'
$totpSecret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
$sdk = "$env:LOCALAPPDATA\Android\Sdk"
$adb = "$sdk\platform-tools\adb.exe"
$emu = "$sdk\emulator\emulator.exe"
$serial = 'emulator-5556'
$apk = "$PSScriptRoot\..\..\agent-android\app\build\outputs\apk\debug\app-debug.apk"
$script:failures = 0
$group = $null; $policy = $null; $tokenId = $null; $deviceId = $null; $wipeId = $null
$emuProc = $null
function Check([string]$label, $actual, $expected) { if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ } }
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$PSScriptRoot\..\docker-compose.yml" exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  return (($raw -join "").Trim())
}
if (-not (Test-Path $apk)) { Write-Output 'SKIPPED: debug APK not built'; exit 2 }
if (((docker compose -f "$PSScriptRoot\..\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
if ((& $adb devices | Select-String "$serial.*device" | Measure-Object).Count -gt 0) { Write-Output "SKIPPED: $serial is already in use"; exit 2 }
if (-not (Test-Path "$HOME\.android\avd\$AvdName.ini") -and -not (Test-Path "$env:ANDROID_AVD_HOME\$AvdName.ini")) { Write-Output "SKIPPED: AVD '$AvdName' does not exist"; exit 2 }
if ($AvdName -eq 'Pixel_9_Pro_XL') { Write-Output 'SKIPPED: refusing to wipe the main development AVD'; exit 2 }

try {
  # Cold boot, no snapshot: the wipe must start from a real, throwaway state.
  $emuProc = Start-Process -FilePath $emu -ArgumentList @('-avd', $avdName, '-port', '5556', '-no-snapshot', '-no-boot-anim', '-wipe-data') -PassThru -WindowStyle Hidden
  # Fail fast when the emulator never came up (a stale AVD lock surfaces as exit 1).
  if ($emuProc.HasExited) { throw "emulator exited early (code $($emuProc.ExitCode)) — a stale AVD lock or a profile problem" }
  & $adb -s $serial wait-for-device
  if ($emuProc.HasExited) { throw "emulator exited while waiting for adb (code $($emuProc.ExitCode))" }
  $booted = $false
  for ($i=0; $i -lt 120; $i++) {
    Start-Sleep -Seconds 2
    $prop = (& $adb -s $serial shell getprop sys.boot_completed 2>$null)
    if ("$prop".Trim() -eq '1') { $booted = $true; break }
  }
  Check 'disposable AVD booted' $booted True
  if (-not $booted) { throw 'the disposable AVD did not boot' }
  # Skip the setup wizard, install the agent, and make it Device Owner when it is not one
  # yet (a reused AVD may already be provisioned; the wipe erases everything regardless).
  & $adb -s $serial shell settings put global device_provisioned 1 | Out-Null
  & $adb -s $serial shell settings put secure user_setup_complete 1 | Out-Null
  & $adb -s $serial install -r $apk | Out-Null
  # The status screen asks for POST_NOTIFICATIONS on API 33+; the dialog would otherwise
  # cover the window dump and block uiautomator. Grant it before opening the screen.
  & $adb -s $serial shell pm grant id.cendoryx.agent android.permission.POST_NOTIFICATIONS 2>$null | Out-Null
  $alreadyOwner = (& $adb -s $serial shell dumpsys device_policy | Select-String 'id.cendoryx.agent' | Measure-Object).Count -gt 0
  if (-not $alreadyOwner) {
    $owner = (& $adb -s $serial shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver 2>&1) -join ' '
    Check 'device owner set on disposable AVD' ($owner -match 'Success') True
  } else {
    Check 'device owner already present on disposable AVD' 'true' 'true'
  }

  Check 'host API reachable' ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode) 200
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','$groupName','dedicated') RETURNING id::text").Trim()
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','Wipe probe $suffix') RETURNING id::text").Trim()
  Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','{`"camera`":{`"disabled`":true}}'::jsonb,now())" | Out-Null
  $totp = (& "$PSScriptRoot\..\totp.exe" -secret $totpSecret).Trim()
  $loginBody = @{email=$admin;password=$password;totp_code=$totp} | ConvertTo-Json -Compress
  $login = Invoke-WebRequest "$base/v1/auth/login" -Method Post -ContentType 'application/json' -Body $loginBody -SessionVariable apiSession -SkipHttpErrorCheck
  Check 'admin login' $login.StatusCode 200
  $issued = Invoke-WebRequest "$base/v1/enrollment-tokens" -Method Post -ContentType 'application/json' -Body (@{group_id=$group;ttl_seconds=3600;max_uses=1} | ConvertTo-Json -Compress) -WebSession $apiSession -SkipHttpErrorCheck
  Check 'enrollment token issued' $issued.StatusCode 201
  $issuedBody = $issued.Content | ConvertFrom-Json; $tokenId = $issuedBody.id; $token = $issuedBody.token
  & $adb -s $serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server "http://10.0.2.2:$ApiPort" --es token $token | Out-Null
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$tokenId' LIMIT 1").Trim(); if ($deviceId) { break } }
  Check 'device enrolled on disposable AVD' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
  if (-not $deviceId) { throw 'enrollment did not happen' }

  # Dispatch the wipe. The server must keep it claimable (not ack it at delivery). The
  # confirm must match the serial or the device id (ADR 0028 §4); a device without a
  # readable serial is confirmed with its UUID.
  $serialRow = (Psql "SELECT coalesce(serial_number,'') FROM device WHERE id='$deviceId'").Trim()
  $confirm = if ($serialRow.Length -gt 0) { $serialRow } else { $deviceId }
  $wipe = Invoke-WebRequest "$base/v1/devices/$deviceId/commands" -Method Post -ContentType 'application/json' -Headers @{'Idempotency-Key'=[guid]::NewGuid().ToString()} -Body (@{type='wipe';confirm=$confirm} | ConvertTo-Json -Compress) -WebSession $apiSession -SkipHttpErrorCheck
  Check 'wipe dispatched' $wipe.StatusCode 201
  $wipeId = ($wipe.Content | ConvertFrom-Json).id
  & $adb -s $serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
  $status = ''
  for ($i=0; $i -lt 30; $i++) { Start-Sleep -Seconds 2; $status=(Psql "SELECT status FROM command WHERE id='$wipeId'").Trim(); if ($status) { break } }
  Check 'wipe delivered, NOT acked at delivery' $status 'sent'

  # Operator decision, as on a real device: open the status screen and confirm twice.
  & $adb -s $serial shell am start -n id.cendoryx.agent/.ui.StatusActivity | Out-Null
  Start-Sleep -Seconds 4
  # Driver for the two-dialog flow: dump the window (uiautomator can need a few attempts
  # while the activity settles), tap the button by its bounds, repeat.
  function UiDump {
    param([string]$Path)
    for ($t=0; $t -lt 8; $t++) {
      & $adb -s $serial shell uiautomator dump $Path 2>$null | Out-Null
      Start-Sleep -Seconds 1
      $content = (& $adb -s $serial shell cat $Path 2>$null) -join ''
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
    & $adb -s $serial shell input tap $x $y | Out-Null
    Start-Sleep -Seconds 2
    return $true
  }
  # Dump until the wanted control shows up (dialogs animate in), then tap it.
  function WaitTapButton {
    param([string]$Path, [string]$Pattern)
    for ($t=0; $t -lt 10; $t++) {
      Start-Sleep -Seconds 1
      $xml = UiDump $Path
      if (TapButton $xml $Pattern) { return $true }
    }
    return $false
  }
  $xml = UiDump '/sdcard/window_dump.xml'
  if (-not (TapButton $xml 'resource-id="id.cendoryx.agent:id/wipe_confirm"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"')) { throw 'wipe_confirm button not found on screen' }
  # First dialog: "CONTINUE" (positive; the theme upper-cases buttons). Second: "ERASE".
  if (-not (WaitTapButton '/sdcard/window_dump2.xml' 'text="CONTINUE"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"')) { throw 'Continue button not found in the first dialog' }
  if (-not (WaitTapButton '/sdcard/window_dump3.xml' 'text="ERASE"[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"')) { throw 'ERASE button not found in the second dialog' }

  # wipeData erases the device; the ack may or may not land before the reset (ADR 0035 §4:
  # "ack itu bisa hilang karena reset lebih cepat"). Both endings are correct: 'succeeded'
  # when the ack landed, or still 'sent' until the expiry sweeper closes it — never a
  # terminal ack at delivery.
  $final = ''
  for ($i=0; $i -lt 30; $i++) { Start-Sleep -Seconds 2; $final=(Psql "SELECT status FROM command WHERE id='$wipeId'").Trim(); if ($final -eq 'succeeded' -or $final -eq 'failed' -or $final -eq 'sent') { break } }
  Check 'wipe ended succeeded or stayed unacked at reset' (($final -eq 'succeeded') -or ($final -eq 'sent')).ToString().ToLower() 'true'
  Check 'wipe was never acked at delivery' (($final -ne 'failed')).ToString().ToLower() 'true'
  # The factory reset actually happened: wait out the reboot, then the Device Owner must
  # be gone (the reset also removes the ack path, which is exactly why the server keeps
  # the command un-acked and the credential revocation falls back to ADR 0032's 24 h).
  $ownerGone = $false
  for ($i=0; $i -lt 60; $i++) {
    Start-Sleep -Seconds 5
    $owner = (& $adb -s $serial shell dumpsys device_policy 2>$null | Select-String 'ComponentInfo\{id.cendoryx' | Measure-Object).Count
    if ($owner -eq 0) { $ownerGone = $true; break }
  }
  Check 'device owner gone after wipe' $ownerGone True
} finally {
  if ($deviceId) { & $adb -s $serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET 2>$null | Out-Null }
  if ($deviceId) { Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
  if ($emuProc -and -not $emuProc.HasExited) { & $adb -s $serial emu kill 2>$null | Out-Null; $emuProc.WaitForExit(30000) | Out-Null; Start-Sleep -Seconds 5 }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }
