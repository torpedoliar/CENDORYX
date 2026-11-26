<#
.SYNOPSIS
Universal Android USB ADB provisioning script for Cendoryx Agent (works across all Android 8-14+ brands:
Zebra, Samsung, Honeywell, Xiaomi, Oppo, Vivo, etc.).

.DESCRIPTION
Automates factory/warehouse desk provisioning without Play Store:
  1. Checks target device via ADB and verifies zero existing user accounts (required for Device Owner).
  2. Installs signed release Cendoryx Agent APK (`adb install -r`).
  3. Promotes Cendoryx to Device Owner (`dpm set-device-owner`).
  4. Either accepts explicit -ServerUrl/-Token/-Pins OR fetches a fresh enrollment token from Cendoryx API.
  5. Dispatches `id.cendoryx.agent.USB_PROVISION` (permission-guarded by `android.permission.DUMP`) and opens StatusActivity.

Note per vendor:
  - Skip Setup Wizard offline without signing into any Google/Samsung/Mi account.
  - Enable Developer Options -> USB Debugging (Xiaomi also requires "Install via USB" + "USB debugging (Security settings)").
#>
param(
    [Parameter(Mandatory = $true)][string]$ApkPath,
    [string]$Serial = '',
    [string]$ServerUrl = '',
    [string]$Token = '',
    [string]$Pins = '',
    [string]$ApiUrl = '',
    [string]$GroupId = '',
    [string]$AdminEmail = '',
    [string]$AdminPassword = '',
    [string]$TotpCode = '',
    [string]$AdbPath = ''
)

$ErrorActionPreference = 'Stop'

function Resolve-Adb {
    if ($AdbPath -and (Test-Path $AdbPath)) { return $AdbPath }
    $cmd = Get-Command adb -ErrorAction SilentlyContinue
    if ($cmd) { return $cmd.Source }
    $sdkAdb = Join-Path $env:LOCALAPPDATA 'Android\Sdk\platform-tools\adb.exe'
    if (Test-Path $sdkAdb) { return $sdkAdb }
    throw 'adb not found in PATH or %LOCALAPPDATA%\Android\Sdk\platform-tools\adb.exe'
}

if (-not (Test-Path $ApkPath)) { throw "APK not found: $ApkPath" }
$adb = Resolve-Adb

$devicesRaw = & $adb devices
$online = @($devicesRaw | Select-String '^([^\s]+)\s+device$' | ForEach-Object { $_.Matches[0].Groups[1].Value })
if ($online.Count -eq 0) { throw 'No online ADB devices detected. Enable USB Debugging and authorize this PC.' }
if (-not $Serial) {
    if ($online.Count -gt 1) { throw "Multiple ADB devices connected ($($online -join ', ')); pass -Serial <id>." }
    $Serial = $online[0]
}
if ($Serial -notin $online) { throw "Device $Serial is not in state 'device'. Connected: $($online -join ', ')" }
Write-Host "[1/5] Target device: $Serial"

# Resolve enrollment material from API if not passed directly.
if (-not $Token) {
    if (-not $ApiUrl -or -not $GroupId -or -not $AdminEmail -or -not $AdminPassword) {
        throw 'Provide either (-ServerUrl, -Token, -Pins) OR (-ApiUrl, -GroupId, -AdminEmail, -AdminPassword).'
    }
    $api = $ApiUrl.TrimEnd('/')
    $cookie = Join-Path $env:TEMP ("cdx-usb-cookie-" + [guid]::NewGuid().ToString('N').Substring(0, 8) + ".txt")
    try {
        $loginBody = @{ email = $AdminEmail; password = $AdminPassword; totp_code = $TotpCode } | ConvertTo-Json -Compress
        & curl.exe -s -S -f -c $cookie -X POST "$api/v1/auth/login" -H 'Content-Type: application/json' -H "Origin: $api" -d $loginBody | Out-Null
        if ($LASTEXITCODE -ne 0) { throw 'Admin login to Cendoryx API failed.' }
        $tokBody = @{ group_id = $GroupId; ttl_seconds = 3600; max_uses = 1 } | ConvertTo-Json -Compress
        $tokJson = & curl.exe -s -S -f -b $cookie -X POST "$api/v1/enrollment-tokens" -H 'Content-Type: application/json' -H "Origin: $api" -d $tokBody
        if ($LASTEXITCODE -ne 0) { throw 'Failed to issue enrollment token.' }
        $tokObj = $tokJson | ConvertFrom-Json
        if (-not $ServerUrl) { $ServerUrl = $tokObj.server_address }
        $Token = $tokObj.token
        if (-not $Pins -and $tokObj.server_spki_pins) { $Pins = ($tokObj.server_spki_pins -join ',') }
    } finally {
        Remove-Item $cookie -ErrorAction SilentlyContinue
    }
}
if (-not $ServerUrl -or -not $Token) { throw 'ServerUrl and Token are required.' }
if ($ServerUrl.StartsWith('https://') -and -not $Pins) { throw 'SPKI -Pins required for https:// release provisioning.' }

# Check existing Device Owner & zero-account rule.
$dpOut = (& $adb -s $Serial shell dumpsys device_policy) -join "`n"
$alreadyOurDo = $dpOut -match 'package=id\.cendoryx\.agent'
if (-not $alreadyOurDo) {
    $accts = (& $adb -s $Serial shell dumpsys account) -join "`n"
    if ($accts -match 'Account \{name=') {
        throw 'Device already has user/Google/vendor accounts signed in. Remove all accounts (or factory reset and skip Setup Wizard) before setting Device Owner.'
    }
}

Write-Host "[2/5] Installing Cendoryx Agent APK..."
& $adb -s $Serial install -r $ApkPath
if ($LASTEXITCODE -ne 0) { throw 'adb install failed. If blocked by Play Protect UI, allow/turn off Play Protect scan in Play Store Settings and retry.' }

if ($alreadyOurDo) {
    Write-Host "[3/5] Device Owner already active for id.cendoryx.agent"
} else {
    Write-Host "[3/5] Activating Device Owner..."
    $dpmOut = (& $adb -s $Serial shell dpm set-device-owner id.cendoryx.agent/.admin.CendoryxAdminReceiver 2>&1) -join "`n"
    Write-Host $dpmOut
    if ($LASTEXITCODE -ne 0) { throw "dpm set-device-owner failed: $dpmOut" }
}

if ($ServerUrl -match '^https?://(127\.0\.0\.1|localhost):(\d+)') {
    $port = $Matches[2]
    & $adb -s $Serial reverse "tcp:$port" "tcp:$port" | Out-Null
    Write-Host "[4/5] Configured adb reverse tcp:$port -> tcp:$port for loopback ServerUrl"
} else {
    Write-Host "[4/5] Using direct network ServerUrl: $ServerUrl"
}

Write-Host "[5/5] Sending USB enrollment config (token redacted)..."
$bArgs = @(
    '-s', $Serial, 'shell', 'am', 'broadcast',
    '-n', 'id.cendoryx.agent/.admin.UsbProvisionReceiver',
    '-a', 'id.cendoryx.agent.USB_PROVISION',
    '--es', 'server', $ServerUrl,
    '--es', 'token', $Token
)
if ($Pins) { $bArgs += @('--es', 'server_spki_pins', $Pins) }
& $adb @bArgs
if ($LASTEXITCODE -ne 0) { throw 'USB_PROVISION broadcast failed.' }

& $adb -s $Serial shell am start -n id.cendoryx.agent/.ui.StatusActivity | Out-Null
Write-Host "OK: USB provisioning triggered on $Serial. Confirm 'Status: enrolled' on device / dashboard."
