# Map signing key for the installers (revisi pilot item 283).
#
# The public map signing key is a trust anchor of the INSTALLER: it is read from
# keys/map-signing.pub (format "<key_id>:<base64>", e.g. "m1:Tlh1..."), never from a map
# package folder, because a signature checked with a key that travelled inside the same
# package would prove nothing. keys/ is git-ignored; only the .pub file is ever read here
# (the private key is the owner's and is never opened by any build step).
#
# With no keys/map-signing.pub the build still works: the installers then carry an empty
# key, write no CENDORYX_MAP_PUBLIC_KEY and the server falls back to no trusted map keys.

function Resolve-MapSigningPublicKey {
    param([Parameter(Mandatory = $true)][string]$RepoRoot)

    $file = Join-Path $RepoRoot 'keys/map-signing.pub'
    if (-not (Test-Path -LiteralPath $file -PathType Leaf)) {
        Write-Warning "no keys/map-signing.pub: the installers will not pin a map signing key (maps cannot be trusted by the server until CENDORYX_MAP_PUBLIC_KEY is set)"
        return ''
    }
    $spec = (Get-Content -Raw -LiteralPath $file).Trim()
    if ($spec -notmatch '^([A-Za-z0-9._-]{1,64}):([A-Za-z0-9+/=]+)(,[A-Za-z0-9._-]{1,64}:[A-Za-z0-9+/=]+)*$') {
        throw "keys/map-signing.pub is not '<key_id>:<base64>' (got $($spec.Length) characters)"
    }
    foreach ($entry in $spec.Split(',')) {
        $b64 = $entry.Substring($entry.IndexOf(':') + 1)
        if ([Convert]::FromBase64String($b64).Length -ne 32) {
            throw "keys/map-signing.pub entry '$($entry.Substring(0, $entry.IndexOf(':')))' must decode to 32 bytes (Ed25519 public key)"
        }
    }
    return $spec
}

# Set-MapKeyInFile FILE KEY replaces the pinned key constant of a staged installer script
# (setup.ps1's $MapPublicKey, install.sh's MAP_PUBLIC_KEY default), so the shipped
# installers carry the key even when the release was built from a clean checkout.
function Set-MapKeyInFile {
    param(
        [Parameter(Mandatory = $true)][string]$File,
        [Parameter(Mandatory = $true)][AllowEmptyString()][string]$Key
    )
    if (-not (Test-Path -LiteralPath $File)) { return }
    $text = [IO.File]::ReadAllText($File)
    $patterns = @(
        @{ P = '(?m)^(\s*\$MapPublicKey\s*=\s*)[^\r\n]*'; Q = "'" + $Key + "'" },
        @{ P = '(?m)^(MAP_PUBLIC_KEY="\$\{MAP_PUBLIC_KEY:-)[^"}]*'; Q = $Key }
    )
    foreach ($spec in $patterns) {
        # The staged file may already carry the same pinned key (the repo default is m1), so
        # a match with nothing to change is success, not a missing constant.
        if ([regex]::IsMatch($text, $spec.P)) {
            $new = [regex]::Replace($text, $spec.P, { param($m) $m.Groups[1].Value + $spec.Q }, 1)
            if ($new -ne $text) {
                [IO.File]::WriteAllText($File, $new, [Text.UTF8Encoding]::new($false))
            }
            return
        }
    }
    throw "no pinned map key constant in $File"
}
