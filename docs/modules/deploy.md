# Modul: deploy

## Fungsi
Aset deployment produksi dan rilis: stack Docker Compose terpisah untuk MDM dan License Server, installer native Linux (`systemd`) & Windows Server (MSI + PowerShell), skrip build/release/signing, migrasi database, backup/restore, instalasi paket peta offline, provisioning USB, dan contoh konfigurasi Caddy.

## File inti
- **Docker Compose MDM:** `deploy/compose.prod.yml` (profil produksi strict `@sha256:`, non-root `10001:10001`, `ManagedPKI`, `CENDORYX_DATA_DIR=/var/lib/cendoryx/data`), `deploy/compose.build.yml`, `deploy/compose.static-tls.yml`, `deploy/.env.example`.
- **Docker Compose License Server:** `deploy/compose.license-server.yml`, `deploy/compose.license-server.build.yml`, `deploy/.env.license-server.example`, `deploy/license-server-role.sql`.
- **Installer native & runbook:** `deploy/linux/README.md`, `deploy/windows/README.md`, `deploy/caddy/Caddyfile.example`, `docs/runbooks/`.
- **Operasi MDM:** `deploy/migrate.sh`, `deploy/backup.sh`, `deploy/backup.ps1`, `deploy/restore.sh`, `deploy/docker-update.sh`, `deploy/docker-install-maps.sh`, `deploy/docker-install-maps.ps1`.
- **Operasi License Server:** `deploy/migrate-central.sh`, `deploy/backup-license-server.sh`, `deploy/restore-license-server.sh`, `deploy/docker-update-license-server.sh`, `deploy/validate-license-keys.sh`.
- **Build & provisioning:** `deploy/build-release.ps1`, `deploy/build-signed-release.ps1`, `deploy/build-windows-release.ps1`, `deploy/build-license-server-release.ps1`, `deploy/build-license-server-windows.ps1`, `deploy/assemble-deployment-package.ps1`, `deploy/provision-usb.sh`, `deploy/provision-usb.ps1`.
- **Container build server:** `server/Dockerfile` (target: `build`, `migrate`, `migrate-central`, `updater`, `license-server`, `api`).

## Relasi
- **Memanggil:** `server/migrations/`, `server/migrations-central/`, `server/dev/app-role.sql`, image PostgreSQL 16 & binary dari `server/`, `web/`, `agent-windows/`.
- **Dipanggil oleh:** operator produksi / pipeline rilis (`.github/workflows/release.yml` — isi workflow release belum dipastikan).
- **Kontrak bersama:** variabel env di `deploy/.env.example` dan `deploy/.env.license-server.example` (jangan commit `.env` aktual); port dashboard `:8080` (di belakang proxy HTTPS `:443`) dan port agen `:8443` (TCP/TLS passthrough tanpa terminasi TLS di proxy).

## Perintah tes
- Installer Linux nyata (job CI `linux-installer`, mesin systemd sekali pakai): `sudo bash deploy/linux/test/install-migrate.sh <folder-paket>`.
- Validasi sintaks & build image lokal (sesuai CI):
  - `cd server && docker build --build-arg ALLOW_DEV_WITHOUT_LICENSE_KEYS=true -t cendoryx-api:ci .` (tanpa arg tersebut, build wajib gagal closed).
  - Validasi `docker compose config` dengan file env contoh: belum dipastikan dijalankan di repo.

