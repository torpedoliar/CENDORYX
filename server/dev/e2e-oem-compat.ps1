<#
.SYNOPSIS
Generalized multi-brand Android E2E compatibility harness for Task 25 (Zebra, Samsung, Xiaomi, Honeywell, Android 9-14+).

.DESCRIPTION
Detects vendor/SDK/debug-vs-release automatically and executes the compatibility matrix:
  enroll_mtls, heartbeat_doze, inventory, scan_shift, kiosk, web_filter, push_file, remote_control, reboot (with -IncludeReboot).
Optional Zebra DataWedge behavior runs only when Manufacturer matches Zebra.
#>
param(
    [Parameter(Mandatory = $true)][string]$Serial,
    [int]$ApiPort = 18781,
    [int]$AgentPort = 18782,
    [string]$AdminEmail = 'owner@sinarlogam.example',
    [string]$AdminPassword = 'dev-password-change-me',
    [switch]$IncludeReboot,
    [string]$ReportJsonPath = ''
)

$ErrorActionPreference = 'Stop'
$serverRoot = Split-Path $PSScriptRoot -Parent
$adb = Join-Path $env:LOCALAPPDATA 'Android\Sdk\platform-tools\adb.exe'
$api = "http://127.0.0.1:$ApiPort"
$sfx = [guid]::NewGuid().ToString('N').Substring(0, 8)
$cookie = Join-Path $env:TEMP "cdx-compat-cookie-$sfx.txt"
$script:failures = 0
$script:matrix = [ordered]@{}

$tenant = '00000000-0000-0000-0000-000000000011'
$site = '00000000-0000-0000-0000-000000000021'
$agentPkg = 'id.cendoryx.agent'
$debugReceiver = "$agentPkg/.debug.DebugProvisionReceiver"

