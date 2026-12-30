# Cek-Prasyarat-Update.ps1
# Pemeriksaan prasyarat SEBELUM update Cendoryx (0.2.9, 0.3.0, atau 0.4.0 -> 0.5.0). Hanya membaca: tidak mengubah berkas,
# layanan, registry, atau database; tidak menyimpan apa pun.
#
#   powershell -ExecutionPolicy Bypass -File Cek-Prasyarat-Update.ps1 -Product mdm
#   powershell -ExecutionPolicy Bypass -File Cek-Prasyarat-Update.ps1 -Product license-server
#   powershell -ExecutionPolicy Bypass -File Cek-Prasyarat-Update.ps1 -Product agent
#   powershell -ExecutionPolicy Bypass -File Cek-Prasyarat-Update.ps1 -Product mdm -Msi C:\rilis\cendoryx-server-0.5.0-x64.msi
#   powershell -ExecutionPolicy Bypass -File Cek-Prasyarat-Update.ps1 -Product mdm -MapSource D:\Peta\package
#
# Pemeriksaan peta: paket peta di -MapSource atau di samping MSI, paket yang sudah terpasang
# di folder maps, CENDORYX_MAP_DIR, CENDORYX_MAP_PUBLIC_KEY di konfigurasi, dan ruang kosong >= 2.4 GB
# di drive data untuk snapshot verifikasi peta (maps-cache). Peta bersifat opsional:
# paket atau kunci yang tidak ada hanya PERINGATAN (instalasi tetap berjalan tanpa peta).
# -MapVerifyHashes menghitung SHA-256 setiap aset paket (lambat untuk paket 2 GB; default hanya
# memeriksa bahwa setiap aset yang disebut manifest ada).
#
# Kode keluar: 0 = semua pemeriksaan lulus, 1 = ada yang GAGAL, 2 = parameter salah.
[CmdletBinding()]
param(
    [ValidateSet('mdm', 'license-server', 'agent')][string]$Product = 'mdm',
    [string]$Msi = '',
    [int]$MinFreeMB = 0,
    [switch]$Json,
    # Folder data alternatif (mis. salinan sintetis untuk latihan); default lokasi resmi produk.
    [string]$DataRoot = '',
    # Folder paket peta eksplisit (sama seperti MAPSOURCE di MSI).
    [string]$MapSource = '',
    # Hash setiap aset paket peta (2,4 GB bisa butuh beberapa menit). Default: cek keberadaan aset.
    [switch]$MapVerifyHashes
)

$ErrorActionPreference = 'Stop'
$results = New-Object System.Collections.Generic.List[object]
function Add-Result([string]$Name, [string]$Status, [string]$Detail) {
    $results.Add([pscustomobject]@{ name = $Name; status = $Status; detail = $Detail })
}
function Pass([string]$n, [string]$d) { Add-Result $n 'LULUS' $d }
function Fail([string]$n, [string]$d) { Add-Result $n 'GAGAL' $d }
function Warn([string]$n, [string]$d) { Add-Result $n 'PERINGATAN' $d }

function Test-PathSafe([string]$path) {
    # ProgramData\Cendoryx is restricted to SYSTEM/Administrators: a non-elevated run gets
    # "access denied" instead of $true/$false, so an unreadable path counts as absent.
    try { return (Test-Path -LiteralPath $path -ErrorAction Stop) } catch { return $false }
}

function Test-Ip4([string]$ip) {
    $a = $ip -split '\.'
    if ($a.Count -ne 4) { return $false }
    foreach ($x in $a) { $n = 0; if (-not [int]::TryParse($x, [ref]$n) -or $n -lt 0 -or $n -gt 255) { return $false } }
    return $true
}

# Only called when -DataRoot is given: points the checks at a folder other than the real
# ProgramData location, so the script can be exercised without touching a live install.
function Resolve-DataRoot([string]$product, [string]$override) {
    if ($override) { return (Resolve-Path -LiteralPath $override -ErrorAction Stop).Path }
    switch ($product) {
        'mdm' { return (Join-Path $env:ProgramData 'Cendoryx') }
        'license-server' { return (Join-Path $env:ProgramData 'CendoryxLicenseServer') }
    }
    return ''
}

