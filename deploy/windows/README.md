# Cendoryx Server di Windows Server

`cendoryx-server-<versi>-x64.msi` memasang seluruh komponen yang dibutuhkan satu server: `cendoryx.exe` (dengan dashboard sudah ter-embed), `cendoryx-admin.exe`, `cendoryx-updater.exe`, PostgreSQL 16 privat, serta skrip setup (`setup.ps1`, `retention.ps1`). Tidak ada komponen yang diunduh selama proses instalasi.

Untuk panduan end-to-end mulai dari instalasi hingga pendaftaran perangkat pertama, lihat [`docs/quick-start-id.md`](../../docs/quick-start-id.md).

## Instal

Klik dua kali file MSI. Halaman **Network** akan menanyakan port dashboard, port perangkat, dan alamat IP reverse proxy. Port apa pun yang bebas dapat digunakan, dan seluruh konfigurasi mengikuti pilihan tersebut: file bootstrap, aturan firewall, serta layanan Windows. Tombol **Next** memvalidasi kedua port di server ini; port yang dipesan Windows (Hyper-V, WSL 2, atau Docker Desktop memesan blok port saat boot) atau sedang dipakai program lain ditolak lengkap dengan alasannya serta saran port yang bebas. Pada instalasi pertama, halaman dimulai dengan `8080`/`8443` (atau port bebas terdekat bila sudah terpakai). PostgreSQL privat memilih port bebasnya sendiri (`54329` atau port bebas berikutnya).

Instalasi senyap (*quiet install*) dari PowerShell **Administrator**, di folder yang berisi MSI:

```powershell
& {
  $msi = "cendoryx-server-0.2.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ada di folder ini. Pindah dulu ke folder berkas itu dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" PROXYIP=10.0.0.2 DASHBOARDPORT=8080 AGENTPORT=8443 /qn /l*v `"install.log`"" -Wait -PassThru
  $p.ExitCode
}
```

| Properti MSI | Default | Arti |
|---|---|---|
| `PROXYIP` | kosong | Alamat IP reverse proxy. Aturan firewall hanya mengizinkan alamat ini; bila kosong, firewall mengizinkan `LocalSubnet`. |
| `DASHBOARDPORT` | `8080` | Port Dashboard dan API Admin. |
| `AGENTPORT` | `8443` | Port jalur agen perangkat (mTLS). |
| `PURGE` | kosong | Set `PURGE=1` saat uninstall untuk ikut menghapus data dan database di `%ProgramData%\Cendoryx`. |

Nilai yang dipilih disimpan di `HKLM\SOFTWARE\Cendoryx\Server`. Upgrade atau instal ulang tanpa properti tersebut mempertahankan nilai lama; memberikan properti baru akan memperbaruinya (file bootstrap dan aturan firewall ikut disesuaikan). Instalasi senyap melakukan validasi port yang sama dan berhenti dengan pesan alasan sebelum mengubah sistem bila port tidak tersedia.

Jika dashboard diakses melalui reverse proxy HTTPS (lihat [`deploy/caddy/Caddyfile.example`](../caddy/Caddyfile.example)), jalankan `setup.ps1` dengan `-DashboardHttps` (atau pastikan `CENDORYX_COOKIE_SECURE=1` ada di `%ProgramData%\Cendoryx\cendoryx.conf` lalu restart service `Cendoryx`):

```powershell
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode install -ProxyIp 10.0.0.2 -DashboardPort 8080 -AgentPort 8443 -DashboardHttps
```

Log instalasi diakhiri dengan baris `SETUP REQUIRED` yang menunjuk file terbatas `%ProgramData%\Cendoryx\data\setup-code.txt` berisi kode setup sekali pakai (kodenya sendiri tidak pernah ditulis ke log). Baris yang sama tercatat di `%ProgramData%\Cendoryx\logs\setup.log`. Baca kode tersebut sebagai Administrator, lalu buka dashboard dan jalankan wizard setup. Tidak ada file konfigurasi yang perlu diedit manual setelahnya.

## Paket peta (basemap) otomatis

Peta tetap paket terpisah (tidak ada di dalam MSI). Installer memasangnya **sekali** pada instalasi pertama, dan update berikutnya melewatinya selama folder `maps\` sudah berisi paket valid dengan versi sama atau lebih baru. Kunci publik penandatangan (`CENDORYX_MAP_PUBLIC_KEY`) dibawa installer sendiri (dari `keys/map-signing.pub` saat build), ditulis ke `cendoryx.conf` hanya bila belum ada, dan tidak pernah menimpa nilai pemilik.

Urutan pencarian otomatis (MSI `/qn` maupun wizard): `MAPSOURCE` bila diisi; lalu folder MSI (`[SourceDir]`), induknya, dan `C:\Peta`; di tiap lokasi: folder itu sendiri bila berisi `manifest.json`, lalu `Peta-Indonesia\package`, lalu `peta\package`.

```powershell
& {
  $msi = "cendoryx-server-0.5.0-x64.msi"
  if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas $msi tidak ada di folder ini. Pindah dulu ke folder berkas itu dengan cd, lalu ulangi." }
  $msi = (Resolve-Path -LiteralPath $msi).ProviderPath
  $p = Start-Process msiexec -ArgumentList "/i `"$msi`" MAPSOURCE=`"D:\Peta\package`" PROXYIP=10.0.0.2 /qn /l*v `"install.log`"" -Wait -PassThru
  $p.ExitCode
}
```

Peta tidak ada atau rusak **tidak menggagalkan** instalasi: `setup.log` mencatat `warning:` dan dashboard berjalan tanpa peta. Pasang kemudian dengan klik dua kali `C:\Program Files\Cendoryx\Pasang-Peta.cmd` (meminta hak admin, membuka pemilih folder) atau `setup.ps1 -Mode install-basemap -BasemapPath <folder>`. Wizard MSI tidak punya kolom lokasi peta; gunakan `MAPSOURCE`, auto-deteksi, atau `Pasang-Peta.cmd`.

## Firewall & Reverse Proxy (`:8080` vs `:8443`)

| Port default | Peran | Aturan firewall & proxy yang disarankan |
|---|---|---|
| `:8080` (`CENDORYX_LISTEN_ADDR`) | Dashboard Web & Admin API (HTTP polos) | Diterminasi HTTPS oleh reverse proxy (mis. Caddy di [`deploy/caddy/Caddyfile.example`](../caddy/Caddyfile.example)). Izinkan `:8080` **hanya** dari IP reverse proxy (`PROXYIP`) atau loopback jika proxy berada di host yang sama. |
| `:8443` (`CENDORYX_AGENT_LISTEN_ADDR`) | Jalur Agen Perangkat (mTLS + SPKI pin di `cendoryx.exe`) | **Jangan** diterminasi TLS-nya oleh reverse proxy. Perangkat harus terhubung langsung ke `:8443` atau melalui L4 TCP/TLS passthrough. Bila perangkat terhubung langsung tanpa stream proxy, buka aturan firewall Windows untuk `:8443` dari subnet perangkat. |

Catatan: `setup.ps1` saat diberi `-ProxyIp` / `PROXYIP` membuat dua aturan firewall (`Cendoryx dashboard` dan `Cendoryx devices`) yang masing-masing hanya mengizinkan `RemoteAddress` dari IP proxy tersebut; jika `-ProxyIp` kosong, keduanya dibuka ke `LocalSubnet`.
- **Jika reverse proxy (mis. Caddy) berjalan di host Windows yang sama (`127.0.0.1`):** tutup/hapus rule firewall `Cendoryx dashboard` agar port `:8080` HTTP polos tidak terbuka ke `LocalSubnet` (trafik loopback dari proxy ke `127.0.0.1:8080` tetap diizinkan tanpa rule inbound LAN):
  ```powershell
  Remove-NetFirewallRule -DisplayName "Cendoryx dashboard" -ErrorAction SilentlyContinue
  ```
- **Jika perangkat terhubung langsung ke `:8443` tanpa melalui proxy L4:** tambahkan/sesuaikan aturan firewall Windows untuk mengizinkan port `:8443/tcp` dari subnet perangkat Anda:
  ```powershell
  New-NetFirewallRule -DisplayName "Cendoryx devices LAN" -Direction Inbound -Protocol TCP -LocalPort 8443 -RemoteAddress <SUBNET_PERANGKAT> -Action Allow
  ```

## Lokasi File & Layanan

| Komponen | Lokasi |
|---|---|
| Program | `C:\Program Files\Cendoryx\` (`cendoryx.exe`, `cendoryx-admin.exe`, `cendoryx-updater.exe`, `setup.ps1`, `retention.ps1`, `app-role.sql`, `VERSION`, `pgsql\`, `migrations\`) |
| File bootstrap | `%ProgramData%\Cendoryx\cendoryx.conf` |
| Data (PKI, APK, setup code) | `%ProgramData%\Cendoryx\data\` |
| Cluster database | `%ProgramData%\Cendoryx\pgdata\` (port `54329`, `127.0.0.1` saja) |
| Log | `%ProgramData%\Cendoryx\logs\setup.log`, `cendoryx.log`, `updater.log`, `retention.log` |
| Backup | `%ProgramData%\Cendoryx\backups\` |
| Paket basemap (peta) | `%ProgramData%\Cendoryx\maps\` — di luar MSI, di luar `data.zip`, dan dipertahankan saat upgrade serta uninstall tanpa `-Purge`. Lokasi diatur `CENDORYX_MAP_DIR` di `cendoryx.conf`. Impor dari media lokal: `setup.ps1 -Mode install-basemap -BasemapPath D:\media\maps` (manifest dan setiap SHA-256 diverifikasi dua kali, hanya file yang disebut manifest yang disalin, link/reparse point ditolak, layanan dihentikan saat swap; tidak menerima URL). Akun layanan diberi akses baca (RX) pada folder ini. |
| Layanan Windows | `Cendoryx` (`NT SERVICE\Cendoryx`, delayed start), `CendoryxPostgreSQL` (`NetworkService`), `CendoryxUpdater` (`LocalSystem`, loopback `127.0.0.1:18910`) |
| Konfigurasi & state updater | `%ProgramData%\Cendoryx\updater.conf`, `%ProgramData%\Cendoryx\data\updater-cache\`, `updater-backups\`, `updater-logs\` |
| Tugas terjadwal | `Cendoryx custody retention` |

## Upgrade, Uninstall, Backup & Restore

- **Pembaruan dari Dashboard (direkomendasikan):** `setup.ps1` memasang layanan `CendoryxUpdater` (`%ProgramData%\Cendoryx\updater.conf`, terhubung otomatis ke `cendoryx.conf`). Di dashboard (**Pengaturan → Pengaturan instalasi → Pembaruan**), admin instansi dapat memicu **Update sekarang** (1-klik online atau terjadwal saat maintenance window) maupun **Unggah & Terapkan** bundle offline bertanda tangan Ed25519 (`.zip` / `.tar.gz` target `windows-x64`):
  1. `CendoryxUpdater` memverifikasi tanda tangan Ed25519, hash SHA-256, kelayakan lisensi, dan memastikan tidak ada proses `msiexec` lain yang berjalan.
  2. Menyimpan dump database pra-update ke `%ProgramData%\Cendoryx\data\updater-backups\` serta menyimpan cache MSI `N-1` dan `N` di `%ProgramData%\Cendoryx\data\updater-cache\` (`cendoryx-server-<versi>-x64.msi`).
  3. Menulis `%ProgramData%\Cendoryx\data\updater-pending.json` dan menjalankan MSI senyap: `msiexec.exe /i <cached-msi> /qn /norestart /l*v <updater-logs\msi-<run>.log>`. Karena MSI memanggil `setup.ps1 -Mode preupgrade`, layanan Windows dihentikan dengan bersih sebelum file diganti.
  4. Saat `CendoryxUpdater` menyala kembali setelah MSI selesai, ia memeriksa `/readyz` dan `/v1/version` dan mencatat status akhir `succeeded` atau `rolled_back`.

  `updater-cache\` hanya bisa dibuka SYSTEM dan Administrators. Server yang versinya dipasang manual lewat MSI belum punya MSI versi itu di sana: saat MSI yang lebih baru dipasang (manual atau dari dashboard), sesudah backup berhasil ia menyalin paket versi terpasang dari cache Windows Installer ke `updater-cache\` dan hanya menyisakan versi itu dan versi baru. Tombol Rollback tetap hanya muncul sesudah pembaruan dari dashboard. Bila cache Windows Installer sudah tidak ada, atau `data\` / `updater-cache\` berupa junction, pembaruan tetap jalan, `setup.log` menulis `Rollback will not be offered`, dan tombolnya tidak muncul.

  Server Windows 0.5.0 ke bawah yang cadangan dari layarnya gagal `invalid database DSN format for pg_dump` diperbaiki sendiri saat naik ke 0.6.0; tidak ada langkah admin.
- **Rollback (Dashboard atau `msiexec` manual):** Klik **Rollback ke v\<versi\>** di halaman **Pembaruan** untuk menurunkan versi memakai MSI `N-1` di `updater-cache\` (didukung karena `cendoryx-server.wxs` menyetel `AllowDowngrades="yes"`). Jika dashboard tidak bisa diakses, jalankan sebagai Administrator:

  ```powershell
  & {
    $msi = "$env:ProgramData\Cendoryx\data\updater-cache\cendoryx-server-<versi-sebelumnya>-x64.msi"
    if (-not (Test-Path -LiteralPath $msi)) { throw "Berkas tidak ditemukan: $msi" }
    Start-Process msiexec -ArgumentList "/i `"$msi`" /qn /l*v `"rollback.log`"" -Wait -PassThru | Select-Object ExitCode
  }
  ```

  Migrasi database bersifat *expand-only* dan tidak dibatalkan otomatis; lakukan restore backup bila perlu kembali ke skema database sebelumnya.
  Bila pemasangan MSI gagal sesudah versi baru sempat berjalan (mis. tidak sehat), rollback lebih dulu menghentikan `Cendoryx` dan `CendoryxUpdater` versi yang gagal (`RunRollbackStop`, sebelum berkas lama dipulihkan supaya biner yang masih dipegang proses gagal tidak lagi memaksa Windows Installer menunda pemulihan sampai reboot), lalu menyalakan versi terpasang dari berkasnya (`setup.ps1 -Mode start`, `RunRollbackStart`) dan baru menulis `rollback: Cendoryx <versi> is answering` bila `/readyz` 200 dan `/v1/version` sama dengan `VERSION` terpasang. PostgreSQL dan layanan lain tidak dihentikan.
- **Pemulihan setelah listrik mati saat update (0.6.0 ke atas):** MSI mengunci `%ProgramData%\Cendoryx\updater-state` (SYSTEM/Administrators saja) sebelum mengganti berkas, dan `setup.ps1` mendaftarkan tugas SYSTEM `Cendoryx update recovery` yang berjalan saat startup tanpa login memakai salinan `%ProgramData%\Cendoryx\recovery\recovery.ps1` di luar berkas MSI. Bila pembaruan terputus, tugas itu memeriksa `/readyz` + `/v1/version` dari salinan konfigurasi tepercaya (`updater.conf.valid`), mempertahankan versi yang sehat, dan bila tidak ada yang menjawab menjalankan `msiexec /fa` dari paket terdaftar di `Windows\Installer` paling banyak sekali per run (catatan di `updater-state\recovery-repair.json` ditulis sebelum repair). Hasilnya (`recovery.log`, `recovery.json`) dipakai pembaru untuk menutup run; database dan data tidak disentuh. Uninstall mencabut tugas dan salinannya. Batas: versi 0.5.0 dan sebelumnya belum punya kunci/tugas/pemulih ini; jalur aman untuk 0.5.0 tetap `msiexec /fa` manual memakai paket di `Windows\Installer` (lihat bagian rollback).
- **Upgrade (CLI manual):** instal MSI versi lebih baru dengan cara yang sama (`setup.ps1 -Mode preupgrade` otomatis membuat backup `cendoryx-pre-upgrade-*.zip` terlebih dahulu). Bila backup itu gagal, update berhenti sebelum file diganti (exit `1603`; alasannya di `%ProgramData%\Cendoryx\logs\setup.log`). Kalau instalasi lama memang rusak (mis. PostgreSQL tidak bisa jalan), salin dulu folder `%ProgramData%\Cendoryx`, uninstall (data tetap), lalu pasang versi baru.
- **Uninstall:** `msiexec /x "<jalur-penuh-msi>" /qn` menghapus program namun tetap menyimpan database dan `%ProgramData%\Cendoryx` sehingga instal ulang tetap memakai data lama. Tambahkan `PURGE=1` untuk ikut menghapus seluruh data.
- **Backup manual:** `powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode backup` (menulis arsip `cendoryx-manual-*.zip` ke `%ProgramData%\Cendoryx\backups\`).
- **Restore:** untuk arsip dengan bootstrap terenkripsi (`cendoryx.conf.enc`), isi `CENDORYX_BACKUP_PASSPHRASE` lewat prompt aman (hindari menaruh frasa sandi di argumen CLI), lalu jalankan `setup.ps1 -Mode restore`:
  ```powershell
  $sec = Read-Host -Prompt "Passphrase backup" -AsSecureString
  $env:CENDORYX_BACKUP_PASSPHRASE = [Net.NetworkCredential]::new('', $sec).Password
  try {
    powershell -ExecutionPolicy Bypass -File "C:\Program Files\Cendoryx\setup.ps1" -Mode restore -Backup <file.zip>
  } finally {
    Remove-Item Env:CENDORYX_BACKUP_PASSPHRASE -ErrorAction SilentlyContinue
  }
  ```

> **PERINGATAN BACKUP OFF-HOST (KUNCI MASTER):**
> Setiap arsip backup (`.zip`) berisi dump PostgreSQL (`db.dump`), folder data (`data.zip`: CA managed PKI, APK, katalog), dan file bootstrap (`cendoryx.conf` atau `cendoryx.conf.enc`) yang memuat **`CENDORYX_MASTER_KEY`**. Aktifkan **Frasa sandi enkripsi bootstrap** di **Pengaturan → Pengaturan instalasi → Backup** dan **salin file backup secara berkala ke penyimpanan di luar host (off-host)** yang aman. Tanpa salinan off-host + kunci master, seluruh identitas PKI dan rahasia instalasi tidak dapat dipulihkan jika disk server rusak.

## Pemecahan Masalah (Troubleshooting)

- **EDR atau antivirus:** Izinkan folder `C:\Program Files\Cendoryx\` (seluruh layanan dan skrip PowerShell setup) di kebijakan EDR/AV sebelum instalasi. Jika EDR memblokir `cendoryx.exe`, instalasi gagal dengan kode `1603` dan Event Log System mencatat event `7000` untuk layanan `Cendoryx` dengan kode error `5` (*access denied*).
- **Instalasi gagal dengan 1603:** Periksa penyebabnya di log MSI:
  `Get-Content install.log -Encoding Unicode | Select-String 'WixQuietExec:'`.
- **PostgreSQL gagal menyala** (*"pre-existing shared memory block is still in use"* di Event Log Application, sumber PostgreSQL): masih ada proses `postgres.exe` sisa dari run sebelumnya. `setup.ps1` menghentikan proses sisa secara otomatis; jika masih tertahan, restart server.
- **Port sudah dipakai atau dipesan Windows:** Program lain sedang memakai port, atau Windows memesannya untuk Hyper-V, WSL 2, atau Docker Desktop (`netsh int ipv4 show excludedportrange protocol=tcp`). Halaman Network dan silent install sama-sama menolak port tersebut dan menawarkan port bebas. Blok port cadangan dipilih ulang tiap boot; jika setelah reboot muncul error `bind: An attempt was made to access a socket in a way forbidden by its access permissions`, jalankan ulang MSI dengan port baru (`DASHBOARDPORT`/`AGENTPORT`) lalu arahkan proxy ke port baru tersebut.

## Lisensi, Trust Anchor & Validasi Pra-Upgrade

Rilis MSI produksi dibangun dengan `$env:CENDORYX_EMBEDDED_LICENSE_KEYS` (wajib dan divalidasi oleh `deploy/build-windows-release.ps1`, misalnya `k1:<base64>`; opsi `-AllowDevWithoutLicenseKeys` hanya untuk build dev/uji internal dan tidak boleh dikirim ke pelanggan). Tool dev `server/cmd/license-dev` (`keygen`/`issue`) tidak pernah dibangun atau dikemas ke dalam MSI, dan `cendoryx-admin.exe` hanya menyediakan `license activate`.

Pada binary rilis:

- `CENDORYX_LICENSE_PUBLIC_KEY` di `%ProgramData%\Cendoryx\cendoryx.conf` **diabaikan** (tidak memperluas trust anchor dan tidak menggagalkan startup; `cendoryx.exe` mencatat warning di log serta mengembalikan `override_ignored: true` pada `GET /v1/license`). Jangan tambahkan `CENDORYX_LICENSE_PUBLIC_KEY` pada instalasi produksi.
- `cendoryx-admin.exe license activate` menolak flag `-public` pada binary rilis dengan embedded keys.
- Untuk pengujian lokal/dev tanpa kunci tertanam, gunakan `go run ./cmd/license-dev keygen|issue` dari `server/` pada build dev saja.

### Validasi kepercayaan sebelum upgrade (existing deployments)

Sebelum menjalankan upgrade MSI dari versi lama:

1. Periksa `%ProgramData%\Cendoryx\cendoryx.conf` dari PowerShell Administrator untuk mendeteksi override lama:
   ```powershell
   Select-String -Path "$env:ProgramData\Cendoryx\cendoryx.conf" -Pattern '^CENDORYX_LICENSE_PUBLIC_KEY='
   ```
2. Periksa tabel `instance_license` / `license` (atau `GET /v1/license` dengan sesi login; tanpa login menjawab 401) guna memastikan `format_version` (`v2`) dan `key_id` sesuai dengan authority key vendor yang tertanam di MSI target. Jika instalasi memakai kunci kustom/dev atau lisensi `v1`, siapkan/aktifkan lisensi `v2` bertanda tangan authority vendor sebelum cutover, lalu hapus baris `CENDORYX_LICENSE_PUBLIC_KEY` yang usang dari `%ProgramData%\Cendoryx\cendoryx.conf` dan restart service (`Restart-Service Cendoryx`).
3. Setelah upgrade, pastikan `%ProgramData%\Cendoryx\logs\cendoryx.log` mencatat `"license verification enabled"` dengan `source=embedded` dan kartu **Pengaturan → Lisensi** menampilkan status aktif tanpa warning `override_ignored`.
