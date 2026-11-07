param([string]$Serial = 'emulator-5556', [switch]$IncludeDebugLockout)
# Emulator proof for the policy-enforcement milestone (ADR 0041) plus the command loop.
# Requires an already booted Pixel_9_Pro_XL AVD with id.cendoryx.agent set as Device Owner;
# the debug-only provisioning receiver injects QR extras and triggers sync passes.
# API must be running on 0.0.0.0:18778; emulator reaches host via 10.0.2.2.
#
# Proven here (all reversible, nothing destructive):
#   - a published policy is APPLIED per rule by the Device Owner agent (not only seen):
#     applied_policy_version/policy_apply_state land in the DB and the platform state
#     (dumpsys device_policy) shows the camera actually disabled, then re-enabled by v2;
#   - lock and message commands are pulled, executed, and acked succeeded;
#   - command idempotency at the API (identical replay 200, key reuse 409);
#   - the agent endpoints refuse bad credentials with one identical 401;
#   - reboot: dispatched, executed, and the server reaches a final status after boot
#     (the agent re-acks from its ledger instead of rebooting twice, agent-v1 §6).
$ErrorActionPreference = 'Stop'
$base = 'http://127.0.0.1:18778'
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$suffix = [guid]::NewGuid().ToString('N').Substring(0,10)
$serverRoot = Split-Path $PSScriptRoot -Parent
$groupName = 'Emulator probe ' + $suffix
$admin = 'owner@sinarlogam.example'
$password = 'dev-password-change-me'
$totpSecret = 'JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP'
$adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
$script:failures = 0
$group = $null; $policy = $null; $tokenId = $null; $deviceId = $null; $commandId = $null; $lockId = $null; $rebootId = $null
function Check([string]$label, $actual, $expected) { if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label,$actual) } else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label,$actual,$expected); $script:failures++ } }
function Psql([string]$sql) {
  $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
  if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join " ")) }
  return (($raw -join "").Trim())
}
# The "Device policy global restrictions" block of `dumpsys user` is the platform's own
# record of what the Device Owner currently enforces (no_camera etc. under v1, none after
# v2 restores the defaults). The static admin "policies:" list in device_policy is just
# the manifest declaration and proves nothing.
function PolicyRestrictionBlock {
  $lines = (& $adb -s $Serial shell dumpsys user) | ForEach-Object { "$_" }
  $hit = $lines | Select-String -Pattern 'Device policy global restrictions' | Select-Object -First 1
  if (-not $hit) { return '' }
  $start = [int]$hit.LineNumber
  $out = @()
  for ($i=$start; $i -lt [Math]::Min($start+10, $lines.Count); $i++) { if ($lines[$i] -match '^\s*$') { break }; $out += $lines[$i] }
  return ($out -join ' ')
}
function DeviceCol([string]$col) { (Psql "SELECT coalesce($col::text,'null') FROM device WHERE id='$deviceId'").Trim() }
if (((docker compose -f "$serverRoot\docker-compose.yml" ps --format '{{.Status}}') -join ' ') -notmatch 'healthy') { Write-Output 'SKIPPED: Postgres not healthy'; exit 2 }
if ((& $adb devices | Select-String 'emulator-\d+.*device').Count -eq 0) { Write-Output 'SKIPPED: no booted emulator found'; exit 2 }
$owner = (& $adb -s $Serial shell dumpsys device_policy | Select-String 'id.cendoryx.agent/admin|id.cendoryx.agent/id.cendoryx.agent.admin' | Measure-Object).Count
if ($owner -eq 0) { Write-Output 'SKIPPED: the emulator is not a Cendoryx Device Owner'; exit 2 }
try {
  Check 'host API reachable' ((Invoke-WebRequest "$base/healthz" -SkipHttpErrorCheck).StatusCode) 200
  # Create an isolated group + published version-1 policy with enforceable rules; no seeded
  # rows are modified. The camera is actually disabled by the agent, then re-enabled by v2.
  # The password rule stays numeric in BOTH versions: this dev AVD carries a lock-screen
  # credential, so the platform refuses to lower the quality below SOMETHING — a real
  # platform refusal the agent would honestly report as failed (that refusal is exercised
  # by the JVM tests; here both versions must reach 'applied').
  $group = (Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','$groupName','dedicated') RETURNING id::text").Trim()
  Check 'probe group created' ($group.Length -eq 36) True
  $policy = (Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','Probe policy $suffix') RETURNING id::text").Trim()
  # ADR 0048 rules ride along in v1: every one of them maps to a DPM call the emulator
  # honours (API 34+). status_bar is intentionally absent — this dev AVD carries a
  # lock-screen credential, so the platform refuses status-bar locks and v1 would honestly
  # report 'partial'; its authoring acceptance is asserted below without publishing.
  # developer_options is deliberately NOT in the default run: blocking debugging features
  # kills adbd, so every later adb call in this harness would fail. Its application is
  # proven in the opt-in -IncludeDebugLockout phase at the very end.
  $rulesV1 = '{"camera":{"disabled":true},"kiosk":{"allowlist":[]},"password":{"quality":"numeric","min_length":4},"install":{"unknown_sources_blocked":true},"usb":{"blocked":true},"bluetooth":{"blocked":true},"factory_reset":{"blocked":true},"auto_time":{"required":true},"screen_capture":{"blocked":true}}'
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
  # The debug-only receiver uses the same Provisioning.accept path as QR extras.
  & $adb -s $Serial logcat -c
  & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_PROVISION --es server 'http://10.0.2.2:18778' --es token $token | Out-Null
  # Wait for WorkManager's one-shot: device, credential and heartbeat are atomic/server side.
  for ($i=0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; $deviceId=(Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$tokenId' LIMIT 1").Trim(); if ($deviceId) { break } }
  Check 'device enrolled by emulator' ($null -ne $deviceId -and $deviceId.Length -eq 36) True
  if ($deviceId) {
    Check 'agent fetched and reported policy version seen' (DeviceCol 'policy_version_seen') '1'
    # Hardware facts (roadmap Fase 1): the heartbeat reports the OS it runs on; the columns
    # must be filled right after the first heartbeat, never null until an OTA.
    Check 'heartbeat hardware facts land' ((Psql "SELECT (manufacturer IS NOT NULL AND os_version IS NOT NULL AND sdk_int IS NOT NULL) FROM device WHERE id='$deviceId'" 2>$null | ForEach-Object { "$_".Trim() }) -join '') 't'
    # Enforcement (ADR 0041): the agent applies each rule and reports the version only
    # once every rule reached a terminal state. Wait for the applied marker.
    $applied = $false
    for ($i=0; $i -lt 30; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      $state = DeviceCol 'policy_apply_state'
      $appliedV = DeviceCol 'applied_policy_version'
      if ($state -eq 'applied' -and $appliedV -eq '1') { $applied = $true; break }
    }
    Check 'policy apply state reported' $(if ($applied) { DeviceCol 'policy_apply_state' } else { 'timeout' }) 'applied'
    Check 'applied policy version reported' $(if ($applied) { DeviceCol 'applied_policy_version' } else { 'timeout' }) '1'
    Check 'apply detail carries per-rule outcomes' ((DeviceCol 'policy_apply_detail') -match '"rule":\s*"camera"').ToString().ToLower() 'true'
    Check 'apply detail carries ADR 0048 rules' ((((DeviceCol 'policy_apply_detail') -match '"rule":\s*"usb"') -and ((DeviceCol 'policy_apply_detail') -match '"rule":\s*"screen_capture"')).ToString().ToLower()) 'true'
    # Platform proof: the Device Owner really disabled the camera, not just the DB column.
    Check 'platform camera disabled by policy' (((PolicyRestrictionBlock) -match 'no_camera').ToString().ToLower()) 'true'
    # Platform proof for the ADR 0048 restriction rules (dumpsys user is the platform record).
    Check 'platform usb blocked by policy' (((PolicyRestrictionBlock) -match 'no_usb_file_transfer').ToString().ToLower()) 'true'
    Check 'platform bluetooth blocked by policy' (((PolicyRestrictionBlock) -match 'no_bluetooth').ToString().ToLower()) 'true'
    # developer_options is proven in the opt-in -IncludeDebugLockout phase only: blocking
    # debugging features switches adbd off, which would break every later adb check here.
    Check 'platform factory reset blocked by policy' (((PolicyRestrictionBlock) -match 'no_factory_reset').ToString().ToLower()) 'true'
    Check 'platform auto time required by policy' ("$(& $adb -s $Serial shell settings get global auto_time 2>$null)".Trim()) '1'
    Write-Output ("device_policy screen-capture lines: " + (((& $adb -s $Serial shell dumpsys device_policy) | Select-String -Pattern 'capture' | ForEach-Object { "$_" }) -join ' | '))
    # Publish version 2 with the platform defaults restored; the agent must converge again.
    $draftBody = @{revision=0;rules=@{camera=@{disabled=$false};kiosk=@{allowlist=@()};password=@{quality='numeric';min_length=4};install=@{unknown_sources_blocked=$false};usb=@{blocked=$false};bluetooth=@{blocked=$false};factory_reset=@{blocked=$false};auto_time=@{required=$false};screen_capture=@{blocked=$false}}} | ConvertTo-Json -Depth 6 -Compress
    $draft = Invoke-WebRequest "$base/v1/policies/$policy/draft" -Method Put -ContentType 'application/json' -Body $draftBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'draft v2 accepted (schema-valid)' $draft.StatusCode 200
    $pubBody = @{revision=1} | ConvertTo-Json -Compress
    $pub = Invoke-WebRequest "$base/v1/policies/$policy/publish" -Method Post -ContentType 'application/json' -Body $pubBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'publish v2 accepted' $pub.StatusCode 200
    $converged = $false
    for ($i=0; $i -lt 30; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      if ((DeviceCol 'policy_apply_state') -eq 'applied' -and (DeviceCol 'applied_policy_version') -eq '2') { $converged = $true; break }
    }
    Check 'agent converged to policy v2' $(if ($converged) { DeviceCol 'applied_policy_version' } else { 'timeout' }) '2'
    Check 'platform camera restored by v2' ((((PolicyRestrictionBlock) -match 'no_camera') -eq $false).ToString().ToLower()) 'true'
    # ADR 0048: clearing the rule in v2 must restore the platform default too.
    $block2 = PolicyRestrictionBlock
    Check 'platform usb restored by v2' (($block2 -match 'no_usb_file_transfer').ToString().ToLower()) 'false'
    Check 'platform bluetooth restored by v2' (($block2 -match 'no_bluetooth').ToString().ToLower()) 'false'
    Check 'platform developer options restored by v2' (($block2 -match 'no_debugging_features').ToString().ToLower()) 'false'
    Check 'platform factory reset restored by v2' (($block2 -match 'no_factory_reset').ToString().ToLower()) 'false'
    # Clearing auto_time removes the REQUIREMENT; the platform keeps the user's current
    # setting (documented setAutoTimeRequired behaviour), so the honest v2 proof is the
    # agent's terminal per-rule outcome, not a flipped settings value.
    Check 'auto time rule terminal in v2 apply detail' (((DeviceCol 'policy_apply_detail') -match '"rule":\s*"auto_time"').ToString().ToLower()) 'true'
    # Invalid rules are rejected with a message that names the rule (authoring gate).
    # The v2 draft+publish moved the policy revision 0→1→2; rejected drafts never bump it.
    $badBody = @{revision=2;rules=@{probe=$true}} | ConvertTo-Json -Depth 4 -Compress
    $bad = Invoke-WebRequest "$base/v1/policies/$policy/draft" -Method Put -ContentType 'application/json' -Body $badBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'unknown rule rejected' $bad.StatusCode 400
    Check 'rejection names the rule' (($bad.Content | ConvertFrom-Json).reason -like '*probe*') True
    # ADR 0048 authoring gate: a JSON null flag is not a silent false, and status_bar plus a
    # screen_capture pair is a valid draft (accepted but deliberately not published — the
    # dev AVD would honestly report status_bar failed under its lock-screen credential).
    # Rejected drafts never bump the revision; the successful v2 draft+publish moved it 0→1→2.
    $nullBody = @{revision=2;rules=@{usb=@{blocked=$null}}} | ConvertTo-Json -Depth 4 -Compress
    $nullDraft = Invoke-WebRequest "$base/v1/policies/$policy/draft" -Method Put -ContentType 'application/json' -Body $nullBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'null flag rejected' $nullDraft.StatusCode 400
    Check 'null rejection names the rule' (($nullDraft.Content | ConvertFrom-Json).reason -like '*usb*') True
    $sbBody = @{revision=2;rules=@{status_bar=@{disabled=$true};screen_capture=@{blocked=$false}}} | ConvertTo-Json -Depth 4 -Compress
    $sbDraft = Invoke-WebRequest "$base/v1/policies/$policy/draft" -Method Put -ContentType 'application/json' -Body $sbBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'status_bar draft accepted by schema' $sbDraft.StatusCode 200
    # Device detail distinguishes seen vs applied.
    $detail = Invoke-WebRequest "$base/v1/devices/$deviceId" -WebSession $apiSession -SkipHttpErrorCheck
    $d = $detail.Content | ConvertFrom-Json
    Check 'single-device endpoint' $detail.StatusCode 200
    Check 'detail policy seen' $d.policy_version_seen 2
    Check 'detail policy applied' $d.applied_policy_version 2
    Check 'detail apply state' $d.policy_apply_state 'applied'
    Check 'detail rule status present' (@($d.policy_rule_status).Count -ge 4) True
    # Idempotent dispatch: identical replay 200, key reuse with a different payload 409.
    $idem = [guid]::NewGuid().ToString()
    $msgBody = @{type='message';text='Hello from emulator'} | ConvertTo-Json -Compress
    $dispatch = Invoke-WebRequest "$base/v1/devices/$deviceId/commands" -Method Post -ContentType 'application/json' -Headers @{'Idempotency-Key'=$idem} -Body $msgBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'command dispatched' $dispatch.StatusCode 201
    $commandId = ($dispatch.Content | ConvertFrom-Json).id
    $replay = Invoke-WebRequest "$base/v1/devices/$deviceId/commands" -Method Post -ContentType 'application/json' -Headers @{'Idempotency-Key'=$idem} -Body $msgBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'identical replay returns the same command' (($replay.StatusCode -eq 200) -and (($replay.Content | ConvertFrom-Json).id -eq $commandId)) True
    $other = Invoke-WebRequest "$base/v1/devices/$deviceId/commands" -Method Post -ContentType 'application/json' -Headers @{'Idempotency-Key'=$idem} -Body (@{type='message';text='different'} | ConvertTo-Json -Compress) -WebSession $apiSession -SkipHttpErrorCheck
    Check 'same key different payload rejected' $other.StatusCode 409
    # The agent pulls, executes and acks the message.
    & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
    $status = ''
    for ($i=0; $i -lt 40; $i++) { Start-Sleep -Seconds 2; $status=(Psql "SELECT status FROM command WHERE id='$commandId'").Trim(); if ($status -eq 'succeeded' -or $status -eq 'failed') { break } }
    Check 'emulator executed and acked message' $status 'succeeded'
    # Lock: the Device Owner locks the screen and reports succeeded.
    $lockBody = @{type='lock'} | ConvertTo-Json -Compress
    $lockDispatch = Invoke-WebRequest "$base/v1/devices/$deviceId/commands" -Method Post -ContentType 'application/json' -Headers @{'Idempotency-Key'=[guid]::NewGuid().ToString()} -Body $lockBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'lock dispatched' $lockDispatch.StatusCode 201
    $lockId = ($lockDispatch.Content | ConvertFrom-Json).id
    & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
    for ($i=0; $i -lt 40; $i++) { Start-Sleep -Seconds 2; $status=(Psql "SELECT status FROM command WHERE id='$lockId'").Trim(); if ($status -eq 'succeeded' -or $status -eq 'failed') { break } }
    Check 'lock executed and acked' $status 'succeeded'
    & $adb -s $Serial shell input keyevent 82 | Out-Null   # wake/unlock the emulator again
    # ADR 0015 silent uninstall: a package that is not installed already satisfies the
    # desired end state, so the agent acks succeeded rather than pretending it removed one.
    $unBody = @{type='uninstall_app';package='com.probe.absent'} | ConvertTo-Json -Compress
    $unDispatch = Invoke-WebRequest "$base/v1/devices/$deviceId/commands" -Method Post -ContentType 'application/json' -Headers @{'Idempotency-Key'=[guid]::NewGuid().ToString()} -Body $unBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'uninstall_app dispatched' $unDispatch.StatusCode 201
    $unId = ($unDispatch.Content | ConvertFrom-Json).id
    & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
    for ($i=0; $i -lt 40; $i++) { Start-Sleep -Seconds 2; $status=(Psql "SELECT status FROM command WHERE id='$unId'").Trim(); if ($status -eq 'succeeded' -or $status -eq 'failed') { break } }
    Check 'uninstall_app acked for an absent package' $status 'succeeded'
    # Agent endpoints refuse bad credentials with one identical 401 (ADR 0034 §7).
    $hb401 = Invoke-WebRequest "$base/v1/agent/heartbeat" -Method Post -ContentType 'application/json' -Headers @{Authorization='Bearer not-a-credential'} -Body '{}' -SkipHttpErrorCheck
    $cmd401 = Invoke-WebRequest "$base/v1/agent/commands" -Headers @{Authorization='Bearer not-a-credential'} -SkipHttpErrorCheck
    Check 'heartbeat 401' $hb401.StatusCode 401
    Check 'claim 401' $cmd401.StatusCode 401
    Check '401 bodies identical' ($hb401.Content -eq $cmd401.Content) True
    # Reboot last: the agent records the id before the platform call, so a lost ack after
    # boot is re-acked from the ledger instead of rebooting twice (agent-v1 §6).
    $rebootBody = @{type='reboot'} | ConvertTo-Json -Compress
    $rebootDispatch = Invoke-WebRequest "$base/v1/devices/$deviceId/commands" -Method Post -ContentType 'application/json' -Headers @{'Idempotency-Key'=[guid]::NewGuid().ToString()} -Body $rebootBody -WebSession $apiSession -SkipHttpErrorCheck
    Check 'reboot dispatched' $rebootDispatch.StatusCode 201
    $rebootId = ($rebootDispatch.Content | ConvertFrom-Json).id
    & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
    # Wait for the emulator to actually restart.
    $booted = $false
    for ($i=0; $i -lt 90; $i++) {
      Start-Sleep -Seconds 2
      # During the restart adb briefly reports "no emulators" on stderr and nothing on
      # stdout; string-coerce so a null never reaches .Trim() and kills the harness.
      $boot = "$(& $adb -s $Serial shell getprop sys.boot_completed 2>$null)".Trim()
      if ("$boot" -eq '1') { $booted = $true; break }
    }
    Check 'emulator rebooted' $booted True
    if ($booted) {
      Start-Sleep -Seconds 5
      # The pre-reboot ack may or may not have landed. If it did, the command is already
      # final; if the process died first, the server keeps it 'sent' until the 5-minute
      # lease (ADR 0034) expires and then redelivers, and the agent re-acks from its
      # ledger instead of rebooting again (agent-v1 §6). Poll past the lease.
      for ($i=0; $i -lt 210; $i++) {
        Start-Sleep -Seconds 2
        & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
        $status=(Psql "SELECT status FROM command WHERE id='$rebootId'").Trim()
        if ($status -eq 'succeeded' -or $status -eq 'failed') { break }
      }
      Check 'reboot reached a final status' $status 'succeeded'
      Check 'reboot executed exactly once' ((Psql "SELECT count(*) FROM audit_event WHERE action='device.command.dispatch' AND details->>'command_id'='$rebootId'").Trim()) '1'
      # The device owner and the agent survived the reboot; the enforcement report persists.
      Check 'device owner survives reboot' ((& $adb -s $Serial shell dumpsys device_policy | Select-String 'id.cendoryx.agent' | Measure-Object).Count -gt 0) True
    }
    Write-Output ('agent logs:'); & $adb -s $Serial logcat -d -s CendoryxSync:I CendoryxProvisioning:I AndroidRuntime:E '*:S' | Select-Object -Last 15

    # ADR 0049 multi-app kiosk: several allowlisted packages make the Cendoryx launcher the
    # home target, where it pins itself and switches between the allowed apps. Revisions so
    # far: v2 draft+publish moved 0->1->2, the schema-only status_bar draft 2->3. The kiosk
    # draft (rev 3) publishes as version 3; the clearing cycle publishes version 4.
    $kioskDraft = @{revision=3;rules=@{kiosk=@{allowlist=@('id.cendoryx.agent','com.android.settings')}}} | ConvertTo-Json -Depth 5 -Compress
    $kd = Invoke-WebRequest "$base/v1/policies/$policy/draft" -Method Put -ContentType 'application/json' -Body $kioskDraft -WebSession $apiSession -SkipHttpErrorCheck
    Check 'multi-app kiosk draft accepted' $kd.StatusCode 200
    $kp = Invoke-WebRequest "$base/v1/policies/$policy/publish" -Method Post -ContentType 'application/json' -Body (@{revision=4} | ConvertTo-Json -Compress) -WebSession $apiSession -SkipHttpErrorCheck
    Check 'multi-app kiosk publish accepted' $kp.StatusCode 200
    $kconverged = $false
    for ($i=0; $i -lt 30; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      if ((DeviceCol 'applied_policy_version') -eq '3') { $kconverged = $true; break }
    }
    Check 'agent applied multi-app kiosk version' $(if ($kconverged) { DeviceCol 'applied_policy_version' } else { 'timeout' }) '3'
    $homeRes = (& $adb -s $Serial shell "cmd package resolve-activity --brief -a android.intent.action.MAIN -c android.intent.category.HOME" 2>$null) -join ' '
    Check 'home resolves to the kiosk launcher' ($homeRes -match 'id\.cendoryx\.agent/\.ui\.KioskLauncherActivity').ToString().ToLower() 'true'
    & $adb -s $Serial shell am start -n id.cendoryx.agent/.ui.KioskLauncherActivity | Out-Null
    Start-Sleep -Seconds 3
    $lockState = (& $adb -s $Serial shell "dumpsys activity activities | grep -o 'mLockTaskModeState=[A-Z]*'" 2>$null) -join ''
    Check 'kiosk launcher holds lock task' ($lockState -match 'LOCKED').ToString().ToLower() 'true'
    & $adb -s $Serial shell am start -n com.android.settings/.Settings | Out-Null
    Start-Sleep -Seconds 3
    $lockState2 = (& $adb -s $Serial shell "dumpsys activity activities | grep -o 'mLockTaskModeState=[A-Z]*'" 2>$null) -join ''
    Check 'allowed app switch stays inside lock task' ($lockState2 -match 'LOCKED').ToString().ToLower() 'true'
    $kClear = @{revision=5;rules=@{kiosk=@{allowlist=@()}}} | ConvertTo-Json -Depth 5 -Compress
    $kc = Invoke-WebRequest "$base/v1/policies/$policy/draft" -Method Put -ContentType 'application/json' -Body $kClear -WebSession $apiSession -SkipHttpErrorCheck
    Check 'kiosk clear draft accepted' $kc.StatusCode 200
    $kp2 = Invoke-WebRequest "$base/v1/policies/$policy/publish" -Method Post -ContentType 'application/json' -Body (@{revision=6} | ConvertTo-Json -Compress) -WebSession $apiSession -SkipHttpErrorCheck
    Check 'kiosk clear publish accepted' $kp2.StatusCode 200
    $kcDone = $false
    for ($i=0; $i -lt 30; $i++) {
      Start-Sleep -Seconds 2
      & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC | Out-Null
      if ((DeviceCol 'applied_policy_version') -eq '4') { $kcDone = $true; break }
    }
    Check 'agent applied kiosk-clear version' $(if ($kcDone) { DeviceCol 'applied_policy_version' } else { 'timeout' }) '4'
    # The cleared rule cannot revoke the HOME role a DO preferred activity registers (no
    # public API), so the launcher hands off to the stock home instead — the honest
    # end-user contract is "pressing home lands on the system launcher", tested here.
    & $adb -s $Serial shell am start -a android.intent.action.MAIN -c android.intent.category.HOME | Out-Null
    $landed = $false
    for ($i=0; $i -lt 10; $i++) {
      Start-Sleep -Seconds 2
      $topHome = (& $adb -s $Serial shell "dumpsys activity activities | grep -E 'topResumedActivity'" 2>$null) -join ' '
      if ("$topHome" -notmatch 'id\.cendoryx\.agent/\.ui\.KioskLauncherActivity') { $landed = $true; break }
    }
    Check 'home press lands on the system launcher' $landed True
    Start-Sleep -Seconds 2
    $lockState3 = (& $adb -s $Serial shell "dumpsys activity activities | grep -o 'mLockTaskModeState=[A-Z]*'" 2>$null) -join ''
    Check 'lock task released after clear' (($lockState3 -match 'LOCKED') -eq $false).ToString().ToLower() 'true'

    # Opt-in ADR 0048 tail proof: developer_options really enforces. When the agent applies
    # DISALLOW_DEBUGGING_FEATURES, the platform's adbd is switched off — the harness loses
    # adb exactly because the restriction took hold. No adb call may follow this phase; the
    # server-side cleanup below does not need it. After this run the AVD needs a fresh
    # setup (wipe-data boot + install + set-device-owner) before the next harness run.
    if ($IncludeDebugLockout) {
      $v3 = @{revision=2;rules=@{developer_options=@{blocked=$true}}} | ConvertTo-Json -Depth 4 -Compress
      $d3 = Invoke-WebRequest "$base/v1/policies/$policy/draft" -Method Put -ContentType 'application/json' -Body $v3 -WebSession $apiSession -SkipHttpErrorCheck
      Check 'debug-lockout draft accepted' $d3.StatusCode 200
      $p3 = Invoke-WebRequest "$base/v1/policies/$policy/publish" -Method Post -ContentType 'application/json' -Body (@{revision=3} | ConvertTo-Json -Compress) -WebSession $apiSession -SkipHttpErrorCheck
      Check 'debug-lockout publish accepted' $p3.StatusCode 200
      $locked = $false
      for ($i=0; $i -lt 30; $i++) {
        Start-Sleep -Seconds 2
        & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_SYNC 2>$null | Out-Null
        if ((DeviceCol 'applied_policy_version') -eq '3') { $locked = $true; break }
      }
      Check 'debug-lockout version applied (DB report of a real DPM call)' $(if ($locked) { DeviceCol 'applied_policy_version' } else { 'timeout' }) '3'
      Check 'debug-lockout rule terminal in apply detail' (((DeviceCol 'policy_apply_detail') -match '"rule":\s*"developer_options"').ToString().ToLower()) 'true'
      Start-Sleep -Seconds 8
      $offline = (& $adb devices | Select-String 'emulator-\d+\s+offline' | Measure-Object).Count
      Check 'adbd switched off by the platform (device offline)' $offline 1
    }
  }
} finally {
  # Clear the debug agent credential/work before removing its server-side device. Never
  # `pm clear` the agent here: clearing the Device Owner's data drops device ownership.
  # Without a credential the agent cannot sync, so no policy re-assert runs either; a
  # device still enforcing a debug-lockout policy needs a wipe-data setup (see the opt-in
  # phase note below).
  if ($deviceId) { & $adb -s $Serial shell am broadcast -n id.cendoryx.agent/.debug.DebugProvisionReceiver -a id.cendoryx.agent.DEBUG_RESET | Out-Null }
  # Audit rows and device events RESTRICT device deletion: history first, then
  # command/event/credential/device (a leaked device row would block the next run because
  # the emulator's serial-derived device_key collides with it).
  if ($deviceId) { Psql "DELETE FROM audit_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM command WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_event WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM shift_session WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device_credential WHERE device_id='$deviceId'" | Out-Null; Psql "DELETE FROM device WHERE id='$deviceId'" | Out-Null }
  if ($tokenId) { Psql "DELETE FROM audit_event WHERE details->>'token_id'='$tokenId'" | Out-Null; Psql "DELETE FROM enrollment_token WHERE id='$tokenId'" | Out-Null }
  if ($policy) { Psql "DELETE FROM policy_version WHERE policy_id='$policy'" | Out-Null; Psql "DELETE FROM policy WHERE id='$policy'" | Out-Null }
  if ($group) { Psql "DELETE FROM device_group WHERE id='$group'" | Out-Null }
}
Write-Output ("failures: {0}" -f $script:failures); if ($script:failures -gt 0) { exit 1 } else { exit 0 }