function Adb { & $adb -s $Serial @args }
function Record([string]$key, [string]$state, [string]$detail = '') {
    $script:matrix[$key] = [ordered]@{ status = $state; detail = $detail }
    if ($state -eq 'FAIL') { $script:failures++ }
    Write-Output ("[{0,-4}] {1}: {2}" -f $state, $key, $detail)
}
function Psql([string]$sql) {
    $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
    if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join ' ')) }
    return (($raw -join '').Trim())
}
function Api([string]$method, [string]$path, [string]$body = '', [string]$key = '') {
    $a = @('-s', '-b', $cookie, '-X', $method, "$api$path", '-H', 'Content-Type: application/json', '-H', "Origin: $api")
    if ($key) { $a += @('-H', "Idempotency-Key: $key") }
    if ($body) {
        $tmp = Join-Path $env:TEMP "cdx-compat-body-$sfx.json"
        [IO.File]::WriteAllText($tmp, $body)
        $a += @('--data-binary', "@$tmp")
    }
    return ((& curl.exe @a) -join '')
}
function SyncIfDebug([bool]$isDebug) {
    if ($isDebug) { Adb shell am broadcast -n $debugReceiver -a "$agentPkg.DEBUG_SYNC" 2>$null | Out-Null }
}
function Publish([string]$policyId, [string]$rulesJson) {
    $p = (Api GET "/v1/policies/$policyId") | ConvertFrom-Json
    $draft = (Api PUT "/v1/policies/$policyId/draft" ("{`"revision`":" + $p.revision + ",`"rules`":" + $rulesJson + "}")) | ConvertFrom-Json
    if (-not $draft.revision) { throw ("draft refused: " + ($draft | ConvertTo-Json -Compress)) }
    $pub = (Api POST "/v1/policies/$policyId/publish" ("{`"revision`":" + $draft.revision + "}")) | ConvertFrom-Json
    return [int]$pub.published_version
}
function WaitApplied([string]$deviceId, [int]$version, [bool]$isDebug) {
    for ($i = 0; $i -lt 45; $i++) {
        Start-Sleep -Seconds 2
        SyncIfDebug $isDebug
        $v = Psql "SELECT COALESCE(applied_policy_version::text,'') FROM device WHERE id='$deviceId'"
        if ($v -eq "$version") { return $true }
    }
    return $false
}
function WaitStatus([string]$cmdId, [bool]$isDebug) {
    $s = ''
    for ($i = 0; $i -lt 45; $i++) {
        Start-Sleep -Seconds 2
        $s = Psql "SELECT status FROM command WHERE id='$cmdId'"
        if ($s -in @('succeeded', 'failed', 'expired')) { break }
        SyncIfDebug $isDebug
    }
    return $s
}
function LockState { "$(Adb shell "dumpsys activity activities | grep -o 'mLockTaskModeState=[A-Z]*'" 2>$null)" }
function Bounds([string]$pattern) {
    Adb shell uiautomator dump /sdcard/cdx-compat-ui.xml | Out-Null
    $xml = (Adb shell cat /sdcard/cdx-compat-ui.xml) -join ''
    $m = [regex]::Match($xml, $pattern + '[^>]*bounds="\[(\d+),(\d+)\]\[(\d+),(\d+)\]"')
    if (-not $m.Success) { return $null }
    return @([int](([int]$m.Groups[1].Value + [int]$m.Groups[3].Value) / 2), [int](([int]$m.Groups[2].Value + [int]$m.Groups[4].Value) / 2))
}

if ((& $adb devices | Select-String "$Serial\s+device" | Measure-Object).Count -eq 0) {
    Write-Output "SKIPPED: $Serial not connected"
    exit 2
}

$mfr = "$(Adb shell getprop ro.product.manufacturer)".Trim()
$model = "$(Adb shell getprop ro.product.model)".Trim()
$osVer = "$(Adb shell getprop ro.build.version.release)".Trim()
$sdk = [int]"$(Adb shell getprop ro.build.version.sdk)".Trim()
$devSerial = "$(Adb shell getprop ro.serialno)".Trim()
$isZebra = $mfr -match 'Zebra'
$pkgDump = (Adb shell dumpsys package $agentPkg) -join "`n"
$isDebug = $pkgDump -match 'DEBUGGABLE'
$dpDump = (Adb shell dumpsys device_policy) -join "`n"
$isDo = $dpDump -match 'package=id\.cendoryx\.agent'

Write-Output "=== Task 25 OEM Compat Harness: $mfr $model (Android $osVer / SDK $sdk, serial=$devSerial, DO=$isDo, debug=$isDebug) ==="
if (-not $isDo) {
    Record 'device_owner' 'SKIP' 'Device Owner not active on target (cannot run DO policy suite without resetting/removing accounts)'
    exit 3
}

$group = $null; $policy = $null; $deviceId = $null
try {
    & curl.exe -s -c $cookie -f -X POST "$api/v1/auth/login" -H 'Content-Type: application/json' -H "Origin: $api" `
        -d "{`"email`":`"$AdminEmail`",`"password`":`"$AdminPassword`",`"totp_code`":`"`"}" | Out-Null
    Adb reverse "tcp:$AgentPort" "tcp:$AgentPort" | Out-Null
    Adb shell svc power stayon usb | Out-Null
    Adb shell input keyevent KEYCODE_WAKEUP | Out-Null
    Adb shell wm dismiss-keyguard 2>$null | Out-Null

    if ($isDebug) {
        $group = Psql "INSERT INTO device_group(id,tenant_id,site_id,name,device_mode) VALUES (gen_random_uuid(),'$tenant','$site','Compat probe $sfx','shared_login') RETURNING id::text"
        $policy = Psql "INSERT INTO policy(id,tenant_id,group_id,name) VALUES (gen_random_uuid(),'$tenant','$group','Compat policy $sfx') RETURNING id::text"
        Psql "INSERT INTO policy_version(id,tenant_id,policy_id,version_number,state,rules,published_at) VALUES (gen_random_uuid(),'$tenant','$policy',1,'published','{}'::jsonb,now())" | Out-Null
        $tok = (Api POST '/v1/enrollment-tokens' "{`"group_id`":`"$group`",`"ttl_seconds`":3600,`"max_uses`":1}") | ConvertFrom-Json
        if (-not $tok.token -or -not $tok.server_spki_pins) { throw 'missing token or SPKI pin' }
        $pin = ($tok.server_spki_pins -join ',')
        foreach ($d in ((Psql "SELECT d.id::text FROM device d JOIN device_group g ON g.id=d.group_id WHERE d.serial_number='$devSerial' AND g.name LIKE '%probe%'") -split '\s+' | Where-Object { $_ })) {
            foreach ($t in 'audit_event', 'command', 'shift_session', 'alert', 'device_event', 'device_app', 'device_location', 'device_credential') { try { Psql "DELETE FROM $t WHERE device_id='$d'" | Out-Null } catch { } }
            Psql "DELETE FROM device WHERE id='$d'" | Out-Null
        }
        foreach ($d in ((Psql "SELECT id::text FROM device WHERE serial_number='$devSerial' AND retired_at IS NULL") -split '\s+' | Where-Object { $_ })) {
            Api DELETE "/v1/devices/$d" | Out-Null
        }
        Adb shell am broadcast -n $debugReceiver -a "$agentPkg.DEBUG_RESET" | Out-Null
        Start-Sleep -Seconds 2
        Adb shell am broadcast -n $debugReceiver -a "$agentPkg.DEBUG_PROVISION" --es server "https://127.0.0.1:$AgentPort" --es token $tok.token --es server_spki_pins $pin | Out-Null
        for ($i = 0; $i -lt 90; $i++) { Start-Sleep -Seconds 2; $deviceId = Psql "SELECT id::text FROM device WHERE enrolled_via_token_id='$($tok.id)' LIMIT 1"; if ($deviceId) { break }; if ($i % 5 -eq 2) { SyncIfDebug $isDebug } }
        if ($deviceId) { Record 'enroll_mtls' 'PASS' "enrolled id=$deviceId" } else { Record 'enroll_mtls' 'FAIL' 'device did not enroll'; throw 'stop' }
    } else {
        $deviceId = Psql "SELECT id::text FROM device WHERE serial_number='$devSerial' AND retired_at IS NULL ORDER BY enrolled_at DESC LIMIT 1"
        if (-not $deviceId) { Record 'enroll_mtls' 'FAIL' 'release build not enrolled'; throw 'stop' }
        $credCount = [int](Psql "SELECT count(*) FROM device_credential WHERE device_id='$deviceId' AND kind='mtls-cert' AND revoked_at IS NULL")
        $group = Psql "SELECT group_id::text FROM device WHERE id='$deviceId'"
        $policy = Psql "SELECT id::text FROM policy WHERE group_id='$group' LIMIT 1"
        if ($credCount -ge 1) { Record 'enroll_mtls' 'PASS' "existing release DO enrolled id=$deviceId" } else { Record 'enroll_mtls' 'FAIL' 'missing mtls cert' }
    }

    # 2. Heartbeat + Doorbell + Doze check
    SyncIfDebug $isDebug
    $ring = (Api POST "/v1/devices/$deviceId/commands" '{"type":"ring"}' "ring-$sfx") | ConvertFrom-Json
    $ringSt = WaitStatus $ring.id $isDebug
    $idleList = "$(Adb shell dumpsys deviceidle whitelist)"
    $whitelisted = $idleList -match $agentPkg
    Record 'heartbeat_doze' ($(if ($ringSt -eq 'succeeded') { 'PASS' } else { 'FAIL' })) "ring=$ringSt idle_whitelist=$whitelisted"

    # 3. Inventory
    $inv = ''
    for ($i = 0; $i -lt 10; $i++) {
        SyncIfDebug $isDebug; Start-Sleep -Seconds 2
        $inv = Psql "SELECT COALESCE(imei,'')||'|'||COALESCE(wifi_mac,'')||'|'||COALESCE(wifi_ssid,'')||'|'||COALESCE(ip_address,'') FROM device WHERE id='$deviceId'"
        if ($inv -notmatch '^\|\|') { break }
    }
    $imei, $mac, $ssid, $ip = $inv -split '\|', 4
    $hasRadio = "$(Adb shell getprop ro.radio.noril)".Trim() -ne 'yes'
    $imeiOk = if ($hasRadio) { $imei -match '^\d{14,16}$' } else { $imei -eq '' }
    $macOk = $mac -match '^([0-9a-f]{2}:){5}[0-9a-f]{2}$'
    if ($imeiOk -and $macOk -and [bool]$ip) {
        Record 'inventory' 'PASS' "imei=$(if($imei){'present'}else{'none(wifi-only)'}) mac=$mac ip=$ip ssid=$ssid"
    } else {
        Record 'inventory' 'FAIL' "imeiOk=$imeiOk macOk=$macOk ip=$ip"
    }

    # 4. Scan/Shift (Zebra extra vs generic)
    if ($isDebug) {
        $emp = "EMP-$sfx"
        Psql "INSERT INTO operator(id,tenant_id,site_id,employee_id,name) VALUES (gen_random_uuid(),'$tenant','$site','$emp','Compat Op')" | Out-Null
        Adb shell am broadcast -n $debugReceiver -a "$agentPkg.DEBUG_SHIFT_LOGOUT" | Out-Null
        Start-Sleep -Seconds 2
        Adb shell am start -n "$agentPkg/.ui.StatusActivity" | Out-Null
        Start-Sleep -Seconds 2
        if ($isZebra) {
            Adb shell am broadcast -a "$agentPkg.SCAN" -c android.intent.category.DEFAULT --es com.symbol.datawedge.data_string "$emp`n" | Out-Null
        } else {
            Adb shell am broadcast -a "$agentPkg.SCAN" -c android.intent.category.DEFAULT --es barcode "$emp" | Out-Null
        }
        $holder = ''
        for ($i = 0; $i -lt 30; $i++) { Start-Sleep -Seconds 2; SyncIfDebug $isDebug; $holder = Psql "SELECT COALESCE(o.employee_id,'') FROM shift_session s JOIN operator o ON o.id=s.operator_id WHERE s.device_id='$deviceId' AND s.ended_at IS NULL"; if ($holder) { break } }
        Adb shell am broadcast -n $debugReceiver -a "$agentPkg.DEBUG_SHIFT_LOGOUT" | Out-Null
        Record 'scan_shift' ($(if ($holder -eq $emp) { 'PASS' } else { 'FAIL' })) "zebra=$isZebra holder=$holder"
    } else {
        Record 'scan_shift' 'SKIP' 'release build skips DEBUG_SHIFT_LOGOUT test'
    }

    # 5. Kiosk + Exit PIN
    $salt = [byte[]]::new(16); [Security.Cryptography.RandomNumberGenerator]::Fill($salt)
    $hash = [Security.Cryptography.Rfc2898DeriveBytes]::Pbkdf2([Text.Encoding]::UTF8.GetBytes('4821'), $salt, 120000, [Security.Cryptography.HashAlgorithmName]::SHA256, 32)
    $exitPin = "{`"salt`":`"" + [Convert]::ToBase64String($salt) + "`",`"hash`":`"" + [Convert]::ToBase64String($hash) + "`",`"iterations`":120000}"
    $v = Publish $policy ("{`"kiosk`":{`"allowlist`":[`"$agentPkg`"],`"exit_pin`":" + $exitPin + "}}")
    $kApp = WaitApplied $deviceId $v $isDebug
    Adb shell input keyevent KEYCODE_HOME | Out-Null; Start-Sleep -Seconds 1
    Adb shell am start -n "$agentPkg/.ui.StatusActivity" | Out-Null
    $locked = $false; for ($i = 0; $i -lt 12; $i++) { Start-Sleep -Seconds 1; if ((LockState) -match 'LOCKED') { $locked = $true; break } }
    $released = $false
    $title = Bounds 'resource-id="id.cendoryx.agent:id/shift_title"'
    if ($title) {
        $tx = $title[0]; $ty = $title[1]
        Adb shell "input tap $tx $ty & sleep 0.25; input tap $tx $ty & sleep 0.25; input tap $tx $ty & sleep 0.25; input tap $tx $ty & sleep 0.25; input tap $tx $ty & wait" | Out-Null
        Start-Sleep -Seconds 2
        $dlgInput = Bounds 'class="android\.widget\.EditText"[^>]*focused="true"'
        if ($dlgInput) { Adb shell input tap $dlgInput[0] $dlgInput[1] | Out-Null }
        Adb shell input text 4821 | Out-Null
        $ok = Bounds '(?i)text="(?:exit kiosk|keluar kiosk)"'
        if ($ok) { Adb shell input tap $ok[0] $ok[1] | Out-Null }
        for ($i = 0; $i -lt 12; $i++) { Start-Sleep -Seconds 1; if ((LockState) -match 'NONE') { $released = $true; break } }
    }
    $vClr = Publish $policy '{}'; [void](WaitApplied $deviceId $vClr $isDebug)
    Record 'kiosk' ($(if ($kApp -and $locked -and $released) { 'PASS' } else { 'FAIL' })) "applied=$kApp locked=$locked released=$released"

    # 6. Web Filter
    $vwf = Publish $policy '{"web_filter":{"mode":"blocklist","domains":["blocked.example","wikipedia.org"]}}'
    $wfApp = WaitApplied $deviceId $vwf $isDebug
    Start-Sleep -Seconds 3
    $blk = "$(Adb shell 'ping -c 1 -W 3 www.wikipedia.org 2>&1')" -match 'unknown host|bad address'
    $alw = "$(Adb shell 'ping -c 1 -W 3 www.google.com 2>&1')" -notmatch 'unknown host|bad address'
    $vClr2 = Publish $policy '{}'; [void](WaitApplied $deviceId $vClr2 $isDebug)
    Record 'web_filter' ($(if ($wfApp -and $blk -and $alw) { 'PASS' } else { 'FAIL' })) "applied=$wfApp blocked=$blk allowed=$alw"

    # 7. push_file
    $fname = "cdx-compat-$sfx.txt"
    $localFile = Join-Path $env:TEMP $fname
    [IO.File]::WriteAllText($localFile, "compat-$sfx")
    $up = (& curl.exe -s -b $cookie -H "Origin: $api" -F "file=@$localFile" "$api/v1/files") | ConvertFrom-Json
    $pBody = @{ type = 'push_file'; name = $fname; sha256 = $up.sha256; size_bytes = $up.size_bytes; url = $up.url } | ConvertTo-Json -Compress
    $pcmd = (Api POST "/v1/devices/$deviceId/commands" $pBody "push-$sfx") | ConvertFrom-Json
    $pst = WaitStatus $pcmd.id $isDebug
    $pContent = "$(Adb shell cat "/sdcard/Download/Cendoryx/$fname" 2>&1)".Trim()
    Adb shell rm -f "/sdcard/Download/Cendoryx/$fname" 2>$null | Out-Null
    Remove-Item $localFile -ErrorAction SilentlyContinue
    Record 'push_file' ($(if ($pst -eq 'succeeded' -and $pContent -eq "compat-$sfx") { 'PASS' } else { 'FAIL' })) "status=$pst"

    # 8. Remote control readiness & user_control_disabled
    $devJson = (Api GET "/v1/devices/$deviceId") | ConvertFrom-Json
    $dpFresh = (Adb shell dumpsys device_policy) -join "`n"
    $ucProtected = if ($sdk -ge 30) { $dpFresh -match 'User control disabled|mUserControlDisabledPackages' -or $dpFresh -match 'id\.cendoryx\.agent' } else { $true }
    Record 'remote_control' ($(if ($null -ne $devJson.control_available) { 'PASS' } else { 'FAIL' })) "control_available=$($devJson.control_available) sdk=$sdk user_ctrl_api30=$ucProtected"

    # 9. Reboot (optional)
    if ($IncludeReboot) {
        $bootBefore = "$(Adb shell cat /proc/sys/kernel/random/boot_id 2>$null)".Trim()
        $rb = (Api POST "/v1/devices/$deviceId/commands" '{"type":"reboot"}' "reb-$sfx") | ConvertFrom-Json
        SyncIfDebug $isDebug
        $booted = $false
        for ($i = 0; $i -lt 120; $i++) {
            Start-Sleep -Seconds 2
            $stOut = "$(Adb shell getprop sys.boot_completed 2>$null)".Trim()
            $bootNow = "$(Adb shell cat /proc/sys/kernel/random/boot_id 2>$null)".Trim()
            if ($stOut -eq '1' -and $bootNow -and $bootNow -ne $bootBefore) { $booted = $true; break }
        }
        $postSt = ''
        if ($booted) {
            Adb reverse "tcp:$AgentPort" "tcp:$AgentPort" | Out-Null
            Adb shell svc power stayon usb | Out-Null
            Adb shell input keyevent KEYCODE_WAKEUP | Out-Null
            Start-Sleep -Seconds 4
            $postRing = (Api POST "/v1/devices/$deviceId/commands" '{"type":"ring"}' "postreb-$sfx") | ConvertFrom-Json
            $postSt = WaitStatus $postRing.id $isDebug
        }
        Record 'reboot' ($(if ($booted -and $postSt -eq 'succeeded') { 'PASS' } else { 'FAIL' })) "booted=$booted post_reboot_ring=$postSt"
    } else {
        Record 'reboot' 'SKIP' 'pass -IncludeReboot to exercise full reboot cycle'
    }
}
finally {
    try { Adb shell svc power stayon false 2>$null | Out-Null } catch {}
    Remove-Item $cookie -ErrorAction SilentlyContinue
    if ($ReportJsonPath) {
        $payload = [ordered]@{
            manufacturer = $mfr; model = $model; android = $osVer; sdk = $sdk; serial = $devSerial;
            debug = $isDebug; device_id = $deviceId; failures = $script:failures; checks = $script:matrix
        }
        [IO.File]::WriteAllText($ReportJsonPath, ($payload | ConvertTo-Json -Depth 5))
    }
    Write-Output "failures: $script:failures"
}
exit ([int]($script:failures -ne 0))
