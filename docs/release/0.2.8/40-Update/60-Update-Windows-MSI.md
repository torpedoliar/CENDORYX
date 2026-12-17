# Update Windows (MSI) ke Cendoryx 0.2.8

Berlaku untuk MSI MDM (`cendoryx-server-<versi>-x64.msi`), MSI License Server
(`cendoryx-license-server-<versi>-x64.msi`), dan agen Windows (`cendoryx-agent-0.2.8-x64.msi`).
Sumber: `deploy/windows/cendoryx-server.wxs`, `deploy/windows/setup.ps1`,
`deploy/windows/setup-license-server.ps1`, `agent-windows/installer/agent.wxs`,
`server/internal/updater/config.go`.

> **Belum diuji:** upgrade ke 0.2.8 di VM (pemilik memilih melewati uji VM untuk server existing).
> Pola MSI lama -> baru pernah diuji harness `deploy/windows/test/lifecycle.ps1` dengan versi lain.
>
> **MSI 0.2.8:** hash dan ukuran ada di `SHA256SUMS.txt`/`RINGKASAN-ARTEFAK.md` setelah build selesai.
> MSI belum ditandatangani Authenticode: cocokkan SHA-256 dulu.

## 1. Prasyarat `[Dari skrip]`

- Windows Server x64, PowerShell 5.1, **Administrator**.
- Ruang disk: beberapa kali MSI + dump database. Updater menolak bila ruang kosong di folder data
  < 128 MiB (`MinDiskBytes = 128 << 20`).
- Tidak ada proses `msiexec` lain.
- EDR: izinkan `C:\Program Files\Cendoryx\`.
- **MSI dari rilis yang sama** dengan License Server yang dipakai (kunci otoritas k1 milik License Server vendor harus cocok).
- Paket peta tersedia di samping MSI bila ingin peta ikut diperbarui (opsional).

## 2. Cek versi saat ini `[Terverifikasi]`

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:8080/readyz
Invoke-RestMethod http://localhost:8080/v1/version
Get-Content "C:\Program Files\Cendoryx\VERSION"
Invoke-RestMethod http://localhost:8080/v1/license   # key_id lisensi aktif
```

License Server:

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
```

## 3. Cocokkan berkas MSI `[Terverifikasi]`

```powershell
Get-FileHash -Algorithm SHA256 .\cendoryx-server-0.2.8-x64.msi
```

Bandingkan dengan `SHA256SUMS.txt` dari sumber tepercaya dan, bila ada, manifest r1 di `50-Manifest/`.

## 4. Backup

### 4a. Backup manual MDM `[Terverifikasi]`

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode backup
```

Menulis `C:\ProgramData\Cendoryx\backups\cendoryx-manual-<ts>.zip` berisi `db.dump`, `cendoryx.conf`
(atau `.enc` bila frasa sandi aktif), dan `data.zip`. Paket peta tidak ikut.

### 4b. Salin off-host

```powershell
Copy-Item "$env:ProgramData\Cendoryx\backups\*.zip" \\nas\cendoryx-backup\ -ErrorAction Stop
```

Arsip memuat `CENDORYX_MASTER_KEY`: tanpa salinan off-host identitas PKI tidak bisa dipulihkan.

### 4c. License Server

