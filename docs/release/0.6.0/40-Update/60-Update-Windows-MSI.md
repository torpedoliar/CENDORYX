# Update Windows (MSI) ke Cendoryx 0.6.0 (dari 0.5.0, 0.4.0, 0.3.0, atau 0.2.9)

> **PENTING:** HP di grup **tanpa kebijakan** bebas dari aturan lama begitu server MDM diperbarui. Periksa grup sebelum update (`../00-Panduan/95-Mengelola-HP-Sehari-hari.md`).

- **Apakah saya perlu dokumen ini?** Ya, jika License Server atau MDM Anda (**0.5.0**, **0.4.0**, **0.3.0**, atau **0.2.9**) dipasang di Windows memakai berkas `.msi`. Untuk pembaruan lewat dashboard oleh staf kantor non-IT, lihat [63-Update-dari-Web.md](63-Update-dari-Web.md). Untuk pemasangan baru, gunakan `../10-Instalasi-MDM/Windows/10-Instalasi-MDM-Windows-MSI.md` atau `../20-License-Server/Windows/40-Instalasi-License-Server-Windows.md`.
- **Cadangan wajib:** (1) Paket Pemulihan Terenkripsi License Server yang disimpan di luar server beserta frasa sandinya, (2) cadangan License Server (`setup-license-server.ps1 -Mode backup`), dan (3) cadangan penuh MDM (`setup.ps1 -Mode backup`). Salin semuanya ke luar server.
- **Ruang kosong wajib saat naik dari 0.5.0 atau 0.4.0:** minimal **5 GB**. Jangan mematikan komputer server selama pembaruan berjalan.
- **Berapa layanan yang berhenti:** **3 layanan per server** berhenti sementara: pada License Server (`CendoryxLicenseServer`, `CendoryxLicenseServerPG`, `CendoryxLicenseUpdater`), pada MDM (`Cendoryx`, `CendoryxPostgreSQL`, `CendoryxUpdater`).
- **Titik di mana masih bisa mundur:** Lihat bagian 7. Dari 0.2.9, setelah MDM 0.6.0 memeriksa ke License Server 0.6.0, lisensi berformat v3 dan kembali ke 0.2.9 memerlukan pemulihan cadangan di **kedua sisi**.

> **Versi asal 0.2.9?** Baca dulu [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md): sisa masa tenggang lisensi lama hangus saat konversi. Versi asal 0.3.0 ke atas tidak terdampak.

> **Perbaikan otomatis cadangan Windows (0.2.6–0.5.0):** bila sandi peran database cadangan berisi garis miring (`/`), cadangan dari layar dan terjadwal di Windows versi 0.2.6 sampai 0.5.0 gagal (`invalid database DSN format for pg_dump`). Masalah ini diperbaiki otomatis saat naik ke 0.6.0 tanpa langkah admin.

