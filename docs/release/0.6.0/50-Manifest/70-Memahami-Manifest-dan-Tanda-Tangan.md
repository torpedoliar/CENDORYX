# Memahami manifest dan tanda tangan rilis

**Bagaimana saya tahu berkas rilis ini asli dari vendor dan tidak rusak saat disalin?**

Cendoryx menyediakan dua lapisan pemeriksaan:
- **Pemeriksaan cepat (cukup untuk kebanyakan orang):** cocokkan nilai *hash* SHA-256 berkas installer dengan baris di `01-INSTALLER/SHA256SUMS.txt` (lihat `../80-Verifikasi/71-Memverifikasi-Paket.md`). Hash adalah deretan 64 huruf dan angka unik; satu byte saja berubah atau terpotong saat disalin, hash-nya langsung berbeda.
- **Pemeriksaan penuh (bukti keaslian dari vendor):** verifikasi berkas *manifest* bertanda tangan digital (`cendoryx-0.6.0.manifest.json` dan `cendoryx-license-server-0.6.0.manifest.json`) memakai alat `release-cli.exe` dan kunci publik `release-signing.pub` di folder ini.

## 1. Tiga kunci berbeda

Cendoryx memisahkan tiga kunci keamanan untuk tiga tugas berbeda. Jangan menukarnya.

| Kunci | ID | Fungsi | Pihak yang memegang kunci privat |
|---|---|---|---|
| Rilis | `r1` | Menandatangani daftar isi paket rilis (*manifest*) | Vendor |
| Otoritas lisensi | `k1` | Menandatangani lisensi pelanggan | License Server (beserta Paket Pemulihan) |
| Peta | `m1` | Menandatangani paket peta Indonesia | Vendor (kunci privat tidak pernah dikirim) |

Menandatangani manifest rilis dengan kunci `r1` tidak membuat lisensi diterima: lisensi tetap diperiksa memakai kunci `k1` yang tertanam di dalam program MDM. Peta diperiksa server memakai `CENDORYX_MAP_PUBLIC_KEY` (`m1`).

## 2. Isi berkas manifest

Berkas `cendoryx-0.6.0.manifest.json` (untuk MDM dan agen) serta `cendoryx-license-server-0.6.0.manifest.json` (untuk License Server) memuat informasi rilis dan daftar seluruh berkas artefak: nama berkas, ukuran dalam byte, hash SHA-256, jenis (`msi`, `linux`, `android`, `docker`), serta rincian APK Android (`version_code`, `version_name`, `signature_checksum`). Manifest ditandatangani dengan algoritma Ed25519; kunci publik `r1` untuk memeriksanya tersimpan di `release-signing.pub`.

## 3. Memverifikasi manifest secara offline memakai `release-cli.exe`

Alat `release-cli.exe verify -dir` mensyaratkan seluruh berkas artefak berada di dalam **satu folder datar** (tanpa subfolder). Padahal paket rilis ini menyimpannya di dalam subfolder `01-INSTALLER/MDM-Server/`, `01-INSTALLER/License-Server/`, dan `01-INSTALLER/Agent/`. Karena itu, salin sementara berkas installer ke satu folder datar terlebih dahulu, jalankan pemeriksaan, lalu hapus folder sementara tersebut.

1. Klik tombol Start Windows, ketik `PowerShell`, klik kanan **Windows PowerShell**, lalu pilih **Run as administrator**.
2. Jalankan perintah berikut (ganti `D:\Cendoryx-Deployment-0.6.0` dengan lokasi folder paket rilis Anda):

