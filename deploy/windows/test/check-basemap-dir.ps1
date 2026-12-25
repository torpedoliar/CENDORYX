# Offline check for the persistent basemap directory (revisi pilot Task 5). No MSI build,
# no national map data, no services: it dot-sources setup.ps1 against a throw-away root,
# copies a synthetic package, and asserts archive/MSI isolation and persistence rules.
#
#   pwsh -NoProfile -File deploy/windows/test/check-basemap-dir.ps1
param([string]$RepoRoot = '')
$ErrorActionPreference = 'Stop'
if (-not $RepoRoot) { $RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot '..\..\..')).Path }
$windows = Join-Path $RepoRoot 'deploy\windows'
$linux = Join-Path $RepoRoot 'deploy\linux'
$script:fails = 0
function Check([string]$label, $actual, $expected) {
    if ("$actual" -eq "$expected") { Write-Output ('ok   {0} = {1}' -f $label, $actual) }
    else { Write-Output ('FAIL {0} = {1} (want {2})' -f $label, $actual, $expected); $script:fails++ }
}
# No ternary here: this file must parse in Windows PowerShell 5.1 too.
function CheckTrue([string]$label, [bool]$cond) { if ($cond) { Check $label 'yes' 'yes' } else { Check $label 'no' 'yes' } }

# ── 1. The MSI never ships the map package ───────────────────────────────────────────────
$wxs = Get-Content -Raw (Join-Path $windows 'cendoryx-server.wxs')
CheckTrue 'wxs has no pmtiles file' (-not ($wxs -match '(?i)\.pmtiles'))
CheckTrue 'wxs has no maps directory' (-not ($wxs -match '(?i)Directory Id="[^"]*Maps'))
CheckTrue 'wxs has no maps harvest' (-not ($wxs -match '(?i)HeatDirectory[^>]*maps'))