> **Tombol Rollback Windows:** saat MSI 0.6.0 dipasang di atas 0.4.0 atau 0.5.0, installer mencoba menyalin paket MSI versi lama dari cache Windows Installer ke `data\updater-cache\` (bila folder aman dan cache tersedia), sehingga tombol **Rollback ke v\<versi\>** di dashboard tetap tersedia sesudah pembaruan dari dashboard.

Catatan status uji 0.6.0: pada **VM Windows 11**, jalur berhasil `0.4.0`/`0.5.0`/`0.6.0`, gagal migrasi, rollback dashboard, jadwal, berkas palsu, dan pembaruan daring dari License Server uji **lulus**. Masalah layanan tidak sehat sesudah mulai (`503`) serta listrik padam saat `install`, `check`, dan sesudah `approve` **sudah diperbaiki** dan lulus uji ulang di VM dengan pemulih boot otomatis (paket salah identitas atau berkas rusak tanpa salinan sah tetap menampilkan layar bantuan untuk menghubungi penyedia; perlindungan ini hanya berlaku untuk pembaruan yang dijalankan pembaru 0.6.0, bukan saat memasang 0.6.0 dari 0.5.0). **Paket rilis akhir 0.6.0 sudah dibangun (MSI `cendoryx-server-0.6.0-x64.msi` 42.882.609 byte, `cendoryx-license-server-0.6.0-x64.msi` 37.286.600 byte, `cendoryx-agent-0.6.0-x64.msi` 2.392.064 byte; Template `x64;1033`; manifest `r1` terverifikasi), tetapi pemasangan dan pembaruan paket akhir ini belum diuji; disk penuh tepat saat `pg_dump` Windows, layar K9 penuh di Windows nyata, laporan ke License Server resmi dari Windows nyata, Windows Server, asal 0.3.0/0.2.9 di Windows, `arm64`, dan lisensi resmi belum diuji.** Berkas MSI belum ditandatangani Authenticode, sehingga SHA-256 wajib dicocokkan.

## 1. Prasyarat

- Windows Server x64 dengan akun **Administrator**.
- Ruang kosong di drive data (`C:\ProgramData\Cendoryx`): beberapa kali ukuran MSI ditambah cadangan database, dan **minimal 2,4 GB ruang kosong** bila peta Indonesia terpasang (untuk snapshot `maps-cache`).
- Tidak ada proses `msiexec` lain yang sedang berjalan.
- Antivirus/EDR mengizinkan folder `C:\Program Files\Cendoryx\` dan `C:\Program Files\Cendoryx License Server\`.
- **Urutan wajib:** **License Server dulu, lalu MDM.**
- **Jangan pernah** menjalankan uninstall dengan `PURGE=1` atau `-Purge`, atau menghapus database maupun folder data pada server produksi.

Jalankan pemeriksaan prasyarat *read-only* dari folder `40-Update\` di PowerShell Administrator:

```powershell
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product license-server -Msi ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.6.0-x64.msi
powershell -ExecutionPolicy Bypass -File .\Cek-Prasyarat-Update.ps1 -Product mdm -Msi ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.6.0-x64.msi -MinFreeMB 5120
```

Pastikan keduanya keluar dengan kode `0`.

## 2. Cek kondisi awal (versi lama)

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
```

Setelah itu buka dashboard MDM, pilih **Pengaturan**, lalu **Lisensi**. Catat versi saat ini, status lisensi (perhatikan bila **Masa tenggang**), **Pemakaian jatah perangkat**, **Edisi**, dan **Masa berlaku**.

## 3. Cocokkan SHA-256 berkas MSI 0.6.0

Berkas `01-INSTALLER\SHA256SUMS.txt` menyimpan jalur relatif dari folder `01-INSTALLER\`. Dari folder `40-Update\`, jalankan:

```powershell
Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.6.0-x64.msi
Select-String -Path ..\01-INSTALLER\SHA256SUMS.txt -Pattern 'cendoryx-license-server-0.6.0-x64.msi'

Get-FileHash -Algorithm SHA256 ..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.6.0-x64.msi
Select-String -Path ..\01-INSTALLER\SHA256SUMS.txt -Pattern 'cendoryx-server-0.6.0-x64.msi'
```

Pastikan deretan karakter `Hash` cocok persis dengan baris pada `SHA256SUMS.txt`. Untuk verifikasi tanda tangan manifest `r1`, ikuti `../80-Verifikasi/71-Memverifikasi-Paket.md`.

## 4. Buat cadangan wajib sebelum mulai

### 4a. License Server

1. Pastikan **Paket Pemulihan Terenkripsi** (`cendoryx-license-recovery-pack.json`) dan frasa sandinya sudah tersimpan di luar server. Jika perlu mengunduh ulang, buka License Server, menu **Pengaturan**, kartu **Paket Pemulihan Terenkripsi** (di 0.5.0 ada di **Pengaturan**, **Keamanan**).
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

> **License Server 0.3.0:** perbarui dengan MSI ini, langsung di server. Jangan lewat dashboard.

Jalankan MSI License Server 0.6.0 sebagai Administrator (klik dua kali, atau mode senyap dengan log). Untuk mode senyap, PowerShell harus berada di folder `40-Update`:

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  $msi = "..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.6.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ditemukan. Pindah dulu ke folder 40-Update dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" /qn /l*v `"C:\Temp\ls-upgrade-060.log`"" -Wait -PassThru
  $p.ExitCode
}
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**.

