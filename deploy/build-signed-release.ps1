# Builds a complete, verified, Ed25519-signed release bundle (pilot plan Task 15):
#   1. Product "cendoryx": Linux amd64/arm64 tar.gz, Windows x64 MSI, signed Android release APK
#   2. Product "cendoryx-license-server": Linux amd64/arm64 tar.gz, Windows x64 MSI
#   3. Canonical JSON manifest per product signed by Ed25519 key in keys/release-signing.key
#      with its public key compiled into Go binaries via EmbeddedReleaseKeys
#   4. Enforces strictly increasing Android versionCode; verifies SHA-256 & manifest signatures
#   5. Optional upload to License Server (`POST /v1/releases`) using a release Bearer token
#
#   pwsh -File deploy/build-signed-release.ps1 -Version 0.2.0 -Channel pilot -AndroidVersionCode 11 [-PgZip ...] [-Offline] [-InitKeys]
param(
    [string]$Version = '0.2.0',
    [ValidateSet('pilot', 'stable')][string]$Channel = 'pilot',
    [string]$MinFromVersion = '0.1.0',
    [string]$Notes = '',
    [string[]]$Arch = @('amd64', 'arm64'),
    [int64]$AndroidVersionCode = 11,
    [string]$PgZip = '',
    [string]$KeyId = 'r1',
    [string]$KeysDir = '',
    [string]$LicenseKeys = '',
    [string]$LicenseServerUrl = '',
    [string]$ReleaseToken = '',
    [switch]$Offline,
    [switch]$SkipWeb,
    [switch]$SkipWindows,
    [switch]$SkipAndroid,
    [switch]$InitKeys
)
. (Join-Path $PSScriptRoot 'lib/license-keys.ps1')

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$out = Join-Path $root 'release'
$bundleCdx = Join-Path $out "bundle-cendoryx-$Version"
$bundleLS = Join-Path $out "bundle-cendoryx-license-server-$Version"
$manifestDir = Join-Path $out 'manifests'
if ([string]::IsNullOrWhiteSpace($KeysDir)) { $KeysDir = Join-Path $root 'keys' }

$privKeyPath = Join-Path $KeysDir 'release-signing.key'
$pubKeyPath = Join-Path $KeysDir 'release-signing.pub'
$lastCodeFile = Join-Path $KeysDir 'android-last-version-code.txt'
$androidProps = Join-Path $KeysDir 'keystore.properties'

New-Item -ItemType Directory -Force $out, $manifestDir | Out-Null

# 0. Compile cmd/release helper binary.
$relCli = Join-Path $out 'release-cli.exe'
Push-Location (Join-Path $root 'server')
try {
    go build -buildvcs=false -trimpath -o $relCli ./cmd/release
    if ($LASTEXITCODE -ne 0) { throw 'building server/cmd/release failed' }
} finally { Pop-Location }

# 1. Ensure release manifest Ed25519 keypair exists outside git.
if (-not (Test-Path $privKeyPath) -or -not (Test-Path $pubKeyPath)) {
    if (-not $InitKeys) {
        throw "Missing release signing keys at $privKeyPath / $pubKeyPath (pass -InitKeys to generate once)"
    }
    New-Item -ItemType Directory -Force $KeysDir | Out-Null
    & $relCli keygen -key-id $KeyId -priv-out $privKeyPath -pub-out $pubKeyPath | Out-Host
    if ($LASTEXITCODE -ne 0) { throw 'release keygen failed' }
}
$pubKeySpec = ([IO.File]::ReadAllText($pubKeyPath)).Trim()
if ($pubKeySpec -notmatch '^[A-Za-z0-9._-]+:[A-Za-z0-9+/=]+$') {
    throw "Invalid public key format in $pubKeyPath"
}
if ($pubKeySpec -match '^([^:]+):') { $KeyId = $Matches[1] }

# Embed trusted release keys and validate authority license keys up front.
$env:CENDORYX_EMBEDDED_RELEASE_KEYS = $pubKeySpec
if (-not [string]::IsNullOrWhiteSpace($LicenseKeys)) {
    $env:CENDORYX_EMBEDDED_LICENSE_KEYS = $LicenseKeys
}
[void](Resolve-EmbeddedLicenseKeySpec -Spec $env:CENDORYX_EMBEDDED_LICENSE_KEYS)

