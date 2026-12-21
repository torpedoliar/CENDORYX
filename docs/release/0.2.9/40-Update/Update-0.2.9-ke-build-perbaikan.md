# Update dari Build 0.2.9 Pertama, Kedua, atau Ketiga ke Build Perbaikan 0.2.9 (Build Keempat)

Berlaku untuk pemilik yang **sudah memasang build 0.2.9 pertama** (MSI MDM `bfb67cc116b897898571f7c32c32e34decefed3cda2d7ca6a9f29c2e0ae622c7`, MSI License Server `8b09d06fb360093289dc374f926d5b99063855c369ee5b2f68935c056a0358bf`) **atau build 0.2.9 kedua** (MSI MDM `bdc6df5ee18ebe8e7ca8c6cf9d73531c91f0584081116c92dc041e5aed557ce5`, MSI License Server `6e19c7359bdbc7a64f4fe0f3f2d7f16581bcf9c547b41a66b3776d80bd2f4e53`) **atau build 0.2.9 ketiga** (MSI MDM `81ae01b03f9647fa1ad1cae85a6fb035825806715844a7e64edc2774bbb182f1`, MSI License Server sama dengan build kedua `6e19c735...`) dan ingin memperbarui ke **build perbaikan 0.2.9 terbaru (build keempat, commit `08c84e3`, MSI MDM `52f4538549071927be5fc09e93d52b0d050772c503152bdbac7f82a2a00d7d08`, versi tetap `0.2.9`)**.

> **Status uji (jujur):** alur upgrade **build 0.2.9 pertama/kedua/ketiga → build perbaikan 0.2.9 (keempat) belum diuji di mesin nyata / VM**.
> Penanda `[Terverifikasi]` berarti tabel MSI, hash SHA-256, dan berkas/skrip diperiksa langsung dari artefak build dan repo;
> `[Dari skrip]` berarti langkah runtime diturunkan dari membaca `cendoryx-license-server.wxs`, `cendoryx-server.wxs`, `setup-license-server.ps1`, dan `setup.ps1`.

---

## 1. Perbedaan Build Pertama, Kedua, Ketiga, dan Build Perbaikan Terbaru (Build Keempat) `[Terverifikasi]`

