# Update Windows (MSI) dari 0.2.9 ke Cendoryx 0.3.0

- **Apakah saya perlu dokumen ini?** Ya, jika server License Server atau MDM Cendoryx **0.2.9** Anda dipasang di Windows memakai berkas installer `.msi`. Untuk pemasangan baru, gunakan `../10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` atau `../20-License-Server/Windows/40-Instalasi-License-Server-Windows.md`.
- **Cadangan wajib:** (1) Paket Pemulihan Terenkripsi License Server yang disimpan *offline* beserta frasa sandinya, (2) cadangan manual terenkripsi License Server (`setup-license-server.ps1 -Mode backup`), dan (3) cadangan manual MDM (`setup.ps1 -Mode backup`). Salin semua hasil cadangan ke luar server.
- **Berapa layanan yang berhenti:** **3 layanan per server** berhenti sementara saat masing-masing MSI dijalankan: pada License Server (`CendoryxLicenseServer`, `CendoryxLicenseServerPG`, `CendoryxLicenseUpdater`), lalu pada MDM (`Cendoryx`, `CendoryxPostgreSQL`, `CendoryxUpdater`).
- **Titik di mana masih bisa mundur:** Sebelum menjalankan MSI MDM, Anda cukup me-restore snapshot License Server bila terjadi kendala. Setelah MDM 0.3.0 berjalan dan melakukan *check-in* ke License Server 0.3.0 (konversi v2 ke v3), kembali bersih ke 0.2.9 mengharuskan *restore* cadangan pra-update di **kedua sisi** (License Server dan MDM).

> **Prasyarat lisensi:** sebelum menaikkan MDM, baca [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md). *Check-in* pertama MDM 0.3.0 ke License Server 0.3.0 mengonversi lisensi v2 ke v3 dan **menghanguskan sisa masa tenggang v2**. Periksa instalasi berstatus *Masa tenggang* terlebih dahulu.

Catatan status uji: alur pembaruan MSI 0.2.9 ke 0.3.0 di bawah disusun dari skrip installer dan **belum diuji di mesin Windows nyata atau VM**. Berkas MSI juga belum ditandatangani Authenticode, sehingga wajib mencocokkan SHA-256 sebelum dijalankan.

## 1. Prasyarat

- Windows Server x64 dengan akun **Administrator**.
- Ruang kosong di drive data (`C:\ProgramData\Cendoryx`): beberapa kali ukuran MSI ditambah cadangan database, dan **minimal 2,4 GB ruang kosong** bila peta Indonesia terpasang (untuk snapshot `maps-cache`).
- Tidak ada proses `msiexec` lain yang sedang berjalan.
- Antivirus/EDR mengizinkan folder `C:\Program Files\Cendoryx\` dan `C:\Program Files\Cendoryx License Server\`.
- **Urutan wajib:** **License Server dulu, lalu MDM.**
- **Jangan pernah** menjalankan uninstall dengan `PURGE=1` atau `-Purge`, atau menghapus database maupun folder data pada server produksi.

Jalankan pemeriksaan prasyarat *read-only* dari folder `40-Update\` di PowerShell Administrator:

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server -Msi ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.3.0-x64.msi
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.3.0-x64.msi -MinFreeMB 2560
```

Pastikan keduanya keluar dengan kode `0`.

## 2. Cek kondisi awal (0.2.9)

Periksa layanan dan versi License Server:

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
Invoke-RestMethod http://localhost:18800/v1/version
Get-Content "C:\Program Files\Cendoryx License Server\VERSION"
```

Periksa layanan, versi, dan status lisensi MDM:

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:8080/readyz
Invoke-RestMethod http://localhost:8080/v1/version
Get-Content "C:\Program Files\Cendoryx\VERSION"
Invoke-RestMethod http://localhost:8080/v1/license
```

Catat versi saat ini, nilai `key_id`, serta `state` lisensi (perhatikan bila masih `grace`).

## 3. Cocokkan SHA-256 berkas MSI 0.3.0