Installer secara otomatis membuat snapshot lokal `C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts>.local.zip` saat pembaruan berjalan, menghentikan layanan, memasang program `0.6.0`, menjalankan migrasi database (termasuk `0017` sejak 0.5.0; dari 0.4.0 juga `0016`; dari 0.2.9 juga `0015`) tanpa menghapus data atau kunci `k1`, lalu menyalakan kembali layanan.

Tepat setelah pembaruan 0.6.0 selesai, catat nama persis snapshot pra-upgrade yang baru dibuat itu (akan dibutuhkan bila kelak harus *rollback*):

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

Pastikan versi terbaca `0.6.0`. Masuk ke License Server, buka **Pengaturan**, **Keamanan**, dan pastikan **Sidik jari server lisensi** tetap `53e395459e5d3422f382793dcccf73a7fb5c7e11d3a4957f0263e91de4d06152`. Periksa juga **Beranda**, **Pelanggan**, dan **Lisensi** untuk memastikan data lama utuh. Isi **Kontak bantuan: nama** dan **Kontak bantuan: telepon** di formulir tiap pelanggan agar tampil di layar pembaruan MDM mereka. Lalu buka **Pengaturan**, **Server & pemberitahuan**, dan pastikan **URL Publik Server Lisensi** diawali `https://`; tanpa itu **Kode Koneksi** tidak bisa dibuat.

### 5b. Langkah 2 — Perbarui MDM ke 0.6.0

Jalankan langkah ini **hanya setelah** License Server 0.6.0 sehat pada langkah 5a.

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  $msi = "..\01-INSTALLER\MDM-Server\Windows\cendoryx-server-0.6.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ditemukan. Pindah dulu ke folder 40-Update dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" /qn /l*v `"C:\Temp\mdm-upgrade-060.log`"" -Wait -PassThru
  $p.ExitCode
}
```

Arti kode keluar: **`0`** berhasil, **`3010`** berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**.

Installer secara otomatis membuat cadangan `C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts>.zip` saat pembaruan berjalan, menghentikan tiga layanan MDM, menyalin paket MSI versi lama ke `data\updater-cache\` bila tersedia dan aman, memasang program `0.6.0`, menjalankan perubahan database (sejak 0.5.0: `0073`; dari 0.4.0 ikut `0070`–`0072`; dari 0.3.0 ditambah `0069`), memperbaiki format sandi peran cadangan bila berisi `/`, mempertahankan folder peta `C:\ProgramData\Cendoryx\maps\`, dan menyalakan kembali layanan.

Tepat setelah pembaruan 0.6.0 selesai, catat nama persis cadangan pra-upgrade yang baru dibuat itu (akan dibutuhkan bila kelak harus *rollback*):

```powershell
Get-ChildItem "$env:ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-*.zip" | Sort-Object LastWriteTime -Descending | Select-Object -First 1 LastWriteTime, FullName | Format-List
```

Pastikan `LastWriteTime` sama dengan waktu pembaruan barusan.

Bila cadangan otomatis gagal dibuat, pembaruan MDM berhenti sebelum program diganti (kode keluar `1603`) dan versi lama tetap terpasang. `C:\ProgramData\Cendoryx\logs\setup.log` memuat alasannya, diikuti baris `ERROR the update was stopped`; pesan yang sama ada di log MSI `C:\Temp\mdm-upgrade-060.log`. Perbaiki penyebabnya (mis. ruang disk penuh atau PostgreSQL tidak jalan), lalu jalankan MSI lagi.

**Folder data kosong (pembaruan dari 0.4.0, 0.3.0, atau 0.2.9).** Bila folder `C:\ProgramData\Cendoryx\data` kosong, misalnya karena server belum pernah berhasil berjalan, cadangan otomatis selalu gagal. Penyebabnya ada di skrip versi lama yang masih terpasang.

- Gejala: MSI berhenti dengan kode `1603`, dan `setup.log` memuat `FAILED: Unable to find type [IO.Compression.ZipArchiveMode].`
- Jalan keluar: isi folder itu dengan satu berkas kecil, lalu jalankan MSI lagi. Buka PowerShell sebagai Administrator:

```powershell
New-Item -ItemType Directory -Force "$env:ProgramData\Cendoryx\data" | Out-Null
Set-Content "$env:ProgramData\Cendoryx\data\penanda-cadangan.txt" 'agar cadangan tidak kosong'
```

Berkas itu tidak mengganggu dan boleh dibiarkan.

Verifikasi MDM:

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-WebRequest http://localhost:8080/readyz -UseBasicParsing | Select-Object StatusCode
Invoke-RestMethod http://localhost:8080/v1/version
Get-Content "C:\Program Files\Cendoryx\VERSION"
```

