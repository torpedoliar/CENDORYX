# Assembles the Cendoryx-Deployment-0.4.0 package folder from the 0.4.0 build output.
# Copies (never moves) artifacts, fills the SHA-256 tables inside the documents from the real
# files, writes SHA256SUMS.txt per folder, and verifies every copied hash against its source.
#
#   pwsh -File deploy/assemble-deployment-package.ps1 -Source <0.4.0 build output> -Dest <deployment dir>
#   pwsh -File deploy/assemble-deployment-package.ps1 -Source <dir> -Dest <dir> -MapPackage <map package folder>
#
# Source layout expected (what build-signed-release.ps1 writes):
#   <Source>/cendoryx-<V>-linux-<arch>-<online|offline>.tar.gz
#   <Source>/cendoryx-server-<V>-x64.msi
#   <Source>/cendoryx-license-server-<V>-linux-<arch>-<online|offline>.tar.gz
#   <Source>/cendoryx-license-server-<V>-x64.msi
#   <Source>/bundle-cendoryx-<V>/            APK (and the files the signed manifest covers)
#   <Source>/bundle-cendoryx-license-server-<V>/
#   <Source>/manifests/cendoryx-<V>.manifest.json, ...-license-server-<V>.manifest.json
#   <Source>/release-cli.exe
#   <Source>/docker/                        optional OCI archives + build.log
#   <Source>/cendoryx-agent-<V>-x64.msi      optional Windows agent MSI
# Anything optional that is missing is skipped with a notice; nothing is invented.
# The map package (-MapPackage) is a folder with manifest.json; it is copied whole under
# 30-Peta-Indonesia/Peta-Indonesia/package/ and never into an MSI or tarball.
param(
    [Parameter(Mandatory = $true)][string]$Source,
    [Parameter(Mandatory = $true)][string]$Dest,
    [string]$Version = '0.4.0',
    [string]$DocsRoot = '',
    [string]$MapPackage = '',
    # Optional path to postgres-16-linux-amd64.tar.gz (default: <Source>/docker/postgres-16-linux-amd64.tar.gz).
    [string]$PostgresArchive = '',
    # Optional path to map-public-key.txt (public key only; default: <Source>/map-public-key.txt).
    [string]$MapPublicKeyFile = '',
    # Reuse an already assembled tree (docs and artifacts already copied) instead of copying again.
    [switch]$SkipCopy
)
$ErrorActionPreference = 'Stop'

$Source = (Resolve-Path -LiteralPath $Source).Path
if (-not $DocsRoot) { $DocsRoot = Join-Path $PSScriptRoot '..\docs\release\0.4.0' }
$DocsRoot = (Resolve-Path -LiteralPath $DocsRoot).Path
$script:copied = 0
$script:skipped = New-Object System.Collections.Generic.List[string]

function Sum([string]$path) { return (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash.ToLowerInvariant() }
function Notice([string]$m) { Write-Output "catatan: $m" }

# Copy-Verified copies one file and fails unless the destination hash equals the source hash.
function Copy-Verified([string]$src, [string]$dst) {
    if (-not (Test-Path -LiteralPath $src -PathType Leaf)) { throw "missing source file: $src" }
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $dst) | Out-Null
    Copy-Item -LiteralPath $src -Destination $dst -Force
    $a = Sum $src
    $b = Sum $dst
    if ($a -ne $b) { throw "hash mismatch after copy: $dst ($a != $b)" }
    $script:copied++
}

# Copy-TextLF copies a text/shell file normalized to LF line endings (UTF-8 without BOM)
# and verifies no CR byte remains in the destination file.
function Copy-TextLF([string]$src, [string]$dst) {
    if (-not (Test-Path -LiteralPath $src -PathType Leaf)) { throw "missing source file: $src" }
    $text = [IO.File]::ReadAllText($src, [Text.UTF8Encoding]::new($false))
    $lf = $text -replace "`r`n", "`n" -replace "`r", "`n"
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $dst) | Out-Null
    [IO.File]::WriteAllText($dst, $lf, [Text.UTF8Encoding]::new($false))
    if ([IO.File]::ReadAllBytes($dst) -contains 13) { throw "CR byte left in LF file: $dst" }
    $script:copied++
}

function Copy-Optional([string]$src, [string]$dst) {
    if (Test-Path -LiteralPath $src -PathType Leaf) { Copy-Verified $src $dst; return $true }
    $script:skipped.Add($src)
    return $false
}