# 2. Enforce strictly increasing Android versionCode BEFORE spending time building.
[int64]$minPrevCode = 0
if (Test-Path $lastCodeFile) {
    $rawLast = ([IO.File]::ReadAllText($lastCodeFile)).Trim()
    if ($rawLast -match '^\d+$') { $minPrevCode = [int64]$rawLast }
}
foreach ($mf in (Get-ChildItem $manifestDir -Filter 'cendoryx-*.manifest.json' -ErrorAction SilentlyContinue)) {
    try {
        $parsed = Get-Content -Raw $mf.FullName | ConvertFrom-Json
        if ($parsed.android -and $parsed.android.version_code) {
            $c = [int64]$parsed.android.version_code
            if ($c -gt $minPrevCode -and $parsed.version -ne $Version) { $minPrevCode = $c }
        }
    } catch { }
}
if (-not $SkipAndroid) {
    if ($AndroidVersionCode -lt 11) { throw "AndroidVersionCode must be >= 11" }
    if ($AndroidVersionCode -le $minPrevCode) {
        throw "Android versionCode regression: requested $AndroidVersionCode, previous highest was $minPrevCode (must strictly increase)"
    }
    if (-not (Test-Path $androidProps)) {
        throw "Missing Android release keystore config at $androidProps (see docs/runbooks/release-keys.md)"
    }
}