Pastikan `StatusCode` bernilai `200` dan versi terbaca `0.6.0`.

Bila Windows dinyalakan ulang (misalnya setelah kode `3010`), layanan baru siap setelah sekitar 1 sampai 3 menit. Selama itu layanan bisa masih `Stopped`. Itu wajar: tunggu 3 menit, lalu periksa lagi. Ini berlaku juga untuk License Server.

### 5c. Langkah 3 — Periksa lisensi

1. Buka dashboard MDM, pilih **Pengaturan**, lalu **Lisensi**.
2. Klik tombol **Periksa sekarang**.
3. Pastikan status **Aktif**, dengan jatah dan masa berlaku seperti sebelumnya. Di layar yang sama muncul tabel **Paket terpasang**; tabel itu menandakan lisensi sudah memakai format paket yang baru.
4. Jika status berubah menjadi **Kedaluwarsa** disertai pemberitahuan konversi, artinya masa tenggang v2 sudah berakhir saat konversi; perpanjang paket **Utama** di License Server lalu klik **Periksa sekarang** kembali (lihat [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md)).
5. Di License Server, buka halaman pelanggan dan pastikan server terbaca **Terpasang di MDM**.

### 5d. Langkah 4 — Verifikasi peta Indonesia di latar belakang

- **Peta tidak perlu dipasang ulang.** Folder `C:\ProgramData\Cendoryx\maps\` dipertahankan oleh MSI.
- Saat layanan `Cendoryx` menyala, MDM memverifikasi paket peta di latar belakang dan menulis snapshot ke `C:\ProgramData\Cendoryx\data\maps-cache` (membutuhkan ruang kosong **≥ 2,4 GB** di drive data).
- Pantau progres `%` di dashboard atau di log `C:\ProgramData\Cendoryx\logs\cendoryx.log` (cari `map package verification`). Biasanya selesai dalam 1–4 menit (batas maksimal 30 menit).
- Jika macet lebih dari 30 menit atau berubah menjadi `invalid`, siapkan informasi dari `GET /v1/maps/config`, baris log `map package verification`, ruang kosong drive `C:\`, daftar berkas di `C:\ProgramData\Cendoryx\data\maps-cache`, dan isi `C:\ProgramData\Cendoryx\maps\manifest.json` untuk dikirim ke tim dukungan.

### 5e. Agen Windows

Agen Windows tidak memperbarui diri secara otomatis. Ikuti [65-Update-Windows-Agent.md](65-Update-Windows-Agent.md) untuk memasang `cendoryx-agent-0.6.0-x64.msi` di setiap PC.

## 6. Alternatif lewat dashboard

Jika layanan `CendoryxUpdater` aktif, Anda dapat memperbarui MDM lewat dashboard ([63-Update-dari-Web.md](63-Update-dari-Web.md)). License Server tetap harus diperbarui ke **0.6.0** terlebih dahulu. Untuk lompatan dari **0.5.0** atau **0.4.0** ke **0.6.0**, buat cadangan penuh dulu, pastikan ruang kosong disk minimal **5 GB**, dan jangan matikan server (masih memakai pembaru lama). Mulai 0.6.0, fitur pasang otomatis tiap malam dihapus; setiap versi baru selalu butuh persetujuan admin.

**Dashboard MDM 0.3.0 menulis "sedang berjalan" terus setelah gagal?** Bila sudah lebih dari 15 menit dan versinya masih 0.3.0, buka PowerShell sebagai Administrator di server, jalankan `Restart-Service CendoryxUpdater`, perbaiki penyebab yang tertulis di `C:\ProgramData\Cendoryx\logs\setup.log`, lalu pasang MSI 0.6.0 langsung di server (langkah 5b).

**Saat memperbarui 0.4.0 ke 0.5.0 lewat dashboard gagal:** Saat memperbarui 0.4.0 ke 0.5.0, pembaruan yang gagal bisa menampilkan 'Cadangan sebelum pembaruan gagal, sehingga tidak ada yang diganti' padahal cadangannya berhasil dan yang gagal adalah langkah sesudahnya; sebab aslinya ada pada 'Pesan pemasang' di dashboard atau baris `FAILED` di `C:\ProgramData\Cendoryx\logs\setup.log`. Cadangan memang ada bila folder `C:\ProgramData\Cendoryx\backups` berisi `cendoryx-pre-upgrade-<yyyyMMddTHHmmssZ>.zip` bertanggal saat pembaruan itu (jam UTC) dan `setup.log` mencatat `backup written:` dengan nama berkas tersebut; bila keduanya tidak ada, anggap tidak ada cadangan baru dan periksa sebabnya sebelum mencoba lagi.

## 7. Rollback dan pemulihan

**Pastikan versi asal Anda terlebih dahulu** sebelum menjalankan perintah mundur (lihat catatan Anda dari langkah 2, atau arsip cadangan yang Anda buat sebelum pembaruan).

Urutannya selalu sama: pasang program versi asal **dulu**, baru pulihkan cadangan sebelum pembaruan. **Jangan** menjalankan `restore` saat program masih 0.6.0. Pakai nama persis cadangan yang Anda catat tepat setelah pembaruan pada langkah 5a dan 5b; memasang MSI lama (`0.5.0`, `0.4.0`, `0.3.0`, atau `0.2.9`) bisa membuat cadangan baru berisi data 0.6.0, jadi **jangan** memilih berkas "terbaru". Data yang masuk sesudah cadangan dibuat akan hilang.

Untuk setiap perintah `msiexec` di bawah: kode keluar **`0`** berarti berhasil, **`3010`** berarti berhasil tetapi perlu *restart*; selain itu **berhenti dan jangan lanjut**. Seluruh langkah dibungkus `& { ... }` agar kegagalan (`throw`) menghentikan langkah berikutnya walau ditempel sekaligus.

### Jalur utama: kembali ke 0.4.0 (asal 0.4.0)

Format lisensi sama di 0.4.0 dan 0.5.0. Dari 0.4.0, migrasi yang ditambahkan di 0.5.0 adalah License Server `0016` serta MDM `0070`, `0071`, dan `0072`.

- **License Server Windows (wajib *uninstall* 0.5.0 dulu — MSI menolak *downgrade* langsung):**

  Jalankan dari folder `40-Update` di paket 0.5.0, karena perintah mencari installer lewat `..\01-INSTALLER`. Pindah dulu dengan `Set-Location` bila PowerShell berada di folder lain.

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  # 0. Isi nama persis snapshot yang dicatat tepat setelah langkah 5a (bukan yang terbaru nanti!)
  $lsBackup = "C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts-pra-060>.local.zip"
  # Isi letak MSI License Server 0.4.0 (ganti <jalur-ke>)
  $msiLama = "<jalur-ke>\cendoryx-license-server-0.4.0-x64.msi"
  $msiBaru = "..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.6.0-x64.msi"
  foreach ($f in $msiBaru, $msiLama, $lsBackup) { if (-not (Test-Path -LiteralPath $f)) { throw "Berkas tidak ditemukan: $f. Belum ada yang diubah." } }
  $msiBaru = (Resolve-Path -LiteralPath $msiBaru).ProviderPath
  $msiLama = (Resolve-Path -LiteralPath $msiLama).ProviderPath
  # 1. Uninstall 0.6.0 TANPA PURGE=1 (database dan kunci k1 tetap ada)
  $p = Start-Process msiexec -ArgumentList "/x `"$msiBaru`" /qn /l*v `"C:\Temp\ls-uninstall-060.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Uninstall 0.6.0 gagal: $($p.ExitCode)" }
  # 2. Pasang MSI License Server 0.4.0 TANPA PURGE=1
  $p = Start-Process msiexec -ArgumentList "/i `"$msiLama`" /qn /l*v `"C:\Temp\ls-downgrade-040.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang 0.4.0 gagal: $($p.ExitCode)" }
  # 3. Restore snapshot pra-upgrade dari langkah 5a
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup $lsBackup -UseLocalConf
}
```