Menu **Backups** di konsol owner, atau:

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx License Server\setup-license-server.ps1" -Mode backup -PassphraseFile C:\aman\frasa.txt
```

Frasa sandi minimal 12 karakter dan tidak boleh lewat argumen baris perintah.

## 5. Update berurutan

### 5a. License Server dulu `[Dari skrip]`

1. Jalankan MSI License Server 0.2.8 (klik dua kali atau `msiexec /i ... /qn /l*v ls-upgrade.log`).
2. `preupgrade` memeriksa konfigurasi, PostgreSQL, disk (min 32 MB), membuat snapshot lokal
   `C:\ProgramData\CendoryxLicenseServer\snapshots\cendoryx-license-pre-upgrade-<ts>.local.zip`,
   menyimpan `*.pre-upgrade`, lalu menghentikan layanan.
3. `install` menjalankan migrasi, menyalakan layanan, dan memeriksa `/readyz`.
4. Verifikasi:

```powershell
Get-Service CendoryxLicenseServer, CendoryxLicenseServerPG, CendoryxLicenseUpdater | Format-Table Name, Status
Invoke-RestMethod http://localhost:18800/readyz
Invoke-RestMethod http://localhost:18800/v1/version
```

Login UI License Server, cek **Keamanan** (kunci otoritas) dan **Rilis**.

### 5b. MDM `[Dari skrip]`

1. Klik dua kali MSI MDM 0.2.8. Halaman **Network** menampilkan port tersimpan; biarkan kecuali perlu diubah.
2. `preupgrade` membuat backup `C:\ProgramData\Cendoryx\backups\cendoryx-pre-upgrade-<ts>.zip`,
   menghentikan `CendoryxUpdater`, `Cendoryx`, `CendoryxPostgreSQL`, membersihkan `postgres.exe` sisa.
3. MSI memasang berkas; `install` menjalankan migrasi, sinkronisasi konfigurasi, dan menyalakan layanan.
4. Bila MSI gagal: rollback berkas + `setup.ps1 -Mode start`. Migrasi database tidak dibatalkan (expand-only).
5. Verifikasi:

```powershell
Get-Service Cendoryx, CendoryxPostgreSQL, CendoryxUpdater | Format-Table Name, Status
Invoke-WebRequest http://localhost:8080/readyz -UseBasicParsing | Select-Object StatusCode
Invoke-RestMethod http://localhost:8080/v1/version
```

Harapan: ketiganya `Running`, `/readyz` 200, versi `0.2.8`. Lalu login, cek **Lisensi**, 2FA, peta,
dan satu perangkat.

### 5c. Peta saat update

Peta dipertahankan. Bila paket di samping MSI lebih baru, installer memperbaruinya; bila sudah sama/lebih baru,
dilewati. Detail: `30-Peta-Indonesia/50-Peta-Windows-MSI.md`.

### 5d. Agen Windows `[Dari skrip]`

```powershell
msiexec /i cendoryx-agent-0.2.8-x64.msi /qn
Get-Service CendoryxAgent
```

Agen Windows tidak punya self-update; harus didistribusikan manual (lihat `65-Update-Windows-Agent.md`).

## 6. Update dari dashboard (alternatif)

Lihat [63-Update-dari-Web.md](63-Update-dari-Web.md). Updater menyimpan dump DB di
`updater-backups\`, MSI N dan N-1 di `updater-cache\`, menulis `updater-pending.json`, lalu menjalankan
`msiexec /i <msi> /qn /norestart /l*v <updater-logs\msi-<run>.log>`, dan memeriksa `/readyz` +
`/v1/version` (`succeeded` / `rolled_back` / `failed`).

## 7. Rollback / pemulihan

```powershell
msiexec /i "%ProgramData%\Cendoryx\data\updater-cache\cendoryx-server-<versi-sebelumnya>-x64.msi" /qn /l*v rollback.log
```

Database tidak ikut turun otomatis. Restore backup pra-upgrade bila perlu (lihat
`00-Panduan/91-Rollback-dan-Pemulihan.md`).

## 8. Masalah umum

| Gejala | Penyebab | Solusi |
|---|---|---|
| MSI 1603 | EDR memblokir `cendoryx.exe` | izinkan folder; `Get-Content install.log -Encoding Unicode \| Select-String 'WixQuietExec:'` |
| Port ditolak | dipakai/dipesan Windows | pakai port bebas; arahkan proxy |
| `pre-existing shared memory block is still in use` | postgres.exe sisa | `setup.ps1` menanganinya; restart bila tetap |
| `another MSI installation is in progress` | msiexec lain | tunggu |
| `insufficient disk space` | < 128 MiB | kosongkan disk |
| `release: target version is not newer than current version` | bundle lama | pakai versi lebih baru |
| `license maintenance window does not cover this release` | lisensi tidak mencakup tanggal | perpanjang lisensi |
| `release: current version is below min_from_version` | lompatan terlalu jauh | update bertahap |
| Dashboard tidak terbuka | layanan mati | `Get-Service Cendoryx`; `logs\cendoryx.log`, `updater.log`, `updater-logs\msi-*.log` |
| Lisensi ditolak setelah update | kunci MDM dan License Server tidak satu lini | pakai License Server dari rilis yang sama (`00-Panduan/Memahami-Kunci.md`) |