- **Build pertama → Build keempat (`08c84e3`):** membawa seluruh perbaikan integrasi lisensi & UI (halaman **Lisensi** License Server, *rekey*/*authority check*, kartu **Dicabut**, `AllowSameVersionUpgrades="yes"` pada MSI License Server dan Agen Windows) **ditambah** perbaikan peta Windows (`stamp` deterministik, sinkronisasi & pembukaan ulang snapshot `maps-cache` read-only dengan `FILE_SHARE_DELETE` agar ukuran NTFS tidak terbaca `0 byte`, coba ulang otomatis dengan *backoff*, endpoint `POST /v1/maps/reverify` / tombol **Periksa ulang peta**, pencatatan log tile/Range, dan `Cek-Peta.ps1`) **ditambah** perbaikan penyebab **"peta hanya siluet"** (layer `buildings-3d` ganda pada style paket, protokol PMTiles, header ETag/CORS Range, label/glyph), kamera default Indonesia, pengabaian koordinat `0,0`, serta kalibrasi *padding* fit-bounds dan klaster pin. Pemasang build pertama **wajib memperbarui License Server DULU, lalu MDM**.
- **Build kedua (`42101dc`) atau ketiga (`a41ae06`) → Build keempat (`08c84e3`):** kode License Server, Agen Windows, dan APK Android **tidak berubah** (tidak ada perubahan di `server/internal/licenseserver`, `agent-*`, maupun `deploy/windows/*license*` antara `a41ae06` dan `08c84e3`; hash MSI/tarball/Docker License Server, MSI Agen Windows, dan APK identik; manifest ditandatangani ulang `r1`). Pemasang yang sudah berada di build kedua/ketiga **cukup memperbarui MDM Server** (MSI/tarball Linux/Docker `api`+`web`; image `migrate`+`updater` isinya sama dengan build ketiga).

| Komponen | Build 0.2.9 Pertama | Build 0.2.9 Kedua (`42101dc`) | Build Ketiga (`a41ae06`) | Build Perbaikan Terbaru / Keempat (`08c84e3`) |
|---|---|---|---|---|
| **MSI License Server** (`cendoryx-license-server-0.2.9-x64.msi`) | SHA-256: `8b09d06fb360093289dc374f926d5b99063855c369ee5b2f68935c056a0358bf`<br>`ProductCode`: `{BCF60BD4-29A4-4F6B-8315-33102BB49673}` | SHA-256: `6e19c7359bdbc7a64f4fe0f3f2d7f16581bcf9c547b41a66b3776d80bd2f4e53`<br>`ProductCode`: `{A4B7789E-1C32-48B3-A528-28D756D1225F}` | **Sama dengan build kedua** | **Sama dengan build kedua** (`6e19c7359bdbc7a64f4fe0f3f2d7f16581bcf9c547b41a66b3776d80bd2f4e53`, `{A4B7789E-1C32-48B3-A528-28D756D1225F}`) |
| **MSI MDM Server** (`cendoryx-server-0.2.9-x64.msi`) | SHA-256: `bfb67cc116b897898571f7c32c32e34decefed3cda2d7ca6a9f29c2e0ae622c7`<br>`ProductCode`: `{356D2801-BEDD-46F8-9470-18F166D5FA7D}` | SHA-256: `bdc6df5ee18ebe8e7ca8c6cf9d73531c91f0584081116c92dc041e5aed557ce5`<br>`ProductCode`: `{70C0B7C2-88C0-4AE7-A518-BD8E77CE37CE}` | SHA-256: `81ae01b03f9647fa1ad1cae85a6fb035825806715844a7e64edc2774bbb182f1`<br>`ProductCode`: `{ED5C5599-DE35-4F04-8F69-171B2B854396}` | **BERUBAH:** SHA-256 `52f4538549071927be5fc09e93d52b0d050772c503152bdbac7f82a2a00d7d08`<br>`ProductCode`: `{45E0FF58-96A7-4FCD-B8A4-2F8F563AE86D}` |
| **MSI Agen Windows** (`cendoryx-agent-0.2.9-x64.msi`) | SHA-256: `1613e530a754f09da6a5570644e755868c89c584de2c189859ccd6d3034c0a62`<br>`ProductCode`: `{D1B53EC0-EF29-401C-9EC0-0A2ED36DB8E4}` | SHA-256: `5d45a02a305853ccbd937d39693a88065c196cfed90aa7da28b4d5a3d3b2957e`<br>`ProductCode`: `{A28E469E-7261-4811-8075-36A990DAF74B}` | **Sama dengan build kedua** | **Sama dengan build kedua** (`5d45a02a305853ccbd937d39693a88065c196cfed90aa7da28b4d5a3d3b2957e`, `{A28E469E-7261-4811-8075-36A990DAF74B}`) |
| **APK Android** (`cendoryx-agent-0.2.9.apk`) | `versionCode` 20 (`501f2b0c...`) | Sama (`501f2b0c0a5a788edfaea9a73424199fd3b56fa47bc111828d639dc6261cd4b9`) | Sama | **Sama** (`501f2b0c0a5a788edfaea9a73424199fd3b56fa47bc111828d639dc6261cd4b9`) |

> Catatan tabel `Upgrade` MSI `[Terverifikasi]`: MSI License Server dan Agen Windows memakai `AllowSameVersionUpgrades="yes"` (`VersionMax=0.2.9` inklusif, `Attr=513`) sambil mempertahankan proteksi downgrade (`> 0.2.9`), sedangkan MSI MDM memakai `AllowDowngrades="yes"` (`VersionMin=0.0` inklusif, `Attr=257`). Karena `ProductCode` baru (`{45E0FF58-...}`), `FindRelatedProducts` mendeteksi build pertama, kedua, maupun ketiga sebagai `WIX_UPGRADE_DETECTED`. Namun karena belum diuji di mesin nyata, ikuti **langkah cadangan (bagian 5)** jika `msiexec` tetap menolak versi yang sama.

---

## 2. Aturan Wajib & Prasyarat

1. **Urutan wajib:** **License Server DULU, lalu MDM** (bila memasang dari build kedua atau ketiga, License Server sudah sama sehingga cukup perbarui MDM).
2. **DILARANG wipe / Purge:** jangan pernah menjalankan `PURGE=1`, `-Purge`, `--purge`, `docker compose down -v`, atau menghapus `C:\ProgramData\CendoryxLicenseServer\` maupun `C:\ProgramData\Cendoryx\`. Penghapusan data License Server menghilangkan kunci otoritas `k1` (`53e39545...`).
3. **Cocokkan hash berkas paket baru** sebelum dijalankan (`01-INSTALLER/SHA256SUMS.txt` & `01-INSTALLER/RINGKASAN-ARTEFAK.md`):

```powershell
Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.2.9-x64.msi
# Harus: 6E19C7359BDBC7A64F4FE0F3F2D7F16581BCF9C547B41A66B3776D80BD2F4E53

Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.2.9-x64.msi
# Harus: 52F4538549071927BE5FC09E93D52B0D050772C503152BDBAC7F82A2A00D7D08
```

4. Jalankan pemeriksaan prasyarat read-only dari folder `40-Update\`:

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server -Msi ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.2.9-x64.msi
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.2.9-x64.msi -MinFreeMB 2560
```

---

## 3. Backup & Paket Pemulihan Dulu (WAJIB) `[Terverifikasi]`

### 3a. License Server

1. Pastikan **Paket Pemulihan Terenkripsi** (`cendoryx-license-recovery-pack.json`) dan frasa sandinya sudah tersimpan **offline** (ekspor dari UI License Server → **Pengaturan → Paket Pemulihan Terenkripsi** bila belum).
2. Buat backup terenkripsi dan salin ke off-host:

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode backup -PassphraseFile C:\aman\frasa-ls.txt
Copy-Item "$env:ProgramData\CendoryxLicenseServer\backups\*" \\nas\cendoryx-backup\ls\ -ErrorAction Stop
```

### 3b. MDM Server

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode backup
Copy-Item "$env:ProgramData\Cendoryx\backups\cendoryx-manual-*.zip" \\nas\cendoryx-backup\mdm\ -ErrorAction Stop
```

*(Paket peta di `C:\ProgramData\Cendoryx\maps\` tidak ikut terhapus dan tidak perlu dipasang ulang.)*

---

## 4. Langkah Update Berurutan `[Dari skrip]`

### 4a. Langkah 1 — Pasang MSI License Server Build Perbaikan DULU (Lewati bila sudah build kedua atau ketiga)

Jika mesin masih di **build pertama** (`8b09d06f...`), jalankan dari PowerShell **Administrator** (bila sudah di build kedua/ketiga `6e19c735...`, langsung ke Langkah 2):

```powershell
msiexec /i ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.2.9-x64.msi /qn /l*v C:\Temp\ls-029-perbaikan.log
```

Tunggu hingga selesai, lalu pastikan layanan hidup dan sehat sebelum lanjut ke MDM:

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
Invoke-RestMethod http://localhost:18800/v1/version
```

*(Jika `msiexec` gagal dengan kode `1638` / "another version already installed", lihat **Bagian 5**.)*

### 4b. Langkah 2 — Pasang MSI MDM Build Perbaikan

Setelah License Server sehat:

```powershell
msiexec /i ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.2.9-x64.msi /qn /l*v C:\Temp\mdm-029-perbaikan.log
```

Pastikan layanan menyala:

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-WebRequest http://localhost:8080/readyz -UseBasicParsing | Select-Object StatusCode
Invoke-RestMethod http://localhost:8080/v1/version
```

*(Bila memakai Linux tarball atau Docker Compose, ikuti `61-Update-Linux.md` / `62-Update-Docker.md` dengan artefak build perbaikan baru, tetap dengan urutan License Server dulu lalu MDM dan tanpa `--purge` / `down -v`. Untuk Agen Windows PC, gunakan `cendoryx-agent-0.2.9-x64.msi` baru sesuai `65-Update-Windows-Agent.md`.)*

---

## 5. Langkah Cadangan Jika MSI Menolak Versi Sama (Error 1638) `[Dari skrip]`

Jika saat menjalankan `msiexec /i` muncul galat **"Another version of this product is already installed"** (kode keluar `1638` di log), **JANGAN panik dan JANGAN memakai `PURGE=1`**. Lakukan uninstall **TANPA Purge/wipe**, lalu pasang MSI baru.

> **Keamanan data `[Dari skrip]`:** Pada `deploy/windows/cendoryx-license-server.wxs` dan `deploy/windows/cendoryx-server.wxs`, `RunUninstall` tanpa `PURGE=1` menghapus layanan dan folder `Program Files\...`, tetapi **mempertahankan seluruh folder data** (`C:\ProgramData\CendoryxLicenseServer\` dan `C:\ProgramData\Cendoryx\`, termasuk `pgdata`, `data`, `maps`, konfigurasi, dan kunci otoritas `k1`). Pemasangan MSI baru langsung memakai kembali klaster database dan kunci yang sama.

### 5a. Cadangan License Server (uninstall tanpa Purge -> pasang baru)

```powershell
# 1. Pastikan backup & Paket Pemulihan sudah aman (Bagian 3a)
# 2. Uninstall build pertama TANPA PURGE=1 (JANGAN tambah PURGE=1!)
msiexec /x "{BCF60BD4-29A4-4F6B-8315-33102BB49673}" /qn /l*v C:\Temp\ls-uninstall-nopurge.log

# 3. Pastikan folder data & DB masih ada
Test-Path "C:\ProgramData\CendoryxLicenseServer\pgdata"
Test-Path "C:\ProgramData\CendoryxLicenseServer\license-server.conf"

# 4. Pasang MSI License Server build perbaikan (pakai PROXYIP/PORT jika kustom)
msiexec /i ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.2.9-x64.msi /qn /l*v C:\Temp\ls-029-perbaikan.log
```

### 5b. Cadangan MDM Server (uninstall tanpa Purge -> pasang baru)

```powershell
# 1. Pastikan backup manual MDM sudah aman (Bagian 3b)
# 2. Uninstall build lama TANPA PURGE=1 (JANGAN tambah PURGE=1!)
#    - Bila dari build pertama (bfb67cc1...):
msiexec /x "{356D2801-BEDD-46F8-9470-18F166D5FA7D}" /qn /l*v C:\Temp\mdm-uninstall-nopurge.log
#    - Bila dari build kedua (bdc6df5e...):
# msiexec /x "{70C0B7C2-88C0-4AE7-A518-BD8E77CE37CE}" /qn /l*v C:\Temp\mdm-uninstall-nopurge.log
#    - Bila dari build ketiga (81ae01b0...):
# msiexec /x "{ED5C5599-DE35-4F04-8F69-171B2B854396}" /qn /l*v C:\Temp\mdm-uninstall-nopurge.log

# 3. Pastikan folder data, DB, dan peta masih ada
Test-Path "C:\ProgramData\Cendoryx\pgdata"
Test-Path "C:\ProgramData\Cendoryx\cendoryx.conf"
Test-Path "C:\ProgramData\Cendoryx\maps\manifest.json"

# 4. Pasang MSI MDM build perbaikan (mempertahankan port & ProxyIp di registry)
msiexec /i ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.2.9-x64.msi /qn /l*v C:\Temp\mdm-029-perbaikan.log
```

*(Untuk Agen Windows jika mengalami 1638: `msiexec /x "{D1B53EC0-EF29-401C-9EC0-0A2ED36DB8E4}" /qn`, lalu pasang `cendoryx-agent-0.2.9-x64.msi` baru; `%ProgramData%\Cendoryx\agent-state.json` tetap utuh.)*

---

## 6. Cek Hash MSI & Binary Terpasang `[Terverifikasi]`

Pastikan instalasi yang berjalan di Windows memakai `ProductCode` dan hash paket perbaikan terbaru (bukan build pertama, kedua, maupun ketiga):

```powershell
# 1. Cek ProductCode terpasang di Windows Registry
Get-ItemProperty HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\* -ErrorAction SilentlyContinue |
  Where-Object { $_.DisplayName -like 'Cendoryx*' } |
  Select-Object DisplayName, DisplayVersion, PSChildName, LocalPackage

# 2. Cocokkan SHA-256 LocalPackage (salinan cache MSI Windows Installer) dengan hash MSI terbaru:
#    License Server terbaru : 6E19C7359BDBC7A64F4FE0F3F2D7F16581BCF9C547B41A66B3776D80BD2F4E53 (ProductCode {A4B7789E-...})
#    MDM Server terbaru     : 52F4538549071927BE5FC09E93D52B0D050772C503152BDBAC7F82A2A00D7D08 (ProductCode {45E0FF58-...})
#    (Bukan hash lama build pertama 8B09D06F... / BFB67CC1... atau MDM build kedua BDC6DF5E... atau build ketiga 81AE01B0...)
Get-FileHash -Algorithm SHA256 (Get-ItemProperty HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\* |
  Where-Object { $_.DisplayName -like 'Cendoryx*' }).LocalPackage

# 3. Cek commit build pada binary/API (License Server memakai 42101dc, MDM Server memakai 08c84e3)
Invoke-RestMethod http://localhost:18800/v1/version
Invoke-RestMethod http://localhost:8080/v1/version
```

---

## 7. Verifikasi Fungsional Setelah Update

### 7a. License Server

1. Buka UI License Server di browser.
2. Buka menu **Lisensi**: pastikan halaman **memuat daftar lisensi dengan normal tanpa error 500** (`Terjadi kesalahan pada server.`).
3. Buka menu **Keamanan**: pastikan **Fingerprint Otoritas** tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`.
4. Buka **Pelanggan → detail pelanggan**: pastikan tab **Instalasi**, **Lisensi**, dan **Kode** utuh.

### 7b. MDM Server

1. Buka dashboard MDM → **Pengaturan → Lisensi**:
   - Klik tombol **Periksa sekarang** (`POST /v1/instance/license/check-now`) dan pastikan pemeriksaan berhasil tanpa kesalahan kunci otoritas.
   - Pada kondisi kartu berstatus **Dicabut** (bila diuji atau dialami), pastikan kartu menampilkan keterangan pencabutan dan menyediakan tombol aksi **Hubungkan ulang / Ganti server…** (serta opsi aktivasi ulang sesuai panduan `00-Panduan/Operasional-Lisensi.md`).
2. Buka tampilan **Peta** (dan bila layanan baru saja start):
   - Pastikan saat verifikasi paket peta berjalan di latar belakang, antarmuka menampilkan **progres persen (%)** (endpoint `GET /v1/maps/config` melaporkan `state: "verifying"`, `progress_bytes`, `total_bytes`), lalu menjadi siap (`"ready"`) dan **tetap `ready`** tanpa mengulang verifikasi di polling berikutnya; jika gagal sementara, server mencoba ulang otomatis dengan *backoff* (`retrying failed map package verification after backoff`) atau dapat dipicu ulang lewat tombol **Periksa ulang peta** (`POST /v1/maps/reverify`).
   - Pastikan snapshot di `C:\ProgramData\Cendoryx\data\maps-cache\cendoryx-mapsnapshot-*.pmtiles` menampilkan ukuran penuh arsip (mis. ~2,4 GB, bukan `0 byte`), dan log `C:\ProgramData\Cendoryx\logs\cendoryx.log` tidak mencatat `map package snapshot size mismatch on open` atau kegagalan tile (`map tile request failed`). Dapat dicek cepat dengan `30-Peta-Indonesia\Cek-Peta.ps1`.
   - **Pastikan peta benar-benar berdetail:** zoom ke **Surabaya**; **jalan dan nama jalan/tempat harus muncul**, bukan hanya siluet daratan. Tanpa koordinat valid (atau `0,0`) kamera memakai tampilan Indonesia, bukan titik di Samudra Atlantik. Bila masih siluet saja, jalankan `Cek-Peta.ps1` dan kirim `C:\Cendoryx-Cek-Peta.txt` ke vendor (lihat `00-Panduan/90-Masalah-Umum.md` bagian E).

---

## 8. Dokumen Terkait

- [Operasional Lisensi (0.2.9)](../00-Panduan/Operasional-Lisensi.md)
- [Memahami Kunci & Paket Pemulihan](../00-Panduan/Memahami-Kunci.md)
- [Rollback dan Pemulihan](../00-Panduan/91-Rollback-dan-Pemulihan.md)
- [Memverifikasi Paket](../80-Verifikasi/71-Memverifikasi-Paket.md)
