# Builds the Windows Server MSI (pilot plan Task 8): cendoryx.exe and cendoryx-admin.exe
# for windows/amd64 (dashboard embedded as for Linux), a private PostgreSQL 16 trimmed to
# bin/lib/share (+ the app-local MSVC runtime), the migrations and setup scripts, packed
# with WiX v4 into release/cendoryx-server-<version>-x64.msi.
#
#   pwsh -File deploy/build-windows-release.ps1 -Version 0.2.0 -PgZip <postgresql-16.x-windows-x64-binaries.zip> [-AllowDevWithoutLicenseKeys]
#   (run deploy/build-release.ps1 first, or pass -BuildWeb, so the dashboard is embedded)
param(
    [string]$Version = '0.2.0',
    [Parameter(Mandatory = $true)][string]$PgZip,
    [switch]$BuildWeb,
    [switch]$AllowDevWithoutLicenseKeys
)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$out = Join-Path $root 'release'
$stage = Join-Path $out "cendoryx-server-$Version-windows"
$msiVersion = ($Version -replace '[^0-9.].*$', '')
if (($msiVersion -split '\.').Count -lt 3) { throw "Version must start with major.minor.patch (got $Version)" }

function Test-EmbeddedLicenseKeySpec([string]$Spec) {
    $trimmed = $Spec.Trim()
    if ($trimmed -match '\s') {
        throw 'CENDORYX_EMBEDDED_LICENSE_KEYS must not contain whitespace (use comma-separated "<key_id>:<base64>" entries)'
    }
    $seen = @{}
    foreach ($entry in $trimmed.Split(',')) {
        if ($entry -notmatch '^([A-Za-z0-9._-]{1,64}):([A-Za-z0-9+/=]+)$') {
            throw "Invalid CENDORYX_EMBEDDED_LICENSE_KEYS entry '$entry' (expected <key_id>:<base64>)"
        }
        $keyId = $Matches[1]
        $b64 = $Matches[2]
        if ($seen.ContainsKey($keyId)) {
            throw "Duplicate key_id '$keyId' in CENDORYX_EMBEDDED_LICENSE_KEYS"
        }
        $seen[$keyId] = $true
        try {
            $raw = [Convert]::FromBase64String($b64)
        } catch {
            throw "Invalid base64 for license key '$keyId' in CENDORYX_EMBEDDED_LICENSE_KEYS"
        }
        if ($raw.Length -ne 32) {
            throw "License key '$keyId' in CENDORYX_EMBEDDED_LICENSE_KEYS must decode to 32 bytes (Ed25519 public key), got $($raw.Length)"
        }
    }
    return $trimmed
}

$embeddedLicenseKeys = ''
if (-not [string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_LICENSE_KEYS)) {
    $embeddedLicenseKeys = Test-EmbeddedLicenseKeySpec $env:CENDORYX_EMBEDDED_LICENSE_KEYS
} elseif (-not $AllowDevWithoutLicenseKeys) {
    throw 'CENDORYX_EMBEDDED_LICENSE_KEYS is required for release builds (expected "<key_id>:<base64>[,<key_id>:<base64>...]"; pass -AllowDevWithoutLicenseKeys only for unembedded dev/test builds)'
} else {
    Write-Warning 'Building DEV MSI WITHOUT embedded authority license keys (-AllowDevWithoutLicenseKeys). Do NOT ship to customers.'
}

if ($BuildWeb) { & (Join-Path $PSScriptRoot 'build-release.ps1') -Version $Version -Arch @() }
if (-not (Test-Path (Join-Path $root 'server/internal/webui/site/index.html'))) { throw 'no embedded dashboard: run deploy/build-release.ps1 first or pass -BuildWeb' }

