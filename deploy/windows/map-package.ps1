# Basemap package helpers shared by setup.ps1 and Pasang-Peta.ps1 (revisi pilot item 283).
#
# A map package is a folder with manifest.json plus the PMTiles archive, the style and the
# glyphs the manifest names, each with its SHA-256. This library answers three questions
# without touching anything outside the maps dir:
#   - where is a package?          Find-MapPackage  (explicit folder, else the search order)
#   - is it complete?              Test-MapPackage  (manifest readable, every named asset
#                                  present with the manifest's hash)
#   - is it newer than what is installed?  Compare-MapPackageVersion
# It deliberately does NOT check the manifest signature: setup.ps1's own import does the
# full check (paths, reparse points, hashes, staging) and the server verifies the signature
# when it serves the package.
#
# Dot-source it:  . "$PSScriptRoot\map-package.ps1"

# Relative package folders the installers look for inside a candidate root, in this order.
$script:MapPackageSubdirs = @('Peta-Indonesia\package', 'peta\package')

function Get-MapPackageSearchRoots {
    param([string[]]$Roots = @())
    # The installers pass their own roots (the MSI source folder, the folder holding the
    # installer files). The fixed Windows data folder <SystemDrive>\Peta is only added when
    # no root was passed: a caller that decides the order gets exactly that order (the MSI
    # passes SourceDir and its parent). A root that does not exist is skipped.
    $roots = @($Roots | Where-Object { $_ -and "$_" -ne '' })
    if ($roots.Count -eq 0 -and $env:SystemDrive) { $roots += (Join-Path $env:SystemDrive 'Peta') }
    return $roots
}

# Find-MapPackage -Root @(ROOT, ...) returns the first folder that looks like a package: a
# ROOT itself that holds manifest.json, else ROOT\<subdir> for each subdir in the
# documented order, root by root. Returns $null when nothing is found; nothing is created.
function Find-MapPackage {
    param([string[]]$Root = @())
    $roots = @(Get-MapPackageSearchRoots -Roots $Root)
    foreach ($root in $roots) {
        if (-not (Test-Path -LiteralPath $root -PathType Container)) { continue }
        if (Test-Path -LiteralPath (Join-Path $root 'manifest.json') -PathType Leaf) { return $root }
        foreach ($sub in $script:MapPackageSubdirs) {
            $cand = Join-Path $root $sub
            if (Test-Path -LiteralPath (Join-Path $cand 'manifest.json') -PathType Leaf) { return $cand }
        }
    }
    return $null
}

# Read-MapManifest parses manifest.json; $null when it is missing or not JSON.
function Read-MapManifest([string]$dir) {
    $path = Join-Path $dir 'manifest.json'
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { return $null }
    try { return (Get-Content -Raw -LiteralPath $path | ConvertFrom-Json) } catch { return $null }
}

function Test-MapManifestPath([string]$rel) {
    if (-not $rel) { return $false }
    if ($rel -match '^([\\/])' -or $rel -match '^[a-zA-Z]:') { return $false }
    return -not (($rel -split '[\\/]') -contains '..')
}

# Test-MapPackage DIR returns $true only when the manifest is readable and every asset it
# names is a regular file whose SHA-256 matches. A link or reparse point fails like a
# missing file (the import refuses those anyway).
function Test-MapPackage([string]$dir) {
    if (-not $dir) { return $false }
    $m = Read-MapManifest $dir
    if (-not $m) { return $false }
    foreach ($name in @('pmtiles_file', 'pmtiles_sha256', 'style_file', 'style_sha256', 'glyphs_dir')) {
        if (-not $m.$name) { return $false }
    }
    $check = {
        param([string]$rel, [string]$want)
        if (-not (Test-MapManifestPath $rel)) { return $false }
        $path = Join-Path $dir $rel
        $item = Get-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
        if (-not $item -or $item.PSIsContainer) { return $false }
        if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { return $false }
        $got = (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash.ToLowerInvariant()
        return ($got -eq "$want".ToLowerInvariant())
    }
    if (-not (& $check $m.pmtiles_file $m.pmtiles_sha256)) { return $false }
    if (-not (& $check $m.style_file $m.style_sha256)) { return $false }
    if ($m.glyphs) {
        foreach ($prop in $m.glyphs.PSObject.Properties) {
            if (-not (& $check (Join-Path $m.glyphs_dir $prop.Name) $prop.Value)) { return $false }
        }
    }
    return $true
}

# Compare-MapPackageVersion INSTALLED CANDIDATE prints newer, same or older: the manifest
# versions are compared by their numeric parts first (2026.12.16-z15 = 12.16.2026.15), then
# as text. A missing or unreadable manifest counts as the oldest possible version.
function ConvertTo-MapVersionParts([string]$version) {
    $nums = @()
    foreach ($n in [regex]::Matches("$version", '\d+')) {
        $v = $n.Value
        if ($v.Length -gt 18) { $v = $v.Substring(0, 18) }
        $nums += [long]$v
    }
    return , $nums
}

function Compare-MapPackageVersion([string]$installed, [string]$candidate) {
    $a = ConvertTo-MapVersionParts $installed
    $b = ConvertTo-MapVersionParts $candidate
    for ($i = 0; $i -lt [Math]::Max($a.Count, $b.Count); $i++) {
        $x = if ($i -lt $a.Count) { $a[$i] } else { 0 }
        $y = if ($i -lt $b.Count) { $b[$i] } else { 0 }
        if ($y -gt $x) { return 'newer' }
        if ($y -lt $x) { return 'older' }
    }
    if ("$candidate" -ne "$installed") {
        if ([string]::CompareOrdinal("$candidate", "$installed") -gt 0) { return 'newer' }
        return 'older'
    }
    return 'same'
}

# Get-MapPackageDecision DIR returns what an installer should do with the package at DIR:
#   none    no package folder was given or found
#   invalid DIR has no usable package (missing manifest or a hash mismatch)
#   skip    MapsDir already holds a valid package of the same or a newer version
#   install DIR is valid and newer than what MapsDir holds (or nothing valid is there)
# It reads only; the caller does the import.
function Get-MapPackageDecision {
    param([string]$Dir, [string]$MapsDir, [ref]$Reason)
    # $MapsDir is the parameter itself (case-insensitive); $Reason is the caller's [ref].
    $dir = $Dir
    $reason = $Reason
    $reason.Value = ''
    if (-not $dir) { $reason.Value = 'no map package folder was given or found'; return 'none' }
    if (-not (Test-MapPackage $dir)) {
        $reason.Value = "the map package in $dir is incomplete or does not match its manifest"
        return 'invalid'
    }
    $cand = (Read-MapManifest $dir).version
    if (Test-MapPackage $mapsDir) {
        $have = (Read-MapManifest $mapsDir).version
        $cmp = Compare-MapPackageVersion $have $cand
        if ($cmp -ne 'newer') {
            $reason.Value = "map package $have is already installed ($cmp as the package $cand in $dir)"
            return 'skip'
        }
        $reason.Value = "installed map package $have is older than $cand"
    } else {
        $reason.Value = "no valid map package installed yet (candidate $cand)"
    }
    return 'install'
}