```powershell
$rel = "D:\Cendoryx-Deployment-0.6.0"
$tmp = Join-Path $env:TEMP "cdx-verify-060"
if (Test-Path $tmp) { Remove-Item -Recurse -Force $tmp }
New-Item -ItemType Directory -Path $tmp | Out-Null
Get-ChildItem "$rel\01-INSTALLER" -Recurse -File | Where-Object { $_.Extension -in '.msi','.gz','.apk' } | ForEach-Object { Copy-Item $_.FullName -Destination (Join-Path $tmp $_.Name) }
& "$rel\50-Manifest\release-cli.exe" verify -manifest "$rel\50-Manifest\cendoryx-0.6.0.manifest.json" -dir $tmp -pub "$rel\50-Manifest\release-signing.pub"
& "$rel\50-Manifest\release-cli.exe" verify -manifest "$rel\50-Manifest\cendoryx-license-server-0.6.0.manifest.json" -dir $tmp -pub "$rel\50-Manifest\release-signing.pub"
Remove-Item -Recurse -Force $tmp
```

Parameter `-pub` menerima format `<key_id>:<base64>` atau jalur ke berkas `.pub`.

**Keluaran terverifikasi pada paket akhir 0.6.0 (`MENUNGGU-060`):**

```text
VERIFIED product=cendoryx version=0.6.0 artifacts=MENUNGGU-060 key_id=r1
VERIFIED product=cendoryx-license-server version=0.6.0 artifacts=MENUNGGU-060 key_id=r1
```

Baris pertama memastikan keaslian tanda tangan dan keutuhan seluruh artefak MDM beserta agen, sedangkan baris kedua memastikan seluruh artefak License Server. Folder sementara `$tmp` otomatis dihapus oleh baris terakhir.

## 4. Menulis catatan rilis dan penanda keamanan (khusus penyedia)

Mulai 0.6.0, penyedia dapat menyertakan catatan rilis berbahasa Indonesia dan Inggris serta menandai rilis keamanan saat menandatangani manifest dengan `release-cli sign`:

- Gunakan `-notes-file <berkas>` untuk membaca teks catatan rilis dari berkas.
- Tambahkan `-security` bila rilis tersebut menutup celah keamanan. Penanda `[security]` otomatis ditempatkan di baris pertama catatan (di dalam tanda tangan rilis), sehingga tetap aman dibaca oleh pembaru 0.5.0 ke bawah.
- Format berkas (maksimal 8192 karakter, `[id]` harus sebelum `[en]`, tiap baris berbentuk `Judul | Penjelasan`):

```text
[id]
Judul singkat | Penjelasan dengan kata sehari-hari.

[en]
Short title | Plain explanation.
```

Contoh berkas catatan rilis ada di `../40-Update/catatan-rilis-0.6.0.txt`.

## 5. Fungsi manifest dalam operasional

- Pembaru otomatis (*web updater*) mengunduh paket dari License Server lalu memeriksa tanda tangan `r1` dan hash SHA-256 setiap berkas sebelum memasangnya.
- Arsip Docker offline belum dapat dipakai lewat jalur *web updater*, karena manifest Docker memakai referensi `repo@sha256`, bukan tag image lokal hasil `docker load`.
- Berkas `SHA256SUMS.txt` di tiap folder adalah alat pemeriksaan cepat untuk salinan media, sedangkan manifest bertanda tangan adalah bukti asal resmi dari vendor. Jika keduanya pernah berbeda setelah berkas disalin ulang, jadikan manifest bertanda tangan sebagai acuan.

## 6. Jika verifikasi gagal

| Pesan atau gejala | Arti | Tindakan |
|---|---|---|
| Pesan `signature` tidak valid | Manifest bukan dari vendor atau berkas rusak | Jangan gunakan paket ini; unduh ulang dari sumber resmi vendor. |
| `checksum mismatch` | Isi berkas berbeda dari catatan di manifest | Jangan dipasang; salin ulang berkas dari media rilis asli. |
| `missing artifact` | Ada berkas yang belum tersalin ke folder datar sementara | Pastikan langkah penyalinan di bagian 3 selesai tanpa galat dan paket rilis utuh. |

Peringatan: jangan pernah mengedit isi berkas manifest atau `SHA256SUMS.txt` hanya agar pemeriksaan terlihat lolos.
