function Test-EmbeddedLicenseKeySpec {
    param([Parameter(Mandatory = $true)][AllowEmptyString()][string]$Spec)

    if ([string]::IsNullOrEmpty($Spec) -or ($Spec -match '\s')) {
        throw 'CENDORYX_EMBEDDED_LICENSE_KEYS must be non-empty and must not contain whitespace (use comma-separated "<key_id>:<base64>" entries)'
    }
    $seen = @{}
    foreach ($entry in $Spec.Split(',')) {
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
    return $Spec
}

function Resolve-EmbeddedLicenseKeySpec {
    param(
        [string]$Spec,
        [switch]$AllowDevWithoutLicenseKeys
    )

    if (-not [string]::IsNullOrEmpty($Spec)) {
        return Test-EmbeddedLicenseKeySpec -Spec $Spec
    }
    if (-not $AllowDevWithoutLicenseKeys) {
        throw 'CENDORYX_EMBEDDED_LICENSE_KEYS is required for release builds (expected "<key_id>:<base64>[,<key_id>:<base64>...]"; pass -AllowDevWithoutLicenseKeys only for unembedded dev/test builds)'
    }
    return ''
}