$commit = ''
if (Test-Path (Join-Path $root '.git')) {
    $commit = ((& git -C $root rev-parse --short=12 HEAD 2>$null) | Out-String).Trim()
    if ($LASTEXITCODE -ne 0) { $commit = '' }
}
$builtAt = (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ')
$ldflags = "-s -w -X github.com/cendoryx/cendoryx/server/internal/buildinfo.Version=$Version -X github.com/cendoryx/cendoryx/server/internal/buildinfo.BuiltAt=$builtAt"
if ($commit -ne '') { $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/buildinfo.Commit=$commit" }
if ($embeddedLicenseKeys -ne '') {
    $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/license.EmbeddedAuthorityKeys=$embeddedLicenseKeys"
}
if (-not [string]::IsNullOrWhiteSpace($env:CENDORYX_EMBEDDED_RELEASE_KEYS)) {
    $ldflags += " -X github.com/cendoryx/cendoryx/server/internal/release.EmbeddedReleaseKeys=$($env:CENDORYX_EMBEDDED_RELEASE_KEYS)"
}

if (Test-Path $stage) { Remove-Item -Recurse -Force $stage }
New-Item -ItemType Directory -Force $stage | Out-Null
Push-Location (Join-Path $root 'server')
try {
    $env:GOOS = 'windows'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
    go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx.exe') ./cmd/cendoryx
    if ($LASTEXITCODE -ne 0) { throw 'build cendoryx.exe failed' }
    go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx-admin.exe') ./cmd/admin
    if ($LASTEXITCODE -ne 0) { throw 'build cendoryx-admin.exe failed' }
    go build -buildvcs=false -trimpath -ldflags $ldflags -o (Join-Path $stage 'cendoryx-updater.exe') ./cmd/updater
    if ($LASTEXITCODE -ne 0) { throw 'build cendoryx-updater.exe failed' }
} finally { Remove-Item Env:GOOS, Env:GOARCH, Env:CGO_ENABLED -ErrorAction SilentlyContinue; Pop-Location }
Copy-Item (Join-Path $PSScriptRoot 'windows/setup.ps1'), (Join-Path $PSScriptRoot 'windows/retention.ps1') $stage
Copy-Item (Join-Path $root 'server/dev/app-role.sql') $stage
Copy-Item -Recurse (Join-Path $root 'server/migrations') (Join-Path $stage 'migrations')
Set-Content -Path (Join-Path $stage 'VERSION') -Value $Version -NoNewline

# Private PostgreSQL: only what a server needs.
$pgTmp = Join-Path $env:TEMP 'cdx-pgzip'
if (Test-Path $pgTmp) { Remove-Item -Recurse -Force $pgTmp }
Expand-Archive $PgZip -DestinationPath $pgTmp
$pg = Join-Path $stage 'pgsql'
New-Item -ItemType Directory $pg | Out-Null
foreach ($d in 'bin', 'lib', 'share') { Copy-Item -Recurse (Join-Path $pgTmp "pgsql/$d") (Join-Path $pg $d) }
Remove-Item -Recurse -Force (Join-Path $pg 'share/doc') -ErrorAction SilentlyContinue
Get-ChildItem $pg -Recurse -Include '*.pdb', '*.lib' | Remove-Item -Force
Get-ChildItem (Join-Path $pg 'bin') -Filter 'pgAdmin*' | Remove-Item -Recurse -Force
# App-local Visual C++ runtime (Server Core installs often lack the redistributable).
foreach ($dll in 'vcruntime140.dll', 'vcruntime140_1.dll', 'msvcp140.dll', 'msvcp140_1.dll', 'msvcp140_2.dll', 'concrt140.dll') {
    $src = Join-Path $env:windir "System32\$dll"
    if (Test-Path $src) { Copy-Item $src (Join-Path $pg 'bin') -Force }
}
Remove-Item -Recurse -Force $pgTmp

# WiX v4 has no wildcard harvesting: generate one component per file for pgsql\ and migrations\.
$sb = New-Object Text.StringBuilder
[void]$sb.AppendLine('<Wix xmlns="http://wixtoolset.org/schemas/v4/wxs"><Fragment>')
$script:n = 0
function Emit-Dir([string]$path, [string]$dirId) {
    foreach ($f in Get-ChildItem -LiteralPath $path -File) {
        $script:n++
        $src = [Security.SecurityElement]::Escape($f.FullName)
        [void]$sb.AppendLine(("<Component Id=""gc{0}"" Directory=""{1}"" Guid=""*""><File Id=""gf{0}"" Source=""{2}"" KeyPath=""yes"" /></Component>" -f $script:n, $dirId, $src))
    }
    foreach ($d in Get-ChildItem -LiteralPath $path -Directory) {
        $script:n++
        $id = "gd$($script:n)"
        [void]$sb.AppendLine(("<DirectoryRef Id=""{0}""><Directory Id=""{1}"" Name=""{2}"" /></DirectoryRef>" -f $dirId, $id, [Security.SecurityElement]::Escape($d.Name)))
        Emit-Dir $d.FullName $id
    }
}
[void]$sb.AppendLine('<DirectoryRef Id="INSTALLFOLDER"><Directory Id="PGSQLDIR" Name="pgsql" /><Directory Id="MIGRATIONSDIR" Name="migrations" /></DirectoryRef>')
[void]$sb.AppendLine('<ComponentGroup Id="GeneratedFiles">')
Emit-Dir $pg 'PGSQLDIR'
Emit-Dir (Join-Path $stage 'migrations') 'MIGRATIONSDIR'
[void]$sb.AppendLine('</ComponentGroup></Fragment></Wix>')
# Directory elements must sit outside the ComponentGroup: move them into their own fragment.
$xml = $sb.ToString()
$dirs = [regex]::Matches($xml, '<DirectoryRef Id="[^"]+"><Directory [^>]+/></DirectoryRef>') | ForEach-Object { $_.Value }
$comps = [regex]::Replace($xml, '<DirectoryRef Id="[^"]+"><Directory [^>]+/></DirectoryRef>\r?\n?', '')
$gen = Join-Path $out 'cendoryx-server-files.wxs'
[IO.File]::WriteAllText($gen, $comps.Replace('<Fragment>', '<Fragment>' + ($dirs -join "`n")))
Write-Output "generated $script:n file/dir entries"

$msi = Join-Path $out "cendoryx-server-$Version-x64.msi"
wix extension add -g WixToolset.Util.wixext/4.0.5 | Out-Null
wix extension add -g WixToolset.UI.wixext/4.0.5 | Out-Null
# The network dialog's port check (tests run as part of this step).
& (Join-Path $PSScriptRoot 'windows/ca/build-ca.ps1') -OutDir (Join-Path $out 'ca')
if (-not $?) { throw 'building the port-check custom action failed' }
$caDll = Join-Path $out 'ca/CendoryxSetupCA.dll'
# wix reports a locked output file as "1631 The Windows Installer service failed to start";
# say what is really wrong instead.
if (Test-Path $msi) {
    try { [IO.File]::Open($msi, 'Open', 'ReadWrite', 'None').Dispose() }
    catch { throw "$msi is open in another process (an MSI viewer, an msiexec, or a shell holding a WindowsInstaller COM object); close it and build again" }
}
wix build -arch x64 -ext WixToolset.Util.wixext -ext WixToolset.UI.wixext -d "Version=$msiVersion" -d "Stage=$stage" -d "CaDll=$caDll" `
    (Join-Path $PSScriptRoot 'windows/cendoryx-server.wxs') (Join-Path $PSScriptRoot 'windows/ui.wxs') $gen -o $msi
if ($LASTEXITCODE -ne 0) { throw 'wix build failed' }
Write-Output ("msi: {0} ({1:N0} MB)" -f $msi, ((Get-Item $msi).Length / 1MB))
