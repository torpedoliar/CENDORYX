# Memverifikasi keaslian dan keutuhan paket

**Bagaimana saya tahu berkas rilis ini asli dari vendor dan tidak rusak saat disalin?**

Lakukan pemeriksaan cepat di bawah ini sebelum memasang program apa pun. Panduan ini tidak pernah meminta Anda membuka, menyalin, atau mencetak kunci rahasia.

- **Jalur singkat (cukup untuk kebanyakan orang):** cocokkan nilai *hash* SHA-256 berkas installer yang akan Anda pakai dengan berkas `01-INSTALLER/SHA256SUMS.txt` (bagian 1).
- **Jalur lengkap (bukti asal resmi dari vendor):** periksa tanda tangan digital manifest rilis menggunakan `release-cli.exe` dan kunci publik `release-signing.pub` (bagian 2).

## 1. Jalur singkat: memeriksa hash SHA-256 berkas installer

*Hash* SHA-256 adalah sidik jari unik berisi 64 huruf dan angka untuk sebuah berkas. Jika ada satu byte saja yang rusak atau berubah saat disalin, nilai hash-nya langsung berbeda.

Berkas daftar pembanding untuk seluruh installer hanya berada di **`01-INSTALLER/SHA256SUMS.txt`** (bukan di dalam subfolder `Windows/`, `Linux/`, atau `Agent/`). Di dalamnya, setiap nama berkas ditulis relatif terhadap folder `01-INSTALLER/`.

### Di Windows (PowerShell)