Berkas `01-INSTALLER\SHA256SUMS.txt` menyimpan jalur relatif dari folder `01-INSTALLER\`. Dari folder `40-Update\`, jalankan:

```powershell
Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.3.0-x64.msi
Select-String -Path ..\01-INSTALLER\SHA256SUMS.txt -Pattern 'cendoryx-license-server-0.3.0-x64.msi'

Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.3.0-x64.msi
Select-String -Path ..\01-INSTALLER\SHA256SUMS.txt -Pattern 'cendoryx-server-0.3.0-x64.msi'
```

Pastikan deretan karakter `Hash` cocok persis dengan baris pada `SHA256SUMS.txt`. Untuk verifikasi tanda tangan manifest `r1`, ikuti `../80-Verifikasi/71-Memverifikasi-Paket.md`.

## 4. Buat cadangan wajib sebelum mulai

### 4a. License Server

1. Pastikan **Paket Pemulihan Terenkripsi** (`cendoryx-license-recovery-pack.json`) dan frasa sandinya sudah tersimpan di luar server. Jika perlu mengunduh ulang, buka UI License Server → **Pengaturan → Paket Pemulihan Terenkripsi**.
2. Buat berkas frasa sandi (minimal 12 karakter) dan batasi izin aksesnya agar `setup-license-server.ps1` tidak menolaknya karena izin `Users`/`Everyone`/`Authenticated Users` (perintah ini aman diulang dan **tidak** menimpa berkas yang sudah ada):

```powershell
New-Item -ItemType Directory -Force -Path C:\aman | Out-Null
if (Test-Path C:\aman\frasa-ls.txt) {
  Write-Warning 'Berkas C:\aman\frasa-ls.txt sudah ada dan tidak ditimpa.'
} else {
  $sec = Read-Host -Prompt "Frasa sandi backup LS (min 12 karakter)" -AsSecureString
  $plain = [Net.NetworkCredential]::new('', $sec).Password
  if ($plain.Length -lt 12) { throw 'Frasa sandi minimal 12 karakter' }
  [IO.File]::WriteAllText("C:\aman\frasa-ls.txt", $plain)
  icacls C:\aman\frasa-ls.txt /inheritance:r /grant:r "Administrators:(R)" "SYSTEM:(R)"
}
```

3. Jalankan cadangan terenkripsi:

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode backup -PassphraseFile C:\aman\frasa-ls.txt
```

Salin berkas cadangan pra-update tersebut dari `C:\ProgramData\CendoryxLicenseServer\backups\` ke penyimpanan di luar server dan **catat nama persisnya**.

### 4b. MDM

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode backup
```

Perintah ini menghasilkan `C:\ProgramData\Cendoryx\backups\cendoryx-manual-<ts>.zip` berisi dump database, konfigurasi, dan data (paket peta tidak ikut ke dalam arsip). Salin berkas ke penyimpanan di luar server, misalnya:

```powershell
Copy-Item "$env:ProgramData\Cendoryx\backups\cendoryx-manual-*.zip" \\nas\cendoryx-backup\ -ErrorAction Stop
```

## 5. Langkah pembaruan berurutan

### 5a. Langkah 1 — Perbarui License Server lebih dulu

Jalankan MSI License Server 0.3.0 sebagai Administrator (klik dua kali, atau mode senyap dengan log):

```powershell
New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
$p = Start-Process msiexec -ArgumentList '/i "..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.3.0-x64.msi" /qn /l*v "C:\Temp\ls-upgrade-029.log"' -Wait -PassThru
$p.ExitCode
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**.

Installer secara otomatis membuat snapshot lokal `C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts>.local.zip` saat pembaruan berjalan, menghentikan layanan, memasang program `0.3.0`, menjalankan migrasi `0015` (menambah tabel paket lisensi tanpa menghapus data atau kunci `k1`), lalu menyalakan kembali layanan.

Tepat setelah pembaruan 0.3.0 selesai, catat nama persis snapshot pra-upgrade yang baru dibuat itu (akan dibutuhkan bila kelak harus *rollback*):

```powershell
Get-ChildItem "$env:ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-*.local.zip" | Sort-Object LastWriteTime -Descending | Select-Object -First 1 LastWriteTime, FullName | Format-List
```

Pastikan `LastWriteTime` sama dengan waktu pembaruan barusan. Jika waktunya lebih lama, cadangan otomatis gagal dibuat; jangan pakai berkas itu untuk *rollback*, gunakan cadangan manual yang Anda buat sebelum pembaruan.

Verifikasi License Server:

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
Invoke-RestMethod http://localhost:18800/v1/version
Get-Content "C:\Program Files\Cendoryx License Server\VERSION"
```