- **MDM Windows (boleh langsung pasang MSI 0.4.0 tanpa *uninstall*):**

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  # 0. Isi nama persis cadangan yang dicatat tepat setelah langkah 5b (bukan yang terbaru nanti!)
  $mdmBackup = "C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts-pra-060>.zip"
  # 1. Pasang MSI MDM 0.4.0 TANPA PURGE=1 (ganti <jalur-ke>)
  $msiLama = "<jalur-ke>\cendoryx-server-0.4.0-x64.msi"
  foreach ($f in $msiLama, $mdmBackup) { if (-not (Test-Path -LiteralPath $f)) { throw "Berkas tidak ditemukan: $f. Belum ada yang diubah." } }
  $msiLama = (Resolve-Path -LiteralPath $msiLama).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msiLama`" /qn /l*v `"C:\Temp\mdm-downgrade-040.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang 0.4.0 gagal: $($p.ExitCode)" }
  # 2. Restore cadangan pra-upgrade dari langkah 5b
  #    (jika arsip terenkripsi, set $env:CENDORYX_BACKUP_PASSPHRASE terlebih dahulu)
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup $mdmBackup
}
```

### Kembali ke 0.3.0 (asal 0.3.0)

Format lisensi sama di 0.3.0 dan 0.5.0. MDM 0.3.0 tidak mengenal **Kode Koneksi**; bila kelak perlu menyambungkan ulang, pakai isian manual.

- **License Server Windows (wajib *uninstall* 0.5.0 dulu):**

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  $lsBackup = "C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts-pra-060>.local.zip"
  $msiLama = "<jalur-ke>\cendoryx-license-server-0.3.0-x64.msi"
  $msiBaru = "..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.6.0-x64.msi"
  foreach ($f in $msiBaru, $msiLama, $lsBackup) { if (-not (Test-Path -LiteralPath $f)) { throw "Berkas tidak ditemukan: $f. Belum ada yang diubah." } }
  $msiBaru = (Resolve-Path -LiteralPath $msiBaru).ProviderPath
  $msiLama = (Resolve-Path -LiteralPath $msiLama).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/x `"$msiBaru`" /qn /l*v `"C:\Temp\ls-uninstall-060.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Uninstall 0.6.0 gagal: $($p.ExitCode)" }
  $p = Start-Process msiexec -ArgumentList "/i `"$msiLama`" /qn /l*v `"C:\Temp\ls-downgrade-030.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang 0.3.0 gagal: $($p.ExitCode)" }
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup $lsBackup -UseLocalConf
}
```

