# Cek-Peta.ps1
# Skrip diagnosis READ-ONLY untuk paket peta Indonesia MDM Cendoryx (Windows Server, PowerShell 5.1+).
# Tidak mengubah berkas, konfigurasi, ACL, layanan, registry, atau database; hanya menulis laporan
# ke C:\Cendoryx-Cek-Peta.txt (atau -OutputPath) tanpa mencetak rahasia/kunci penuh.
#
# Cara pakai (PowerShell sebagai Administrator):
#   Set-ExecutionPolicy -Scope Process Bypass
#   .\Cek-Peta.ps1
#
# Parameter pengujian (opsional, untuk folder tiruan tanpa menyentuh instalasi produksi):
#   .\Cek-Peta.ps1 -DataRoot C:\Temp\mock-data -InstallDir C:\Temp\mock-app -ServiceName MockCendoryx -OutputPath C:\Temp\laporan.txt
[CmdletBinding()]
param(
    [string]$DataRoot = '',
    [string]$InstallDir = 'C:\Program Files\Cendoryx',
    [string]$ServiceName = 'Cendoryx',
    [string]$OutputPath = 'C:\Cendoryx-Cek-Peta.txt',
    [string]$TempDir = '',
    [switch]$SkipDefender
)

$ErrorActionPreference = 'Continue'

if (-not $DataRoot) {
    $progData = if ($env:ProgramData) { $env:ProgramData } else { 'C:\ProgramData' }
    $DataRoot = Join-Path $progData 'Cendoryx'
}
if (-not $TempDir) {
    $winDir = if ($env:windir) { $env:windir } else { 'C:\Windows' }
    $TempDir = Join-Path $winDir 'Temp'
}

$lines = New-Object System.Collections.Generic.List[string]
function Add-Line([string]$text = '') {
    $lines.Add($text)
}
function Add-Section([string]$title) {
    Add-Line ''
    Add-Line ('=' * 72)
    Add-Line $title
    Add-Line ('=' * 72)
}

function Format-Bytes([long]$bytes) {
    if ($bytes -ge 1GB) { return ('{0:N2} GB ({1:N0} byte)' -f ($bytes / 1GB), $bytes) }
    if ($bytes -ge 1MB) { return ('{0:N2} MB ({1:N0} byte)' -f ($bytes / 1MB), $bytes) }
    if ($bytes -ge 1KB) { return ('{0:N2} KB ({1:N0} byte)' -f ($bytes / 1KB), $bytes) }
    return ('{0:N0} byte' -f $bytes)
}

function Test-PathSafe([string]$path) {
    if (-not $path) { return $false }
    try { return (Test-Path -LiteralPath $path -ErrorAction Stop) } catch { return $false }
}

function Read-LinesShared([string]$path) {
    $out = New-Object System.Collections.Generic.List[string]
    if (-not (Test-PathSafe $path)) { return $out }
    $fs = $null
    $sr = $null
    try {
        $share = [IO.FileShare]::ReadWrite -bor [IO.FileShare]::Delete
        $fs = New-Object IO.FileStream($path, [IO.FileMode]::Open, [IO.FileAccess]::Read, $share)
        $sr = New-Object IO.StreamReader($fs, [Text.Encoding]::UTF8, $true)
        while (-not $sr.EndOfStream) {
            $out.Add($sr.ReadLine())
        }
    } catch {
        # Abaikan bila tidak bisa dibuka; pemanggil melaporkan status tidak terbaca.
    } finally {
        if ($sr) { $sr.Dispose() }
        if ($fs) { $fs.Dispose() }
    }
    return $out
}

function Test-SecretLine([string]$line) {
    return ($line -match '(?i)(password|passwd|token|secret|master_key|database_url|map_public_key|key=|postgres://[^@\s]+@|bearer\s+\S+|cookie:|set-cookie)')
}

function Resolve-AccountVariants([string]$svcAccount) {
    $list = New-Object System.Collections.Generic.List[string]
    if ($svcAccount) { $list.Add($svcAccount) }
    if ($svcAccount -match '^(?i)(LocalSystem|NT AUTHORITY\\SYSTEM)$') {
        if (-not ($list -contains 'NT AUTHORITY\SYSTEM')) { $list.Add('NT AUTHORITY\SYSTEM') }
        if (-not ($list -contains 'BUILTIN\Administrators')) { $list.Add('BUILTIN\Administrators') }
    } elseif (-not $svcAccount) {
        $list.Add('NT SERVICE\Cendoryx')
        $list.Add('NT AUTHORITY\SYSTEM')
    }
    return $list
}

function Inspect-AclSummary([string]$targetPath, [string]$svcAccount, [switch]$RequireWrite) {
    $info = [pscustomobject]@{
        Exists       = $false
        Readable     = $false
        Writable     = $false
        HasDeny      = $false
        DenyDetail   = @()
        IcaclsLines  = @()
        Error        = ''
    }
    if (-not (Test-PathSafe $targetPath)) {
        $info.Error = 'jalur tidak ditemukan atau akses ditolak'
        return $info
    }
    $info.Exists = $true

    # Ringkasan icacls (tanpa /T agar tidak membanjiri laporan).
    try {
        $raw = & icacls.exe $targetPath 2>&1
        $textLines = @($raw | ForEach-Object { "$_".TrimEnd() } | Where-Object { $_ -and $_ -notmatch '^Successfully processed' })
        $info.IcaclsLines = $textLines
        foreach ($l in $textLines) {
            if ($l -match '\(N\)|\(DENY\)') {
                $info.HasDeny = $true
                $info.DenyDetail += $l.Trim()
            }
        }
    } catch {
        $info.Error = $_.Exception.Message
    }

    # Pemeriksaan hak baca/tulis efektif dari DACL .NET untuk akun layanan + SYSTEM.
    try {
        $acl = (Get-Item -LiteralPath $targetPath -Force -ErrorAction Stop).GetAccessControl()
        $rules = @($acl.GetAccessRules($true, $true, [Security.Principal.NTAccount]))
        $variants = Resolve-AccountVariants $svcAccount
        $readMask = [Security.AccessControl.FileSystemRights]::ReadData -bor [Security.AccessControl.FileSystemRights]::ReadAndExecute -bor [Security.AccessControl.FileSystemRights]::FullControl
        $writeMask = [Security.AccessControl.FileSystemRights]::WriteData -bor [Security.AccessControl.FileSystemRights]::Modify -bor [Security.AccessControl.FileSystemRights]::FullControl
        $denyRead = $false
        $denyWrite = $false
        foreach ($r in $rules) {
            $id = "$($r.IdentityReference)"
            if ($r.AccessControlType -eq [Security.AccessControl.AccessControlType]::Deny) {
                if ($id -ieq 'Everyone' -or $id -ieq 'BUILTIN\Users' -or ($variants | Where-Object { $id -ieq $_ })) {
                    $info.HasDeny = $true
                    $info.DenyDetail += "DENY $id ($($r.FileSystemRights))"
                    if (($r.FileSystemRights -band $readMask) -ne 0) { $denyRead = $true }
                    if (($r.FileSystemRights -band $writeMask) -ne 0) { $denyWrite = $true }
                }
            } elseif ($r.AccessControlType -eq [Security.AccessControl.AccessControlType]::Allow) {
                if ($variants | Where-Object { $id -ieq $_ }) {
                    if (($r.FileSystemRights -band $readMask) -ne 0) { $info.Readable = $true }
                    if (($r.FileSystemRights -band $writeMask) -ne 0) { $info.Writable = $true }
                }
            }
        }
        if ($denyRead) { $info.Readable = $false }
        if ($denyWrite) { $info.Writable = $false }
    } catch {
        # Fallback parsing icacls teks bila GetAccessControl tidak didukung (mis. filesystem non-NTFS).
        $variants = Resolve-AccountVariants $svcAccount
        $pat = ($variants | ForEach-Object { [regex]::Escape($_) }) -join '|'
        foreach ($l in $info.IcaclsLines) {
            if ($pat -and ($l -match $pat)) {
                if ($l -match '\(N\)') { $info.Readable = $false; $info.Writable = $false }
                elseif ($l -match '\((?:[^)]*,)?(?:F|M|RX|R)\)') { $info.Readable = $true }
                if ($l -match '\((?:[^)]*,)?(?:F|M|W)\)') { $info.Writable = $true }
            }
        }
    }
    return $info
}