try {
    # Clean staging bundles for this version
    foreach ($b in $bundleCdx, $bundleLS) {
        if (Test-Path $b) { Remove-Item -Recurse -Force $b }
        New-Item -ItemType Directory -Force $b | Out-Null
    }

    # 3. Build Cendoryx MDM Linux packages (amd64, arm64)
    $linuxArgs = @{ Version = $Version; Arch = $Arch }
    if ($SkipWeb) { $linuxArgs.SkipWeb = $true }
    if ($Offline) { $linuxArgs.Offline = $true }
    & (Join-Path $PSScriptRoot 'build-release.ps1') @linuxArgs | Out-Host
    $variant = if ($Offline) { 'offline' } else { 'online' }
    foreach ($a in $Arch) {
        $tgz = Join-Path $out "cendoryx-$Version-linux-$a-$variant.tar.gz"
        if (-not (Test-Path $tgz)) { throw "Expected Linux archive missing: $tgz" }
        Copy-Item $tgz $bundleCdx
    }

    # 4. Build Cendoryx License Server Linux packages (amd64, arm64)
    $lsLinuxArgs = @{ Version = $Version; Arch = $Arch }
    if ($Offline) { $lsLinuxArgs.Offline = $true }
    & (Join-Path $PSScriptRoot 'build-license-server-release.ps1') @lsLinuxArgs | Out-Host
    foreach ($a in $Arch) {
        $tgz = Join-Path $out "cendoryx-license-server-$Version-linux-$a-$variant.tar.gz"
        if (-not (Test-Path $tgz)) { throw "Expected License Server Linux archive missing: $tgz" }
        Copy-Item $tgz $bundleLS
    }

    # 5. Build Windows MSIs
    if (-not $SkipWindows) {
        if ([string]::IsNullOrWhiteSpace($PgZip) -or -not (Test-Path $PgZip)) {
            throw "Windows MSI build requires -PgZip <postgresql-16-windows-x64.zip> (or pass -SkipWindows)"
        }
        & (Join-Path $PSScriptRoot 'build-windows-release.ps1') -Version $Version -PgZip $PgZip | Out-Host
        $cdxMsi = Join-Path $out "cendoryx-server-$Version-x64.msi"
        Copy-Item $cdxMsi $bundleCdx

        & (Join-Path $PSScriptRoot 'build-license-server-windows.ps1') -Version $Version -PgZip $PgZip | Out-Host
        $lsMsi = Join-Path $out "cendoryx-license-server-$Version-x64.msi"
        Copy-Item $lsMsi $bundleLS
    }

    # 6. Build signed Android release APK & verify with apksigner
    if (-not $SkipAndroid) {
        $jdk17 = Join-Path $env:LOCALAPPDATA 'cendoryx-tools\jdk-17.0.20.1+1'
        if (Test-Path $jdk17) { $env:JAVA_HOME = $jdk17 }
        if ([string]::IsNullOrWhiteSpace($env:ANDROID_HOME)) {
            $defSdk = Join-Path $env:LOCALAPPDATA 'Android\Sdk'
            if (Test-Path $defSdk) { $env:ANDROID_HOME = $defSdk }
        }
        $apkOutRel = 'app\build\outputs\apk\release\app-release.apk'
        Push-Location (Join-Path $root 'agent-android')
        try {
            & .\gradlew.bat :app:assembleRelease "-PcdxVersionCode=$AndroidVersionCode" "-PcdxVersionName=$Version" --no-daemon | Out-Host
            if ($LASTEXITCODE -ne 0) { throw 'Gradle :app:assembleRelease failed' }
        } finally { Pop-Location }

        $builtApk = Join-Path $root "agent-android\$apkOutRel"
        if (-not (Test-Path $builtApk)) {
            throw "Signed APK not produced at $builtApk (check keys/keystore.properties)"
        }
        $apksigner = Get-ChildItem (Join-Path $env:ANDROID_HOME 'build-tools') -Filter 'apksigner.bat' -Recurse -ErrorAction SilentlyContinue | Sort-Object FullName -Descending | Select-Object -First 1
        if ($apksigner) {
            & $apksigner.FullName verify --print-certs $builtApk | Out-Host
            if ($LASTEXITCODE -ne 0) { throw 'apksigner verification failed for release APK' }
        }
        $targetApk = Join-Path $bundleCdx "cendoryx-agent-$Version.apk"
        Copy-Item $builtApk $targetApk
    }

    if ([string]::IsNullOrWhiteSpace($Notes)) {
        $Notes = "Cendoryx release $Version ($Channel)"
    }

    # 7. Sign & verify canonical manifests for both products
    $cdxManifest = Join-Path $manifestDir "cendoryx-$Version.manifest.json"
    & $relCli sign -product cendoryx -version $Version -channel $Channel -min-from $MinFromVersion -notes $Notes `
        -dir $bundleCdx -key $privKeyPath -key-id $KeyId -min-android-version-code $minPrevCode -out $cdxManifest | Out-Host
    if ($LASTEXITCODE -ne 0) { throw 'signing cendoryx manifest failed' }
    & $relCli verify -manifest $cdxManifest -dir $bundleCdx -pub $pubKeyPath | Out-Host
    if ($LASTEXITCODE -ne 0) { throw 'local verification of cendoryx manifest failed' }

    $lsManifest = Join-Path $manifestDir "cendoryx-license-server-$Version.manifest.json"
    & $relCli sign -product cendoryx-license-server -version $Version -channel $Channel -min-from $MinFromVersion -notes $Notes `
        -dir $bundleLS -key $privKeyPath -key-id $KeyId -out $lsManifest | Out-Host
    if ($LASTEXITCODE -ne 0) { throw 'signing license-server manifest failed' }
    & $relCli verify -manifest $lsManifest -dir $bundleLS -pub $pubKeyPath | Out-Host
    if ($LASTEXITCODE -ne 0) { throw 'local verification of license-server manifest failed' }

    if (-not $SkipAndroid) {
        Set-Content -Path $lastCodeFile -Value ([string]$AndroidVersionCode) -NoNewline
    }

    # 8. Optional upload to License Server
    if (-not [string]::IsNullOrWhiteSpace($LicenseServerUrl) -and -not [string]::IsNullOrWhiteSpace($ReleaseToken)) {
        & $relCli upload -url $LicenseServerUrl -token $ReleaseToken -manifest $cdxManifest -dir $bundleCdx | Out-Host
        if ($LASTEXITCODE -ne 0) { throw 'uploading cendoryx release failed' }
        & $relCli upload -url $LicenseServerUrl -token $ReleaseToken -manifest $lsManifest -dir $bundleLS | Out-Host
        if ($LASTEXITCODE -ne 0) { throw 'uploading cendoryx-license-server release failed' }
    }

    Write-Output "RELEASE PIPELINE OK version=$Version channel=$Channel pub=$pubKeySpec"
    Write-Output "  cendoryx manifest: $cdxManifest"
    Write-Output "  license-server manifest: $lsManifest"
} finally {
    Remove-Item Env:CENDORYX_EMBEDDED_RELEASE_KEYS -ErrorAction SilentlyContinue
    Remove-Item Env:CENDORYX_EMBEDDED_LICENSE_KEYS -ErrorAction SilentlyContinue
}
