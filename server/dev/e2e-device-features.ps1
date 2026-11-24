# Device end-to-end check for the 2026-11-20 features on a REAL Device Owner handset:
# scan-first shift login, app blocklist (suspend/release), ring, kiosk exit PIN, reset
# password (then cleared again), and the hardened web filter. Wipe is NOT exercised here:
# it is irreversible (use e2e-device-wipe.ps1 with an explicit -ConfirmWipe).
#
#   pwsh -File dev/e2e-device-features.ps1 -Serial <adb serial>
#
# Prerequisites: dev Postgres (docker compose up -d) and an API started with the split
# listeners — dashboard on http://localhost:$ApiPort, devices on https://127.0.0.1:$AgentPort
# with the dev TLS + device CA material and CENDORYX_AGENT_REQUIRE_MTLS=1. The device reaches
# the agent listener through `adb reverse`. The admin signs in with the password only.
param(
    [Parameter(Mandatory = $true)][string]$Serial,
    [int]$ApiPort = 18781,
    [int]$AgentPort = 18782,
    [string]$AdminEmail = 'owner@sinarlogam.example',
    [string]$AdminPassword = 'dev-password-change-me'
)
$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$adb = "$env:LOCALAPPDATA\Android\Sdk\platform-tools\adb.exe"
$api = "http://localhost:$ApiPort"
$sfx = [guid]::NewGuid().ToString('N').Substring(0, 8)
$cookie = Join-Path $env:TEMP "cdx-feat-cookie-$sfx.txt"
$script:failures = 0
$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$agentPkg = 'id.cendoryx.agent'
$receiver = "$agentPkg/.debug.DebugProvisionReceiver"