# ── Kumpulkan fakta ──────────────────────────────────────────────────────────────────────
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
$isAdmin = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)

Add-Line 'LAPORAN DIAGNOSIS PETA INDONESIA CENDORYX (READ-ONLY)'
Add-Line ("Waktu      : {0} (UTC {1})" -f (Get-Date).ToString('yyyy-MM-dd HH:mm:ss zzz'), (Get-Date).ToUniversalTime().ToString('yyyy-MM-ddTHH:mm:ssZ'))
Add-Line ("Komputer   : {0}" -f $env:COMPUTERNAME)
Add-Line ("Hak Admin  : {0}" -f $(if ($isAdmin) { 'Ya (Administrator)' } else { 'TIDAK (disarankan jalankan sebagai Administrator)' }))
Add-Line ("DataRoot   : {0}" -f $DataRoot)
Add-Line ("InstallDir : {0}" -f $InstallDir)

# 1. Versi layanan / MDM
Add-Section '1. VERSI LAYANAN / MDM'
$versionFile = Join-Path $InstallDir 'VERSION'
$exePath = Join-Path $InstallDir 'cendoryx.exe'
$setupPath = Join-Path $InstallDir 'setup.ps1'
$mdmVersion = ''
$hasNewSetupMapFix = $false
$expectedKeyPrefix = ''

if (Test-PathSafe $versionFile) {
    $mdmVersion = ((Read-LinesShared $versionFile) -join '').Trim()
    Add-Line ("Berkas VERSION       : {0}" -f $mdmVersion)
} else {
    Add-Line ("Berkas VERSION       : tidak ditemukan ({0})" -f $versionFile)
}