# Copy-Tree copies every file under a source folder, keeping relative paths, each one verified.
function Copy-Tree([string]$srcDir, [string]$dstDir) {
    if (-not (Test-Path -LiteralPath $srcDir -PathType Container)) { $script:skipped.Add($srcDir); return 0 }
    $n = 0
    foreach ($f in Get-ChildItem -LiteralPath $srcDir -File -Recurse | Sort-Object FullName) {
        $rel = $f.FullName.Substring($srcDir.Length).TrimStart('\', '/')
        Copy-Verified $f.FullName (Join-Path $dstDir $rel)
        $n++
    }
    return $n
}

# Write-Sums writes a GNU-format SHA256SUMS.txt (LF, "<hash> *<name>") for the files under a folder.
function Write-Sums([string]$dir, [switch]$Recurse) {
    if (-not (Test-Path -LiteralPath $dir -PathType Container)) { return }
    $files = Get-ChildItem -LiteralPath $dir -File -Recurse:$Recurse |
        Where-Object { $_.Name -ne 'SHA256SUMS.txt' } | Sort-Object FullName
    $lines = foreach ($f in $files) {
        $rel = $f.FullName.Substring($dir.Length).TrimStart('\', '/') -replace '\\', '/'
        "$(Sum $f.FullName) *$rel"
    }
    $out = Join-Path $dir 'SHA256SUMS.txt'
    [IO.File]::WriteAllText($out, (($lines -join "`n") + "`n"), [Text.UTF8Encoding]::new($false))
    Write-Output "SHA256SUMS.txt: $(@($lines).Count) berkas di $(Rel $dir)"
}

function Rel([string]$path) { return $path.Substring($Dest.Length).TrimStart('\', '/') }
function ToUtf8([string]$path, [string]$text) {
    New-Item -ItemType Directory -Force -Path (Split-Path -Parent $path) | Out-Null
    [IO.File]::WriteAllText($path, ($text -replace "`r`n", "`n"), [Text.UTF8Encoding]::new($false))
}
function Get-Doc([string]$rel) {
    $p = Join-Path $DocsRoot $rel
    if (-not (Test-Path -LiteralPath $p -PathType Leaf)) { throw "documentation missing in DocsRoot: $rel" }
    return (Get-Content -Raw -LiteralPath $p)
}
# Set-CheckTable replaces the marker block in a document with a generated Markdown table.
# $files holds FileInfo objects: it must stay untyped, [string[]] would flatten them to names.
function Set-CheckTable([string]$docRel, $files) {
    $text = Get-Doc $docRel
    $rows = @('| Berkas | Ukuran (byte) | SHA-256 |', '|---|---|---|')
    foreach ($f in $files) {
        $rel = $f.FullName.Substring($Dest.Length).TrimStart('\', '/') -replace '\\', '/'
        $rows += "| ``$rel`` | $($f.Length) | ``$(Sum $f.FullName)`` |"
    }
    $table = $rows -join "`n"
    $pattern = '(?s)(<!-- CHECKSUM-TABLE:start -->\r?\n).*?(<!-- CHECKSUM-TABLE:end -->)'
    if ($text -match $pattern) {
        $text = [regex]::Replace($text, $pattern, { param($m) $m.Groups[1].Value + $table + "`n" + $m.Groups[2].Value })
    } else {
        Notice "no CHECKSUM-TABLE marker in $docRel; table appended"
        $text = $text.TrimEnd() + "`n`n" + $table + "`n"
    }
    ToUtf8 (Join-Path $Dest $docRel) $text
}

# Artifact files under a folder, without the generated checksum/summary files.
function Get-Artifacts([string]$dir) {
    if (-not (Test-Path -LiteralPath $dir -PathType Container)) { return @() }
    return @(Get-ChildItem -LiteralPath $dir -File -Recurse |
        Where-Object { $_.Name -notin 'SHA256SUMS.txt', 'RINGKASAN-ARTEFAK.md' } | Sort-Object FullName)
}

# Write-Summary writes the artifact table of 01-INSTALLER from the copied files.
function Write-Summary([string]$artRoot) {
    $files = Get-Artifacts $artRoot
    $lines = @(
        "# Cendoryx $Version - ringkasan artefak",
        '',
        'Dibuat perakit dari berkas yang benar-benar ada. SHA-256 lengkap juga ada di SHA256SUMS.txt tiap folder.',
        '',
        '| Berkas | Ukuran (byte) | SHA-256 |',
        '|---|---|---|'
    )
    foreach ($f in $files) {
        $rel = $f.FullName.Substring($artRoot.Length).TrimStart('\', '/') -replace '\\', '/'
        $lines += "| ``$rel`` | $($f.Length) | ``$(Sum $f.FullName)`` |"
    }
    ToUtf8 (Join-Path $artRoot 'RINGKASAN-ARTEFAK.md') ($lines -join "`n")
}

function Assert-PublicKeyFile([string]$path) {
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
        throw "missing required map-public-key.txt (public map key needed by docker-install-maps; pass -MapPublicKeyFile or place in <Source>/map-public-key.txt)"
    }
    $raw = [IO.File]::ReadAllText($path, [Text.UTF8Encoding]::new($false))
    if ($raw -match 'PRIVATE KEY|-----BEGIN ') {
        throw "map-public-key.txt rejected: appears to contain a private key or PEM block: $path"
    }
    $lines = @($raw -split "\r?\n" | ForEach-Object { $_.Trim() } | Where-Object { $_ -ne '' })
    if ($lines.Count -ne 1) {
        throw "map-public-key.txt rejected: expected a single '<key_id>:<base64>[,<key_id>:<base64>...]' line, found $($lines.Count): $path"
    }
    if ($lines[0] -notmatch '^([A-Za-z0-9._-]{1,64}):([A-Za-z0-9+/=]+)(,[A-Za-z0-9._-]{1,64}:[A-Za-z0-9+/=]+)*$') {
        throw "map-public-key.txt rejected: invalid '<key_id>:<base64>[,...]' format: $path"
    }
    foreach ($entry in $lines[0].Split(',')) {
        $sep = $entry.IndexOf(':')
        $keyId = $entry.Substring(0, $sep)
        $b64 = $entry.Substring($sep + 1)
        try { $bytes = [Convert]::FromBase64String($b64) } catch {
            throw "map-public-key.txt rejected: base64 payload is invalid for key '$keyId': $path"
        }
        if ($bytes.Length -ne 32) {
            throw "map-public-key.txt rejected: Ed25519 public key '$keyId' must decode to 32 bytes, got $($bytes.Length): $path"
        }
    }
}

function Assert-MapPackageSafe([string]$dir) {
    if (-not (Test-Path -LiteralPath (Join-Path $dir 'manifest.json') -PathType Leaf)) {
        throw "map package has no manifest.json: $dir"
    }
    foreach ($f in Get-ChildItem -LiteralPath $dir -File -Recurse) {
        if ($f.Name -match '^\.env(\..+)?$' -or $f.Name -match '\.(key|pem|p12|pfx)$' -or $f.Name -match '(?i)private') {
            throw "map package contains forbidden secret/env file: $($f.FullName)"
        }
        if ($f.Length -le 1MB -and $f.Extension -notin '.png', '.jpg', '.jpeg', '.webp', '.pbf', '.pmtiles', '.gz', '.zip') {
            $head = [IO.File]::ReadAllText($f.FullName, [Text.UTF8Encoding]::new($false))
            if ($head -match 'PRIVATE KEY|-----BEGIN [A-Z0-9 ]*PRIVATE') {
                throw "map package contains private key material: $($f.FullName)"
            }
        }
    }
}

$sentinel = Join-Path $Dest '.assembling'
if (-not $SkipCopy) {
    # Validate all required inputs BEFORE creating $Dest or copying any file.
    $docker = Join-Path $Source 'docker'
    $requiredDockerArchives = @(
        "cendoryx-docker-api-$Version-linux-amd64.tar.gz",
        "cendoryx-docker-web-$Version-linux-amd64.tar.gz",
        "cendoryx-docker-migrate-$Version-linux-amd64.tar.gz",
        "cendoryx-docker-license-server-$Version-linux-amd64.tar.gz",
        "cendoryx-docker-migrate-central-$Version-linux-amd64.tar.gz"
    )
    $missingDocker = @($requiredDockerArchives | Where-Object { -not (Test-Path -LiteralPath (Join-Path $docker $_) -PathType Leaf) })
    if ($missingDocker.Count -gt 0) {
        throw ("missing required Docker image archive(s) in {0}: {1}" -f $docker, ($missingDocker -join ', '))
    }
    $pgSrc = if ($PostgresArchive) { $PostgresArchive } else { Join-Path $docker 'postgres-16-linux-amd64.tar.gz' }
    if (-not (Test-Path -LiteralPath $pgSrc -PathType Leaf)) {
        throw "missing required postgres-16-linux-amd64.tar.gz (save with 'docker save postgres:16' without --platform; pass -PostgresArchive or place in <Source>/docker/)"
    }
    $mapKeySrc = if ($MapPublicKeyFile) { $MapPublicKeyFile } else { Join-Path $Source 'map-public-key.txt' }
    Assert-PublicKeyFile $mapKeySrc
    $map = ''
    if ($MapPackage) {
        $map = (Resolve-Path -LiteralPath $MapPackage).Path
        Assert-MapPackageSafe $map
    }

    $destExisted = Test-Path -LiteralPath $Dest
    if ($destExisted) {
        if (Test-Path -LiteralPath (Join-Path $Dest '01-INSTALLER')) {
            throw "destination already contains 01-INSTALLER; remove the assembled tree first: $Dest"
        }
        if (Test-Path -LiteralPath $sentinel) {
            throw "destination contains incomplete assembly marker (.assembling); remove it first: $Dest"
        }
    } else {
        New-Item -ItemType Directory -Force -Path $Dest | Out-Null
    }
    [IO.File]::WriteAllText($sentinel, "assembling`n", [Text.UTF8Encoding]::new($false))
    try {

    # --- 1. Documentation (the numbered tree), one copy at the top level -------------------
    $docCount = Copy-Tree $DocsRoot $Dest
    Write-Output "dokumen: $docCount berkas"

    # --- 2. Manifests and the release CLI --------------------------------------------------
    Copy-Optional (Join-Path $Source 'release-cli.exe') (Join-Path $Dest '50-Manifest/release-cli.exe') | Out-Null
    Copy-Optional (Join-Path $Source "manifests/cendoryx-$Version.manifest.json") (Join-Path $Dest "50-Manifest/cendoryx-$Version.manifest.json") | Out-Null
    Copy-Optional (Join-Path $Source "manifests/cendoryx-license-server-$Version.manifest.json") (Join-Path $Dest "50-Manifest/cendoryx-license-server-$Version.manifest.json") | Out-Null
    # release-signing.pub: the owner's public key file when present next to the build output.
    $pub = Get-ChildItem -LiteralPath $Source -File -Filter 'release-signing.pub' -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $pub) { $pub = Get-ChildItem -LiteralPath (Split-Path -Parent $Source) -File -Filter 'release-signing.pub' -ErrorAction SilentlyContinue | Select-Object -First 1 }
    if ($pub) { Copy-Verified $pub.FullName (Join-Path $Dest '50-Manifest/release-signing.pub') }
    else { $script:skipped.Add('release-signing.pub (copy it from the owner keys folder)') }

    # --- 3. Map package folder (whole folder, never into MSI/tarball) ----------------------
    if ($map) {
        $n = Copy-Tree $map (Join-Path $Dest '30-Peta-Indonesia/Peta-Indonesia/package')
        Write-Output "peta Indonesia: $n berkas"
        # The public key/package notes travel with it (public key + fingerprint only).
        Copy-Optional (Join-Path (Split-Path -Parent $map) 'Kunci-dan-Paket-Peta.md') (Join-Path $Dest '30-Peta-Indonesia/Kunci-dan-Paket-Peta.md') | Out-Null
    } else {
        Notice 'no -MapPackage: the map folder stays empty in this assembly (copy a real package later)'
        New-Item -ItemType Directory -Force -Path (Join-Path $Dest '30-Peta-Indonesia/Peta-Indonesia/package') | Out-Null
    }

    # --- 4. Installers under 01-INSTALLER --------------------------------------------------
    $art = Join-Path $Dest '01-INSTALLER'
    Copy-Optional (Join-Path $Source "cendoryx-server-$Version-x64.msi") (Join-Path $art "MDM-Server/Windows/cendoryx-server-$Version-x64.msi") | Out-Null
    foreach ($arch in 'amd64', 'arm64') {
        foreach ($kind in 'online', 'offline') {
            $name = "cendoryx-$Version-linux-$arch-$kind.tar.gz"
            Copy-Optional (Join-Path $Source $name) (Join-Path $art "MDM-Server/Linux/$name") | Out-Null
            $ls = "cendoryx-license-server-$Version-linux-$arch-$kind.tar.gz"
            Copy-Optional (Join-Path $Source $ls) (Join-Path $art "License-Server/Linux/$ls") | Out-Null
        }
    }
    Copy-Optional (Join-Path $Source "cendoryx-license-server-$Version-x64.msi") (Join-Path $art "License-Server/Windows/cendoryx-license-server-$Version-x64.msi") | Out-Null
    Copy-Optional (Join-Path $Source "cendoryx-agent-$Version-x64.msi") (Join-Path $art "Agent/Windows/cendoryx-agent-$Version-x64.msi") | Out-Null
    # Android APK: from the signed bundle, else a loose APK.
    $apk = Get-ChildItem -LiteralPath $Source -File -Filter "cendoryx-agent-$Version.apk" -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $apk) { $apk = Get-ChildItem -LiteralPath (Join-Path $Source "bundle-cendoryx-$Version") -File -Filter '*.apk' -ErrorAction SilentlyContinue | Select-Object -First 1 }
    if ($apk) { Copy-Verified $apk.FullName (Join-Path $art "Agent/Android/$($apk.Name)") }
    else { $script:skipped.Add('APK cendoryx-agent') }
    # Docker OCI archives (required set already validated before copying anything).
    foreach ($f in Get-ChildItem -LiteralPath $docker -File -Filter "*-$Version-*.tar.gz") {
        $destDir = if ($f.Name -like '*license-server*' -or $f.Name -like '*migrate-central*') { 'License-Server/Docker' } else { 'MDM-Server/Docker' }
        Copy-Verified $f.FullName (Join-Path $art "$destDir/$($f.Name)")
    }
    Copy-Optional (Join-Path $docker 'build.log') (Join-Path $art 'MDM-Server/Docker/build.log') | Out-Null
    # Minimal Docker offline runtime files (no build files, no private keys, no active .env).
    $mdmDocker = Join-Path $art 'MDM-Server/Docker'
    $lsDocker = Join-Path $art 'License-Server/Docker'
    foreach ($rel in 'compose.prod.yml', '.env.example', 'backup.sh', 'restore.sh', 'docker-update.sh', 'docker-install-maps.sh', 'lib/docker-common.sh', 'linux/map-package.sh', 'caddy/Caddyfile.example') {
        Copy-TextLF (Join-Path $PSScriptRoot $rel) (Join-Path $mdmDocker $rel)
    }
    foreach ($rel in 'docker-install-maps.ps1', 'windows/map-package.ps1') {
        Copy-Verified (Join-Path $PSScriptRoot $rel) (Join-Path $mdmDocker $rel)
    }
    foreach ($rel in 'compose.license-server.yml', '.env.license-server.example', 'backup-license-server.sh', 'restore-license-server.sh', 'docker-update-license-server.sh', 'lib/docker-common.sh') {
        Copy-TextLF (Join-Path $PSScriptRoot $rel) (Join-Path $lsDocker $rel)
    }
    # Required public map signing key and pinned PostgreSQL 16 archive (validated before copy).
    Copy-TextLF $mapKeySrc (Join-Path $mdmDocker 'map-public-key.txt')
    Copy-Verified $pgSrc (Join-Path $mdmDocker 'postgres-16-linux-amd64.tar.gz')
    Copy-Verified $pgSrc (Join-Path $lsDocker 'postgres-16-linux-amd64.tar.gz')
    Write-Summary $art
    Remove-Item -LiteralPath $sentinel -Force
    } catch {
        if (-not $destExisted -and (Test-Path -LiteralPath $Dest)) {
            Remove-Item -Recurse -Force -LiteralPath $Dest -ErrorAction SilentlyContinue
        }
        throw
    }
} else {
    if (Test-Path -LiteralPath $sentinel) {
        throw "cannot use -SkipCopy on an incomplete assembly (.assembling marker exists): $Dest"
    }
    if (-not (Test-Path -LiteralPath (Join-Path $Dest '01-INSTALLER') -PathType Container)) {
        throw "cannot use -SkipCopy: 01-INSTALLER not found in $Dest"
    }
    Notice '-SkipCopy: reusing the assembled tree'
}

# --- 5. Generated checksum tables inside the documents -----------------------------------
# Only for folders that exist: a table is never written for artifacts that are not there.
$manifestFiles = Get-Artifacts (Join-Path $Dest '50-Manifest')
if ($manifestFiles.Count -gt 0) {
    Set-CheckTable '80-Verifikasi/71-Memverifikasi-Paket.md' $manifestFiles
}

# --- 6. Per-folder SHA256SUMS.txt ---------------------------------------------------------
foreach ($d in '00-Panduan', '01-INSTALLER', '10-Instalasi-MDM', '20-License-Server', '30-Peta-Indonesia', '40-Update', '50-Manifest', '80-Verifikasi') {
    $full = Join-Path $Dest $d
    if (Test-Path -LiteralPath $full -PathType Container) { Write-Sums $full -Recurse }
}

Write-Output "disalin dan diverifikasi: $script:copied berkas"
if ($script:skipped.Count -gt 0) {
    Write-Output 'dilewati (tidak ada di sumber):'
    $script:skipped | Sort-Object -Unique | ForEach-Object { Write-Output "  - $_" }
}