# ── 2. setup.ps1 places the package outside the data dir ────────────────────────────────
$setupText = Get-Content -Raw (Join-Path $windows 'setup.ps1')
$testRoot = Join-Path ([IO.Path]::GetTempPath()) ('cdx-maps-check-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
$env:CENDORYX_SETUP_TEST_ROOT = $testRoot
$script:Log = { param($m) }
function Log([string]$m) { }
function Fail([string]$m) { throw $m }
. (Join-Path $windows 'setup.ps1')
# The package helpers setup.ps1 loads from its own folder (search order, validity, version).
. (Join-Path $windows 'map-package.ps1')
# ACLs need administrator rights, so the real SecureMapsDir (like Restrict and SecureFiles
# in the other unelevated checks) is exercised structurally in section 8 below and stubbed
# here, where the functions run in the caller's own temp folder.
$realSecureMapsDir = ${function:SecureMapsDir}
function SecureMapsDir { }
# The service is not installed here; a real registered service from another run cannot be
# stopped without administrator rights, which would make every import fail closed. The
# service is stubbed as "not installed" for the happy paths, and the fail-closed behaviour
# is exercised explicitly in section 12 with a service that refuses to stop.
$script:servicePresent = $false
$script:serviceStops = $true
$script:serviceCalls = @()
function Get-Service { param([string]$Name, [switch]$ErrorAction) if ($script:servicePresent) { [pscustomobject]@{ Status = 'Running' } } }
function Stop-Service { param([string]$Name, [switch]$Force, [switch]$ErrorAction) $script:serviceCalls += 'stop'; if (-not $script:serviceStops) { throw 'service is locked' } }
function Start-Service { param([string]$Name) $script:serviceCalls += 'start' }

CheckTrue 'MapsDir is defined under Root' ($script:MapsDir -eq (Join-Path $Root 'maps'))
CheckTrue 'MapsDir is outside DataDir' (-not $script:MapsDir.StartsWith($script:DataDir + [IO.Path]::DirectorySeparatorChar))
CheckTrue 'MapsDir is outside PgData' (-not $script:MapsDir.StartsWith($script:PgData + [IO.Path]::DirectorySeparatorChar))

# ── 3. A backup of the data dir never contains the maps ────────────────────────────────
New-Item -ItemType Directory -Force -Path $script:DataDir, $script:MapsDir | Out-Null
Set-Content -Path (Join-Path $script:DataDir 'setup-code.txt') -Value 'x' -NoNewline
Set-Content -Path (Join-Path $script:MapsDir 'basemap.pmtiles') -Value 'tiles' -NoNewline
$zip = Join-Path $testRoot 'data.zip'
CompressDataDir $zip
Add-Type -AssemblyName System.IO.Compression.FileSystem
$entries = [IO.Compression.ZipFile]::OpenRead($zip).Entries | ForEach-Object { $_.FullName }
CheckTrue 'data.zip contains the data dir file' ([bool]($entries -match 'setup-code'))
CheckTrue 'data.zip contains no maps entry' (-not [bool]($entries -match '(?i)mapps|basemap\.pmtiles'))

# ── 4. Local import verifies the manifest before copying ───────────────────────────────
$pkg = Join-Path $testRoot 'package'
New-Item -ItemType Directory -Force -Path $pkg, (Join-Path $pkg 'glyphs\Noto Sans Regular') | Out-Null
Set-Content -NoNewline -Path (Join-Path $pkg 'basemap.pmtiles') -Value 'synthetic-tiles'
Set-Content -NoNewline -Path (Join-Path $pkg 'style.json') -Value '{"version":8}'
Set-Content -NoNewline -Path (Join-Path $pkg 'glyphs\Noto Sans Regular\0-255.pbf') -Value 'glyph'
function Sha([string]$path) { (Get-FileHash -Algorithm SHA256 -Path $path).Hash.ToLowerInvariant() }
$manifest = [ordered]@{
    format_version = 1; id = 'test'; version = '1.0.0'
    attribution = 'x'; license = 'ODbL-1.0'; min_zoom = 0; max_zoom = 14; has_buildings = $false
    pmtiles_file = 'basemap.pmtiles'; pmtiles_sha256 = (Sha (Join-Path $pkg 'basemap.pmtiles'))
    style_file = 'style.json'; style_sha256 = (Sha (Join-Path $pkg 'style.json'))
    glyphs_dir = 'glyphs'
    glyphs = @{ 'Noto Sans Regular/0-255.pbf' = (Sha (Join-Path $pkg 'glyphs\Noto Sans Regular\0-255.pbf')) }
    signature = 'not-checked-by-the-installer'
}
$manifest | ConvertTo-Json -Depth 5 | Set-Content -Path (Join-Path $pkg 'manifest.json')
ImportBasemap $pkg
CheckTrue 'import copies the verified package' (Test-Path (Join-Path $script:MapsDir 'basemap.pmtiles'))
CheckTrue 'import copies the manifest' (Test-Path (Join-Path $script:MapsDir 'manifest.json'))

# A tampered asset is refused and nothing is copied over the good package.
Set-Content -NoNewline -Path (Join-Path $pkg 'basemap.pmtiles') -Value 'tampered'
$refused = $false
try { ImportBasemap $pkg } catch { $refused = $true }
CheckTrue 'import refuses a package whose hash does not match' $refused
CheckTrue 'refused import leaves the installed package intact' ((Get-Content -Raw (Join-Path $script:MapsDir 'basemap.pmtiles')) -eq 'synthetic-tiles')

# ── 5. The conf carries CENDORYX_MAP_DIR, including on upgrade ─────────────────────────
Set-Content -Path $Conf -Value "CENDORYX_DATA_DIR=$script:DataDir`r`n"
SetMapConf
$confText = Get-Content -Raw $Conf
CheckTrue 'conf carries CENDORYX_MAP_DIR' ([bool]([regex]::IsMatch($confText, '(?m)^CENDORYX_MAP_DIR=' + [regex]::Escape($script:MapsDir) + '?$')))
# Running again must not duplicate the line (upgrade reuses an existing conf).
SetMapConf
$count = ([regex]::Matches((Get-Content -Raw $Conf), '(?m)^CENDORYX_MAP_DIR=')).Count
Check 'conf has exactly one CENDORYX_MAP_DIR line after a second upgrade' $count 1

# ── 6. Non-purge uninstall keeps the maps; purge removes them ──────────────────────────
# DoUninstall needs services, so the persistence rule is asserted structurally: the maps
# directory lives under $Root, and only the purge branch removes $Root.
CheckTrue 'maps dir lives under the kept Root' ($script:MapsDir.StartsWith($Root + [IO.Path]::DirectorySeparatorChar))
$uninstall = ($setupText -split 'function DoUninstall')[1]
$purgeOnly = ($uninstall -split "if \(\`$Purge\)")[1]
CheckTrue 'DoUninstall removes Root only in the purge branch' ($purgeOnly -match 'Remove-Item -Recurse -Force \$Root')
CheckTrue 'the kept branch names the maps dir as kept' ($uninstall -match '(?i)maps')

# ── 7. install.sh: maps outside the data dir and outside the backup tarball ────────────
$sh = Get-Content -Raw (Join-Path $linux 'install.sh')
CheckTrue 'install.sh defines MAP_DIR sibling to DATA_DIR' ($sh -match 'MAP_DIR="\$\{MAP_DIR:-')
CheckTrue 'install.sh writes CENDORYX_MAP_DIR into the conf' ($sh -match 'CENDORYX_MAP_DIR=')
CheckTrue 'install.sh backup tars only DATA_DIR' ($sh -match 'tar -C "\$DATA_DIR"[^\r\n]*-czf[^\r\n]*data\.tar\.gz')
CheckTrue 'install.sh backup does not add MAP_DIR to the tarball' (-not ($sh -match 'tar[^\r\n]*MAP_DIR'))
# bash -n is a parse check: the script must stay valid shell.
$bash = Get-Command bash -ErrorAction SilentlyContinue
if ($bash) {
    & $bash.Source -n (Join-Path $linux 'install.sh') 2>&1 | Out-Null
    Check 'bash -n install.sh' $LASTEXITCODE 0
} else {
    Write-Output 'skip bash -n (bash not available)'
}


# ── 8. The Cendoryx service can read MapsDir (read-only, inheritable) ──────────────────
# Root's grant to the service account is not inheritable, so MapsDir needs its own ACE or
# the server cannot open the package at all.
$setupText2 = Get-Content -Raw (Join-Path $windows 'setup.ps1')
CheckTrue 'setup has a SecureMapsDir function' ($setupText2 -match 'function SecureMapsDir')
$secureBody = [regex]::Match($setupText2, '(?s)function SecureMapsDir.*?^\}', 'Multiline').Value
CheckTrue 'the maps dir grant is read-only, never Modify' ($secureBody -match "RX'")
CheckTrue 'the maps dir grant is inheritable over the package tree' ($secureBody -match '\(OI\)\(CI\)')
CheckTrue 'the maps dir grant names the service account' ($secureBody -match 'ServiceAccount')
CheckTrue 'the service is granted read on MapsDir during Install (before Start-Service)' `
    ([bool]([regex]::Match($setupText2, '(?s)function DoInstall.*?SecureMapsDir.*?Start-Service \$Service').Success))

# ── 9. Import copies only the manifest and the assets it names, and refuses links ─────
$pkg2 = Join-Path $testRoot 'package2'
New-Item -ItemType Directory -Force -Path $pkg2, (Join-Path $pkg2 'glyphs\Noto Sans Regular'), (Join-Path $pkg2 'extras') | Out-Null
Set-Content -NoNewline -Path (Join-Path $pkg2 'basemap.pmtiles') -Value 'v2-tiles'
Set-Content -NoNewline -Path (Join-Path $pkg2 'style.json') -Value '{"version":8}'
Set-Content -NoNewline -Path (Join-Path $pkg2 'glyphs\Noto Sans Regular\0-255.pbf') -Value 'glyph'
Set-Content -NoNewline -Path (Join-Path $pkg2 'extras\notes.txt') -Value 'unrelated'
$m2 = [ordered]@{
    format_version = 1; id = 'test2'; version = '2.0.0'
    attribution = 'x'; license = 'ODbL-1.0'; min_zoom = 0; max_zoom = 14; has_buildings = $false
    pmtiles_file = 'basemap.pmtiles'; pmtiles_sha256 = (Sha (Join-Path $pkg2 'basemap.pmtiles'))
    style_file = 'style.json'; style_sha256 = (Sha (Join-Path $pkg2 'style.json'))
    glyphs_dir = 'glyphs'
    glyphs = @{ 'Noto Sans Regular/0-255.pbf' = (Sha (Join-Path $pkg2 'glyphs\Noto Sans Regular\0-255.pbf')) }
    signature = 'x'
}
$m2 | ConvertTo-Json -Depth 5 | Set-Content -Path (Join-Path $pkg2 'manifest.json')
ImportBasemap $pkg2
CheckTrue 'import installs the new version' ((Get-Content -Raw (Join-Path $script:MapsDir 'basemap.pmtiles')) -eq 'v2-tiles')
CheckTrue 'import copies the manifest' (Test-Path (Join-Path $script:MapsDir 'manifest.json'))
CheckTrue 'import does not copy unlisted files' (-not (Test-Path (Join-Path $script:MapsDir 'extras\notes.txt')))
CheckTrue 'import does not copy the extras folder' (-not (Test-Path (Join-Path $script:MapsDir 'extras')))

# A reparse point (symlink/junction) anywhere in the package is refused.
$linkOk = $false
try {
    New-Item -ItemType SymbolicLink -Path (Join-Path $pkg2 'linked.pmtiles') -Target (Join-Path $pkg2 'basemap.pmtiles') -ErrorAction Stop | Out-Null
    $linkOk = $true
} catch { }
if ($linkOk) {
    $m2.pmtiles_file = 'linked.pmtiles'
    $m2 | ConvertTo-Json -Depth 5 | Set-Content -Path (Join-Path $pkg2 'manifest.json')
    $refusedLink = $false
    try { ImportBasemap $pkg2 } catch { $refusedLink = $true }
    CheckTrue 'import refuses a reparse-point asset' $refusedLink
    $m2.pmtiles_file = 'basemap.pmtiles'
} else {
    Write-Output 'skip reparse-point fixture (symlink creation not permitted)'
}
CheckTrue 'setup.ps1 checks for reparse points' ($setupText2 -match '(?i)ReparsePoint')

# glyphs_dir is validated like any other manifest path.
foreach ($evil in @('..\..\Windows', '/etc', 'C:\Windows', '')) {
    $m2.glyphs_dir = $evil
    $m2 | ConvertTo-Json -Depth 5 | Set-Content -Path (Join-Path $pkg2 'manifest.json')
    $refusedDir = $false
    try { ImportBasemap $pkg2 } catch { $refusedDir = $true }
    CheckTrue ("import refuses glyphs_dir '" + $evil + "'") $refusedDir
}

# ── 10. The service is stopped for the swap and restarted afterwards ──────────────────
$importBody = [regex]::Match($setupText2, '(?s)function ImportBasemap.*?\r?\n\}', 'Multiline').Value
CheckTrue 'import stops the Cendoryx service before the swap' ($importBody -match 'Stop-Service')
CheckTrue 'import starts it again after the swap' ($importBody -match 'Start-Service')
CheckTrue 'the swap happens while the service is stopped' `
    ($importBody.IndexOf('Stop-Service') -lt $importBody.IndexOf('Move-Item -LiteralPath $stage'))
CheckTrue 'the staged copy is verified before the swap' `
    ([bool]([regex]::Match($importBody, '(?s)Copy-Item.*?(AssertPackageHashes|Get-FileHash).*?Move-Item').Success))

# ── 11. install.sh: approved location, backup exclusion, upgrade, purge ──────────────
$sh2 = Get-Content -Raw (Join-Path $linux 'install.sh')
CheckTrue 'MAP_DIR defaults to the documented /var/lib/cendoryx/maps' `
    ($sh2 -match 'MAP_DIR="\$\{MAP_DIR:-\$DATA_DIR/maps\}"')
CheckTrue 'backup excludes ./maps from the data tarball' ($sh2 -match '--exclude=\./maps')
$restoreBody = [regex]::Match($sh2, '(?s)do_restore\(\).*?\n\}', 'Multiline').Value
CheckTrue 'restore keeps the maps dir' ($restoreBody -match '! -name maps')
$upgradeBody = [regex]::Match($sh2, '(?s)do_upgrade\(\).*?\n\}', 'Multiline').Value
CheckTrue 'upgrade ensures the maps dir and writes the conf unconditionally' `
    ($upgradeBody -match 'ensure_map_dir' -and $upgradeBody -match 'sync_bootstrap')
$uninstallBody = [regex]::Match($sh2, '(?s)do_uninstall\(\).*?\n\}', 'Multiline').Value
CheckTrue 'purge removes the maps dir together with DATA_DIR (MAP_DIR lives inside it)' `
    ($uninstallBody -match 'rm -rf "\$DATA_DIR"' -and $sh2 -match 'MAP_DIR="\$\{MAP_DIR:-\$DATA_DIR/maps\}"')


# ── 12. ACL is applied before the service starts, and a failed stop fails the import ──
# The service must never start against a package it cannot read: SecureMapsDir has to run
# after the swap and before the Start-Service in ImportBasemap's finally block.
$importBody2 = [regex]::Match($setupText2, '(?s)function ImportBasemap.*?\r?\n\}', 'Multiline').Value
$moveAt = $importBody2.IndexOf('Move-Item -LiteralPath $stage')
$aclAt = $importBody2.IndexOf('SecureMapsDir', $moveAt)
$startAt = $importBody2.IndexOf('Start-Service', $moveAt)
CheckTrue 'the swap precedes the ACL step' ($moveAt -lt $aclAt)
CheckTrue 'the ACL step precedes the restart' ($aclAt -lt $startAt)

# A service that cannot be stopped must abort the import instead of swapping under it.
CheckTrue 'a failed stop aborts the import' `
    (($importBody2 -match 'cannot stop') -and -not ($importBody2 -match 'could not stop[^\r\n]*continuing'))
CheckTrue 'the failure path only cleans staging, never MapsDir' `
    ([bool]([regex]::Match($importBody2, '(?s)finally \{.*?Remove-Item[^\r\n]*\$stage').Success) -and
     -not [bool]([regex]::Match($importBody2, '(?s)finally \{.*?Remove-Item[^\r\n]*\$MapsDir').Success))

# Install and upgrade create + secure the maps dir before starting the service.
CheckTrue 'DoInstall secures MapsDir before Start-Service' `
    ([bool]([regex]::Match($setupText2, '(?s)function DoInstall.*?SecureMapsDir.*?Start-Service \$Service').Success))
CheckTrue 'the install-basemap mode secures MapsDir after the import' `
    ([bool]([regex]::Match($setupText2, "(?s)'install-basemap' \{.*?ImportBasemap.*?SecureMapsDir").Success))


# ── 13. A service that refuses to stop fails the import and leaves MapsDir untouched ──
# Restore a valid manifest: the glyphs_dir loop above left the last one hostile.
$m2.glyphs_dir = 'glyphs'
$m2 | ConvertTo-Json -Depth 5 | Set-Content -Path (Join-Path $pkg2 'manifest.json')
$beforeTiles = Get-Content -Raw (Join-Path $script:MapsDir 'basemap.pmtiles')
$script:servicePresent = $true
$script:serviceStops = $false
$script:serviceCalls = @()
$aborted = $false
try { ImportBasemap $pkg2 } catch { $aborted = ($_.Exception.Message -match 'cannot stop') }
CheckTrue 'an unstoppable service aborts the import' $aborted
CheckTrue 'the aborted import never started the service' (-not ($script:serviceCalls -contains 'start'))
CheckTrue 'the aborted import left MapsDir untouched' ((Get-Content -Raw (Join-Path $script:MapsDir 'basemap.pmtiles')) -eq $beforeTiles)
$leftover = @(Get-ChildItem -Path $Root -Filter 'maps.new-*' -Directory -ErrorAction SilentlyContinue)
Check 'the aborted import left no staging folder' $leftover.Count 0
$script:servicePresent = $false

$savedMaps = $script:MapsDir; $savedConf = $Conf

# ── 14. Automatic install (item 283): auto-detect, explicit MAPSOURCE, missing/broken
#        package, already installed, newer package, key handling ──────────────────────
$root2 = Join-Path $testRoot 'auto'
$maps2 = Join-Path $root2 'maps'
$env:CENDORYX_SETUP_TEST_ROOT = $root2
$script:MapsDir = Join-Path $root2 'maps'
$conf2 = Join-Path $root2 'cendoryx.conf'
$script:MapSearchDir = ''
$script:MapPublicKey = 'm1:Tlh1X4apm+hy9sdkJMGy/hcYNf0DSaWGqCYcb3oFquA='
New-Item -ItemType Directory -Force -Path $root2 | Out-Null

# A small synthetic package with a chosen version, written under a root as a real package.
function MakePkg([string]$dir, [string]$version, [string]$tiles) {
    New-Item -ItemType Directory -Force -Path $dir, (Join-Path $dir 'glyphs\Noto Sans Regular') | Out-Null
    Set-Content -NoNewline -Path (Join-Path $dir 'basemap.pmtiles') -Value $tiles
    Set-Content -NoNewline -Path (Join-Path $dir 'style.json') -Value '{"version":8}'
    Set-Content -NoNewline -Path (Join-Path $dir 'glyphs\Noto Sans Regular\0-255.pbf') -Value 'glyph'
    $mm = [ordered]@{
        format_version = 1; id = 't'; version = $version
        attribution = 'x'; license = 'ODbL-1.0'; min_zoom = 0; max_zoom = 14; has_buildings = $false
        pmtiles_file = 'basemap.pmtiles'; pmtiles_sha256 = (Sha (Join-Path $dir 'basemap.pmtiles'))
        style_file = 'style.json'; style_sha256 = (Sha (Join-Path $dir 'style.json'))
        glyphs_dir = 'glyphs'
        glyphs = @{ 'Noto Sans Regular/0-255.pbf' = (Sha (Join-Path $dir 'glyphs\Noto Sans Regular\0-255.pbf')) }
        signature = 'x'
    }
    $mm | ConvertTo-Json -Depth 5 | Set-Content -Path (Join-Path $dir 'manifest.json')
}

# 14.1 Auto-detect: <root>\Peta-Indonesia\package is found and installed, and the key is
# written once (a later run never replaces the owner's value).
$srcRoot = Join-Path $testRoot 'media'
MakePkg (Join-Path $srcRoot 'Peta-Indonesia\package') '2026.12.16-z15' 'auto-tiles'
$script:MapSearchDir = $srcRoot
Set-Content -Path $conf2 -Value "CENDORYX_DATA_DIR=$root2`r`n"
$Conf = $conf2
InstallBasemapIfNeeded ''
CheckTrue 'auto-detect installs Peta-Indonesia\package' (Test-MapPackage $maps2)
Check 'auto-detect installed the right package' (Get-Content -Raw (Join-Path $maps2 'basemap.pmtiles')) 'auto-tiles'
CheckTrue 'the map signing key is written to the conf' ([bool](Select-String -Path $conf2 -Pattern ('^CENDORYX_MAP_PUBLIC_KEY=' + [regex]::Escape($script:MapPublicKey) + '$') -Quiet))
# Already installed: the same (or an older) package is skipped, the maps are untouched.
Set-Content -Path (Join-Path $srcRoot 'Peta-Indonesia\package\basemap.pmtiles') -Value 'auto-tiles' -NoNewline
$logBefore = @(Get-Content $LogFile -ErrorAction SilentlyContinue).Count
InstallBasemapIfNeeded ''
CheckTrue 'a package already installed is skipped (maps unchanged)' ((Get-Content -Raw (Join-Path $maps2 'basemap.pmtiles')) -eq 'auto-tiles')

# 14.2 Explicit MAPSOURCE wins over auto-detect, and a newer package updates the maps.
$explicit = Join-Path $testRoot 'explicit\package'
MakePkg $explicit '2026.12.17-z15' 'explicit-newer-tiles'
InstallBasemapIfNeeded $explicit
Check 'an explicit MAPSOURCE newer than the installed package updates the maps' (Get-Content -Raw (Join-Path $maps2 'basemap.pmtiles')) 'explicit-newer-tiles'
# An older explicit package is skipped.
MakePkg (Join-Path $testRoot 'older\package') '2026.12.15-z15' 'older-tiles'
InstallBasemapIfNeeded (Join-Path $testRoot 'older\package')
Check 'an older package does not replace a newer installed one' (Get-Content -Raw (Join-Path $maps2 'basemap.pmtiles')) 'explicit-newer-tiles'

# 14.3 The owner's key is never replaced.
[IO.File]::WriteAllText($conf2, ((Get-Content -Raw $conf2) -replace '(?m)^CENDORYX_MAP_PUBLIC_KEY=.*$', 'CENDORYX_MAP_PUBLIC_KEY=m9:ownerownerdownown'))
SetMapKeyConf
Check 'an existing CENDORYX_MAP_PUBLIC_KEY is not overwritten' (@(Select-String -Path $conf2 -Pattern '^CENDORYX_MAP_PUBLIC_KEY=').Line) 'CENDORYX_MAP_PUBLIC_KEY=m9:ownerownerdownown'

# 14.4 Missing package and broken package never fail the install.
$before = Get-Content -Raw (Join-Path $maps2 'basemap.pmtiles')
$script:MapSearchDir = Join-Path $testRoot 'nothing-here'
$threw = $false
try { InstallBasemapIfNeeded '' } catch { $threw = $true }
CheckTrue 'a missing package does not throw' (-not $threw)
Check 'a missing package leaves the maps as they are' (Get-Content -Raw (Join-Path $maps2 'basemap.pmtiles')) $before
$broken = Join-Path $testRoot 'broken\package'
MakePkg $broken '2027.01.01-z15' 'broken-tiles'
# One byte changed after the manifest was written: the hash check must reject it.
Set-Content -NoNewline -Path (Join-Path $broken 'basemap.pmtiles') -Value 'broken-tileZ'
$threw = $false
try { InstallBasemapIfNeeded $broken } catch { $threw = $true }
CheckTrue 'a package broken by one byte does not throw' (-not $threw)
Check 'a broken package is not installed' (Get-Content -Raw (Join-Path $maps2 'basemap.pmtiles')) $before
CheckTrue 'the broken package is reported in setup.log' ([bool](Select-String -Path $LogFile -Pattern 'warning: .*map package' -Quiet))

# 14.5 A package that is valid but not signed cannot be distinguished here (the signature is
# checked by the server); that a package folder never supplies the trusted key is structural:
$setupText3 = Get-Content -Raw (Join-Path $windows 'setup.ps1')
CheckTrue 'the map key is a constant, never read from the package folder' `
    (($setupText3 -match '(?m)^\$MapPublicKey\s*=') -and -not ($setupText3 -match 'MapPublicKey\s*=\s*.*(source|package|MapSource|BasemapPath)'))
$cmdText = Get-Content -Raw (Join-Path $windows 'Pasang-Peta.cmd')
CheckTrue 'Pasang-Peta.cmd runs the helper that elevates' ($cmdText -match 'Pasang-Peta\.ps1')
$helperText = Get-Content -Raw (Join-Path $windows 'Pasang-Peta.ps1')
CheckTrue 'Pasang-Peta.ps1 asks for admin rights itself' ($helperText -match 'RunAs')
CheckTrue 'Pasang-Peta.ps1 calls setup.ps1 -Mode install-basemap' ($helperText -match 'install-basemap')
CheckTrue 'Pasang-Peta.ps1 opens a folder picker without a path' ($helperText -match 'FolderBrowserDialog')
# Run unelevated it relaunches itself: it must wait and pass the elevated exit code on. The
# stand-in Start-Process keeps UAC out of it; an elevated test run never takes this branch.
$me = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if ($me.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { Write-Output 'skip  Pasang-Peta.ps1 elevation exit code (elevated run)' }
else {
    $seen = @{}   # filled from inside Pasang-Peta.ps1, where $script: means that script
    function Start-Process { param($FilePath, $Verb, $ArgumentList, [switch]$Wait, [switch]$PassThru)
        $seen.elevation = "$Verb wait=$Wait passthru=$PassThru"; [pscustomobject]@{ ExitCode = 7 } }
    & (Join-Path $windows 'Pasang-Peta.ps1') -Path 'D:\Peta\package' | Out-Null
    CheckTrue 'Pasang-Peta.ps1 waits for the elevated run' ($seen.elevation -eq 'RunAs wait=True passthru=True')
    CheckTrue 'Pasang-Peta.ps1 returns the elevated exit code' ($LASTEXITCODE -eq 7)
    # What the elevated PowerShell really receives: the same argument list, real quoting,
    # with a script that writes -Path down in place of Pasang-Peta.ps1.
    $echoDir = Join-Path ([IO.Path]::GetTempPath()) ('cdx-arg-' + [guid]::NewGuid().ToString('N').Substring(0, 8))
    New-Item -ItemType Directory -Path $echoDir | Out-Null
    Set-Content (Join-Path $echoDir 'echo.ps1') 'param([string]$Path) [IO.File]::WriteAllText("$PSScriptRoot\got.txt", $Path)'
    function Start-Process { param($FilePath, $Verb, $ArgumentList, [switch]$Wait, [switch]$PassThru)
        $seen.args = $ArgumentList; [pscustomobject]@{ ExitCode = 0 } }
    # A quote at the end is what "D:\...\package\" typed in cmd turns into.
    foreach ($case in @(@('D:\My Peta\package\', 'D:\My Peta\package\'), @('D:\My Peta\package"', 'D:\My Peta\package\'), @('D:\', 'D:\'))) {
        & (Join-Path $windows 'Pasang-Peta.ps1') -Path $case[0] | Out-Null
        $relaunch = @($seen.args)
        $relaunch[[array]::IndexOf($relaunch, '-File') + 1] = "`"$echoDir\echo.ps1`""
        Microsoft.PowerShell.Management\Start-Process -FilePath 'powershell.exe' -ArgumentList $relaunch -Wait -WindowStyle Hidden
        $got = [IO.File]::ReadAllText("$echoDir\got.txt")
        CheckTrue "Pasang-Peta.ps1 passes $($case[0]) on to the elevated run (got $got)" ($got -eq $case[1])
        Remove-Item "$echoDir\got.txt"
    }
    Remove-Item -Recurse -Force $echoDir
    function Start-Process { throw 'The operation was canceled by the user.' }
    $said = & (Join-Path $windows 'Pasang-Peta.ps1') -Path 'D:\Peta\package' *>&1 | Out-String
    CheckTrue 'Pasang-Peta.ps1 explains a cancelled UAC prompt' ($LASTEXITCODE -eq 1 -and $said -match 'Peta belum dipasang' -and $said -match 'UAC')
    Remove-Item function:Start-Process
}