# Listener on all interfaces (0.0.0.0) or a wildcard check: a port is "held by Cendoryx" when a
# process listens on it AND that process is a Cendoryx service process.
function Get-Listeners([int]$port) {
    try {
        return @(Get-NetTCPConnection -State Listen -LocalPort $port -ErrorAction Stop)
    } catch {
        return @()
    }
}
function Get-OwningProcessName($conn) {
    try { return (Get-Process -Id $conn.OwningProcess -ErrorAction Stop).ProcessName } catch { return '' }
}

function Check-Ports([int]$dashboard, [int]$agent) {
    if ($dashboard -le 0 -and $agent -le 0) {
        Warn 'port' 'Port dashboard/perangkat belum dikonfigurasi; lewati pemeriksaan port'
        return
    }
    if ($dashboard -gt 0 -and $agent -gt 0 -and $dashboard -eq $agent) {
        Fail 'port' "Port dashboard dan perangkat sama ($dashboard); keduanya harus berbeda"
        return
    }
    foreach ($p in @(@('dashboard', $dashboard), @('perangkat', $agent))) {
        if ($p[1] -le 0) { continue }
        $conns = Get-Listeners $p[1]
        if ($conns.Count -eq 0) {
            Pass ("port $($p[0])") "Port $($p[1]) bebas"
            continue
        }
        $owners = @($conns | ForEach-Object { Get-OwningProcessName $_ } | Where-Object { $_ } | Sort-Object -Unique)
        $ours = @($owners | Where-Object { $_ -match '^(cendoryx|postgres)' })
        if ($ours.Count -gt 0 -and $ours.Count -eq $owners.Count) {
            Pass ("port $($p[0])") "Port $($p[1]) dipegang layanan Cendoryx/PostgreSQL ($($ours -join ', ')) - normal saat update"
        } elseif ($ours.Count -gt 0) {
            Warn ("port $($p[0])") "Port $($p[1]) dipakai bersama: Cendoryx ($($ours -join ', ')) dan proses lain ($((@($owners | Where-Object { $_ -notmatch '^(cendoryx|postgres)' })) -join ', ')); pastikan ini memang listener Cendoryx"
        } else {
            Fail ("port $($p[0])") "Port $($p[1]) dipakai proses lain: $($owners -join ', ')"
        }
    }
}

function Check-Disk([string]$path, [int]$minMB) {
    if (-not (Test-PathSafe $path)) { Warn 'disk' "Folder $path belum ada"; return }
    $qual = Split-Path -Qualifier (Resolve-Path -LiteralPath $path).Path
    $freeMB = [math]::Floor(([IO.DriveInfo]::new($qual)).AvailableFreeSpace / 1MB)
    if ($minMB -le 0) { Pass 'disk' "Ruang bebas di $qual : $freeMB MB" }
    elseif ($freeMB -ge $minMB) { Pass 'disk' "$freeMB MB bebas (minimal $minMB MB)" }
    else { Fail 'disk' "Hanya $freeMB MB bebas di $qual; butuh minimal $minMB MB" }
}

function Check-Msi([string]$path) {
    if (-not $path) { return }
    if (-not (Test-PathSafe $path)) { Fail 'msi' "Berkas MSI tidak ditemukan: $path"; return }
    $h = Get-FileHash -Algorithm SHA256 -LiteralPath $path
    $pub = Get-AuthenticodeSignature -LiteralPath $path
    Pass 'msi' "SHA-256: $($h.Hash)"
    if ($pub.Status -eq 'Valid') { Pass 'msi-signature' "Tanda tangan: $($pub.SignerCertificate.Subject)" }
    else { Warn 'msi-signature' "Tanda tangan Authenticode: $($pub.Status) (cocokkan SHA-256 dengan SHA256SUMS.txt dari sumber tepercaya)" }
}

# ── Peta Indonesia ──────────────────────────────────────────────────────────────────────
# Urutan pencarian sama dengan installer (deploy/windows/map-package.ps1): di tiap root,
# root itu sendiri bila berisi manifest.json, lalu Peta-Indonesia\package, lalu peta\package.
$mapSubdirs = @('Peta-Indonesia\package', 'peta\package')

