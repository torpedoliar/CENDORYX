# Update Windows (MSI) dari 0.2.9 ke Cendoryx 0.3.0

Berlaku untuk pemilik yang **sudah menjalankan 0.2.9** dan ingin memperbarui ke **0.3.0**:
MSI License Server (`01-INSTALLER/License-Server/Windows/cendoryx-license-server-0.3.0-x64.msi`),
MSI MDM (`01-INSTALLER/MDM-Server/Windows/cendoryx-server-0.3.0-x64.msi`), dan
MSI agen Windows (`01-INSTALLER/Agent/Windows/cendoryx-agent-0.3.0-x64.msi`).
Sumber: `deploy/windows/cendoryx-server.wxs`, `deploy/windows/setup.ps1`,
`deploy/windows/setup-license-server.ps1`, `agent-windows/installer/agent.wxs`,
`server/migrations/`, `server/migrations-central/`.

> **Belum diuji:** update **0.2.9 -> 0.3.0** di mesin nyata / VM. Langkah `[Terverifikasi]`
> berarti skrip/berkasnya diperiksa di repo; `[Dari skrip]` berarti diturunkan dari membaca
> skrip dan belum dijalankan langsung pada mesin target.
>
> **MSI 0.3.0:** hash dan ukuran ada di `01-INSTALLER/SHA256SUMS.txt` dan
> `01-INSTALLER/RINGKASAN-ARTEFAK.md`. MSI belum ditandatangani Authenticode: cocokkan SHA-256 dulu.

> **Prasyarat lisensi (0.3.0):** sebelum menaikkan MDM, baca [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).
> Check-in pertama MDM 0.3.0 mengonversi lisensi v2 ke v3 dan **menghanguskan sisa masa tenggang v2**:
> lisensi yang sudah lewat `expires_at` (walau masih dalam 14 hari) langsung `expired` dan dashboard hanya-baca.
> Periksa instalasi berstatus *Masa tenggang* di License Server, lalu perpanjang atau tunda sesuai bagian 2 dokumen itu.

## 1. Prasyarat `[Dari skrip]`

- Windows Server x64, PowerShell 5.1, akun **Administrator**.
- Ruang disk di drive data (`C:\ProgramData\Cendoryx` untuk MDM):
  - Beberapa kali ukuran MSI + dump database (minimal 128 MiB untuk updater).
  - **Jika peta Indonesia terpasang:** minimal **2,4 GB ruang kosong** di drive data untuk snapshot verifikasi peta (`C:\ProgramData\Cendoryx\data\maps-cache`).
- Tidak ada proses `msiexec` lain berjalan.
- EDR/AV: izinkan `C:\Program Files\Cendoryx\` dan `C:\Program Files\Cendoryx License Server\`.
- **Urutan wajib:** **License Server DULU, lalu MDM.**
- **Jangan wipe/Purge:** jangan pernah menjalankan uninstall dengan `PURGE=1` atau `-Purge` atau menghapus database/folder data.

Jalankan pemeriksaan prasyarat (read-only) dari folder `40-Update\`:

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server -Msi ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.3.0-x64.msi
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.3.0-x64.msi -MinFreeMB 2560
```

## 2. Cek versi saat ini (0.2.9) `[Terverifikasi]`

License Server:

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
Invoke-RestMethod http://localhost:18800/v1/version
Get-Content "C:\Program Files\Cendoryx License Server\VERSION"
```

MDM:

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:8080/readyz
Invoke-RestMethod http://localhost:8080/v1/version
Get-Content "C:\Program Files\Cendoryx\VERSION"
Invoke-RestMethod http://localhost:8080/v1/license   # key_id dan status lisensi aktif
```

## 3. Cocokkan berkas MSI 0.3.0 `[Terverifikasi]`

```powershell
Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.3.0-x64.msi
Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.3.0-x64.msi
Get-Content ..\01-INSTALLER\SHA256SUMS.txt
```

Cocokkan juga dengan manifest `r1` di `50-Manifest/` memakai `release-cli.exe verify` (`80-Verifikasi/71-Memverifikasi-Paket.md`).

## 4. Backup wajib sebelum mulai

### 4a. License Server: Paket Pemulihan + Backup `[Terverifikasi]`

1. Pastikan **Paket Pemulihan Terenkripsi** (`cendoryx-license-recovery-pack.json`) dan frasa sandinya sudah tersimpan **offline** (atau ekspor ulang dari UI License Server → **Pengaturan → Paket Pemulihan Terenkripsi**).
2. Buat backup terenkripsi License Server:

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode backup -PassphraseFile C:\aman\frasa-ls.txt
```

Salin hasil di `C:\ProgramData\CendoryxLicenseServer\backups\` ke penyimpanan off-host.

### 4b. MDM: Backup manual `[Terverifikasi]`

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode backup
```

Menulis `C:\ProgramData\Cendoryx\backups\cendoryx-manual-<ts>.zip` berisi `db.dump`, `cendoryx.conf` (atau terenkripsi bila frasa sandi aktif), dan `data.zip`. Paket peta tidak ikut ke arsip. Salin ke off-host:

```powershell
Copy-Item "$env:ProgramData\Cendoryx\backups\cendoryx-manual-*.zip" \\nas\cendoryx-backup\ -ErrorAction Stop
```

## 5. Langkah update berurutan

### 5a. Langkah 1 — Update License Server DULU `[Dari skrip]`

1. Jalankan MSI License Server 0.3.0 sebagai Administrator (klik dua kali, atau senyap):

```powershell
msiexec /i ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.3.0-x64.msi /qn /l*v C:\Temp\ls-upgrade-029.log
```

2. Yang dilakukan installer (`preupgrade` lalu `install`):
   - Memeriksa konfigurasi, PostgreSQL, dan ruang disk (min 32 MB).
   - Membuat snapshot lokal `C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts>.local.zip` tanpa menghapus database atau kunci otoritas `k1`.
   - Menghentikan layanan, memasang binary `0.3.0`, menjalankan seluruh migrasi di `migrations-central\` **secara otomatis** (yang baru di 0.3.0: `0015_license_packages.sql`, tabel paket/set lisensi beserta backfill idempoten dari lisensi v2), lalu menyalakan layanan kembali.
3. Verifikasi License Server 0.3.0:

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
Invoke-RestMethod http://localhost:18800/v1/version      # harus 0.3.0
Get-Content "C:\Program Files\Cendoryx License Server\VERSION"
```

4. Login ke UI License Server, buka menu **Keamanan**, pastikan **Fingerprint Otoritas** tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`, dan buka **Ringkasan** / **Pelanggan** / **Lisensi** untuk memastikan data lama utuh.

### 5b. Langkah 2 — Update MDM ke 0.3.0 `[Dari skrip]`

> Jalankan langkah ini **hanya setelah** License Server 0.3.0 sehat pada langkah 5a.

1. Jalankan MSI MDM 0.3.0 sebagai Administrator (klik dua kali — halaman **Network** mempertahankan port tersimpan — atau senyap):

```powershell
msiexec /i ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.3.0-x64.msi /qn /l*v C:\Temp\mdm-upgrade-029.log
```

2. Yang dilakukan installer (`preupgrade` lalu `install`):
   - Membuat backup otomatis `C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts>.zip`.
   - Menghentikan `CendoryxUpdater`, `Cendoryx`, `CendoryxPostgreSQL` (dan membersihkan `postgres.exe` sisa).
   - Memasang binary `0.3.0`, menjalankan seluruh migrasi di `migrations\` **secara otomatis** (yang baru di 0.3.0: `0067_license_sets.sql` dan `0068_license_reminders.sql`), mempertahankan `C:\ProgramData\Cendoryx\maps\`, menyinkronkan konfigurasi, dan menyalakan layanan kembali.
   - Bila MSI gagal di tengah jalan: MSI melakukan rollback berkas dan memanggil `setup.ps1 -Mode start`. Migrasi database bersifat *expand-only*.
3. Verifikasi layanan & versi MDM 0.3.0:

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-WebRequest http://localhost:8080/readyz -UseBasicParsing | Select-Object StatusCode
Invoke-RestMethod http://localhost:8080/v1/version      # harus 0.3.0
Get-Content "C:\Program Files\Cendoryx\VERSION"
```

### 5c. Langkah 3 — Verifikasi lisensi tetap valid & klik Periksa sekarang `[Terverifikasi]`

Setelah check-in pertama, `GET /v1/license` harus menampilkan `format_version: 3` dan `set_sequence >= 1` dengan seat/edisi yang sama (bila v2 masih berlaku). Bila `state` menjadi `expired` dengan notice konversi, itu akibat konversi (bagian 2 Migrasi-Lisensi-0.3.0.md): perpanjang paket `base` di License Server, lalu **Periksa sekarang**.

1. Catatan kunci: paket MDM 0.3.0 menanam kunci otoritas `k1` yang sama (`53e39545...`) seperti 0.2.9. Selama License Server tidak di-wipe/Purge, kunci `k1` tidak berubah dan lisensi yang sudah terpasang tetap valid.
2. Login ke dashboard MDM → **Pengaturan → Lisensi**:
   - Pastikan kartu hero menampilkan status **Aktif** (bukan *Kedaluwarsa*, *Dicabut*, atau *Ditolak*), dengan seat, edisi, dan masa berlaku yang sama seperti sebelum update.
   - Klik tombol **Periksa sekarang** (`POST /v1/instance/license/check-now`).
   - Pastikan hasil pemeriksaan menampilkan **Berhasil** dan di UI License Server (**Pelanggan → detail → tab Instalasi** dan menu **Lisensi**) instalasi ini terhubung dan berstatus **Terpasang di MDM**.
3. Cek API cepat bila perlu: `Invoke-RestMethod http://localhost:8080/v1/license` (pastikan `key_id` = `k1`, `override_ignored` sesuai).

### 5d. Langkah 4 — Peta Indonesia: tidak perlu dipasang ulang & verifikasi latar belakang `[Dari skrip + kode]`