if (Test-PathSafe $exePath) {
    $exeItem = Get-Item -LiteralPath $exePath -Force -ErrorAction SilentlyContinue
    $vi = $exeItem.VersionInfo
    Add-Line ("cendoryx.exe         : ada | ukuran {0} | diubah {1}" -f (Format-Bytes $exeItem.Length), $exeItem.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss'))
    Add-Line ("FileVersion/Product  : FileVersion='{0}' | ProductVersion='{1}'" -f $vi.FileVersion, $vi.ProductVersion)
} else {
    Add-Line ("cendoryx.exe         : TIDAK DITEMUKAN ({0})" -f $exePath)
}

if (Test-PathSafe $setupPath) {
    $setupItem = Get-Item -LiteralPath $setupPath -Force -ErrorAction SilentlyContinue
    $setupLines = Read-LinesShared $setupPath
    $setupText = $setupLines -join "`n"
    $hasNewSetupMapFix = ($setupText -match 'SecureMapsDir')
    $mKey = [regex]::Match($setupText, '(?m)^\$MapPublicKey\s*=\s*''([^'']+)''')
    if ($mKey.Success -and $mKey.Groups[1].Value.Length -gt 0) {
        $fullPub = $mKey.Groups[1].Value
        $expectedKeyPrefix = $fullPub.Substring(0, [Math]::Min(12, $fullPub.Length))
    }
    Add-Line ("setup.ps1            : ada | diubah {0} | SecureMapsDir={1}" -f $setupItem.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss'), $hasNewSetupMapFix)
} else {
    Add-Line ("setup.ps1            : tidak ditemukan ({0})" -f $setupPath)
}

# 2. Status layanan Cendoryx & akunnya
Add-Section '2. STATUS LAYANAN CENDORYX'
$svcAccount = ''
$svcRunning = $false
$svcExists = $false
$svcObj = Get-Service -Name $ServiceName -ErrorAction SilentlyContinue
if ($svcObj) {
    $svcExists = $true
    $svcRunning = ($svcObj.Status -eq 'Running')
    $cimSvc = $null
    try { $cimSvc = Get-CimInstance -ClassName Win32_Service -Filter ("Name='{0}'" -f $ServiceName.Replace("'", "''")) -ErrorAction Stop } catch { }
    if ($cimSvc) {
        $svcAccount = "$($cimSvc.StartName)"
        Add-Line ("Layanan {0,-14}: Status={1} | StartMode={2} | Akun={3} | PID={4}" -f $ServiceName, $cimSvc.State, $cimSvc.StartMode, $svcAccount, $cimSvc.ProcessId)
        Add-Line ("PathName             : {0}" -f $cimSvc.PathName)
    } else {
        Add-Line ("Layanan {0,-14}: Status={1} (detail akun tidak tersedia)" -f $ServiceName, $svcObj.Status)
    }
} else {
    Add-Line ("Layanan {0,-14}: TIDAK TERDAFTAR" -f $ServiceName)
}
if ($ServiceName -eq 'Cendoryx') {
    foreach ($extraSvc in @('CendoryxPostgreSQL', 'CendoryxUpdater')) {
        $s2 = Get-Service -Name $extraSvc -ErrorAction SilentlyContinue
        if ($s2) { Add-Line ("Layanan {0,-14}: Status={1}" -f $extraSvc, $s2.Status) }
        else { Add-Line ("Layanan {0,-14}: tidak ditemukan" -f $extraSvc) }
    }
}

# 3. Konfigurasi peta dari cendoryx.conf (tanpa membocorkan baris lain / rahasia)
Add-Section '3. KONFIGURASI PETA (cendoryx.conf - HANYA BARIS PETA, TANPA RAHASIA)'
$confPath = Join-Path $DataRoot 'cendoryx.conf'
$confExists = Test-PathSafe $confPath
$confReadable = $false
$confMapDir = ''
$confMapKeyPrefix = ''
$confMapKeyLen = 0
$dashboardPort = 8080
$confDataDir = Join-Path $DataRoot 'data'

if ($confExists) {
    $confLines = Read-LinesShared $confPath
    if ($confLines.Count -gt 0) {
        $confReadable = $true
        foreach ($cl in $confLines) {
            $t = $cl.Trim()
            if (-not $t -or $t.StartsWith('#')) { continue }
            if ($t -match '^CENDORYX_MAP_DIR=(.*)$') {
                $confMapDir = $Matches[1].Trim().Trim('"').Trim("'")
            } elseif ($t -match '^CENDORYX_MAP_PUBLIC_KEY=(.*)$') {
                $kv = $Matches[1].Trim().Trim('"').Trim("'")
                $confMapKeyLen = $kv.Length
                if ($kv.Length -gt 0) {
                    $confMapKeyPrefix = $kv.Substring(0, [Math]::Min(12, $kv.Length))
                }
            } elseif ($t -match '^CENDORYX_DATA_DIR=(.*)$') {
                $dv = $Matches[1].Trim().Trim('"').Trim("'")
                if ($dv) { $confDataDir = $dv }
            } elseif ($t -match '^CENDORYX_LISTEN_ADDR=.*:(\d+)\s*$') {
                $dashboardPort = [int]$Matches[1]
            }
        }
        Add-Line ("Berkas konfigurasi   : {0} (terbaca)" -f $confPath)
        Add-Line ("CENDORYX_MAP_DIR     : {0}" -f $(if ($confMapDir) { $confMapDir } else { '(TIDAK DISETEL)' }))
        if ($confMapKeyLen -gt 0) {
            Add-Line ("CENDORYX_MAP_PUBLIC_KEY (12 char awal): {0}... (total {1} karakter)" -f $confMapKeyPrefix, $confMapKeyLen)
        } else {
            Add-Line 'CENDORYX_MAP_PUBLIC_KEY (12 char awal): (TIDAK DISETEL / KOSONG)'
        }
    } else {
        Add-Line ("Berkas konfigurasi   : {0} (kosong atau akses ditolak)" -f $confPath)
    }
} else {
    Add-Line ("Berkas konfigurasi   : tidak ditemukan ({0})" -f $confPath)
}

$mapsDir = if ($confMapDir) { $confMapDir } else { Join-Path $DataRoot 'maps' }

# 4. Isi folder maps dan kecocokan dengan manifest
Add-Section '4. ISI FOLDER MAPS DAN VALIDITAS STRUKTUR MANIFEST'
Add-Line ("Lokasi folder maps   : {0}" -f $mapsDir)
$mapsDirExists = Test-PathSafe $mapsDir
$manifestObj = $null
$manifestValidJson = $false
$manifestHasSig = $false
$pmtilesExists = $false
$pmtilesSize = [long]0
$styleExists = $false
$glyphsDirExists = $false
$manifestGlyphCount = 0
$presentGlyphCount = 0
$missingGlyphs = 0
$sizeMismatchMsg = ''

if (-not $mapsDirExists) {
    Add-Line 'STATUS: Folder maps TIDAK DITEMUKAN atau tidak dapat diakses.'
} else {
    $topItems = @(Get-ChildItem -LiteralPath $mapsDir -Force -ErrorAction SilentlyContinue | Sort-Object Name)
    Add-Line ("Jumlah entri tingkat atas: {0}" -f $topItems.Count)
    foreach ($it in $topItems) {
        if ($it.PSIsContainer) {
            Add-Line ("  [DIR ] {0,-28} {1}" -f $it.Name, $it.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss'))
        } else {
            Add-Line ("  [FILE] {0,-28} {1,24}  {2}" -f $it.Name, (Format-Bytes $it.Length), $it.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss'))
        }
    }

    $manifestPath = Join-Path $mapsDir 'manifest.json'
    if (Test-PathSafe $manifestPath) {
        $mRaw = (Read-LinesShared $manifestPath) -join "`n"
        try {
            $manifestObj = $mRaw | ConvertFrom-Json -ErrorAction Stop
            $manifestValidJson = $true
        } catch {
            Add-Line ("PERINGATAN: manifest.json bukan JSON valid ({0})" -f $_.Exception.Message)
        }
    } else {
        Add-Line 'PERINGATAN: manifest.json TIDAK ADA.'
    }

    $pmFile = if ($manifestValidJson -and $manifestObj.pmtiles_file) { "$($manifestObj.pmtiles_file)" } else { 'basemap.pmtiles' }
    $stFile = if ($manifestValidJson -and $manifestObj.style_file) { "$($manifestObj.style_file)" } else { 'style.json' }
    $glDir = if ($manifestValidJson -and $manifestObj.glyphs_dir) { "$($manifestObj.glyphs_dir)" } else { 'glyphs' }

    $pmPath = Join-Path $mapsDir $pmFile
    $stPath = Join-Path $mapsDir $stFile
    $glPath = Join-Path $mapsDir $glDir

    if (Test-PathSafe $pmPath) {
        $pmItem = Get-Item -LiteralPath $pmPath -Force -ErrorAction SilentlyContinue
        if ($pmItem -and -not $pmItem.PSIsContainer) {
            $pmtilesExists = $true
            $pmtilesSize = [long]$pmItem.Length
        }
    }
    if (Test-PathSafe $stPath) {
        $stItem = Get-Item -LiteralPath $stPath -Force -ErrorAction SilentlyContinue
        if ($stItem -and -not $stItem.PSIsContainer) { $styleExists = $true }
    }
    if (Test-PathSafe $glPath) {
        $glItem = Get-Item -LiteralPath $glPath -Force -ErrorAction SilentlyContinue
        if ($glItem -and $glItem.PSIsContainer) { $glyphsDirExists = $true }
    }

    Add-Line ("- manifest.json      : {0}" -f $(if ($manifestValidJson) { "ada (id=$($manifestObj.id), versi=$($manifestObj.version))" } elseif (Test-PathSafe $manifestPath) { 'ada tapi JSON rusak' } else { 'TIDAK ADA' }))
    Add-Line ("- {0,-19}: {1}" -f $pmFile, $(if ($pmtilesExists) { "ada ($(Format-Bytes $pmtilesSize))" } else { 'TIDAK ADA' }))
    Add-Line ("- {0,-19}: {1}" -f $stFile, $(if ($styleExists) { 'ada' } else { 'TIDAK ADA' }))
    Add-Line ("- {0,-19}: {1}" -f ($glDir + '\'), $(if ($glyphsDirExists) { 'ada' } else { 'TIDAK ADA' }))

    if ($manifestValidJson) {
        $manifestHasSig = -not [string]::IsNullOrWhiteSpace("$($manifestObj.signature)")
        Add-Line ("- Tanda tangan       : {0}" -f $(if ($manifestHasSig) { "ada (panjang $(("$($manifestObj.signature)").Length) char)" } else { 'TIDAK ADA / KOSONG' }))

        # Kecocokan ukuran dengan manifest (bila field opsional ada; standar manifest memakai SHA-256)
        if ($manifestObj.PSObject.Properties['pmtiles_size'] -and $manifestObj.pmtiles_size) {
            $wantSz = [long]$manifestObj.pmtiles_size
            if ($pmtilesExists -and $pmtilesSize -ne $wantSz) {
                $sizeMismatchMsg = "Ukuran $pmFile ($pmtilesSize byte) != manifest ($wantSz byte)"
                Add-Line ("- PERINGATAN ukuran  : {0}" -f $sizeMismatchMsg)
            } else {
                Add-Line ("- Ukuran vs manifest : cocok ($pmtilesSize byte)" -f $pmtilesSize)
            }
        } else {
            Add-Line ("- Ukuran vs manifest : manifest memakai SHA-256 (tidak mencantumkan byte size); ukuran {0} = {1}" -f $pmFile, (Format-Bytes $pmtilesSize))
        }

        if ($manifestObj.glyphs) {
            $props = @($manifestObj.glyphs.PSObject.Properties)
            $manifestGlyphCount = $props.Count
            foreach ($p in $props) {
                $rel = ($p.Name -replace '/', '\')
                $gp = Join-Path $glPath $rel
                if (Test-PathSafe $gp) { $presentGlyphCount++ } else { $missingGlyphs++ }
            }
            Add-Line ("- Glif di manifest   : {0} berkas | ada di disk: {1} | hilang: {2}" -f $manifestGlyphCount, $presentGlyphCount, $missingGlyphs)
        }
    }
}

# 5. ACL folder maps dan folder data
Add-Section '5. ACL FOLDER MAPS DAN FOLDER DATA (icacls RINGKAS)'
$mapsAcl = Inspect-AclSummary $mapsDir $svcAccount
$pmAcl = if ($pmtilesExists) { Inspect-AclSummary (Join-Path $mapsDir $pmFile) $svcAccount } else { $null }
$dataRootAcl = Inspect-AclSummary $DataRoot $svcAccount
$dataDirAcl = Inspect-AclSummary $confDataDir $svcAccount -RequireWrite
$cacheDir = Join-Path $confDataDir 'maps-cache'
$cacheAcl = if (Test-PathSafe $cacheDir) { Inspect-AclSummary $cacheDir $svcAccount -RequireWrite } else { $null }

foreach ($entry in @(
    @('Folder maps', $mapsDir, $mapsAcl, $false),
    @('Arsip PMTiles', (Join-Path $mapsDir $pmFile), $pmAcl, $false),
    @('DataRoot', $DataRoot, $dataRootAcl, $false),
    @('Folder data', $confDataDir, $dataDirAcl, $true),
    @('Folder maps-cache', $cacheDir, $cacheAcl, $true)
)) {
    $lbl = $entry[0]; $p = $entry[1]; $r = $entry[2]; $needW = $entry[3]
    if (-not $r) { Add-Line ("[{0}] {1} -> tidak ada" -f $lbl, $p); continue }
    $permTxt = if (-not $r.Exists) { 'tidak ada/tidak terbaca' }
               elseif ($needW) { "Baca=$($r.Readable) | Tulis=$($r.Writable) | Deny=$($r.HasDeny)" }
               else { "Baca=$($r.Readable) | Deny=$($r.HasDeny)" }
    Add-Line ("[{0}] {1} -> {2}" -f $lbl, $p, $permTxt)
    if ($r.HasDeny) {
        Add-Line ("  PERINGATAN DENY: {0}" -f ($r.DenyDetail -join '; '))
    }
    foreach ($il in ($r.IcaclsLines | Select-Object -First 8)) {
        Add-Line ("  icacls: {0}" -f $il.Trim())
    }
}

# 6. Ruang kosong drive sistem dan drive data
Add-Section '6. RUANG KOSONG DRIVE SISTEM DAN DRIVE DATA'
$archiveRefBytes = if ($pmtilesSize -gt 0) { $pmtilesSize } else { [long](2.4 * 1GB) }
$minNeededBytes = [long][Math]::Ceiling($archiveRefBytes * 1.2)
Add-Line ("Patokan ruang kosong minimal (ukuran arsip x 1,2): {0}" -f (Format-Bytes $minNeededBytes))

$sysDrive = if ($env:SystemDrive) { $env:SystemDrive } else { 'C:' }
$dataQual = ''
try { $dataQual = Split-Path -Qualifier $confDataDir } catch { }
if (-not $dataQual) { $dataQual = $sysDrive }

$sysFreeBytes = [long]-1
$dataFreeBytes = [long]-1
$driveTargets = New-Object System.Collections.Generic.List[string]
$driveTargets.Add($sysDrive)
if ($dataQual -and ($dataQual -ine $sysDrive)) { $driveTargets.Add($dataQual) }

foreach ($drv in $driveTargets) {
    try {
        $di = New-Object IO.DriveInfo($drv)
        $free = [long]$di.AvailableFreeSpace
        $tot = [long]$di.TotalSize
        if ($drv -ieq $sysDrive) { $sysFreeBytes = $free }
        if ($drv -ieq $dataQual) { $dataFreeBytes = $free }
        $warn = if ($free -lt $minNeededBytes) { ' [PERINGATAN: KURANG DARI 1,2x ARSIP!]' } else { ' [OK]' }
        Add-Line ("Drive {0,-4} (Sistem={1}, Data={2}): bebas {3} dari {4}{5}" -f $drv, ($drv -ieq $sysDrive), ($drv -ieq $dataQual), (Format-Bytes $free), (Format-Bytes $tot), $warn)
    } catch {
        Add-Line ("Drive {0,-4}: gagal membaca ruang kosong ({1})" -f $drv, $_.Exception.Message)
    }
}
if ($dataFreeBytes -lt 0 -and $sysFreeBytes -ge 0) { $dataFreeBytes = $sysFreeBytes }

# 7. Isi maps-cache dan sisa lama di C:\Windows\Temp
Add-Section '7. SNAPSHOT DI maps-cache DAN SISA LAMA DI TEMP'
$cacheItems = @()
$cacheTotalBytes = [long]0
if (Test-PathSafe $cacheDir) {
    $cacheItems = @(Get-ChildItem -LiteralPath $cacheDir -Force -ErrorAction SilentlyContinue | Sort-Object LastWriteTime -Descending)
    foreach ($ci in $cacheItems) {
        if (-not $ci.PSIsContainer) { $cacheTotalBytes += [long]$ci.Length }
    }
    Add-Line ("Folder maps-cache ({0}): {1} berkas, total {2}" -f $cacheDir, $cacheItems.Count, (Format-Bytes $cacheTotalBytes))
    foreach ($ci in ($cacheItems | Select-Object -First 20)) {
        Add-Line ("  {0,-40} {1,22}  {2}" -f $ci.Name, (Format-Bytes $ci.Length), $ci.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss'))
    }
} else {
    Add-Line ("Folder maps-cache ({0}): belum ada" -f $cacheDir)
}

$tempLeftovers = @()
$tempLeftoverBytes = [long]0
if (Test-PathSafe $TempDir) {
    $tempLeftovers = @(Get-ChildItem -LiteralPath $TempDir -Force -ErrorAction SilentlyContinue |
        Where-Object { $_.Name -like 'cendoryx*' -or $_.Name -like '*pmtiles*' } |
        Sort-Object LastWriteTime -Descending)
    foreach ($ti in $tempLeftovers) {
        if (-not $ti.PSIsContainer) { $tempLeftoverBytes += [long]$ti.Length }
    }
    Add-Line ("Sisa di {0} (cendoryx*/pmtiles*): {1} entri, total {2}" -f $TempDir, $tempLeftovers.Count, (Format-Bytes $tempLeftoverBytes))
    foreach ($ti in ($tempLeftovers | Select-Object -First 20)) {
        $sz = if ($ti.PSIsContainer) { '<DIR>' } else { Format-Bytes $ti.Length }
        Add-Line ("  {0,-40} {1,22}  {2}" -f $ti.Name, $sz, $ti.LastWriteTime.ToString('yyyy-MM-dd HH:mm:ss'))
    }
} else {
    Add-Line ("Folder temp ({0}): tidak dapat diakses" -f $TempDir)
}

# 8. 40 baris terakhir log layanan yang memuat kata 'map' (tanpa baris rahasia)
Add-Section "8. 40 BARIS TERAKHIR LOG LAYANAN MEMUAT KATA 'map' (TANPA RAHASIA)"
$logsDir = Join-Path $DataRoot 'logs'
$svcLog = Join-Path $logsDir 'cendoryx.log'
$svcLog1 = Join-Path $logsDir 'cendoryx.log.1'
$setupLog = Join-Path $logsDir 'setup.log'
$mapLogLines = New-Object System.Collections.Generic.List[string]

foreach ($lp in @($svcLog1, $svcLog)) {
    if (Test-PathSafe $lp) {
        foreach ($line in (Read-LinesShared $lp)) {
            if (($line -match '(?i)map') -and -not (Test-SecretLine $line)) {
                $mapLogLines.Add($line)
            }
        }
    }
}

$last40 = @()
if ($mapLogLines.Count -gt 0) {
    $startIdx = [Math]::Max(0, $mapLogLines.Count - 40)
    for ($i = $startIdx; $i -lt $mapLogLines.Count; $i++) {
        $last40 += $mapLogLines[$i]
    }
    Add-Line ("Sumber: {0} (menampilkan {1} dari {2} baris cocok)" -f $svcLog, $last40.Count, $mapLogLines.Count)
    foreach ($l in $last40) { Add-Line ('  ' + $l) }
} else {
    Add-Line ("Tidak ada baris memuat 'map' di {0} (atau berkas log belum ada)." -f $svcLog)
}

if (Test-PathSafe $setupLog) {
    $setupMap = New-Object System.Collections.Generic.List[string]
    foreach ($line in (Read-LinesShared $setupLog)) {
        if (($line -match '(?i)(map|peta|basemap)') -and -not (Test-SecretLine $line)) {
            $setupMap.Add($line)
        }
    }
    if ($setupMap.Count -gt 0) {
        Add-Line ''
        Add-Line 'Ringkasan baris peta di setup.log (maks. 15 terakhir):'
        $sIdx = [Math]::Max(0, $setupMap.Count - 15)
        for ($i = $sIdx; $i -lt $setupMap.Count; $i++) {
            Add-Line ('  ' + $setupMap[$i])
        }
    }
}

# 9. Status Windows Defender
Add-Section '9. STATUS WINDOWS DEFENDER'
$defenderRealtime = $null
$defenderExcludesCdx = $false
if ($SkipDefender) {
    Add-Line 'Pemeriksaan Windows Defender dilewati (-SkipDefender).'
} else {
    try {
        $mp = Get-MpComputerStatus -ErrorAction Stop
        $defenderRealtime = [bool]$mp.RealTimeProtectionEnabled
        Add-Line ("AntivirusEnabled          : {0}" -f $mp.AntivirusEnabled)
        Add-Line ("RealTimeProtectionEnabled : {0}" -f $mp.RealTimeProtectionEnabled)
        Add-Line ("IoavProtectionEnabled     : {0}" -f $mp.IoavProtectionEnabled)
    } catch {
        Add-Line ("Get-MpComputerStatus tidak tersedia/gagal: {0}" -f $_.Exception.Message)
    }
    try {
        $pref = Get-MpPreference -ErrorAction Stop
        $exPaths = @($pref.ExclusionPath | Where-Object { $_ })
        $relevant = @()
        foreach ($ep in $exPaths) {
            $epTrim = $ep.TrimEnd('\') + '\'
            $mapsCover = $mapsDir -and ($mapsDir -ieq $ep -or $mapsDir.StartsWith($epTrim, [StringComparison]::OrdinalIgnoreCase))
            $dataCover = $DataRoot -and ($DataRoot -ieq $ep -or $DataRoot.StartsWith($epTrim, [StringComparison]::OrdinalIgnoreCase))
            if ($ep -match '(?i)cendoryx' -or $mapsCover -or $dataCover) {
                $relevant += $ep
                $defenderExcludesCdx = $true
            }
        }
        Add-Line ("Jumlah ExclusionPath      : {0}" -f $exPaths.Count)
        if ($relevant.Count -gt 0) {
            Add-Line ("Pengecualian Cendoryx     : YA ({0})" -f ($relevant -join ', '))
        } else {
            Add-Line 'Pengecualian Cendoryx     : TIDAK ADA jalur Cendoryx/maps/data di ExclusionPath'
        }
    } catch {
        Add-Line ("Get-MpPreference tidak tersedia/gagal: {0}" -f $_.Exception.Message)
    }
}

# 10. Ketersediaan port dashboard
Add-Section '10. KETERSEDIAAN PORT DASHBOARD'
Add-Line ("Port dashboard dikonfigurasi: {0}" -f $dashboardPort)
$portOwnedByCendoryx = $false
$portConflictProc = ''
$conns = @(Get-NetTCPConnection -LocalPort $dashboardPort -State Listen -ErrorAction SilentlyContinue)
if ($conns.Count -eq 0) {
    Add-Line ("Listener port {0}           : TIDAK ADA proses yang mendengarkan" -f $dashboardPort)
} else {
    foreach ($c in $conns) {
        $pname = ''
        try { $pname = (Get-Process -Id $c.OwningProcess -ErrorAction Stop).ProcessName } catch { }
        Add-Line ("Listener port {0}           : {1}:{2} PID={3} ({4})" -f $dashboardPort, $c.LocalAddress, $c.LocalPort, $c.OwningProcess, $pname)
        if ($pname -match '(?i)^cendoryx') { $portOwnedByCendoryx = $true }
        elseif ($pname) { $portConflictProc = $pname }
    }
}

try {
    $resp = Invoke-WebRequest -UseBasicParsing -TimeoutSec 3 -Uri ("http://127.0.0.1:{0}/readyz" -f $dashboardPort) -ErrorAction Stop
    Add-Line ("Uji lokal /readyz           : HTTP {0}" -f $resp.StatusCode)
} catch {
    Add-Line ("Uji lokal /readyz           : tidak menjawab ({0})" -f $_.Exception.Message)
}

# 10b. Konfigurasi style lokal & pemeriksaan mount /v1/maps/* (read-only, tanpa token sesi)
Add-Section '10b. KONFIGURASI STYLE & PEMERIKSAAN MOUNT /v1/maps/* (TANPA TOKEN)'
$styleCheckIssue = ''
$styleSourceOk = $false
$styleGlyphsOk = $false
$styleHasBuildings3d = $false
$styleExternalRefs = New-Object System.Collections.Generic.List[string]
if ($styleExists) {
    try {
        $stRaw = (Read-LinesShared $stPath) -join "`n"
        $stJson = $stRaw | ConvertFrom-Json -ErrorAction Stop
        if ($stJson.sources -and $stJson.sources.basemap -and ("$($stJson.sources.basemap.url)" -eq 'pmtiles:///v1/maps/tiles.pmtiles')) {
            $styleSourceOk = $true
        }
        $glyphUrl = "$($stJson.glyphs)"
        if ($glyphUrl -match '^/v1/maps/glyphs/\{fontstack\}/\{range\}\.pbf$') {
            $styleGlyphsOk = $true
        }
        if ($stJson.layers) {
            foreach ($ly in $stJson.layers) {
                if ("$($ly.id)" -eq 'buildings-3d') { $styleHasBuildings3d = $true; break }
            }
        }
        if ($stJson.sprite) { $styleExternalRefs.Add("sprite=$($stJson.sprite)") }
        foreach ($mExt in [regex]::Matches($stRaw, 'https?://[^\s"''<>]+')) {
            $styleExternalRefs.Add($mExt.Value)
        }
        Add-Line ("style.json source basemap   : {0}" -f $(if ($styleSourceOk) { 'pmtiles:///v1/maps/tiles.pmtiles (OK)' } else { 'BUKAN basemap=pmtiles:///v1/maps/tiles.pmtiles' }))
        Add-Line ("style.json glyphs URL       : {0}" -f $(if ($styleGlyphsOk) { "$glyphUrl (OK)" } else { "$glyphUrl (TIDAK STANDAR)" }))
        Add-Line ("style.json layer buildings-3d: {0} (manifest has_buildings={1})" -f $styleHasBuildings3d, $(if ($manifestValidJson) { "$($manifestObj.has_buildings)" } else { '?' }))
        Add-Line ("style.json referensi luar   : {0}" -f $(if ($styleExternalRefs.Count -eq 0) { 'tidak ada (OK)' } else { ($styleExternalRefs | Select-Object -First 5) -join ', ' }))
        if (-not $styleSourceOk -or -not $styleGlyphsOk -or $styleExternalRefs.Count -gt 0) {
            $styleCheckIssue = 'Konfigurasi URL di style.json tidak sesuai standar /v1/maps/*'
        }
    } catch {
        $styleCheckIssue = "style.json gagal diparse: $($_.Exception.Message)"
        Add-Line ("style.json                  : GAGAL PARSE ({0})" -f $_.Exception.Message)
    }
} else {
    Add-Line 'style.json                  : tidak ditemukan untuk diperiksa'
}

function Invoke-LocalProbe([string]$method, [string]$url, [hashtable]$headers = @{}) {
    try {
        $req = [Net.HttpWebRequest]::Create($url)
        $req.Method = $method
        $req.Timeout = 3000
        $req.AllowAutoRedirect = $false
        foreach ($k in $headers.Keys) {
            if ($k -ieq 'Range' -and $headers[$k] -match '^bytes=(\d+)-(\d+)$') {
                $req.AddRange([long]$Matches[1], [long]$Matches[2])
            } else {
                $req.Headers[$k] = $headers[$k]
            }
        }
        $resp = [Net.HttpWebResponse]$req.GetResponse()
        $code = [int]$resp.StatusCode
        $resp.Close()
        return $code
    } catch [Net.WebException] {
        if ($_.Exception.Response) {
            $r = [Net.HttpWebResponse]$_.Exception.Response
            $code = [int]$r.StatusCode
            $r.Close()
            return $code
        }
        return -1
    } catch {
        return -1
    }
}

$mapRouteConfigCode = -1
$mapRouteTilesHeadCode = -1
$mapRouteTilesRangeCode = -1
if ($svcRunning -or $portOwnedByCendoryx) {
    $baseLocal = "http://127.0.0.1:{0}" -f $dashboardPort
    $mapRouteConfigCode = Invoke-LocalProbe 'GET' ($baseLocal + '/v1/maps/config')
    $mapRouteTilesHeadCode = Invoke-LocalProbe 'HEAD' ($baseLocal + '/v1/maps/tiles.pmtiles')
    $mapRouteTilesRangeCode = Invoke-LocalProbe 'GET' ($baseLocal + '/v1/maps/tiles.pmtiles') @{ 'Range' = 'bytes=0-127' }
    Add-Line ("Probe lokal /v1/maps/config (tanpa sesi)       : HTTP {0} (401 = route terpasang & terlindungi sesi)" -f $mapRouteConfigCode)
    Add-Line ("Probe HEAD /v1/maps/tiles.pmtiles (tanpa sesi) : HTTP {0}" -f $mapRouteTilesHeadCode)
    Add-Line ("Probe Range /v1/maps/tiles.pmtiles (tanpa sesi): HTTP {0}" -f $mapRouteTilesRangeCode)
    Add-Line 'Catatan: uji HTTP 200/206 penuh membutuhkan cookie sesi admin aktif sehingga tidak dijalankan oleh skrip read-only ini.'
} else {
    Add-Line 'Probe lokal /v1/maps/*      : dilewati (layanan Cendoryx tidak aktif)'
}

# 11. DUGAAN PENYEBAB BERPERINGKAT
Add-Section '11. DUGAAN PENYEBAB BERPERINGKAT & LANGKAH PERBAIKAN'
$suspects = New-Object System.Collections.Generic.List[object]
function Add-Suspect([int]$score, [string]$level, [string]$title, [string]$evidence, [string]$fix) {
    $suspects.Add([pscustomobject]@{
        Score    = $score
        Level    = $level
        Title    = $title
        Evidence = $evidence
        Fix      = $fix
    })
}

# Analisis baris log terbaru terkait verifikasi peta
$lastStartIdx = -1; $lastFinishIdx = -1; $lastFailIdx = -1; $lastProgIdx = -1
$lastFailReason = ''; $lastProgPct = ''
$lastFinishElapsedSec = -1; $lastFinishState = ''
$verifyStartCount = 0; $verifyFinishCount = 0
for ($i = 0; $i -lt $last40.Count; $i++) {
    $ln = $last40[$i]
    if ($ln -match 'map package verification started') { $lastStartIdx = $i; $verifyStartCount++ }
    if ($ln -match 'map package verification finished') {
        $lastFinishIdx = $i
        $verifyFinishCount++
        if ($ln -match 'state=(\S+)') { $lastFinishState = $Matches[1] }
        if ($ln -match 'elapsed=(\S+)') {
            $el = $Matches[1]
            if ($el -match '^(\d+)ms$') { $lastFinishElapsedSec = 0 }
            elseif ($el -match '^(\d+)s$') { $lastFinishElapsedSec = [int]$Matches[1] }
            elseif ($el -match '^(\d+)m(\d+)s$') { $lastFinishElapsedSec = ([int]$Matches[1] * 60) + [int]$Matches[2] }
            elseif ($el -match '^(\d+)m$') { $lastFinishElapsedSec = [int]$Matches[1] * 60 }
        }
    }
    if ($ln -match 'map package verification failed') {
        $lastFailIdx = $i
        if ($ln -match 'reason="([^"]+)"') { $lastFailReason = $Matches[1] }
    }
    if ($ln -match 'map package verification progress') {
        $lastProgIdx = $i
        if ($ln -match 'percent=(\d+)') { $lastProgPct = $Matches[1] }
    }
}
$fastFinish = ($lastFinishIdx -ge 0 -and $lastFinishIdx -gt $lastFailIdx -and $lastFinishElapsedSec -ge 0 -and $lastFinishElapsedSec -lt 120)
$zeroSnapshots = @($cacheItems | Where-Object { -not $_.PSIsContainer -and $_.Name -like 'cendoryx-mapsnapshot-*' -and $_.Length -eq 0 })

# Cek: ACL folder maps/data
if ($mapsDirExists -and (($mapsAcl.HasDeny) -or ($pmAcl -and $pmAcl.HasDeny) -or (-not $mapsAcl.Readable) -or ($pmAcl -and -not $pmAcl.Readable))) {
    Add-Suspect 95 'TINGGI' 'ACL folder maps tanpa hak baca atau ada aturan Deny' `
        "Layanan '$svcAccount' tidak memiliki izin baca penuh ke $mapsDir atau arsip di dalamnya." `
        'Jalankan ulang setup.ps1 -Mode install-basemap sebagai Administrator atau perbaiki ACL icacls agar akun layanan mendapat hak baca (OI)(CI)RX.'
}
if ($dataDirAcl.Exists -and (($dataDirAcl.HasDeny) -or (-not $dataDirAcl.Writable))) {
    Add-Suspect 92 'TINGGI' 'ACL folder data tidak memberi hak tulis untuk maps-cache' `
        "Akun layanan '$svcAccount' tidak bisa menulis ke $confDataDir." `
        'Berikan izin ubah (OI)(CI)M pada folder data Cendoryx untuk akun layanan lalu restart layanan Cendoryx.'
}

# Cek: Ruang disk kurang
if ($dataFreeBytes -ge 0 -and $dataFreeBytes -lt $minNeededBytes) {
    Add-Suspect 93 'TINGGI' 'Ruang kosong drive data kurang untuk snapshot peta' `
        "Ruang kosong $(Format-Bytes $dataFreeBytes) lebih kecil dari batas aman $(Format-Bytes $minNeededBytes)." `
        'Kosongkan ruang disk di drive data minimal 1,2 kali ukuran arsip peta (sekitar 3 GB) lalu periksa ulang peta.'
}
if ($lastFailReason -match 'disk space') {
    Add-Suspect 94 'TINGGI' 'Log mencatat ruang disk tidak cukup untuk maps-cache' `
        "Log layanan mencatat kegagalan: $lastFailReason." `
        'Bebaskan ruang disk di drive data Cendoryx minimal 3 GB lalu klik Periksa ulang peta atau restart layanan.'
}

# Cek: Konfigurasi / kunci peta tidak cocok
if (-not $confMapDir) {
    Add-Suspect 88 'TINGGI' 'CENDORYX_MAP_DIR belum disetel di cendoryx.conf' `
        'Baris CENDORYX_MAP_DIR tidak ditemukan di konfigurasi.' `
        'Tambahkan CENDORYX_MAP_DIR ke folder paket peta di cendoryx.conf lalu restart layanan Cendoryx.'
}
if ($confMapKeyLen -eq 0) {
    Add-Suspect 91 'TINGGI' 'CENDORYX_MAP_PUBLIC_KEY kosong' `
        'Server tidak memiliki kunci publik peta m1 sehingga semua paket ditolak.' `
        'Jalankan setup.ps1 sebagai Administrator atau isi CENDORYX_MAP_PUBLIC_KEY dengan kunci publik m1 resmi lalu restart layanan.'
} elseif ($expectedKeyPrefix -and ($confMapKeyPrefix -ne $expectedKeyPrefix)) {
    Add-Suspect 90 'TINGGI' 'Awalan CENDORYX_MAP_PUBLIC_KEY tidak cocok dengan kunci installer' `
        "Awalan di conf '$confMapKeyPrefix...' berbeda dari kunci installer '$expectedKeyPrefix...'." `
        'Samakan CENDORYX_MAP_PUBLIC_KEY di cendoryx.conf dengan kunci publik m1 resmi dari paket rilis lalu restart layanan.'
}
if ($lastFailReason -match 'signature') {
    Add-Suspect 92 'TINGGI' 'Verifikasi tanda tangan manifest gagal' `
        "Log layanan mencatat kegagalan: $lastFailReason." `
        'Pastikan paket peta adalah rilis resmi yang ditandatangani kunci m1 yang cocok dengan CENDORYX_MAP_PUBLIC_KEY.'
}

# Cek: Paket tidak lengkap / rusak
if (-not $mapsDirExists -or -not $manifestValidJson -or -not $pmtilesExists -or -not $styleExists -or -not $glyphsDirExists -or $missingGlyphs -gt 0 -or $pmtilesSize -lt 1024 -or $sizeMismatchMsg) {
    $ev = if (-not $mapsDirExists) { "Folder $mapsDir tidak ada." }
          elseif (-not $manifestValidJson) { 'manifest.json hilang atau rusak.' }
          elseif (-not $pmtilesExists) { "$pmFile tidak ditemukan." }
          elseif ($pmtilesSize -lt 1024) { "Ukuran $pmFile terlalu kecil ($pmtilesSize byte)." }
          elseif ($sizeMismatchMsg) { $sizeMismatchMsg }
          elseif (-not $styleExists) { "$stFile tidak ditemukan." }
          elseif (-not $glyphsDirExists -or $missingGlyphs -gt 0) { "Glif hilang ($missingGlyphs dari $manifestGlyphCount)." }
          else { 'Struktur paket tidak lengkap.' }
    Add-Suspect 90 'TINGGI' 'Paket peta tidak lengkap atau korup' $ev `
        'Pasang ulang paket peta utuh dari media sumber menggunakan C:\Program Files\Cendoryx\Pasang-Peta.cmd.'
}
if ($lastFailReason -match 'hash|unsafe|external|incomplete') {
    Add-Suspect 89 'TINGGI' 'Isi atau hash paket peta ditolak verifier' `
        "Log layanan mencatat kegagalan: $lastFailReason." `
        'Salin ulang dan pasang paket peta asli yang lolos verifikasi SHA-256 menggunakan Pasang-Peta.cmd.'
}

# Cek: Versi MDM lama (sebelum 0.2.9)
$mdmNumber = ($mdmVersion -replace '^[vV]', '' -replace '[^0-9.].*$', '') -as [version]
if ($mdmNumber -and ($mdmNumber -lt [version]'0.2.9')) {
    Add-Suspect 85 'TINGGI' 'Versi MDM lebih lama dari 0.2.9' `
        "Berkas VERSION mencatat versi '$mdmVersion'." `
        'Perbarui server MDM ke rilis terbaru memakai installer MSI resmi.'
} elseif (-not $hasNewSetupMapFix -and (Test-PathSafe $InstallDir)) {
    Add-Suspect 75 'SEDANG' 'Skrip instalasi tidak memuat SecureMapsDir (kemungkinan build lama)' `
        'setup.ps1 tidak memiliki fungsi SecureMapsDir.' `
        'Jalankan update MSI MDM rilis terbaru sebagai Administrator agar biner dan ACL peta diperbarui.'
}

# Cek: Snapshot 0 byte di maps-cache atau loop verifikasi berulang
if ($lastFinishIdx -ge 0 -and $lastFinishIdx -gt $lastFailIdx -and $lastFinishState -eq 'ready' -and ($zeroSnapshots.Count -gt 0 -or ($cacheItems.Count -gt 0 -and $cacheTotalBytes -eq 0))) {
    $snapNames = ($zeroSnapshots | ForEach-Object { $_.Name }) -join ', '
    if (-not $snapNames) { $snapNames = "$($cacheItems.Count) berkas (total 0 byte)" }
    Add-Suspect 94 'TINGGI' 'Snapshot peta di maps-cache berukuran 0 byte padahal layanan ready' `
        "Verifikasi terakhir berstatus state=ready (layanan running=$svcRunning), namun snapshot ($snapNames) tercatat 0 byte di $cacheDir." `
        'Perbarui server MDM ke rilis terbaru (memperbaiki stamp glif & sinkronisasi handle snapshot Windows), lalu restart layanan dan pastikan ukuran snapshot sesuai arsip sumber.'
}
if ($verifyFinishCount -ge 3 -or $verifyStartCount -ge 3) {
    Add-Suspect 92 'TINGGI' 'Verifikasi paket peta berulang terus (looping)' `
        "Ditemukan $verifyStartCount kali started dan $verifyFinishCount kali finished dalam 40 baris log peta terakhir." `
        'Perbarui server MDM ke rilis terbaru agar stamp paket deterministik dan tidak memicu verifikasi ulang tiap polling /v1/maps/config.'
}

# Cek: Verifikasi masih berjalan N%
if ($lastStartIdx -ge 0 -and $lastStartIdx -gt $lastFinishIdx -and $lastStartIdx -gt $lastFailIdx) {
    $pctInfo = if ($lastProgPct) { "progres terakhir $lastProgPct%" } else { 'baru dimulai' }
    Add-Suspect 80 'SEDANG' "Verifikasi peta masih berjalan ($pctInfo)" `
        'Log mencatat verification started tanpa finished/failed setelahnya.' `
        'Tunggu proses verifikasi selesai (biasanya 1-4 menit di SSD atau lebih lama di HDD) lalu muat ulang dashboard.'
}

# Cek: Snapshot macet / Windows Defender / timeout
# Bila log menunjukkan verifikasi selesai cepat (<120 detik), Defender bukan penyebab utama kemacetan.
if ($lastFailReason -match 'timed out' -or ((-not $fastFinish) -and $defenderRealtime -eq $true -and -not $defenderExcludesCdx)) {
    $ev = if ($lastFailReason -match 'timed out') { 'Log mencatat verifikasi melewati batas waktu 30 menit.' }
          else { 'Windows Defender Real-Time aktif tanpa pengecualian folder Cendoryx/maps/data dan verifikasi tidak selesai cepat.' }
    Add-Suspect 78 'SEDANG' 'Snapshot macet karena pemindaian antivirus atau disk lambat' $ev `
        'Tambahkan pengecualian Windows Defender untuk folder C:\ProgramData\Cendoryx dan C:\Program Files\Cendoryx lalu periksa ulang peta.'
}
if ($tempLeftovers.Count -gt 0) {
    Add-Suspect 55 'INFO' 'Ditemukan sisa snapshot peta lama di folder Temp sistem' `
        "Ada $($tempLeftovers.Count) sisa berkas ($(Format-Bytes $tempLeftoverBytes)) di $TempDir (tanda build lama atau proses terhenti)." `
        'Pastikan MDM memakai rilis terbaru dan hapus sisa cendoryx-mapsnapshot-* lama di Temp saat layanan berhenti bila ruang sistem penuh.'
}

if ($styleCheckIssue) {
    Add-Suspect 86 'TINGGI' 'Konfigurasi style.json paket peta tidak valid' `
        $styleCheckIssue `
        'Pastikan style.json menggunakan source basemap pmtiles:///v1/maps/tiles.pmtiles, glyphs /v1/maps/glyphs/{fontstack}/{range}.pbf, dan tanpa URL luar.'
}
if ($mapRouteConfigCode -eq 404 -or $mapRouteTilesHeadCode -eq 404 -or $mapRouteTilesRangeCode -eq 404) {
    Add-Suspect 91 'TINGGI' 'Route /v1/maps/* menjawab 404 (fitur peta tidak terpasang di proses server)' `
        "Probe lokal tanpa sesi ke /v1/maps/* menjawab 404 (config=$mapRouteConfigCode, head=$mapRouteTilesHeadCode, range=$mapRouteTilesRangeCode), bukan 401." `
        'Periksa CENDORYX_MAP_DIR di cendoryx.conf lalu restart layanan Cendoryx agar route /v1/maps/* aktif.'
}

# Cek: Layanan mati / port bermasalah
if (-not $svcExists -or -not $svcRunning) {
    Add-Suspect 96 'TINGGI' 'Layanan Cendoryx tidak berjalan' `
        "Status layanan '$ServiceName' tidak Running." `
        'Nyalakan layanan Cendoryx dari Services (services.msc) atau PowerShell Start-Service Cendoryx lalu pantau log cendoryx.log.'
} elseif ($portConflictProc) {
    Add-Suspect 87 'TINGGI' "Port dashboard $dashboardPort dipakai proses lain" `
        "Proses '$portConflictProc' mendengarkan port $dashboardPort, bukan cendoryx.exe." `
        'Ubah port dashboard atau hentikan proses yang memakai port tersebut lalu restart layanan Cendoryx.'
}

if ($suspects.Count -eq 0) {
    if ($lastFinishIdx -ge 0 -and $lastFinishIdx -gt $lastFailIdx) {
        Add-Suspect 10 'INFO' 'Paket peta tercatat siap (ready) di log terbaru' `
            'Tidak ditemukan masalah ACL, ruang disk, kunci, atau kelengkapan paket.' `
            'Muat ulang halaman dashboard (Ctrl+F5) atau periksa konsol browser/reverse proxy bila peta tetap tidak tampil.'
    } else {
        Add-Suspect 50 'INFO' 'Belum ada bukti kegagalan spesifik di laporan lokal' `
            'Semua prasyarat lokal tampak normal namun belum ada log selesai/gagal verifikasi.' `
            'Buka dashboard untuk memicu atau memantau /v1/maps/config lalu kirim berkas laporan ini ke vendor bila masalah berlanjut.'
    }
}

$ranked = @($suspects | Sort-Object -Property Score -Descending)
for ($i = 0; $i -lt $ranked.Count; $i++) {
    $s = $ranked[$i]
    Add-Line ("#{0} [{1}] {2}" -f ($i + 1), $s.Level, $s.Title)
    Add-Line ("   Bukti    : {0}" -f $s.Evidence)
    Add-Line ("   Perbaikan: {0}" -f $s.Fix)
}

$report = ($lines -join "`r`n") + "`r`n"
try {
    $outDir = Split-Path -Parent $OutputPath
    if ($outDir -and -not (Test-PathSafe $outDir)) {
        New-Item -ItemType Directory -Force -Path $outDir | Out-Null
    }
    [IO.File]::WriteAllText($OutputPath, $report, (New-Object Text.UTF8Encoding $false))
    Write-Output ("Laporan tersimpan ke: {0}" -f $OutputPath)
} catch {
    Write-Warning ("Gagal menulis laporan ke {0}: {1}" -f $OutputPath, $_.Exception.Message)
    Write-Output $report
    exit 1
}

Write-Output ''
Write-Output 'Ringkasan Dugaan Penyebab:'
for ($i = 0; $i -lt $ranked.Count; $i++) {
    Write-Output ("  #{0} [{1}] {2} -> {3}" -f ($i + 1), $ranked[$i].Level, $ranked[$i].Title, $ranked[$i].Fix)
}
exit 0