# 14.6 MSI: MAPSOURCE is public and reaches setup.ps1.
$wxs2 = Get-Content -Raw (Join-Path $windows 'cendoryx-server.wxs')
CheckTrue 'wxs declares MAPSOURCE as a Secure property' ([bool]([regex]::Match($wxs2, '<Property Id="MAPSOURCE" Secure="yes"').Success))
CheckTrue 'wxs passes MAPSOURCE to setup.ps1' ($wxs2 -match '\[MAPSOURCE\]')
CheckTrue 'wxs passes the MSI source dir for auto-detection' ($wxs2 -match '-MapSearchDir &quot;\[SourceDir\]\.&quot;')
CheckTrue 'wxs still ships no map data' (-not ($wxs2 -match '(?i)\.pmtiles'))

# 14.7 New install order: the maps ACL must not name NT SERVICE\Cendoryx before the service
# exists (icacls fails with 1332 and the whole install rolled back), and an icacls failure
# is a warning, never an exception. icacls is stubbed; nothing touches the real ACLs.
$script:iclCalls = @()
$script:svcKnown = $false
function ServiceAccountResolves { return $script:svcKnown }
function Exec([string]$file, [string[]]$arguments) { $script:iclCalls += ,($arguments -join ' '); if ($script:iclFail) { throw 'icacls failed (1332)' } }
$script:iclFail = $false
New-Item -ItemType Directory -Force -Path $script:MapsDir | Out-Null
& $realSecureMapsDir
CheckTrue 'new install: no service yet -> one icacls call' ($script:iclCalls.Count -eq 1)
CheckTrue 'new install: maps ACL does not name the unregistered service' (-not ($script:iclCalls[0] -match 'NT SERVICE'))
CheckTrue 'new install: SYSTEM and Administrators still get the maps dir' ($script:iclCalls[0] -match 'S-1-5-18' -and $script:iclCalls[0] -match 'S-1-5-32-544')
$script:iclCalls = @(); $script:svcKnown = $true
& $realSecureMapsDir
CheckTrue 'update / after registration: service gets read-only inheritable access' ($script:iclCalls[0] -match 'NT SERVICE\\Cendoryx:\(OI\)\(CI\)RX')
$script:iclFail = $true; $threw = $false
try { & $realSecureMapsDir } catch { $threw = $true }
CheckTrue 'a failing icacls on the maps dir is not fatal' (-not $threw)
CheckTrue 'DoInstall secures the maps dir again after EnsureService' ([bool]([regex]::Match($setupText2, '(?s)function DoInstall.*?EnsureService\s+SecureMapsDir\s+SecureFiles').Success))

$script:MapsDir = $savedMaps; $Conf = $savedConf
Remove-Item -Recurse -Force $testRoot -ErrorAction SilentlyContinue
Write-Output ''
if ($script:fails -gt 0) { Write-Output ("basemap dir check: {0} failure(s)" -f $script:fails); exit 1 }
Write-Output 'basemap dir check: all checks passed'