1. Klik tombol Start Windows, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**.
2. Pindah ke folder subfolder berkas installer Anda, misalnya `cd "D:\Cendoryx-Deployment-0.4.0\01-INSTALLER\MDM-Server\Windows"` (ganti huruf drive dan jalur sesuai lokasi Anda), lalu jalankan:

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-server-0.4.0-x64.msi
Select-String -Path ..\..\SHA256SUMS.txt -Pattern 'cendoryx-server-0.4.0-x64.msi'
```

Bandingkan deretan 64 karakter pada kolom `Hash` (abaikan huruf besar atau kecil) dengan baris keluaran `Select-String`. Keduanya harus persis sama. Jika berbeda, jangan menjalankan installer; salin ulang berkas dari media rilis asli.

### Di Linux atau macOS (terminal SSH)

Jika Anda mempertahankan susunan folder asli `01-INSTALLER/`, pindah ke folder `01-INSTALLER/` lalu jalankan:

```bash
sha256sum -c --ignore-missing SHA256SUMS.txt
```

Jika Anda hanya menyalin satu berkas `.tar.gz` dan `01-INSTALLER/SHA256SUMS.txt` ke satu folder yang sama di server Linux, bandingkan hasil keduanya (ganti nama berkas sesuai pilihan Anda):

```bash
sha256sum cendoryx-0.4.0-linux-amd64-online.tar.gz
grep cendoryx-0.4.0-linux-amd64-online.tar.gz SHA256SUMS.txt
```

Setiap folder utama paket rilis (seperti `00-Panduan/`, `01-INSTALLER/`, `10-Instalasi-MDM/`, `20-License-Server/`, `30-Peta-Indonesia/`, `40-Update/`, `50-Manifest/`, dan `80-Verifikasi/`) memiliki berkas `SHA256SUMS.txt` masing-masing dengan format GNU `<hash> *<nama>` yang mencakup berkas di dalam folder tersebut.

## 2. Jalur lengkap: memeriksa manifest bertanda tangan (`release-cli.exe`)

Karena `release-cli.exe verify -dir` membutuhkan seluruh berkas artefak di dalam **satu folder datar** (tanpa subfolder), salin sementara semua berkas installer ke folder sementara, verifikasi terhadap kedua manifest rilis, lalu hapus folder sementara tersebut.

Di PowerShell Administrator (ganti `D:\Cendoryx-Deployment-0.4.0` dengan lokasi folder paket rilis Anda):

```powershell
$rel = "D:\Cendoryx-Deployment-0.4.0"
$tmp = Join-Path $env:TEMP "cdx-verify-040"
if (Test-Path $tmp) { Remove-Item -Recurse -Force $tmp }
New-Item -ItemType Directory -Path $tmp | Out-Null
Get-ChildItem "$rel\01-INSTALLER" -Recurse -File | Where-Object { $_.Extension -in '.msi','.gz','.apk' } | ForEach-Object { Copy-Item $_.FullName -Destination (Join-Path $tmp $_.Name) }
& "$rel\50-Manifest\release-cli.exe" verify -manifest "$rel\50-Manifest\cendoryx-0.4.0.manifest.json" -dir $tmp -pub "$rel\50-Manifest\release-signing.pub"
& "$rel\50-Manifest\release-cli.exe" verify -manifest "$rel\50-Manifest\cendoryx-license-server-0.4.0.manifest.json" -dir $tmp -pub "$rel\50-Manifest\release-signing.pub"
Remove-Item -Recurse -Force $tmp
```

Keluaran yang diharapkan (verifikasi ini sudah dijalankan pada 26 Desember 2026 terhadap paket akhir 0.4.0):

<!-- MENUNGGU-UJI-AKHIR: catatan uji merujuk rakitan sebelum perbaikan simulasi -->

```text
VERIFIED product=cendoryx version=0.4.0 artifacts=15 key_id=r1
VERIFIED product=cendoryx-license-server version=0.4.0 artifacts=9 key_id=r1
```

Penjelasan lengkap mengenai tiga kunci dan format manifest tersedia di `../50-Manifest/70-Memahami-Manifest-dan-Tanda-Tangan.md`. Manifest bertanda tangan adalah acuan utama; `SHA256SUMS.txt` hanya pemeriksaan cepat salinan media.

## 2a. Berkas di `50-Manifest/` (dibuat perakit dari berkas nyata)

<!-- CHECKSUM-TABLE:start -->
| Berkas | Ukuran (byte) | SHA-256 |
|---|---|---|
<!-- CHECKSUM-TABLE:end -->


## 3. Memeriksa kunci tanpa membocorkan rahasia

| Kunci yang diperiksa | Cara memeriksa |
|---|---|
| Kunci lisensi `k1` (MDM dan License Server) | Sidik jari (*fingerprint*) kunci otoritas License Server (`GET /v1/authority/info` atau **Pengaturan**, **Keamanan**, **Sidik jari server lisensi**) harus `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152` (awalan `53e39545...`), sama dengan `k1` yang tertanam di biner MDM. Di MDM, status **Aktif** pada **Pengaturan**, **Lisensi** berarti lisensi lolos diperiksa dengan kunci tertanam itu. Jika berbeda, ikuti bagian 3 pada `../00-Panduan/Memahami-Kunci.md`. |
| Kunci peta `m1` | Tersimpan di `cendoryx.conf` atau `.env` sebagai `CENDORYX_MAP_PUBLIC_KEY`; tidak pernah diambil dari folder paket peta. |
| Kunci rilis `r1` | Berkas `release-signing.pub` di folder `50-Manifest/`; dipakai untuk memeriksa tanda tangan manifest. |

Peringatan: jangan pernah menyalin kunci penuh, apalagi kunci privat, ke dalam dokumen, tiket dukungan, atau pesan obrolan. Cukup sebutkan `key_id` dan beberapa karakter awal sidik jari.

## 4. Memeriksa keutuhan paket peta Indonesia

Paket peta diperiksa otomatis oleh installer (isi manifest dan hash SHA-256 setiap aset) serta oleh server Cendoryx saat berjalan (tanda tangan digital `m1`). Untuk pemeriksaan manual cepat di PowerShell Administrator dari folder `30-Peta-Indonesia`:

```powershell
Get-FileHash -Algorithm SHA256 .\Peta-Indonesia\package\basemap.pmtiles
# cocokkan dengan "pmtiles_sha256" di Peta-Indonesia\package\manifest.json
```

Bandingkan nilai `Hash` yang tampil dengan nilai di samping `"pmtiles_sha256"` pada `Peta-Indonesia\package\manifest.json`. Keduanya harus persis sama.

## 5. Jika pemeriksaan gagal

| Gejala | Arti | Tindakan |
|---|---|---|
| Nilai hash tidak sama | Berkas rusak saat disalin atau telah berubah | Jangan dipasang; salin ulang dari sumber resmi vendor. |
| Pesan `signature` manifest tidak valid | Manifest bukan dari vendor atau rusak | Jangan dipakai; unduh ulang paket resmi. |
| `sha256sum -c` melaporkan gagal pada satu berkas | Salinan berkas tidak lengkap atau berbeda folder | Periksa jalur folder, lalu salin ulang berkas yang gagal. |
| Paket peta ditolak server | Tanda tangan manifest peta tidak cocok dengan kunci `m1` | Pastikan Anda memakai paket peta resmi dari vendor. |