Pastikan versi terbaca `0.3.0`. Masuk ke UI License Server, buka menu **Keamanan**, dan pastikan **Fingerprint Otoritas** tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`. Periksa juga menu **Ringkasan**, **Pelanggan**, dan **Lisensi** untuk memastikan data lama utuh.

### 5b. Langkah 2 — Perbarui MDM ke 0.3.0

Jalankan langkah ini **hanya setelah** License Server 0.3.0 sehat pada langkah 5a.

```powershell
New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
$p = Start-Process msiexec -ArgumentList '/i "..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.3.0-x64.msi" /qn /l*v "C:\Temp\mdm-upgrade-029.log"' -Wait -PassThru
$p.ExitCode
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**.

Installer secara otomatis membuat cadangan `C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts>.zip` saat pembaruan berjalan, menghentikan tiga layanan MDM, memasang program `0.3.0`, menjalankan migrasi `0067` dan `0068`, mempertahankan folder peta `C:\ProgramData\Cendoryx\maps\`, dan menyalakan kembali layanan.

Tepat setelah pembaruan 0.3.0 selesai, catat nama persis cadangan pra-upgrade yang baru dibuat itu (akan dibutuhkan bila kelak harus *rollback*):

```powershell
Get-ChildItem "$env:ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-*.zip" | Sort-Object LastWriteTime -Descending | Select-Object -First 1 LastWriteTime, FullName | Format-List
```

Pastikan `LastWriteTime` sama dengan waktu pembaruan barusan. Jika waktunya lebih lama, cadangan otomatis gagal dibuat; jangan pakai berkas itu untuk *rollback*, gunakan cadangan manual yang Anda buat sebelum pembaruan.

Verifikasi MDM:

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-WebRequest http://localhost:8080/readyz -UseBasicParsing | Select-Object StatusCode
Invoke-RestMethod http://localhost:8080/v1/version
Get-Content "C:\Program Files\Cendoryx\VERSION"
```

Pastikan `StatusCode` bernilai `200` dan versi terbaca `0.3.0`.

### 5c. Langkah 3 — Periksa lisensi dan klik Periksa sekarang

1. Buka dashboard MDM → **Pengaturan → Lisensi**.
2. Klik tombol **Periksa sekarang**.
3. Pastikan status menjadi **Aktif** (bila lisensi v2 belum melewati `expires_at`), dan hasil `Invoke-RestMethod http://localhost:8080/v1/license` menampilkan `format_version: 3`, `set_sequence >= 1`, serta `key_id: "k1"`.
4. Jika status berubah menjadi **Kedaluwarsa** disertai pemberitahuan konversi, artinya masa tenggang v2 sudah berakhir saat konversi; perpanjang paket `base` di License Server lalu klik **Periksa sekarang** kembali (lihat [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md)).
5. Di License Server (**Pelanggan → detail → tab Instalasi** dan menu **Lisensi**), pastikan status penyaluran terbaca **Terpasang di MDM**.

### 5d. Langkah 4 — Verifikasi peta Indonesia di latar belakang

