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
- Validasi sintaks & build image lokal (sesuai CI):
  - `cd server && docker build --build-arg ALLOW_DEV_WITHOUT_LICENSE_KEYS=true -t cendoryx-api:ci .` (tanpa arg tersebut, build wajib gagal closed).
  - Validasi `docker compose config` dengan file env contoh: belum dipastikan dijalankan di repo.

## Jebakan terbukti dari kode
- **Konflik dokumentasi:** `docs/dev-environment.md:19-22` menyatakan `deploy/compose.prod.yml` khusus dev/lab karena `CENDORYX_DATA_DIR` tidak diset dan memakai updater sidecar. Faktanya `deploy/compose.prod.yml:5-11,85` menyetel `CENDORYX_DATA_DIR: /var/lib/cendoryx/data`, mewajibkan `@sha256:`, dan **tanpa** updater sidecar (selaras dengan `README.md:55-58`).
- Port agen `:8443` **tidak boleh** diterminasi TLS di reverse proxy agar mTLS perangkat tetap sampai ke proses `api` (`README.md:53`, `deploy/compose.prod.yml:23-24`).
- Paket basemap dipasang ke volume terpisah `cendoryx_maps:/var/lib/cendoryx/maps:ro` agar backup volume data tidak membawa gigabyte tile peta (`deploy/compose.prod.yml:118-120`).
- Jangan salin nilai secret atau isi `.env` ke dokumentasi atau Git.