function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Write-Output ("ok   {0} = {1}" -f $label, $actual) }
    else { Write-Output ("FAIL {0} = {1}, want {2}" -f $label, $actual, $expected); $script:failures++ }
}
function Psql([string]$sql) {
    $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
    if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join ' ')) }
    return (($raw -join '').Trim())
}
function Adb { & $adb -s $Serial @args }
function Sync { Adb shell am broadcast -n $receiver -a "$agentPkg.DEBUG_SYNC" | Out-Null }
function Api([string]$method, [string]$path, [string]$body = '', [string]$key = '') {
    $a = @('-s', '-b', $cookie, '-X', $method, "$api$path", '-H', 'Content-Type: application/json')
    if ($key) { $a += @('-H', "Idempotency-Key: $key") }
    if ($body) {
        $tmp = Join-Path $env:TEMP "cdx-feat-body-$sfx.json"
        [IO.File]::WriteAllText($tmp, $body)
        $a += @('--data-binary', "@$tmp")
    }
    $out = & curl.exe @a
    return ($out -join '')
}
function Publish([string]$policyId, [string]$rulesJson) {
    $p = (Api GET "/v1/policies/$policyId") | ConvertFrom-Json
    $draft = (Api PUT "/v1/policies/$policyId/draft" ("{`"revision`":" + $p.revision + ",`"rules`":" + $rulesJson + "}")) | ConvertFrom-Json
    if (-not $draft.revision) { throw ("draft refused: " + ($draft | ConvertTo-Json -Compress)) }
    $pub = (Api POST "/v1/policies/$policyId/publish" ("{`"revision`":" + $draft.revision + "}")) | ConvertFrom-Json
    return [int]$pub.published_version
}
function WaitApplied([string]$deviceId, [int]$version) {
    for ($i = 0; $i -lt 40; $i++) {
        Start-Sleep -Seconds 2; Sync
        $v = Psql "SELECT COALESCE(applied_policy_version::text,'') FROM device WHERE id='$deviceId'"
        if ($v -eq "$version") { return $true }
    }
    return $false
}
function WaitStatus([string]$cmdId) {
    $s = ''
    for ($i = 0; $i -lt 45; $i++) { Start-Sleep -Seconds 2; $s = Psql "SELECT status FROM command WHERE id='$cmdId'"; if ($s -in @('succeeded', 'failed', 'expired')) { break }; Sync }
    return $s
}
function LockState { "$(Adb shell "dumpsys activity activities | grep -o 'mLockTaskModeState=[A-Z]*'" 2>$null)" }
function Bounds([string]$pattern) {
    Adb shell uiautomator dump /sdcard/cdx-ui.xml | Out-Null
    $xml = (Adb shell cat /sdcard/cdx-ui.xml) -join ''
    $m = [regex]::Match($xml, $pattern + '[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"')
    if (-not $m.Success) { return $null }
    return @([int](([int]$m.Groups[1].Value + [int]$m.Groups[3].Value) / 2), [int](([int]$m.Groups[2].Value + [int]$m.Groups[4].Value) / 2))
}

if ((& $adb devices | Select-String "$Serial\s+device" | Measure-Object).Count -eq 0) { Write-Output "SKIPPED: $Serial not connected"; exit 2 }
$group = $null; $policy = $null; $deviceId = $null
try {
    # --- setup: group, policy, admin session, enrollment over pinned TLS + mTLS -------------
    $group = Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','Feature probe $sfx','shared_login') RETURNING id::text"
    $policy = Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','Feature probe policy $sfx') RETURNING id::text"
    Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','{}'::jsonb,now())" | Out-Null
    & curl.exe -s -c $cookie -o NUL -X POST "$api/v1/auth/login" -H 'Content-Type: application/json' -d "{`"email`":`"$AdminEmail`",`"password`":`"$AdminPassword`",`"totp_code`":`"`"}"
    $tok = (Api POST '/v1/enrollment-tokens' "{`"group_id`":`"$group`",`"ttl_seconds`":3600,`"max_uses`":1}") | ConvertFrom-Json
    Check 'admin signed in and token issued' ($null -ne $tok.token) True
    if (-not $tok.token) { throw 'no enrollment token' }
    # Pins: the ones the token carries (managed PKI, Task 3), else base64 SHA-256 of the dev
    # CA's SubjectPublicKeyInfo (file mode; no openssl needed).
    if ($tok.server_spki_pins) {
        $pin = ($tok.server_spki_pins -join ',')
        Write-Output "pins from the token (managed PKI): $pin"
    } else {
        $ca = [Security.Cryptography.X509Certificates.X509Certificate2]::new((Join-Path $PSScriptRoot 'tls\dev-ca.pem'))
        $pin = [Convert]::ToBase64String([Security.Cryptography.SHA256]::HashData($ca.PublicKey.ExportSubjectPublicKeyInfo()))
    }
    $devSerial = (Adb shell getprop ro.serialno).Trim()
    foreach ($d in ((Psql "SELECT d.id::text FROM device d JOIN device_group g ON g.id=d.group_id WHERE d.serial_number='$devSerial' AND g.name LIKE '%probe%'") -split '\s+' | Where-Object { $_ })) {
        foreach ($t in 'audit_event', 'command', 'shift_session', 'alert', 'device_event', 'device_app', 'device_location', 'device_credential') { try { Psql "DELETE FROM $t WHERE device_id='$d'" | Out-Null } catch { } }
        Psql "DELETE FROM device WHERE id='$d'" | Out-Null
    }
    Adb reverse "tcp:$AgentPort" "tcp:$AgentPort" | Out-Null
    Adb shell svc power stayon true | Out-Null
    Adb shell input keyevent KEYCODE_WAKEUP | Out-Null
    Adb shell am broadcast -n $receiver -a "$agentPkg.DEBUG_RESET" | Out-Null
    Adb shell am broadcast -n $receiver -a "$agentPkg.DEBUG_PROVISION" --es server "https://127.0.0.1:$AgentPort" --es token $tok.token --es server_spki_pins $pin | Out-Null
    # Up to 300 s: a doorbell hold from the previous identity (up to 270 s since long-polls
    # are no longer cut at 10 s) finishes before the agent's next pass enrolls.
    for ($i = 0; $i -lt 150; $i++) { Start-Sleep -Seconds 2; $deviceId = Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$($tok.id)' LIMIT 1"; if ($deviceId) { break } }
    Check 'device enrolled' ($deviceId.Length -eq 36) True
    if (-not $deviceId) { throw 'device did not enroll' }
    Check 'credential is a client certificate' (Psql "SELECT count(*) FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NULL") '1'
    $seen = ''
    for ($i = 0; $i -lt 40; $i++) { Start-Sleep -Seconds 2; Sync; $seen = Psql "SELECT CASE WHEN last_seen_at > enrolled_at THEN 'landed' ELSE 'stale' END FROM device WHERE id='$deviceId'"; if ($seen -eq 'landed') { break } }
    Check 'heartbeat over mTLS' $seen 'landed'
    # --- identity and network inventory (Task 19) ---------------------------------------------
    # The SSID needs location, which is policy-gated: the real name or the unknown marker are
    # both honest answers; an empty value is not. The expected SSID is read from the device.
    $wifiDump = "$(Adb shell 'dumpsys wifi | grep -m1 mWifiInfo' 2>$null)"
    $wantSsid = if ($wifiDump -match 'SSID: "([^"]*)"') { $Matches[1] } else { '' }
    $inv = ''
    for ($i = 0; $i -lt 20; $i++) { Sync; Start-Sleep -Seconds 2; $inv = Psql "SELECT COALESCE(imei,'')||'|'||COALESCE(wifi_ssid,'')||'|'||COALESCE(ip_address,'') FROM device WHERE id='$deviceId'"; if ($inv -notmatch '^\|') { break } }
    $imei, $ssid, $ip = $inv -split '\|', 3
    # A Wi-Fi-only build (ro.radio.noril=yes, no telephony feature) has no modem and so no
    # IMEI: then the honest report is none at all, not a fabricated value.
    $hasRadio = "$(Adb shell 'getprop ro.radio.noril')".Trim() -ne 'yes'
    if ($hasRadio) {
        $imeiValid = $imei -match '^\d{14,16}$'
        Check 'IMEI reported by the device (14-16 digits)' $imeiValid True
        if ($imeiValid) {
            $byImei = (Api GET "/v1/devices?q=$($imei.Substring(4, 8))") | ConvertFrom-Json
            Check 'device found by IMEI search' ([bool]($byImei.devices | Where-Object id -eq $deviceId)) True
        }
    } else {
        Check 'Wi-Fi-only device reports no IMEI' $imei ''
    }
    Check 'SSID is the connected network or the unknown marker' ($ssid -eq $wantSsid -or $ssid -eq '<unknown ssid>') True
    Check 'IP address reported' ([bool]$ip) True
    $mac = Psql "SELECT COALESCE(wifi_mac,'') FROM device WHERE id='$deviceId'"
    $macValid = $mac -match '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
    Check 'Wi-Fi MAC reported' $macValid True
    if ($macValid) {
        $byMac = (Api GET "/v1/devices?q=$($mac.Substring(6))") | ConvertFrom-Json
        Check 'device found by MAC search' ([bool]($byMac.devices | Where-Object id -eq $deviceId)) True
    }

    # --- operator screen + scan-first shift login ------------------------------------------
    Adb shell am start -n "$agentPkg/.ui.StatusActivity" | Out-Null
    Start-Sleep -Seconds 3
    Adb shell screencap -p /sdcard/cdx-status.png | Out-Null
    & $adb -s $Serial pull /sdcard/cdx-status.png (Join-Path $env:TEMP 'cdx-status.png') 2>$null | Out-Null
    $employee = "EMP-$sfx"
    Psql "INSERT INTO operator(id,tenant_id,site_id,employee_id,name) VALUES (gen_random_uuid(),'$tenant','$site','$employee','Scan Operator')" | Out-Null
    # A local shift marker left by an earlier run would make the scan a no-op (one shift at a
    # time): end it first, then scan with the screen in front.
    Adb shell am broadcast -n $receiver -a "$agentPkg.DEBUG_SHIFT_LOGOUT" | Out-Null
    Start-Sleep -Seconds 3
    Adb shell am start -n "$agentPkg/.ui.StatusActivity" | Out-Null
    Start-Sleep -Seconds 2
    Adb shell am broadcast -a "$agentPkg.SCAN" -c android.intent.category.DEFAULT --es com.symbol.datawedge.data_string "$employee`n" | Out-Null
    $holder = ''
    for ($i = 0; $i -lt 60; $i++) { Start-Sleep -Seconds 2; if ($i % 5 -eq 4) { Sync }; $holder = Psql "SELECT COALESCE(o.employee_id,'') FROM shift_session s JOIN operator o ON o.id=s.operator_id WHERE s.device_id='$deviceId' AND s.ended_at IS NULL"; if ($holder) { break } }
    Check 'DataWedge-style scan broadcast opened the shift' $holder $employee
    Adb shell am broadcast -n $receiver -a "$agentPkg.DEBUG_SHIFT_LOGOUT" | Out-Null

    # --- app blocklist ----------------------------------------------------------------------
    $victim = 'com.google.android.calculator'
    $v = Publish $policy "{`"apps`":{`"blocked`":[`"$victim`"]}}"
    Check 'apps blocklist applied' (WaitApplied $deviceId $v) True
    $susp = "$(Adb shell "dumpsys package $victim | grep -o 'suspended=[a-z]*' | head -1")"
    Check 'blocked app is suspended on the device' $susp 'suspended=true'
    $v = Publish $policy '{}'
    Check 'empty policy applied' (WaitApplied $deviceId $v) True
    $susp = "$(Adb shell "dumpsys package $victim | grep -o 'suspended=[a-z]*' | head -1")"
    Check 'dropped app is released' $susp 'suspended=false'

    # --- ring -------------------------------------------------------------------------------
    $ring = (Api POST "/v1/devices/$deviceId/commands" '{"type":"ring"}' "ring-$sfx") | ConvertFrom-Json
    Check 'ring command acked succeeded' (WaitStatus $ring.id) 'succeeded'

    # --- reset password (device had no lock; cleared again afterwards) ----------------------
    $noLock = "$(Adb shell locksettings verify)" -match 'verified successfully'
    if ($noLock) {
        $reset = (Api POST "/v1/devices/$deviceId/commands" '{"type":"reset_password","password":"4821"}' "reset-$sfx") | ConvertFrom-Json
        $st = WaitStatus $reset.id
        Check 'reset_password acked succeeded' $st 'succeeded'
        if ($st -ne 'succeeded') { Write-Output ("  reason: " + (Psql "SELECT COALESCE(failure_reason,'') FROM command WHERE id='$($reset.id)'")) }
        Check 'password scrubbed from the command row' (Psql "SELECT payload::text FROM command WHERE id='$($reset.id)'") '{}'
        $listed = Api GET "/v1/devices/$deviceId/commands"
        Check 'password never returned by the API' ($listed -match '4821') False
        Check 'device now requires the new PIN' ("$(Adb shell locksettings verify --old 4821)" -match 'verified successfully') True
        Adb shell locksettings clear --old 4821 | Out-Null
        Check 'probe PIN cleared again' ("$(Adb shell locksettings verify)" -match 'verified successfully') True
    } else {
        Write-Output 'SKIPPED reset_password: the device already has a screen lock'
    }

    # --- kiosk with admin exit PIN ----------------------------------------------------------
    $salt = [byte[]]::new(16); [Security.Cryptography.RandomNumberGenerator]::Fill($salt)
    $hash = [Security.Cryptography.Rfc2898DeriveBytes]::Pbkdf2([Text.Encoding]::UTF8.GetBytes('4821'), $salt, 120000, [Security.Cryptography.HashAlgorithmName]::SHA256, 32)
    $exitPin = "{`"salt`":`"" + [Convert]::ToBase64String($salt) + "`",`"hash`":`"" + [Convert]::ToBase64String($hash) + "`",`"iterations`":120000}"
    $v = Publish $policy ("{`"kiosk`":{`"allowlist`":[`"$agentPkg`"],`"exit_pin`":" + $exitPin + "}}")
    Check 'kiosk with exit PIN applied' (WaitApplied $deviceId $v) True
    # Leave and re-enter the screen so onResume runs and the app pins itself.
    Adb shell input keyevent KEYCODE_HOME | Out-Null
    Start-Sleep -Seconds 1
    Adb shell am start -n "$agentPkg/.ui.StatusActivity" | Out-Null
    $locked = $false
    for ($i = 0; $i -lt 15; $i++) { Start-Sleep -Seconds 1; if ((LockState) -match 'LOCKED') { $locked = $true; break } }
    Check 'kiosk hold engaged' $locked True
    $title = Bounds 'resource-id="id.cendoryx.agent:id/shift_title"'
    if ($title) {
        1..5 | ForEach-Object { Adb shell input tap $title[0] $title[1] | Out-Null }
        Start-Sleep -Seconds 2
        Adb shell input text 4821 | Out-Null
        $ok = Bounds 'text="(?:EXIT KIOSK|Exit kiosk|KELUAR KIOSK|Keluar kiosk)"'
        if ($ok) { Adb shell input tap $ok[0] $ok[1] | Out-Null }
        $released = $false
        for ($i = 0; $i -lt 15; $i++) { Start-Sleep -Seconds 1; if ((LockState) -match 'NONE') { $released = $true; break } }
        Check 'admin exit PIN released the kiosk' $released True
    } else {
        Check 'shift title found for the exit gesture' 'not found' 'found'
    }
    $v = Publish $policy '{}'
    Check 'kiosk cleared' (WaitApplied $deviceId $v) True
    # Every cleared category must report applied, including password (Android 12+ order).
    Check 'no rule failed while clearing' (Psql "SELECT count(*) FROM device d, jsonb_array_elements(COALESCE(d.policy_apply_detail->'rules','[]'::jsonb)) e WHERE d.id='$deviceId' AND e->>'state' <> 'applied'") '0'

    # --- web filter: blocklist + encrypted-DNS bootstrap refused -------------------------------
    $v = Publish $policy '{"web_filter":{"mode":"blocklist","domains":["blocked.example"]}}'
    $wfApplied = WaitApplied $deviceId $v
    Check 'web filter policy applied' $wfApplied True
    Start-Sleep -Seconds 3
    $doh = "$(Adb shell 'ping -c 1 -W 3 dns.google 2>&1')"
    Check 'DoH bootstrap host refused by the filter' ($doh -match 'unknown host|bad address') True
    $allowed = "$(Adb shell 'ping -c 1 -W 3 www.google.com 2>&1')"
    Check 'allowed host still resolves' ($allowed -notmatch 'unknown host|bad address') True
    # A changed blocklist must take effect on the RUNNING filter (rules reload on start):
    # a domain only the NEW list names (never resolved before, so no DNS cache hides it) is refused.
    $v = Publish $policy '{"web_filter":{"mode":"blocklist","domains":["blocked.example","wikipedia.org"]}}'
    Check 'web filter update applied' (WaitApplied $deviceId $v) True
    Start-Sleep -Seconds 3
    $nowBlocked = "$(Adb shell 'ping -c 1 -W 3 www.wikipedia.org 2>&1')"
    Check 'updated blocklist enforced without restart' ($nowBlocked -match 'unknown host|bad address') True
    # The process dies (crash, low-memory kill): the system restarts the sticky / always-on
    # VPN service with a null or SERVICE_INTERFACE intent, which must bring the filter back.
    # `am crash` refuses a Device Owner ("protected package"), so the debug build kills its
    # own process with run-as (same uid). The probe names are fresh subdomains of a blocked
    # domain that resolve publicly: "unknown host" can only come from a running filter.
    $pidBefore = "$(Adb shell pidof $agentPkg)".Trim()
    Adb shell run-as $agentPkg kill -9 $pidBefore | Out-Null
    $back = $false; $pidAfter = ''
    for ($i = 0; $i -lt 30; $i++) {
        Start-Sleep -Seconds 3
        $pidAfter = "$(Adb shell pidof $agentPkg)".Trim()
        if (-not $pidAfter -or $pidAfter -eq $pidBefore) { continue }
        $lang = @('en','de','fr','ja','es','it','nl','pl','pt','ru','sv','zh','id','ko','ar','fa','he','hi','tr','uk','vi','cs','fi','hu','no','ro','da','el','th','ms')[$i]
        $probe = "$(Adb shell "ping -c 1 -W 3 $lang.wikipedia.org 2>&1")"
        if ($probe -match 'unknown host|bad address') { $back = $true; break }
    }
    Check 'agent process was really killed' ($pidBefore -and $pidAfter -ne $pidBefore) True
    Check 'filter restored after the agent process died' $back True
    $v = Publish $policy '{}'
    Check 'web filter cleared' (WaitApplied $deviceId $v) True
}
finally {
    Remove-Item $cookie -ErrorAction SilentlyContinue
    Write-Output "screenshot: $(Join-Path $env:TEMP 'cdx-status.png')"
    Write-Output "failures: $script:failures"
}
exit ([int]($script:failures -ne 0))
