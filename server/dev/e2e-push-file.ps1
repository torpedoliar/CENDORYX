# End-to-end proof of push_file on a real device (T9): a file uploaded in the dashboard lands
# in the shared Download/Cendoryx folder, and a second push of the same name replaces it.
#
#   pwsh -File server/dev/e2e-push-file.ps1 -Serial <adb-serial>
#
# Same prerequisites as e2e-device-features.ps1, which must have enrolled the device first
# (the API on 18781/18782 with the dev TLS material, adb reverse in place).
param(
    [Parameter(Mandatory = $true)][string]$Serial,
    [string]$Api = 'http://localhost:18781',
    [string]$AdminEmail = 'owner@sinarlogam.example',
    [string]$AdminPassword = 'dev-password-change-me'
)
$ErrorActionPreference = 'Stop'
$adb = Join-Path $env:LOCALAPPDATA 'Android\Sdk\platform-tools\adb.exe'
$serverRoot = Split-Path $PSScriptRoot -Parent
$agentPkg = 'id.cendoryx.agent'
$receiver = "$agentPkg/.debug.DebugProvisionReceiver"
$script:failures = 0
function Check([string]$label, $actual, $expected) {
    $ok = "$actual" -eq "$expected"
    Write-Output ("{0} {1} = {2}{3}" -f ($(if ($ok) { 'ok  ' } else { 'FAIL' })), $label, $actual, $(if ($ok) { '' } else { " (want $expected)" }))
    if (-not $ok) { $script:failures++ }
}
function Psql([string]$sql) {
    $raw = $sql | docker compose -f "$serverRoot\docker-compose.yml" exec -T postgres psql -U cendoryx_migrator -d cendoryx -t -q 2>&1
    if ($LASTEXITCODE -ne 0) { throw ("psql failed: " + ($raw -join ' ')) }
    return (($raw -join '').Trim())
}
function Adb { & $adb -s $Serial @args }
$sfx = [guid]::NewGuid().ToString('N').Substring(0, 8)
$cookie = Join-Path $env:TEMP "cdx-push-cookie-$sfx.txt"
$name = "cdx-e2e-$sfx.txt"
try {
    $devSerial = (Adb shell getprop ro.serialno).Trim()
    $deviceId = Psql "SELECT id::text FROM device WHERE serial_number='$devSerial' AND retired_at IS NULL ORDER BY enrolled_at DESC LIMIT 1"
    if (-not $deviceId) { throw "no enrolled device for $devSerial; run e2e-device-features.ps1 first" }
    & curl.exe -s -c $cookie -o NUL -X POST "$Api/v1/auth/login" -H 'Content-Type: application/json' -H "Origin: $Api" -d "{`"email`":`"$AdminEmail`",`"password`":`"$AdminPassword`",`"totp_code`":`"`"}"
    foreach ($round in 1, 2) {
        $local = Join-Path $env:TEMP $name
        [IO.File]::WriteAllText($local, "round $round of $sfx`n")
        $up = (& curl.exe -s -b $cookie -H "Origin: $Api" -F "file=@$local" "$Api/v1/files") | ConvertFrom-Json
        if (-not $up.sha256) { throw 'upload refused' }
        $body = @{ type = 'push_file'; name = $name; sha256 = $up.sha256; size_bytes = $up.size_bytes; url = $up.url } | ConvertTo-Json -Compress
        $tmp = Join-Path $env:TEMP "cdx-push-body-$sfx.json"
        [IO.File]::WriteAllText($tmp, $body)
        $cmd = (& curl.exe -s -b $cookie -X POST "$Api/v1/devices/$deviceId/commands" -H 'Content-Type: application/json' -H "Origin: $Api" -H "Idempotency-Key: $([guid]::NewGuid())" --data-binary "@$tmp") | ConvertFrom-Json
        if (-not $cmd.id) { throw ('dispatch refused: ' + ($cmd | ConvertTo-Json -Compress)) }
        $status = ''
        for ($i = 0; $i -lt 45; $i++) {
            Start-Sleep -Seconds 2
            $status = Psql "SELECT status FROM command WHERE id='$($cmd.id)'"
            if ($status -in @('succeeded', 'failed', 'expired')) { break }
            Adb shell am broadcast -n $receiver -a "$agentPkg.DEBUG_SYNC" | Out-Null
        }
        Check "push $round acked" $status 'succeeded'
        if ($status -ne 'succeeded') { Write-Output ('  reason: ' + (Psql "SELECT COALESCE(failure_reason,'') FROM command WHERE id='$($cmd.id)'")) }
        $content = "$(Adb shell cat "/sdcard/Download/Cendoryx/$name" 2>&1)".Trim()
        Check "push $round content in Download/Cendoryx" $content "round $round of $sfx"
    }
    $copies = (Adb shell ls /sdcard/Download/Cendoryx/ 2>&1) | Where-Object { $_ -like "cdx-e2e-$sfx*" }
    Check 'a re-push replaced the file instead of adding a copy' (@($copies).Count) 1
}
finally {
    Adb shell rm -f "/sdcard/Download/Cendoryx/$name" 2>$null | Out-Null
    Remove-Item $cookie -ErrorAction SilentlyContinue
    Write-Output "failures: $script:failures"
}
exit ([int]($script:failures -ne 0))