- **MDM Windows (boleh langsung pasang MSI 0.3.0 tanpa *uninstall*):**

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  $mdmBackup = "C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts-pra-060>.zip"
  $msiLama = "<jalur-ke>\cendoryx-server-0.3.0-x64.msi"
  foreach ($f in $msiLama, $mdmBackup) { if (-not (Test-Path -LiteralPath $f)) { throw "Berkas tidak ditemukan: $f. Belum ada yang diubah." } }
  $msiLama = (Resolve-Path -LiteralPath $msiLama).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msiLama`" /qn /l*v `"C:\Temp\mdm-downgrade-030.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang 0.3.0 gagal: $($p.ExitCode)" }
  # (jika arsip terenkripsi, set $env:CENDORYX_BACKUP_PASSPHRASE terlebih dahulu)
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup $mdmBackup
}
```

### Kembali ke 0.2.9 (asal 0.2.9)

**Wajib pulihkan kedua sisi (License Server dan MDM).** Begitu MDM 0.5.0 memeriksa ke License Server 0.5.0, lisensi v2 dikonversi ke v3 dan sisa masa tenggang 14 hari hangus. Memulihkan satu sisi saja tidak cukup.

- **License Server Windows (wajib *uninstall* 0.5.0 dulu):**

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  $lsBackup = "C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts-pra-060>.local.zip"
  $msiLama = "<jalur-ke>\cendoryx-license-server-0.2.9-x64.msi"
  $msiBaru = "..\01-INSTALLER\License-Server\Windows\cendoryx-license-server-0.6.0-x64.msi"
  foreach ($f in $msiBaru, $msiLama, $lsBackup) { if (-not (Test-Path -LiteralPath $f)) { throw "Berkas tidak ditemukan: $f. Belum ada yang diubah." } }
  $msiBaru = (Resolve-Path -LiteralPath $msiBaru).ProviderPath
  $msiLama = (Resolve-Path -LiteralPath $msiLama).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/x `"$msiBaru`" /qn /l*v `"C:\Temp\ls-uninstall-060.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Uninstall 0.6.0 gagal: $($p.ExitCode)" }
  $p = Start-Process msiexec -ArgumentList "/i `"$msiLama`" /qn /l*v `"C:\Temp\ls-downgrade-029.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang 0.2.9 gagal: $($p.ExitCode)" }
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode restore -Backup $lsBackup -UseLocalConf
}
```