## Jebakan terbukti dari kode
- **Pemasang peta:** `docker-install-maps.ps1` harus jalan di PowerShell 5.1 dan 7 dan menyalin dengan `docker cp` (tar lewat pipa PowerShell dibaca ke memori dan gagal di atas 2 GB). `map-package.sh` memverifikasi semua aset dalam satu proses `sha256sum`; proses per berkas membuat Git Bash macet pada paket berisi ratusan glyph.
- **Rollback Windows:** `RunPreUpgrade` di `cendoryx-server.wxs` (kode MSI BARU, sebab `setup.ps1` yang terpasang masih lama) menyalin MSI versi terpasang dari `LocalPackage` Windows Installer ke `data\updater-cache\` dan memangkas paket versi lain; `SecureMsiCache` di `setup.ps1` membatasi folder itu ke SYSTEM/Administrators (akun layanan punya Modify di `data\`, sedangkan MSI di sana dijalankan sebagai SYSTEM). Sumbernya dicari lewat UpgradeCode dan harus berada di `Windows\Installer`; `data\` atau `updater-cache\` yang berupa tautan (junction) ditolak dan folder dikunci sebelum ada yang disalin atau dihapus, bila tidak bisa dipastikan aman MSI lama tidak disimpan dan pembaruan tetap jalan. Di perintah itu dilarang kurung siku dan properti di dalam kurung kurawal. Uji: `deploy/windows/test/check-msi.ps1`.
- **Sandi peran yang masuk URL** harus bebas `/ + =` (`RandomPassword` / `random_pw`): `/` mengakhiri bagian host, sehingga sampai 0.5.0 cadangan dari layar dan terjadwal di Windows gagal `invalid database DSN format for pg_dump`. `SyncBackupPassword` di `setup.ps1` (pasang, perbaikan, naik versi, restore) menulis ulang URL dari `backup-role.pw` dengan enkode persen; sandinya tidak diganti, jadi versi lama tetap membacanya. Linux memakai `random_pw` dan Docker mengirim sandi terpisah (server yang meng-enkode), keduanya tidak kena.
- **nginx image web** (`web/web.conf`) mencari nama `api` lewat DNS Docker (`resolver 127.0.0.11` + `proxy_pass $api`); `proxy_pass http://api:8080` literal menyimpan IP saat start dan memberi 502 setelah kontainer `api` dibuat ulang. Tes: `bash deploy/linux/test/check-web-nginx.sh`.
- **Kontrak `migrate.sh`:** pemanggil wajib mengirim `CENDORYX_APP_DB_PASSWORD` **dan** `CENDORYX_BACKUP_DB_PASSWORD` lewat environment (bukan argumen). Sandi backup harus sama dengan yang dipakai API: Docker memakai variabel itu, Linux native mengambilnya dari `CENDORYX_BACKUP_DATABASE_URL` di `cendoryx.conf` (dibuat bila belum ada; URL tanpa sandi diisi sandi itu, dan CENDORYX_BACKUP_DB_PASSWORD di berkas itu didahulukan). `migrate.sh` satu-satunya pembuat peran `cendoryx_backup` di Linux/Docker; kegagalannya menghentikan `install.sh` (upgrade juga mengembalikan binary lama). Menjalankan ulang `install.sh` memulihkan grant dan sandi peran.
- **Konflik dokumentasi:** `docs/dev-environment.md:19-22` menyatakan `deploy/compose.prod.yml` khusus dev/lab karena `CENDORYX_DATA_DIR` tidak diset dan memakai updater sidecar. Faktanya `deploy/compose.prod.yml:5-11,85` menyetel `CENDORYX_DATA_DIR: /var/lib/cendoryx/data`, mewajibkan `@sha256:`, dan **tanpa** updater sidecar (selaras dengan `README.md:55-58`).
- Port agen `:8443` **tidak boleh** diterminasi TLS di reverse proxy agar mTLS perangkat tetap sampai ke proses `api` (`README.md:53`, `deploy/compose.prod.yml:23-24`).
- Paket basemap dipasang ke volume terpisah `cendoryx_maps:/var/lib/cendoryx/maps:ro` agar backup volume data tidak membawa gigabyte tile peta (`deploy/compose.prod.yml:118-120`).
- Jangan salin nilai secret atau isi `.env` ke dokumentasi atau Git.
- `deploy/restore.sh` menerima backup `backup.sh` dan backup dari layar. Untuk yang dari layar: pasang server baru dulu (`.env` ada), lalu restore menyalin pengaturan dan `MASTER_KEY` lama ke `.env` itu; sandi database dan ref image tetap milik server baru. Paket peta tidak ikut backup mana pun.
- `restore.sh` mengekstrak volume ke `.cdx-restore` di volume itu dulu (cek ruang kosong) dan baru mengganti isi lama; `backups/` dipertahankan. Dari backup layar hanya kunci `dashboard_keys` (= `envBootstrapKeys`) yang masuk `.env`, ditulis dengan `cdx_env_quote`; uji `bash deploy/linux/test/check-restore-env.sh`. Batas ekstraksi 200 GiB (`CDX_MAX_EXTRACT_BYTES`). Arsip `backup.sh` ke server yang benar-benar baru: restore tanpa `.env` dan beri `--api-image`.