- **Peta tidak perlu dipasang ulang** saat update dari 0.2.9 ke 0.3.0. Folder `C:\ProgramData\Cendoryx\maps\` dipertahankan oleh MSI (jika tidak menyertakan paket peta lebih baru, installer melewatinya).
- Saat layanan `Cendoryx` menyala, MDM memverifikasi paket peta **di latar belakang**:
  - Dashboard menampilkan status **sedang diverifikasi** beserta **progres persen (%)**; endpoint `GET /v1/maps/config` (butuh sesi login) melaporkan `state: "verifying"`, `progress_bytes`, dan `total_bytes`.
  - Log `C:\ProgramData\Cendoryx\logs\cendoryx.log` mencatat `map package verification started`, `map package verification progress` (persen), lalu `finished` atau `failed` beserta `elapsed`.
  - Verifikasi membuat snapshot di `C:\ProgramData\Cendoryx\data\maps-cache`, sehingga **drive tempat `DATA_DIR` berada (`C:\`) membutuhkan ruang kosong minimal 2,4 GB**. Snapshot lama dibersihkan otomatis saat start.
  - Biasanya selesai dalam 1–4 menit (batas maksimal 30 menit) hingga `state` menjadi `"ready"`.
- **Data yang diminta vendor bila peta macet** (> 30 menit di `verifying` atau berubah ke `invalid` padahal ruang kosong ≥ 2,4 GB):
  1. Output `GET /v1/maps/config` (`state`, `reason`, `progress_bytes`, `total_bytes`).
  2. Baris log `C:\ProgramData\Cendoryx\logs\cendoryx.log` yang memuat `map package verification`.
  3. Ruang kosong drive `C:\ProgramData\Cendoryx\data` dan daftar nama + ukuran berkas di `C:\ProgramData\Cendoryx\data\maps-cache`.
  4. Jenis installer (`Windows MSI`), output `/v1/version`, jenis disk (SSD/HDD/jaringan), dan status antivirus/EDR pada folder `maps` dan `data`.
  5. Isi `C:\ProgramData\Cendoryx\maps\manifest.json` (versi paket) dan hasil verifikasi media paket asal (`sha256sum -c`).

### 5e. Agen Windows `[Dari skrip]`

Agen Windows tidak punya self-update; perbarui per PC dengan [65-Update-Windows-Agent.md](65-Update-Windows-Agent.md) (`cendoryx-agent-0.3.0-x64.msi`).

## 6. Update dari dashboard (alternatif)

Lihat [63-Update-dari-Web.md](63-Update-dari-Web.md). Pastikan License Server tetap diperbarui ke 0.3.0 lebih dulu sebelum memicu update MDM dari dashboard.

## 7. Rollback / pemulihan

Migrasi database (di 0.3.0: `0015` di License Server, `0067`/`0068` di MDM) bersifat *expand-only* dan **tidak** dibatalkan oleh downgrade MSI saja.

- **MDM — restore backup penuh (disarankan bila skema berubah atau update gagal):**

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup "C:\ProgramData\Cendoryx\backups\cendoryx-manual-<ts>.zip"
```

*(Jika memakai arsip otomatis pra-upgrade, ganti nama berkasnya ke `cendoryx-pre-upgrade-<ts>.zip`; jika dienkripsi, set `$env:CENDORYX_BACKUP_PASSPHRASE` seperti pada `00-Panduan/91-Rollback-dan-Pemulihan.md`. Bila perlu kembalikan binary MSI 0.2.9 dulu, pasang MSI 0.2.9 tanpa `PURGE=1`, lalu jalankan `setup.ps1 -Mode restore`.)*

- **License Server — restore snapshot pra-upgrade:**

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup "C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts>.local.zip" -UseLocalConf
```

Rincian lengkap ada di `00-Panduan/91-Rollback-dan-Pemulihan.md`.

## 8. Masalah umum

| Gejala | Penyebab | Solusi |
|---|---|---|
| MSI gagal kode 1603 | EDR memblokir `cendoryx.exe` | Izinkan folder program di EDR; cek `Get-Content C:\Temp\mdm-upgrade-029.log -Encoding Unicode \| Select-String 'WixQuietExec:'` |
| `pre-existing shared memory block is still in use` | `postgres.exe` sisa | `setup.ps1` membersihkannya; restart server bila tetap |
| `another MSI installation is in progress` | ada `msiexec` lain | tunggu hingga selesai |
| `insufficient disk space` | ruang kosong < 128 MiB | kosongkan disk |
| Peta `invalid` karena disk | ruang kosong drive data < 2,4 GB | kosongkan minimal 2,4 GB lalu restart layanan `Cendoryx` |
| Lisensi ditolak (`license key_id is not trusted by this binary`) | License Server sempat di-wipe/Purge sehingga kunci `k1` berubah | Jangan wipe License Server; pulihkan Paket Pemulihan `k1` (`53e39545...`) via Opsi B sebelum setup ulang (`00-Panduan/Memahami-Kunci.md`) |