- **MDM Windows (boleh langsung pasang MSI 0.2.9 tanpa *uninstall*):**

```powershell
& {
  New-Item -ItemType Directory -Force -Path C:\Temp | Out-Null
  $mdmBackup = "C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts-pra-060>.zip"
  $msiLama = "<jalur-ke>\cendoryx-server-0.2.9-x64.msi"
  foreach ($f in $msiLama, $mdmBackup) { if (-not (Test-Path -LiteralPath $f)) { throw "Berkas tidak ditemukan: $f. Belum ada yang diubah." } }
  $msiLama = (Resolve-Path -LiteralPath $msiLama).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msiLama`" /qn /l*v `"C:\Temp\mdm-downgrade-029.log`"" -Wait -PassThru
  $p.ExitCode
  if ($p.ExitCode -notin 0, 3010) { throw "Pasang 0.2.9 gagal: $($p.ExitCode)" }
  # (jika arsip terenkripsi, set $env:CENDORYX_BACKUP_PASSPHRASE terlebih dahulu)
  powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup $mdmBackup
}
```

Status uji rollback: rollback dashboard `0.6.1 → 0.6.0` di VM Windows 11 lulus pada jalur API (paket uji), dan perbaikan rollback layanan tidak sehat (`503`) lulus uji ulang di VM. Rollback **paket rilis akhir 0.6.0** (sudah dibangun, belum diuji), **Windows Server**, dan asal 0.3.0/0.2.9 di Windows belum diuji. Rincian perbaikan dan batas pemulihan Windows ada di [Temuan-Update-0.6.0.md](Temuan-Update-0.6.0.md) (bagian *Hasil uji pembaruan Windows* dan *Masalah yang diketahui*). Untuk prosedur pemulihan manual umum lihat `../00-Panduan/91-Rollback-dan-Pemulihan.md`, dan untuk batas mundur lisensi lihat [Migrasi-Lisensi-0.6.0.md](Migrasi-Lisensi-0.6.0.md).

## 8. Masalah umum

| Gejala | Penyebab | Tindakan |
|---|---|---|
| MSI gagal dengan kode `1603` | Antivirus/EDR memblokir program | Izinkan folder program di EDR; periksa `Get-Content C:\Temp\mdm-upgrade-060.log -Encoding Unicode \| Select-String 'WixQuietExec:'` |
| `pre-existing shared memory block is still in use` | Proses `postgres.exe` lama masih tersisa | Tunggu sebentar atau *restart* server, lalu ulangi |
| `another MSI installation is in progress` | Ada instalasi MSI lain berjalan | Tunggu hingga instalasi tersebut selesai |
| `insufficient disk space` | Ruang kosong kurang dari 128 MiB | Kosongkan ruang disk |
| Peta berubah `invalid` | Ruang kosong drive data kurang dari 2,4 GB | Kosongkan minimal 2,4 GB lalu *restart* layanan `Cendoryx` |
| Lisensi ditolak (`key_id is not trusted`) | License Server sempat dihapus bersih sehingga kunci berubah | Jangan *wipe*/*purge*; pulihkan Paket Pemulihan `k1` (`53e39545...`) lewat wizard awal, **Sudah punya paket pemulihan lama? Pulihkan di sini** |