function Find-MapPackage([string[]]$Roots) {
    foreach ($root in $Roots) {
        if (-not $root) { continue }
        if (-not (Test-PathSafe $root)) { continue }
        if (Test-PathSafe (Join-Path $root 'manifest.json')) { return $root }
        foreach ($sub in $mapSubdirs) {
            $cand = Join-Path $root $sub
            if (Test-PathSafe (Join-Path $cand 'manifest.json')) { return $cand }
        }
    }
    return ''
}

function Read-MapManifest([string]$dir) {
    $path = Join-Path $dir 'manifest.json'
    if (-not (Test-PathSafe $path)) { return $null }
    try { return (Get-Content -Raw -LiteralPath $path | ConvertFrom-Json) } catch { return $null }
}

function Test-MapManifestPath([string]$rel) {
    if (-not $rel) { return $false }
    if ($rel -match '^([\\/])' -or $rel -match '^[a-zA-Z]:') { return $false }
    return -not (($rel -split '[\\/]') -contains '..')
}

# Returns '' when the package is usable, otherwise the first problem. Hashes only with -Verify.
function Test-MapPackage([string]$dir, [switch]$Verify) {
    $m = Read-MapManifest $dir
    if (-not $m) { return 'manifest.json tidak ada atau bukan JSON' }
    foreach ($name in @('pmtiles_file', 'pmtiles_sha256', 'style_file', 'style_sha256', 'glyphs_dir')) {
        if (-not $m.$name) { return "manifest tidak memuat $name" }
    }
    $check = {
        param([string]$rel, [string]$want)
        if (-not (Test-MapManifestPath $rel)) { return "path tidak aman di manifest: $rel" }
        $path = Join-Path $dir $rel
        $item = Get-Item -LiteralPath $path -Force -ErrorAction SilentlyContinue
        if (-not $item -or $item.PSIsContainer) { return "aset hilang: $rel" }
        if (($item.Attributes -band [IO.FileAttributes]::ReparsePoint) -ne 0) { return "aset adalah link/reparse point: $rel" }
        if ($Verify) {
            $got = (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash.ToLowerInvariant()
            if ($got -ne "$want".ToLowerInvariant()) { return "SHA-256 tidak cocok: $rel" }
        }
        return ''
    }
    $problem = & $check $m.pmtiles_file $m.pmtiles_sha256
    if ($problem) { return $problem }
    $problem = & $check $m.style_file $m.style_sha256
    if ($problem) { return $problem }
    if ($m.glyphs) {
        foreach ($prop in $m.glyphs.PSObject.Properties) {
            $problem = & $check (Join-Path $m.glyphs_dir $prop.Name) $prop.Value
            if ($problem) { return $problem }
        }
    }
    return ''
}

function Check-Maps([string]$confPath, [string]$mapsDir) {
    # 1. Paket yang akan dipasang: -MapSource, lalu folder MSI dan induknya, lalu C:\Peta.
    #    Tanpa keduanya (-MapSource/-Msi), folder skrip ini dipakai seperti auto-deteksi installer.
    $roots = @()
    if ($MapSource) { $roots += $MapSource }
    if ($Msi -and (Test-PathSafe $Msi)) {
        $msiDir = Split-Path -Parent (Resolve-Path -LiteralPath $Msi).Path
        $roots += $msiDir
        $roots += (Split-Path -Parent $msiDir)
    }
    if (-not $MapSource -and -not $Msi) { $roots += $PSScriptRoot }
    if ($env:SystemDrive) { $roots += (Join-Path $env:SystemDrive 'Peta') }
    $pkg = Find-MapPackage $roots
    if ($pkg) {
        $problem = Test-MapPackage $pkg -Verify:$MapVerifyHashes
        $m = Read-MapManifest $pkg
        if ($problem) { Warn 'peta-paket' "Paket ditemukan di $pkg tetapi tidak lengkap: $problem. Instalasi tetap jalan tanpa peta; salin ulang paket." }
        else { Pass 'peta-paket' "Paket valid di $pkg (versi $($m.version))$(if ($MapVerifyHashes) { ', semua SHA-256 cocok' })" }
    } else {
        Warn 'peta-paket' "Tidak ada paket peta di -MapSource, samping MSI, atau $env:SystemDrive\Peta. Instalasi tetap jalan (peta 2D dasar); pasang nanti dengan Pasang-Peta.cmd."
    }
    # 2. Paket yang sudah terpasang (dipakai installer untuk memutuskan lewati/pasang).
    if ($mapsDir -and (Test-PathSafe (Join-Path $mapsDir 'manifest.json'))) {
        $problem = Test-MapPackage $mapsDir
        $m = Read-MapManifest $mapsDir
        if ($problem) { Warn 'peta-terpasang' "Folder $mapsDir berisi paket tidak valid: $problem" }
        else {
            Pass 'peta-terpasang' "Peta terpasang di $mapsDir (versi $($m.version))"
            if ($dataDir -and (Test-PathSafe $dataDir)) {
                $qual = Split-Path -Qualifier (Resolve-Path -LiteralPath $dataDir).Path
                $freeMB = [math]::Floor(([IO.DriveInfo]::new($qual)).AvailableFreeSpace / 1MB)
                if ($freeMB -ge 2458) { Pass 'disk-maps-cache' "Ruang bebas di $qual untuk maps-cache: $freeMB MB (>= 2458 MB / 2,4 GB)" }
                else { Warn 'disk-maps-cache' "Ruang bebas di $qual hanya $freeMB MB; verifikasi latar belakang peta (maps-cache) butuh minimal 2458 MB (2,4 GB)" }
            }
        }
    } else {
        Warn 'peta-terpasang' "Belum ada paket peta di $mapsDir (peta dipasang saat instalasi/update bila paket ditemukan)"
    }
    # 3. Konfigurasi: lokasi dan kunci publik peta (nilai kunci tidak pernah dicetak).
    if ($confPath -and (Test-PathSafe $confPath)) {
        $dirLine = Select-String -Path $confPath -Pattern '^CENDORYX_MAP_DIR=(.*)$' -ErrorAction SilentlyContinue
        if ($dirLine) { Pass 'peta-dir' "CENDORYX_MAP_DIR=$($dirLine[-1].Matches[0].Groups[1].Value.Trim())" }
        else { Warn 'peta-dir' 'CENDORYX_MAP_DIR tidak ada di konfigurasi; installer menambahkannya saat install/update' }
        $keyLine = Select-String -Path $confPath -Pattern '^CENDORYX_MAP_PUBLIC_KEY=\S' -ErrorAction SilentlyContinue
        if ($keyLine) { Pass 'peta-kunci' 'CENDORYX_MAP_PUBLIC_KEY terisi (nilai tidak dicetak)' }
        else { Warn 'peta-kunci' 'CENDORYX_MAP_PUBLIC_KEY kosong: server tidak memercayai paket peta mana pun sampai kunci m1 diisi installer' }
    }
}

$installDir = ''
$serviceNames = @()
$dataDir = ''
$dashboardPort = 0
$agentPort = 0
switch ($Product) {
    'mdm' {
        $installDir = 'C:\Program Files\Cendoryx'
        $serviceNames = @('Cendoryx', 'CendoryxPostgreSQL', 'CendoryxUpdater')
        $dataDir = Resolve-DataRoot $Product $DataRoot
        if (-not (Test-PathSafe "$dataDir\cendoryx.conf")) {
            Warn 'config' "Tidak bisa membaca $dataDir\cendoryx.conf (jalankan sebagai Administrator); port tidak diperiksa"
        } else {
            $m = Select-String -Path "$dataDir\cendoryx.conf" -Pattern '^CENDORYX_LISTEN_ADDR=.*:(\d+)\s*$'
            if ($m) { $dashboardPort = [int]$m[-1].Matches[0].Groups[1].Value }
            $m = Select-String -Path "$dataDir\cendoryx.conf" -Pattern '^CENDORYX_AGENT_LISTEN_ADDR=.*:(\d+)\s*$'
            if ($m) { $agentPort = [int]$m[-1].Matches[0].Groups[1].Value }
        }
    }
    'license-server' {
        $installDir = 'C:\Program Files\Cendoryx License Server'
        $serviceNames = @('CendoryxLicenseServer', 'CendoryxLicenseServerPG', 'CendoryxLicenseUpdater')
        $dataDir = Resolve-DataRoot $Product $DataRoot
        if (-not (Test-PathSafe "$dataDir\license-server.conf")) {
            Warn 'config' "Tidak bisa membaca $dataDir\license-server.conf (jalankan sebagai Administrator); port tidak diperiksa"
        } else {
            $m = Select-String -Path "$dataDir\license-server.conf" -Pattern '^CENDORYX_CENTRAL_LISTEN_ADDR=.*:(\d+)\s*$'
            if ($m) { $dashboardPort = [int]$m[-1].Matches[0].Groups[1].Value }
        }
    }
    'agent' {
        $installDir = 'C:\Program Files\Cendoryx Agent'
        $serviceNames = @('CendoryxAgent')
    }
}

$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($identity)
if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { Pass 'admin' 'Dijalankan sebagai Administrator' }
else { Warn 'admin' 'Tidak dijalankan sebagai Administrator; beberapa pemeriksaan mungkin tidak lengkap' }

if (Test-PathSafe $installDir) { Pass 'install-dir' "Ditemukan: $installDir" }
else { Fail 'install-dir' "Tidak ditemukan: $installDir (produk ini terpasang?)" }

foreach ($svc in $serviceNames) {
    $s = Get-Service -Name $svc -ErrorAction SilentlyContinue
    if ($s) { Pass "service $svc" "Status: $($s.Status)" }
    elseif ($svc -eq 'CendoryxUpdater' -or $svc -eq 'CendoryxLicenseUpdater') { Warn "service $svc" 'Layanan updater tidak ada: update dari dashboard tidak tersedia; pakai installer/CLI' }
    else { Fail "service $svc" 'Layanan tidak ditemukan' }
}

$msiexec = @(Get-Process msiexec -ErrorAction SilentlyContinue)
if ($msiexec.Count -eq 0) { Pass 'msiexec' 'Tidak ada proses msiexec lain' }
else { Fail 'msiexec' "Ada $($msiexec.Count) proses msiexec berjalan; tunggu hingga selesai" }

Check-Ports $dashboardPort $agentPort
if ($dataDir) {
    if (Test-PathSafe $dataDir) { Check-Disk $dataDir $MinFreeMB }
    else { Warn 'disk' "Tidak bisa membaca $dataDir (jalankan sebagai Administrator); ruang disk tidak diperiksa" }
}
if ($Msi) { Check-Msi $Msi }

# Peta hanya untuk MDM (License Server tidak memuat peta).
if ($Product -eq 'mdm') {
    $mapDir = Join-Path $dataDir 'maps'
    $confPath = if ($dataDir) { Join-Path $dataDir 'cendoryx.conf' } else { '' }
    if ($confPath -and (Test-PathSafe $confPath)) {
        $m = Select-String -Path $confPath -Pattern '^CENDORYX_MAP_DIR=(.*)$' -ErrorAction SilentlyContinue
        if ($m) { $mapDir = $m[-1].Matches[0].Groups[1].Value.Trim() }
    }
    Check-Maps $confPath $mapDir
}

# K1/key_id: hanya key_id lisensi aktif bila bisa dibaca dari konfigurasi; tidak pernah mencetak kunci.
$conf = switch ($Product) { 'mdm' { "$dataDir\cendoryx.conf" } 'license-server' { "$dataDir\license-server.conf" } default { '' } }
if ($conf -and (Test-PathSafe $conf)) {
    $override = Select-String -Path $conf -Pattern '^CENDORYX_LICENSE_PUBLIC_KEY=' -ErrorAction SilentlyContinue
    if ($override) { Warn 'license-override' 'cendoryx.conf memuat CENDORYX_LICENSE_PUBLIC_KEY; pada binary rilis baris ini diabaikan (override_ignored). Hapus bila tidak dipakai.' }
    else { Pass 'license-override' 'Tidak ada override CENDORYX_LICENSE_PUBLIC_KEY di konfigurasi' }
}

$failed = @($results | Where-Object { $_.status -eq 'GAGAL' }).Count
if ($Json) {
    $results | ConvertTo-Json -Depth 3
} else {
    $results | ForEach-Object { '{0,-9} {1,-24} {2}' -f $_.status, $_.name, $_.detail }
    Write-Output ''
    if ($failed -eq 0) { Write-Output 'HASIL: semua pemeriksaan lulus (atau peringatan saja). Lanjutkan sesuai panduan update.' }
    else { Write-Output "HASIL: $failed pemeriksaan GAGAL. Perbaiki dulu sebelum update." }
}
if ($failed -gt 0) { exit 1 }
exit 0