- **Peta tidak perlu dipasang ulang.** Folder `C:\ProgramData\Cendoryx\maps\` dipertahankan oleh MSI.
- Saat layanan `Cendoryx` menyala, MDM memverifikasi paket peta di latar belakang dan menulis snapshot ke `C:\ProgramData\Cendoryx\data\maps-cache` (membutuhkan ruang kosong **≥ 2,4 GB** di drive data).
- Pantau progres `%` di dashboard atau di log `C:\ProgramData\Cendoryx\logs\cendoryx.log` (cari `map package verification`). Biasanya selesai dalam 1–4 menit (batas maksimal 30 menit).
- Jika macet lebih dari 30 menit atau berubah menjadi `invalid`, siapkan informasi dari `GET /v1/maps/config`, baris log `map package verification`, ruang kosong drive `C:\`, daftar berkas di `C:\ProgramData\Cendoryx\data\maps-cache`, dan isi `C:\ProgramData\Cendoryx\maps\manifest.json` untuk dikirim ke tim dukungan.

### 5e. Agen Windows

Agen Windows tidak memperbarui diri secara otomatis. Ikuti [65-Update-Windows-Agent.md](65-Update-Windows-Agent.md) untuk memasang `cendoryx-agent-0.3.0-x64.msi` di setiap PC.

## 6. Alternatif lewat dashboard

Jika layanan `CendoryxUpdater` aktif, Anda dapat memperbarui MDM dari dashboard (**Pengaturan instalasi → Pembaruan**); ikuti [63-Update-dari-Web.md](63-Update-dari-Web.md). License Server tetap harus diperbarui ke 0.3.0 terlebih dahulu.

## 7. Rollback dan pemulihan

Migrasi database 0.3.0 (`0015` di License Server, `0067` dan `0068` di MDM) bersifat menambah saja (*expand-only*), dan perintah `restore` selalu menjalankan ulang migrasi milik program yang sedang terpasang. Karena itu, **jangan** langsung menjalankan `restore` saat program masih 0.3.0. **Gunakan nama persis berkas cadangan/snapshot pra-upgrade yang Anda catat tepat setelah upgrade 0.3.0 selesai pada langkah 5a dan 5b**, karena memasang MSI 0.2.9 akan membuat *snapshot* baru yang berisi data 0.3.0 — **jangan** memilih berkas "terbaru".

Untuk setiap perintah `msiexec` di bawah: kode keluar **`0`** berarti berhasil, **`3010`** berarti berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**. Seluruh langkah dibungkus `& { ... }` agar kegagalan (`throw`) menghentikan langkah berikutnya walau ditempel sekaligus.

- **License Server Windows (wajib *uninstall* dulu — MSI menolak *downgrade* langsung):**

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  # 0. Isi nama persis snapshot yang dicatat tepat setelah langkah 5a (bukan yang terbaru nanti!)
  $lsBackup = "C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts-pra-030>.local.zip"
  # 1. Uninstall 0.3.0 TANPA PURGE=1 (database dan kunci k1 tetap ada)
  $p = Start-Process msiexec -ArgumentList '/x "..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.3.0-x64.msi" /qn /l*v "C:\Temp\ls-uninstall-030.log"' -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Uninstall gagal: $($p.ExitCode)" }
  # 2. Pasang MSI License Server 0.2.9 TANPA PURGE=1 (ganti <jalur-ke>)
  $p = Start-Process msiexec -ArgumentList '/i "<jalur-ke>\cendoryx-license-server-0.2.9-x64.msi" /qn /l*v "C:\Temp\ls-downgrade-029.log"' -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang 0.2.9 gagal: $($p.ExitCode)" }
  # 3. Restore snapshot pra-upgrade dari langkah 5a
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup $lsBackup -UseLocalConf
}
```

- **MDM Windows (boleh langsung pasang MSI 0.2.9 tanpa *uninstall*):**

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  # 0. Isi nama persis cadangan yang dicatat tepat setelah langkah 5b (bukan yang terbaru nanti!)
  $mdmBackup = "C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts-pra-030>.zip"
  # 1. Pasang MSI MDM 0.2.9 TANPA PURGE=1 (ganti <jalur-ke>)
  $p = Start-Process msiexec -ArgumentList '/i "<jalur-ke>\cendoryx-server-0.2.9-x64.msi" /qn /l*v "C:\Temp\mdm-downgrade-029.log"' -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang 0.2.9 gagal: $($p.ExitCode)" }
  # 2. Restore cadangan pra-upgrade dari langkah 5b
  #    (jika arsip terenkripsi, set $env:CENDORYX_BACKUP_PASSPHRASE terlebih dahulu)
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup $mdmBackup
}
```

Langkah *rollback* 0.3.0 ke 0.2.9 di atas **belum diuji di mesin Windows nyata**. Rincian batas rollback lisensi bertumpuk dan prosedur lengkap ada di `../00-Panduan/91-Rollback-dan-Pemulihan.md` dan [Migrasi-Lisensi-0.3.0.md](Migrasi-Lisensi-0.3.0.md).

## 8. Masalah umum

| Gejala | Penyebab | Tindakan |
|---|---|---|
| MSI gagal dengan kode `1603` | Antivirus/EDR memblokir program | Izinkan folder program di EDR; periksa `Get-Content C:\Temp\mdm-upgrade-029.log -Encoding Unicode \| Select-String 'WixQuietExec:'` |
| `pre-existing shared memory block is still in use` | Proses `postgres.exe` lama masih tersisa | Tunggu sebentar atau *restart* server, lalu ulangi |
| `another MSI installation is in progress` | Ada instalasi MSI lain berjalan | Tunggu hingga instalasi tersebut selesai |
| `insufficient disk space` | Ruang kosong kurang dari 128 MiB | Kosongkan ruang disk |
| Peta berubah `invalid` | Ruang kosong drive data kurang dari 2,4 GB | Kosongkan minimal 2,4 GB lalu *restart* layanan `Cendoryx` |
| Lisensi ditolak (`key_id is not trusted`) | License Server sempat dihapus bersih sehingga kunci berubah | Jangan *wipe*/*purge*; pulihkan Paket Pemulihan `k1` (`53e39545...`) lewat **Opsi B: Pulihkan dari Paket Pemulihan Lama (DR)** |
