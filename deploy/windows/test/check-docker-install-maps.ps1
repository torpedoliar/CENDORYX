# Check for deploy/docker-install-maps.ps1 without Docker: `docker` is replaced by a
# function whose "volume" is a folder. Runs on Windows PowerShell 5.1 and PowerShell 7.
#
#   powershell -NoProfile -File deploy/windows/test/check-docker-install-maps.ps1
#   pwsh       -NoProfile -File deploy/windows/test/check-docker-install-maps.ps1
$ErrorActionPreference = 'Stop'
$script = Join-Path $PSScriptRoot '../../docker-install-maps.ps1'
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('cdx-dmaps-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$fails = 0
function Check([string]$label, [bool]$ok) {
    if ($ok) { Write-Output "ok   $label" } else { Write-Output "FAIL $label"; $script:fails++ }
}

$pkg = Join-Path $tmp 'package'
$volume = Join-Path $tmp 'volume'
New-Item -ItemType Directory -Force (Join-Path $pkg 'glyphs/Noto Sans Regular'), $volume | Out-Null
[IO.File]::WriteAllText((Join-Path $pkg 'basemap.pmtiles'), 'tiles')
[IO.File]::WriteAllText((Join-Path $pkg 'style.json'), '{}')
[IO.File]::WriteAllText((Join-Path $pkg 'glyphs/Noto Sans Regular/0-255.pbf'), 'glyph')
function Sha([string]$rel) { (Get-FileHash (Join-Path $pkg $rel) -Algorithm SHA256).Hash.ToLowerInvariant() }
$manifest = @{
    version = '2026.12.16-z15'; pmtiles_file = 'basemap.pmtiles'; pmtiles_sha256 = Sha 'basemap.pmtiles'
    style_file = 'style.json'; style_sha256 = Sha 'style.json'; glyphs_dir = 'glyphs'
    glyphs = @{ 'Noto Sans Regular/0-255.pbf' = Sha 'glyphs/Noto Sans Regular/0-255.pbf' }
}
[IO.File]::WriteAllText((Join-Path $pkg 'manifest.json'), ($manifest | ConvertTo-Json))
$envFile = Join-Path $tmp '.env'
$composeFile = Join-Path $tmp 'compose.yml'
[IO.File]::WriteAllText($envFile, "CENDORYX_API_IMAGE=repo@sha256:0`nCENDORYX_MAP_PUBLIC_KEY=m1:AAAA`n")
[IO.File]::WriteAllText($composeFile, "services: {}`n")

$global:cpFails = $false
$global:calls = @()
function global:docker {
    $line = $args -join ' '
    $global:calls += $line
    $global:LASTEXITCODE = 0
    if ($line -like 'compose* ps *') { return 'cid1' }
    if ($line -like 'inspect*') { return '[{"Destination":"/var/lib/other","Name":"no"},{"Destination":"/var/lib/cendoryx/maps","Name":"vol1"}]' }
    if ($line -like 'run*rm -f /target/manifest.json') { Remove-Item (Join-Path $global:volume 'manifest.json') -ErrorAction SilentlyContinue; return }
    if ($args[0] -eq 'cp') {
        Copy-Item -Recurse -Force (Join-Path $args[1] '*') $global:volume
        if ($global:cpFails) { $global:LASTEXITCODE = 1 }
    }
}
$global:volume = $volume

function Run {
    $global:LASTEXITCODE = 0
    try { & $script -Path $pkg -EnvFile $envFile -ComposeFile $composeFile *> (Join-Path $tmp 'out.log'); return $LASTEXITCODE }
    catch { Write-Host $_; return 99 }
}

try {
    $rc = Run
    Check "install exit 0 (got $rc)" ($rc -eq 0)
    Check 'every asset reached the volume' ((Test-Path (Join-Path $volume 'manifest.json')) -and (Test-Path (Join-Path $volume 'glyphs/Noto Sans Regular/0-255.pbf')) -and (Test-Path (Join-Path $volume 'basemap.pmtiles')))
    Check 'the volume found by its mount path is used' ([bool]($global:calls -like '*vol1:/target*'))
    Check 'the helper container is removed' ([bool]($global:calls -like 'rm -f cdx-maps-*'))
    Check 'api is restarted' ([bool]($global:calls -like 'compose* up -d --no-build api'))

    $global:cpFails = $true
    $global:calls = @()
    # The fake's compose/inspect answers stay; the volume starts empty so it is not "installed".
    Remove-Item -Recurse -Force (Join-Path $volume '*')
    $err = [IO.StringWriter]::new()
    $old = [Console]::Error
    [Console]::SetError($err)
    try { $rc = Run } finally { [Console]::SetError($old) }
    Check "a failed copy exits 1 (got $rc)" ($rc -eq 1)
    Check 'a failed copy says so' ($err.ToString() -match 'copying the package into the volume vol1 failed')
    Check 'a failed copy leaves no manifest' (-not (Test-Path (Join-Path $volume 'manifest.json')))
    Check 'a failed copy does not restart api' (-not ($global:calls -like 'compose* up *'))
} finally {
    Remove-Item function:docker -ErrorAction SilentlyContinue
    Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
}
if ($fails -gt 0) { Write-Output "$fails failure(s)"; exit 1 }
Write-Output 'docker map installer check: all checks passed'
